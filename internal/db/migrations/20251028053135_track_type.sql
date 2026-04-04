-- migrate:up

-- Create custom types if they don't exist
DO $$
BEGIN
IF NOT EXISTS (SELECT 1 FROM pg_type WHERE typname = 'track_type') THEN
    CREATE TYPE track_type AS ENUM ('car', 'kart', 'rc');
END IF;

END
$$;

-- Update tracks table to use custom type
ALTER TABLE tracks
ALTER COLUMN track_type TYPE track_type USING track_type::track_type;

ALTER TABLE tracks
ALTER COLUMN types TYPE track_type[]
USING types::track_type[];


-- migrate:down

-- Update tracks table to use text type
ALTER TABLE tracks
ALTER COLUMN track_type TYPE TEXT;

ALTER TABLE tracks
ALTER COLUMN types TYPE TEXT[];

-- Drop custom types
DROP TYPE IF EXISTS track_type;
