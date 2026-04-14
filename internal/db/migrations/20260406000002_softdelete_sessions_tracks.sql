-- migrate:up

ALTER TABLE sessions ADD COLUMN deleted    BOOLEAN     NOT NULL DEFAULT FALSE;
ALTER TABLE sessions ADD COLUMN deleted_at TIMESTAMPTZ;

ALTER TABLE tracks ADD COLUMN deleted    BOOLEAN     NOT NULL DEFAULT FALSE;
ALTER TABLE tracks ADD COLUMN deleted_at TIMESTAMPTZ;

-- track_configs already has 'deleted'; add deleted_at for 90-day cleanup consistency
ALTER TABLE track_configs ADD COLUMN deleted_at TIMESTAMPTZ;

-- migrate:down

ALTER TABLE sessions    DROP COLUMN IF EXISTS deleted;
ALTER TABLE sessions    DROP COLUMN IF EXISTS deleted_at;
ALTER TABLE tracks      DROP COLUMN IF EXISTS deleted;
ALTER TABLE tracks      DROP COLUMN IF EXISTS deleted_at;
ALTER TABLE track_configs DROP COLUMN IF EXISTS deleted_at;
