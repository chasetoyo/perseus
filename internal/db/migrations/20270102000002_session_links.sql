-- migrate:up

-- A link that opens one session for whoever has it, until its driver stops it.
-- The token is the whole of the permission, so it is random and long. Stored as
-- it is, because the driver can come back for the same link.
CREATE TABLE session_links (
    session_id UUID        PRIMARY KEY REFERENCES sessions(id) ON DELETE CASCADE,
    token      TEXT        NOT NULL UNIQUE,
    -- The picture a chat shows for the link, as a JPEG.
    picture    BYTEA       NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- Opening a link adds a share like one made by name. Marked, so that stopping
-- the link takes back what it gave and nothing else.
ALTER TABLE session_shares
    ADD COLUMN via_link BOOLEAN NOT NULL DEFAULT false;

-- migrate:down

DELETE FROM session_shares WHERE via_link;
ALTER TABLE session_shares DROP COLUMN IF EXISTS via_link;
DROP TABLE IF EXISTS session_links;
