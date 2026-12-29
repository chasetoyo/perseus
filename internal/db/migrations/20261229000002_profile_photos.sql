-- migrate:up

-- The photo itself, kept out of profiles so reading a profile never loads it.
-- In Postgres rather than on disk or in a bucket: a photo is a few hundred KB,
-- there is one per driver, and this needs no setup locally or on Cloud Run.
CREATE TABLE profile_photos (
    user_id    UUID        PRIMARY KEY REFERENCES profiles(user_id) ON DELETE CASCADE,
    data       BYTEA       NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

COMMENT ON TABLE profile_photos IS
    'One JPEG per driver. profiles.profile_photo_url is the path that serves it.';

-- migrate:down

UPDATE profiles SET profile_photo_url = NULL WHERE user_id IN (SELECT user_id FROM profile_photos);
DROP TABLE IF EXISTS profile_photos;
