-- migrate:up

-- Durable analysis jobs, daily lap rollups, and a summary lifecycle on sessions.
--
-- Until now a summary was computed in a goroutine guarded by a Redis lock,
-- started by whichever request happened to notice it was missing. A restart,
-- a scale-to-zero, or a Redis flush lost the work silently, and nothing ever
-- went back to re-score the sessions a deletion had changed. Jobs now live in
-- Postgres: enqueued in the same transaction as the change that needs them,
-- claimed with FOR UPDATE SKIP LOCKED, retried with backoff, and kept as
-- 'failed' once they run out of attempts so a poisoned session stops looping.

-- The summary lifecycle the app reads to tell "still scoring" from "never
-- will be". IF NOT EXISTS because schema.sql was dumped from a database that
-- already carried these columns from a migration that never reached main.
ALTER TABLE sessions
    ADD COLUMN IF NOT EXISTS summary_status   text     NOT NULL DEFAULT 'pending',
    ADD COLUMN IF NOT EXISTS summary_attempts smallint NOT NULL DEFAULT 0;

DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint WHERE conname = 'sessions_summary_status_check'
    ) THEN
        ALTER TABLE sessions ADD CONSTRAINT sessions_summary_status_check
            CHECK (summary_status IN ('pending', 'processing', 'ready', 'failed'));
    END IF;
END $$;

UPDATE sessions s SET summary_status = 'ready'
WHERE EXISTS (SELECT 1 FROM session_summaries ss WHERE ss.session_id = s.id);

-- The change feed reads a user's live sessions changed after a time.
CREATE INDEX IF NOT EXISTS idx_sessions_user_updated
    ON sessions (user_id, updated_at, id);

-- What a syncing device is told about deletions: the id and when, nothing of
-- the session. Deliberately not a foreign key to sessions, so purging
-- soft-deleted sessions never shortens or lengthens how long a device can be
-- told; the runner deletes rows past the 30-day retention window.
CREATE TABLE session_deletions (
    session_id uuid        PRIMARY KEY,
    user_id    uuid        NOT NULL,
    deleted_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX session_deletions_user_deleted
    ON session_deletions (user_id, deleted_at);
CREATE INDEX session_deletions_deleted_at
    ON session_deletions (deleted_at);

INSERT INTO session_deletions (session_id, user_id, deleted_at)
SELECT s.id, s.user_id, COALESCE(s.deleted_at, s.updated_at)
FROM sessions s
JOIN users u ON u.id = s.user_id AND u.deleted = false
WHERE s.deleted = true
  AND COALESCE(s.deleted_at, s.updated_at) > now() - interval '30 days'
ON CONFLICT DO NOTHING;

CREATE TABLE analysis_jobs (
    id              bigserial PRIMARY KEY,
    kind            text NOT NULL CHECK (kind IN ('summarize_session', 'rescore_config')),
    user_id         uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    session_id      uuid REFERENCES sessions(id) ON DELETE CASCADE,
    track_config_id uuid REFERENCES track_configs(id) ON DELETE CASCADE,

    -- rescore_config only: the earliest day whose laps changed. Every session
    -- before it was scored against bests that are still true, so only this day
    -- and later are rebuilt and re-scored. Null means the whole history.
    from_day        date,

    -- 'pending' covers queued and running; a running job is one whose lease
    -- (locked_until) is in the future. Done jobs are deleted.
    status          text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'failed')),
    attempts        smallint NOT NULL DEFAULT 0,
    run_after       timestamptz NOT NULL DEFAULT now(),
    locked_until    timestamptz,
    last_error      text,
    created_at      timestamptz NOT NULL DEFAULT now(),
    updated_at      timestamptz NOT NULL DEFAULT now(),

    CHECK (
        (kind = 'summarize_session' AND session_id IS NOT NULL) OR
        (kind = 'rescore_config' AND track_config_id IS NOT NULL)
    )
);

-- One live job per target. A second request for the same work merges into the
-- first (and, if that one is already running, makes it run again) instead of
-- queuing a duplicate.
CREATE UNIQUE INDEX analysis_jobs_one_summary
    ON analysis_jobs (session_id) WHERE kind = 'summarize_session' AND status = 'pending';
CREATE UNIQUE INDEX analysis_jobs_one_rescore
    ON analysis_jobs (user_id, track_config_id) WHERE kind = 'rescore_config' AND status = 'pending';
CREATE INDEX analysis_jobs_due ON analysis_jobs (run_after) WHERE status = 'pending';

-- One row per driver, layout, vehicle and UTC day: that day's quickest clean
-- lap and how much driving backs it.
--
-- Bests and Pace references are minima over these rows, so a change to one day
-- rebuilds that day's row and everything downstream re-reads a handful of
-- rows rather than every lap the driver has ever driven at the layout.
CREATE TABLE daily_lap_rollups (
    user_id          uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    track_config_id  uuid NOT NULL REFERENCES track_configs(id) ON DELETE CASCADE,
    vehicle_id       uuid REFERENCES vehicles(id) ON DELETE CASCADE,
    day              date NOT NULL,
    best_lap_ms      integer NOT NULL CHECK (best_lap_ms > 0),
    best_lap_id      uuid NOT NULL REFERENCES laps(id) ON DELETE CASCADE,
    best_session_id  uuid NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
    best_achieved_at timestamptz NOT NULL,
    session_count    integer NOT NULL,
    clean_lap_count  integer NOT NULL,
    updated_at       timestamptz NOT NULL DEFAULT now(),
    UNIQUE NULLS NOT DISTINCT (user_id, track_config_id, vehicle_id, day)
);

WITH clean AS (
    SELECT s.user_id, s.track_config_id, s.vehicle_id,
           (s.started_at AT TIME ZONE 'UTC')::date AS day,
           s.id AS session_id, l.id AS lap_id, l.duration_ms,
           COALESCE(l.ended_at, s.started_at) AS achieved_at
    FROM sessions s
    JOIN users u          ON u.id = s.user_id AND u.deleted = false
    JOIN track_configs tc ON tc.id = s.track_config_id
    JOIN laps l           ON l.session_id = s.id AND l.quality = 'clean' AND l.duration_ms > 0
    WHERE s.deleted = false
),
best AS (
    SELECT DISTINCT ON (user_id, track_config_id, vehicle_id, day) *
    FROM clean
    ORDER BY user_id, track_config_id, vehicle_id, day, duration_ms ASC, achieved_at ASC
),
counts AS (
    SELECT user_id, track_config_id, vehicle_id, day,
           COUNT(DISTINCT session_id) AS session_count, COUNT(*) AS clean_lap_count
    FROM clean
    GROUP BY user_id, track_config_id, vehicle_id, day
)
INSERT INTO daily_lap_rollups (
    user_id, track_config_id, vehicle_id, day,
    best_lap_ms, best_lap_id, best_session_id, best_achieved_at,
    session_count, clean_lap_count
)
SELECT b.user_id, b.track_config_id, b.vehicle_id, b.day,
       b.duration_ms, b.lap_id, b.session_id, b.achieved_at,
       c.session_count, c.clean_lap_count
FROM best b
JOIN counts c ON c.user_id = b.user_id
             AND c.track_config_id = b.track_config_id
             AND c.vehicle_id IS NOT DISTINCT FROM b.vehicle_id
             AND c.day = b.day;

-- Re-score everything once. Pace is now measured against the best from
-- earlier sessions only, and scores computed before this ran may have been
-- measured against laps from sessions that have since been deleted.
INSERT INTO analysis_jobs (kind, user_id, track_config_id)
SELECT DISTINCT 'rescore_config', s.user_id, s.track_config_id
FROM sessions s
JOIN users u          ON u.id = s.user_id AND u.deleted = false
JOIN track_configs tc ON tc.id = s.track_config_id
WHERE s.deleted = false;

-- Closed sessions that were never summarised: the old path only noticed them
-- when someone asked for the summary.
INSERT INTO analysis_jobs (kind, user_id, session_id)
SELECT 'summarize_session', s.user_id, s.id
FROM sessions s
JOIN users u ON u.id = s.user_id AND u.deleted = false
WHERE s.deleted = false
  AND s.status IN ('closed', 'historical')
  AND NOT EXISTS (SELECT 1 FROM session_summaries ss WHERE ss.session_id = s.id);

-- migrate:down

DROP TABLE IF EXISTS session_deletions;
DROP TABLE IF EXISTS daily_lap_rollups;
DROP TABLE IF EXISTS analysis_jobs;
DROP INDEX IF EXISTS idx_sessions_user_updated;
