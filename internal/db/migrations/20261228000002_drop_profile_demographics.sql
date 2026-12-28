-- migrate:up

-- Nothing reads or writes these since the profile was cut to names. Deploy that
-- release first: migrations run before new code serves, and the code before it
-- selects these columns.
ALTER TABLE profiles
    DROP COLUMN IF EXISTS birthday,
    DROP COLUMN IF EXISTS gender,
    DROP COLUMN IF EXISTS height_cm,
    DROP COLUMN IF EXISTS weight_kg;

-- migrate:down

-- The columns come back empty; what they held is gone.
ALTER TABLE profiles
    ADD COLUMN IF NOT EXISTS birthday  date,
    ADD COLUMN IF NOT EXISTS gender    varchar(10),
    ADD COLUMN IF NOT EXISTS height_cm numeric(5,2),
    ADD COLUMN IF NOT EXISTS weight_kg numeric(5,2);
