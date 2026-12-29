-- migrate:up

-- Drivers share GPS units and OBD adapters, so several accounts may pair the
-- same hardware. Bluetooth already limits it to one connection at a time.
-- The per-account limits (idx_devices_user_type, idx_devices_user_gps) stay.
DROP INDEX idx_devices_mac_address;

-- migrate:down

-- Fails once two accounts share a device. Remove the duplicate rows first.
CREATE UNIQUE INDEX idx_devices_mac_address ON devices (mac_address);
