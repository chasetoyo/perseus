-- migrate:up

-- The same totals split by track, so the app can show where they come from.
-- NULL is a row saved before the split existed: it counts as not saved, and the
-- next read works it out again.
ALTER TABLE driver_stats ADD COLUMN tracks jsonb;

COMMENT ON COLUMN driver_stats.tracks IS
    'Totals per track, furthest driven first. No track_id is sessions with no track, such as free drives.';

-- migrate:down

ALTER TABLE driver_stats DROP COLUMN IF EXISTS tracks;
