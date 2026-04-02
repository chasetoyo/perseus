-- Enable extensions
CREATE EXTENSION IF NOT EXISTS "uuid-ossp";

-- Create enum types
CREATE TYPE user_role AS ENUM ('admin', 'user');
CREATE TYPE track_type AS ENUM ('road_course', 'oval', 'street', 'rally', 'drift');
CREATE TYPE surface_type AS ENUM ('asphalt', 'concrete', 'dirt', 'gravel');
CREATE TYPE direction AS ENUM ('clockwise', 'counter_clockwise');

-- Users table
CREATE TABLE users (
    id            UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    created_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    deleted_at    TIMESTAMPTZ,
    keycloak_id   VARCHAR(255) UNIQUE,
    email         VARCHAR(255) UNIQUE NOT NULL,
    username      VARCHAR(255) UNIQUE NOT NULL,
    first_name    VARCHAR(255),
    last_name     VARCHAR(255),
    is_active     BOOLEAN NOT NULL DEFAULT TRUE,
    last_login_at TIMESTAMPTZ,
    role          user_role NOT NULL DEFAULT 'user'
);
CREATE INDEX idx_users_deleted_at ON users(deleted_at);

-- Profiles table
CREATE TABLE profiles (
    id            UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    created_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    deleted_at    TIMESTAMPTZ,
    user_id       UUID NOT NULL UNIQUE REFERENCES users(id),
    bio           TEXT,
    avatar_url    VARCHAR(500),
    date_of_birth TIMESTAMPTZ,
    phone_number  VARCHAR(50),
    address       VARCHAR(255),
    city          VARCHAR(100),
    country       VARCHAR(100),
    postal_code   VARCHAR(20)
);
CREATE INDEX idx_profiles_deleted_at ON profiles(deleted_at);

-- Cars table
CREATE TABLE cars (
    id            UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    created_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    deleted_at    TIMESTAMPTZ,
    user_id       UUID NOT NULL REFERENCES users(id),
    make          VARCHAR(100) NOT NULL,
    model         VARCHAR(100) NOT NULL,
    year          INT NOT NULL,
    color         VARCHAR(50),
    license_plate VARCHAR(50),
    vin           VARCHAR(17) UNIQUE,
    is_default    BOOLEAN NOT NULL DEFAULT FALSE
);
CREATE INDEX idx_cars_user_id ON cars(user_id);
CREATE INDEX idx_cars_deleted_at ON cars(deleted_at);

-- Tracks table
CREATE TABLE tracks (
    id          UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    created_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    deleted_at  TIMESTAMPTZ,
    name        VARCHAR(255) NOT NULL,
    description TEXT,
    location    VARCHAR(255),
    country     VARCHAR(100),
    length      DOUBLE PRECISION,
    turns       INT,
    is_active   BOOLEAN NOT NULL DEFAULT TRUE
);
CREATE INDEX idx_tracks_deleted_at ON tracks(deleted_at);

-- Outlines table
CREATE TABLE outlines (
    id           UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    deleted_at   TIMESTAMPTZ,
    track_id     UUID NOT NULL REFERENCES tracks(id),
    name         VARCHAR(255) NOT NULL,
    description  TEXT,
    track_type   track_type NOT NULL DEFAULT 'road_course',
    surface_type surface_type NOT NULL DEFAULT 'asphalt',
    direction    direction NOT NULL DEFAULT 'clockwise',
    length       DOUBLE PRECISION,
    is_default   BOOLEAN NOT NULL DEFAULT FALSE,
    geojson      JSONB
);
CREATE INDEX idx_outlines_track_id ON outlines(track_id);
CREATE INDEX idx_outlines_deleted_at ON outlines(deleted_at);
CREATE INDEX idx_outlines_geojson ON outlines USING GIN (geojson jsonb_path_ops);
