-- migrate:up

-- 1. Create profiles table
CREATE TABLE profiles (
    id               UUID        PRIMARY KEY DEFAULT uuid_generate_v4(),
    user_id          UUID        NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    first_name       TEXT        NOT NULL DEFAULT '',
    last_name        TEXT        NOT NULL DEFAULT '',
    username         TEXT        NOT NULL,
    birthday         DATE,
    gender           VARCHAR(10),
    height_cm        NUMERIC(5,2),
    weight_kg        NUMERIC(5,2),
    profile_photo_url TEXT,
    created_at       TIMESTAMPTZ DEFAULT NOW(),
    updated_at       TIMESTAMPTZ DEFAULT NOW(),
    UNIQUE(user_id),
    UNIQUE(username)
);

CREATE INDEX idx_profiles_user_id ON profiles(user_id);

-- 2. Migrate existing user data into profiles
INSERT INTO profiles (user_id, first_name, last_name, username, birthday, gender, height_cm, weight_kg)
SELECT
    id,
    first_name,
    last_name,
    'user_' || REPLACE(id::TEXT, '-', ''),
    birthday,
    gender,
    height_cm,
    weight_kg
FROM users;

-- 3. Drop profile columns from users
ALTER TABLE users DROP COLUMN IF EXISTS first_name;
ALTER TABLE users DROP COLUMN IF EXISTS last_name;
ALTER TABLE users DROP COLUMN IF EXISTS birthday;
ALTER TABLE users DROP COLUMN IF EXISTS gender;
ALTER TABLE users DROP COLUMN IF EXISTS height_cm;
ALTER TABLE users DROP COLUMN IF EXISTS weight_kg;

-- 4. Add soft-delete to users
ALTER TABLE users ADD COLUMN deleted    BOOLEAN     NOT NULL DEFAULT FALSE;
ALTER TABLE users ADD COLUMN deleted_at TIMESTAMPTZ;

-- migrate:down

-- Restore profile columns on users
ALTER TABLE users ADD COLUMN first_name TEXT        NOT NULL DEFAULT '';
ALTER TABLE users ADD COLUMN last_name  TEXT        NOT NULL DEFAULT '';
ALTER TABLE users ADD COLUMN birthday   DATE;
ALTER TABLE users ADD COLUMN gender     VARCHAR(10);
ALTER TABLE users ADD COLUMN height_cm  NUMERIC(5,2);
ALTER TABLE users ADD COLUMN weight_kg  NUMERIC(5,2);

UPDATE users u
SET first_name = p.first_name,
    last_name  = p.last_name,
    birthday   = p.birthday,
    gender     = p.gender,
    height_cm  = p.height_cm,
    weight_kg  = p.weight_kg
FROM profiles p
WHERE p.user_id = u.id;

DROP TABLE IF EXISTS profiles;

ALTER TABLE users DROP COLUMN IF EXISTS deleted;
ALTER TABLE users DROP COLUMN IF EXISTS deleted_at;
