-- migrate:up

-- Who can see a driver's profile and sessions. Private until they choose
-- otherwise: every account so far was made before anything could be shared.
ALTER TABLE profiles
    ADD COLUMN visibility TEXT NOT NULL DEFAULT 'private'
        CHECK (visibility IN ('private', 'public'));

-- Usernames are looked up whatever their case, in full or by how they start.
-- Not unique: two that differ only in case may already exist. New ones are
-- refused by the repository.
CREATE INDEX idx_profiles_username_lower
    ON profiles (lower(username) text_pattern_ops);

-- 'profile' is whoever can see the driver's profile. The server picks one when
-- a session is created: a free drive starts private, because it usually starts
-- at home, and the rest follow the profile. The column's own default is the
-- safe one, for rows written by the version this replaces.
ALTER TABLE sessions
    ADD COLUMN visibility TEXT NOT NULL DEFAULT 'private'
        CHECK (visibility IN ('profile', 'private'));
UPDATE sessions SET visibility = 'profile' WHERE session_type <> 'free_drive';

CREATE TABLE follows (
    follower_id UUID        NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    followee_id UUID        NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    status      TEXT        NOT NULL CHECK (status IN ('pending', 'accepted')),
    created_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (follower_id, followee_id),
    CHECK (follower_id <> followee_id)
);
CREATE INDEX idx_follows_followee ON follows (followee_id, status);

CREATE TABLE blocks (
    blocker_id UUID        NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    blocked_id UUID        NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (blocker_id, blocked_id),
    CHECK (blocker_id <> blocked_id)
);
CREATE INDEX idx_blocks_blocked ON blocks (blocked_id);

-- One session shown to one driver, whatever the profile or the session says.
CREATE TABLE session_shares (
    session_id UUID        NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
    user_id    UUID        NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (session_id, user_id)
);
CREATE INDEX idx_session_shares_user ON session_shares (user_id);

-- migrate:down

DROP TABLE IF EXISTS session_shares;
DROP TABLE IF EXISTS blocks;
DROP TABLE IF EXISTS follows;
ALTER TABLE sessions DROP COLUMN IF EXISTS visibility;
DROP INDEX IF EXISTS idx_profiles_username_lower;
ALTER TABLE profiles DROP COLUMN IF EXISTS visibility;
