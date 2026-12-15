-- migrate:up

-- A layout with sessions on it is locked: its timing lines are what those laps
-- were measured against, so editing them would silently change what every lap
-- time on it means. The track service asks "does this layout have sessions?"
-- before any geometry edit, and every track read reports it per layout as
-- has_sessions so the app can show the lock before a driver tries.
--
-- That question is an EXISTS over sessions by track_config_id, which until now
-- had no index — every list page would have been a sequential scan of sessions
-- per layout. Partial on the rows the lock actually counts: a deleted session
-- no longer holds anything in place, and an untimed session has no layout.

CREATE INDEX idx_sessions_track_config_id ON sessions (track_config_id)
WHERE deleted = false AND track_config_id IS NOT NULL;

-- migrate:down

DROP INDEX IF EXISTS idx_sessions_track_config_id;
