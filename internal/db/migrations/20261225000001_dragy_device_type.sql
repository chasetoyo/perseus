-- migrate:up

-- 3 = Dragy
ALTER TABLE devices DROP CONSTRAINT devices_device_type_check;
ALTER TABLE devices ADD CONSTRAINT devices_device_type_check
    CHECK (device_type IN (1, 2, 3));

-- One GPS device per account, whichever make. idx_devices_user_type allows a
-- RaceBox and a Dragy together because their types differ, but a session
-- records from one GPS device and has no honest way to pick between two.
--
-- Needs no pre-flight: no type 3 rows can exist yet, and idx_devices_user_type
-- already limits each account to one type 1 row.
CREATE UNIQUE INDEX idx_devices_user_gps ON devices (user_id)
    WHERE device_type IN (1, 3);

-- migrate:down

-- Fails once any Dragy is paired. Deciding what happens to those rows is not
-- a decision a migration should make silently, so resolve them by hand first.
DROP INDEX IF EXISTS idx_devices_user_gps;
ALTER TABLE devices DROP CONSTRAINT devices_device_type_check;
ALTER TABLE devices ADD CONSTRAINT devices_device_type_check
    CHECK (device_type IN (1, 2));
