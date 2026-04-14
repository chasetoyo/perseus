-- migrate:up

-- sessions: one per track visit
CREATE TABLE sessions (
    id               UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    user_id          UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    track_config_id  UUID REFERENCES track_configs(id) ON DELETE SET NULL,
    status           TEXT NOT NULL CHECK (status IN ('staging', 'active', 'closed', 'historical')),
    started_at       TIMESTAMPTZ NOT NULL,
    ended_at         TIMESTAMPTZ,
    created_at       TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at       TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX idx_sessions_user_id ON sessions(user_id);
CREATE INDEX idx_sessions_user_status ON sessions(user_id, status);

-- laps: subdivisions within a session
CREATE TABLE laps (
    id          UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    session_id  UUID NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
    lap_number  INTEGER NOT NULL,
    started_at  TIMESTAMPTZ NOT NULL,
    ended_at    TIMESTAMPTZ,
    duration_ms INTEGER,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (session_id, lap_number)
);
CREATE INDEX idx_laps_session_id ON laps(session_id);

-- telemetry_samples: one row per device data point
CREATE TABLE telemetry_samples (
    id          UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    session_id  UUID NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
    lap_id      UUID REFERENCES laps(id) ON DELETE SET NULL,
    elapsed_s   FLOAT8 NOT NULL,
    lap_number  INTEGER,
    gps_update  BOOLEAN NOT NULL DEFAULT FALSE,
    gps_delay_s FLOAT8 NOT NULL DEFAULT 0,
    accuracy_m  FLOAT8 NOT NULL DEFAULT 0,
    lat         FLOAT8 NOT NULL DEFAULT 0,
    lng         FLOAT8 NOT NULL DEFAULT 0,
    altitude_m  FLOAT8 NOT NULL DEFAULT 0,
    speed_mph   FLOAT8 NOT NULL DEFAULT 0,
    heading     FLOAT8 NOT NULL DEFAULT 0,
    accel_x     FLOAT8 NOT NULL DEFAULT 0,
    accel_y     FLOAT8 NOT NULL DEFAULT 0,
    accel_z     FLOAT8 NOT NULL DEFAULT 0,
    obd_update  BOOLEAN NOT NULL DEFAULT FALSE,
    obd         JSONB,
    recorded_at TIMESTAMPTZ NOT NULL,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX idx_telemetry_session_lap_elapsed ON telemetry_samples(session_id, lap_number, elapsed_s);
CREATE INDEX idx_telemetry_session_recorded_at ON telemetry_samples(session_id, recorded_at);

-- session_summaries: computed stats (stub — all nullable, populated by future ComputeSummary)
CREATE TABLE session_summaries (
    id                UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    session_id        UUID NOT NULL UNIQUE REFERENCES sessions(id) ON DELETE CASCADE,
    best_lap_ms       INTEGER,
    avg_lap_ms        INTEGER,
    top_speed_mph     FLOAT8,
    lap_count         INTEGER,
    total_time_ms     INTEGER,
    top_accel_g       FLOAT8,
    sector_times_ms   JSONB,
    score_consistency FLOAT8,
    score_handling    FLOAT8,
    score_performance FLOAT8,
    score_overall     FLOAT8,
    computed_at       TIMESTAMPTZ,
    created_at        TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at        TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- migrate:down
DROP TABLE IF EXISTS session_summaries;
DROP TABLE IF EXISTS telemetry_samples;
DROP TABLE IF EXISTS laps;
DROP TABLE IF EXISTS sessions;
