-- migrate:up

-- distance_m is rewritten by every summary recompute. While it sits in an
-- index no update of it can be HOT, so each one rewrote all four sample
-- indexes. No query filters or orders samples by distance_m.
DROP INDEX IF EXISTS idx_samples_session_lap_dist;

-- LapBoundsBySessionID, the only reader filtering on session alone, is served
-- by the session_id prefix of idx_telemetry_session_lap_elapsed.
DROP INDEX IF EXISTS idx_telemetry_session_recorded_at;

-- Both are prefixes of idx_sessions_user_updated (user_id, updated_at, id).
DROP INDEX IF EXISTS idx_sessions_user_id;
DROP INDEX IF EXISTS idx_sessions_user_updated_at;

-- ListSessionsByUserID pages by started_at DESC.
CREATE INDEX IF NOT EXISTS idx_sessions_user_started
    ON sessions (user_id, started_at DESC) WHERE deleted = false;

-- ListConfigBestsBefore reads one user's sessions at one layout on one day.
CREATE INDEX IF NOT EXISTS idx_sessions_user_config_started
    ON sessions (user_id, track_config_id, started_at) WHERE deleted = false;

-- migrate:down

DROP INDEX IF EXISTS idx_sessions_user_config_started;
DROP INDEX IF EXISTS idx_sessions_user_started;
CREATE INDEX IF NOT EXISTS idx_sessions_user_updated_at ON sessions (user_id, updated_at);
CREATE INDEX IF NOT EXISTS idx_sessions_user_id ON sessions (user_id);
CREATE INDEX IF NOT EXISTS idx_telemetry_session_recorded_at ON telemetry_samples (session_id, recorded_at);
CREATE INDEX IF NOT EXISTS idx_samples_session_lap_dist ON telemetry_samples (session_id, lap_number, distance_m);
