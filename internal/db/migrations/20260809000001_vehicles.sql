-- migrate:up

-- Cars a driver runs. Everything but the name is optional: a track-day driver
-- knows what they call their car long before they know its corrected weight,
-- and forcing a guess would put worse data in the column than NULL does.
--
-- Units follow the user-facing convention already set by telemetry (speed in
-- MPH) rather than the metric one used for track geometry: this is a number a
-- driver types from a spec sheet, not a measurement the server computes.
CREATE TABLE vehicles (
    id                   uuid        PRIMARY KEY DEFAULT uuid_generate_v4(),
    user_id              uuid        NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    name                 text        NOT NULL,
    make                 text,
    model                text,
    year                 smallint    CHECK (year IS NULL OR year BETWEEN 1885 AND 2100),
    horsepower           integer     CHECK (horsepower IS NULL OR horsepower BETWEEN 0 AND 5000),
    weight_lbs           integer     CHECK (weight_lbs IS NULL OR weight_lbs BETWEEN 0 AND 100000),
    other_modifications  text,
    is_default           boolean     NOT NULL DEFAULT false,
    deleted              boolean     NOT NULL DEFAULT false,
    deleted_at           timestamptz,
    created_at           timestamptz NOT NULL DEFAULT now(),
    updated_at           timestamptz NOT NULL DEFAULT now()
);

-- A name identifies a car within one garage, not across the service: two
-- drivers both calling theirs "Miata" is expected, one driver holding two is
-- not, since the name is what they pick the car by.
--
-- Partial on deleted = false so removing a car frees its name again. The
-- recreated vehicle is a new row: sessions already recorded stay attached to
-- the old one, which is the honest outcome when the name may well have been
-- reused for a different car.
CREATE UNIQUE INDEX idx_vehicles_user_name ON vehicles (user_id, name) WHERE deleted = false;

-- At most one default per driver, enforced here rather than by the service
-- alone: promoting a vehicle is a two-row write, and a partial unique index is
-- what makes a lost race fail loudly instead of leaving a garage with two
-- defaults and no way to say which the app should pre-select.
CREATE UNIQUE INDEX idx_vehicles_user_default ON vehicles (user_id) WHERE is_default AND deleted = false;

CREATE INDEX idx_vehicles_user_id ON vehicles (user_id) WHERE deleted = false;

-- Which car a session was run in. Nullable on purpose — a driver may record
-- before adding any vehicle, or deliberately run a session against none.
--
-- ON DELETE SET NULL mirrors sessions.track_config_id, but it is a backstop
-- rather than the usual path: vehicles are soft-deleted precisely so that
-- "which car ran this lap" survives, and this only fires if a row is ever
-- hard-deleted (a user deletion cascade, for one).
ALTER TABLE sessions
    ADD COLUMN vehicle_id uuid REFERENCES vehicles(id) ON DELETE SET NULL;

CREATE INDEX idx_sessions_vehicle_id ON sessions (vehicle_id) WHERE vehicle_id IS NOT NULL;

-- migrate:down

ALTER TABLE sessions DROP COLUMN IF EXISTS vehicle_id;
DROP TABLE IF EXISTS vehicles;
