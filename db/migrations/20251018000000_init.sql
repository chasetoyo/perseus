-- migrate:up

CREATE EXTENSION IF NOT EXISTS "uuid-ossp";


-- 2. Create the USERS table
CREATE TABLE users (
    id UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    firebase_auth_id TEXT UNIQUE NOT NULL, 
    first_name TEXT NOT NULL,
    last_name TEXT NOT NULL,
    birthday DATE,
    gender VARCHAR(10),
    height_cm NUMERIC(5, 2),
    weight_kg NUMERIC(5, 2),
    created_at TIMESTAMP WITH TIME ZONE DEFAULT NOW(),
    updated_at TIMESTAMP WITH TIME ZONE DEFAULT NOW()
);

-- Index for quick lookups by the external Firebase ID
CREATE INDEX idx_users_firebase_auth_id ON users (firebase_auth_id);


-- 3. Create the CARS table
CREATE TABLE cars (
    id UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    user_id UUID REFERENCES users(id) ON DELETE CASCADE, -- Foreign key to the owner
    make TEXT NOT NULL,
    model TEXT NOT NULL,
    year INTEGER,
    vin TEXT UNIQUE,
    nickname TEXT,
    weight_kg NUMERIC(6, 2),
    horsepower INTEGER,
    created_at TIMESTAMP WITH TIME ZONE DEFAULT NOW(),
    updated_at TIMESTAMP WITH TIME ZONE DEFAULT NOW()
);


-- 4. Create the TRACKS table
CREATE TABLE tracks (
    id UUID PRIMARY KEY DEFAULT uuid_generate_v4(),                                      
    name TEXT NOT NULL,
    length_m INTEGER,
    altitude_m INTEGER,
    country TEXT,
    official BOOLEAN DEFAULT FALSE,
    track_type TEXT,
    bounds JSONB, 
    center JSONB, 
    types TEXT[], 
    created_at TIMESTAMP WITH TIME ZONE DEFAULT NOW(),
    updated_at TIMESTAMP WITH TIME ZONE DEFAULT NOW()
);


-- 5. Create the TRACK_CONFIGS table
CREATE TABLE track_configs (
    id UUID PRIMARY KEY DEFAULT uuid_generate_v4(),                                      
    track_id UUID NOT NULL REFERENCES tracks(id) ON DELETE CASCADE, 
    name TEXT NOT NULL,
    is_default BOOLEAN DEFAULT FALSE, -- Renamed from 'default'
    official BOOLEAN DEFAULT FALSE,
    deleted BOOLEAN DEFAULT FALSE,
    bridge_to_gate BOOLEAN DEFAULT FALSE,
    hill_climb BOOLEAN DEFAULT FALSE,
    hill_climb_without_start BOOLEAN DEFAULT FALSE,
    length_m REAL, 
    start_line JSONB,                                         
    split_lines JSONB,                                        
    finish_line JSONB,                                        
    corners JSONB,                                            
    sample_driving_line JSONB,                                
    created_at TIMESTAMP WITH TIME ZONE DEFAULT NOW(),
    updated_at TIMESTAMP WITH TIME ZONE DEFAULT NOW(),
    UNIQUE (track_id, name)
);

-- Index to quickly find all configurations for a given track
CREATE INDEX idx_track_configs_track_id ON track_configs (track_id);

-- migrate:down

-- 1. Drop the table with foreign key constraints first
DROP TABLE IF EXISTS track_configs;

-- 2. Drop the main track table
DROP TABLE IF EXISTS tracks;

-- 3. Drop the cars table, which references users
DROP TABLE IF EXISTS cars;

-- 4. Drop the users table
DROP TABLE IF EXISTS users;