-- migrate:up

-- Erasing a session deletes its laps, and for each lap Postgres looks for
-- samples that still point at it. Without this it reads the whole table, once a
-- lap.
CREATE INDEX IF NOT EXISTS idx_telemetry_lap_id
    ON telemetry_samples (lap_id) WHERE lap_id IS NOT NULL;

-- migrate:down

DROP INDEX IF EXISTS idx_telemetry_lap_id;
