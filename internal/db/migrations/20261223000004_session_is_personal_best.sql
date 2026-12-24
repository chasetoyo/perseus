-- migrate:up

ALTER TABLE sessions
    ADD COLUMN IF NOT EXISTS is_personal_best boolean DEFAULT false NOT NULL;

COMMENT ON COLUMN sessions.is_personal_best IS
    'Whether this is the driver''s best session at its layout, in any vehicle. Every layout with a live session has exactly one: the one with the quickest clean lap, or the earliest session when none has a clean lap.';

-- updated_at moves so that the change feed sends the flag to devices.
UPDATE sessions s
SET is_personal_best = true, updated_at = NOW()
FROM (
    SELECT DISTINCT ON (s.user_id, s.track_config_id) s.id
    FROM sessions s
    LEFT JOIN personal_bests pb ON pb.session_id = s.id
                               AND pb.track_config_id = s.track_config_id
    WHERE s.deleted = false AND s.track_config_id IS NOT NULL
    ORDER BY s.user_id, s.track_config_id,
             pb.duration_ms ASC NULLS LAST, pb.achieved_at, s.started_at, s.id
) best
WHERE s.id = best.id;

-- Deploys migrate before the new code is live, and the old code does not
-- maintain the flag. A re-score half an hour from now settles any layout whose
-- best moved in between; only today's rollups need rebuilding for that.
UPDATE analysis_jobs
SET run_after    = now() + interval '30 minutes',
    locked_until = NULL,
    attempts     = 0,
    updated_at   = clock_timestamp()
WHERE kind = 'rescore_config' AND status = 'pending';

INSERT INTO analysis_jobs (kind, user_id, track_config_id, from_day, run_after)
SELECT DISTINCT 'rescore_config', s.user_id, s.track_config_id,
       (now() AT TIME ZONE 'UTC')::date, now() + interval '30 minutes'
FROM sessions s
JOIN users u ON u.id = s.user_id AND u.deleted = false
WHERE s.deleted = false AND s.track_config_id IS NOT NULL
ON CONFLICT (user_id, track_config_id) WHERE kind = 'rescore_config' AND status = 'pending' DO NOTHING;

-- migrate:down

ALTER TABLE sessions
    DROP COLUMN IF EXISTS is_personal_best;
