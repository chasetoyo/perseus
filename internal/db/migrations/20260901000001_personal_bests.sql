-- migrate:up

-- F8: personal bests, one per driver per track configuration per vehicle.
--
-- This table exists for two different readers. The app reads it to answer
-- "am I faster at Laguna than I was in May", which is the retention story a
-- single-session file browser structurally cannot tell. The scorer reads it as
-- rung 1 of the Pace reference ladder — the only fair benchmark for a lap time
-- is the same driver's own history at the same configuration.
--
-- lap_id and session_id are both stored even though one implies the other:
-- lap_id is the record, session_id is what a session deletion has to find.
CREATE TABLE personal_bests (
    id              uuid PRIMARY KEY DEFAULT uuid_generate_v4(),
    user_id         uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    track_config_id uuid NOT NULL REFERENCES track_configs(id) ON DELETE CASCADE,

    -- Null means "recorded without a vehicle", which is a real category rather
    -- than missing data: a driver who never filled in their garage still has a
    -- personal best, and it must not be compared against one set in a car.
    vehicle_id      uuid REFERENCES vehicles(id) ON DELETE CASCADE,

    lap_id          uuid NOT NULL REFERENCES laps(id) ON DELETE CASCADE,
    session_id      uuid NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
    duration_ms     integer NOT NULL CHECK (duration_ms > 0),
    achieved_at     timestamptz NOT NULL,

    created_at      timestamptz NOT NULL DEFAULT now(),
    updated_at      timestamptz NOT NULL DEFAULT now(),

    -- NULLS NOT DISTINCT is the point: without it every vehicle-less best would
    -- be a separate row, because SQL's default treats two NULLs as different
    -- values and the ON CONFLICT target would never fire for them.
    UNIQUE NULLS NOT DISTINCT (user_id, track_config_id, vehicle_id)
);

-- The progression query — every best this driver has, newest first — and the
-- per-configuration lookup the Pace ladder makes on every summary.
CREATE INDEX idx_personal_bests_user ON personal_bests (user_id, achieved_at DESC);
CREATE INDEX idx_personal_bests_config ON personal_bests (user_id, track_config_id);

-- Deleting a session must recompute any best it held rather than cascade it
-- away silently, so the recompute needs to find the affected rows by session.
CREATE INDEX idx_personal_bests_session ON personal_bests (session_id);

COMMENT ON TABLE personal_bests IS
    'Best clean lap per driver per track configuration per vehicle. Recomputed, not cascaded, when a session is deleted.';

-- migrate:down

DROP TABLE IF EXISTS personal_bests;
