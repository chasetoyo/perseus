-- migrate:up

-- A client-generated identifier for one recorded session's upload. It is what
-- makes a retried backfill safe: the overlap check in FindOverlappingSession
-- deliberately excludes historical sessions, so without this a re-POST after a
-- timeout was indistinguishable from a second drive and created a second
-- session.
ALTER TABLE sessions ADD COLUMN upload_id TEXT;

-- Scoped per user, not globally: upload ids come from client-side row ids and
-- are only guaranteed unique within one device's database. Partial, so the
-- overwhelming majority of sessions (live ones, which have no upload) don't
-- carry an index entry, and so a soft-deleted session doesn't block re-uploading
-- the same recording.
CREATE UNIQUE INDEX idx_sessions_user_upload_id
    ON sessions (user_id, upload_id)
    WHERE upload_id IS NOT NULL AND deleted = FALSE;

-- One row per accepted chunk. A large session cannot go up in a single request
-- forever, and chunking needs its own dedupe: the upload_id identifies the
-- session, this identifies which pieces of it have already landed, so a retried
-- chunk is a no-op rather than a double insert of its samples.
CREATE TABLE backfill_chunks (
    session_id  UUID        NOT NULL REFERENCES sessions (id) ON DELETE CASCADE,
    chunk_index INTEGER     NOT NULL,
    received_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (session_id, chunk_index)
);

-- migrate:down

DROP TABLE IF EXISTS backfill_chunks;
DROP INDEX IF EXISTS idx_sessions_user_upload_id;
ALTER TABLE sessions DROP COLUMN IF EXISTS upload_id;
