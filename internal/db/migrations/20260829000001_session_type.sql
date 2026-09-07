-- migrate:up

-- Every existing session was recorded against the old implicit model, where
-- lap timing was always assumed, so 'circuit' is the correct backfill value
-- rather than an arbitrary placeholder.
ALTER TABLE sessions ADD COLUMN session_type TEXT NOT NULL DEFAULT 'circuit'
    CHECK (session_type IN ('circuit', 'hill_climb', 'free_drive', 'drag'));

CREATE INDEX idx_sessions_user_session_type ON sessions (user_id, session_type);

-- migrate:down

DROP INDEX IF EXISTS idx_sessions_user_session_type;
ALTER TABLE sessions DROP COLUMN IF EXISTS session_type;
