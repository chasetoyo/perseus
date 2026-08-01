-- migrate:up

-- One device of each type per account.
--
-- The app needs to know which RaceBox and which OBD-II adapter a session
-- should record from, and there is no honest way to pick when an account holds
-- two of a kind. Orion previously took whichever the list returned first —
-- most recently paired, since the list is ORDER BY created_at DESC — so
-- pairing a second adapter silently changed what every future session logged.
-- Making it impossible is better than making it visible.
--
-- Not a partial index: devices are hard-deleted, so there is no `deleted`
-- column for rows to hide behind.
--
-- PRE-FLIGHT. This fails on a table that already violates it, so run this
-- first and resolve anything it returns by hand — deciding which of a user's
-- two adapters to delete is not a decision a migration should make silently:
--
--   SELECT user_id, device_type, count(*), array_agg(id ORDER BY created_at)
--   FROM devices
--   GROUP BY user_id, device_type
--   HAVING count(*) > 1;
CREATE UNIQUE INDEX idx_devices_user_type ON devices (user_id, device_type);

-- migrate:down

DROP INDEX IF EXISTS idx_devices_user_type;
