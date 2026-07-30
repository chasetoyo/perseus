-- migrate:up

-- Supported hardware a user can pair with the app. Int-coded rather than a
-- native Postgres ENUM: a native enum only gives ordered labels, not codes we
-- choose, and the client needs stable integers starting from 1 to send over
-- the wire. New hardware support is rare enough that widening the CHECK in a
-- migration is the right cost, not a reference table nobody else joins against.
--
-- 1 = RaceBox Mini
-- 2 = VEEPEAK
CREATE TABLE devices (
    id          uuid        PRIMARY KEY DEFAULT uuid_generate_v4(),
    user_id     uuid        NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    device_type smallint    NOT NULL CHECK (device_type IN (1, 2)),
    device_name text        NOT NULL,
    mac_address text        NOT NULL,
    created_at  timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now()
);

-- A MAC address identifies real hardware, so it is unique across every
-- account, not just within one — two users cannot both claim the same
-- physical device. Stored normalized (uppercase, colon-separated) by the
-- service layer so the index can be a plain unique index rather than an
-- expression index over UPPER(mac_address).
CREATE UNIQUE INDEX idx_devices_mac_address ON devices (mac_address);

CREATE INDEX idx_devices_user_id ON devices (user_id);

-- migrate:down

DROP TABLE IF EXISTS devices;
