-- migrate:up

-- Backfill any NULL timestamps before adding NOT NULL constraints.
UPDATE users    SET created_at = NOW() WHERE created_at IS NULL;
UPDATE users    SET updated_at = NOW() WHERE updated_at IS NULL;
UPDATE profiles SET created_at = NOW() WHERE created_at IS NULL;
UPDATE profiles SET updated_at = NOW() WHERE updated_at IS NULL;

ALTER TABLE users    ALTER COLUMN created_at SET NOT NULL;
ALTER TABLE users    ALTER COLUMN updated_at SET NOT NULL;
ALTER TABLE profiles ALTER COLUMN created_at SET NOT NULL;
ALTER TABLE profiles ALTER COLUMN updated_at SET NOT NULL;

-- migrate:down

ALTER TABLE users    ALTER COLUMN created_at DROP NOT NULL;
ALTER TABLE users    ALTER COLUMN updated_at DROP NOT NULL;
ALTER TABLE profiles ALTER COLUMN created_at DROP NOT NULL;
ALTER TABLE profiles ALTER COLUMN updated_at DROP NOT NULL;
