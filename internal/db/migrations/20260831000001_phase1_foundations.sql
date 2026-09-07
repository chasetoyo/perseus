-- migrate:up

-- Phase 1 of docs/session-analysis-plan.md: the three foundations that every
-- later analysis feature reduces to a query against.

-- F1 — distance along the racing line, in metres, for each sample.
--
-- Nullable, so the migration is instant on a large table and so configs with
-- no sample_driving_line simply have no distance rather than a fabricated one.
-- Backfilled per session by the summary worker.
ALTER TABLE telemetry_samples ADD COLUMN distance_m double precision;

CREATE INDEX idx_samples_session_lap_dist
    ON telemetry_samples (session_id, lap_number, distance_m);

-- F2 — lap classification. 'unclassified' is the honest default: a lap that
-- has not been through the classifier is not the same as a lap judged clean.
ALTER TABLE laps
    ADD COLUMN quality text NOT NULL DEFAULT 'unclassified',
    ADD COLUMN quality_reason text,
    ADD CONSTRAINT laps_quality_check CHECK (quality IN (
        'unclassified', 'clean', 'out', 'in', 'traffic', 'incident', 'invalid'));

CREATE INDEX idx_laps_session_quality ON laps (session_id, quality);

-- Accelerometer frame alignment. A phone mounted at any angle mixes the
-- longitudinal and lateral axes, so the derived rotation is stored per session
-- rather than applied silently: it is auditable, and a low-confidence fit can
-- be told apart from a genuinely zero rotation.
ALTER TABLE sessions
    ADD COLUMN accel_rotation_rad double precision,
    ADD COLUMN accel_rotation_confidence double precision;

-- migrate:down

ALTER TABLE sessions
    DROP COLUMN IF EXISTS accel_rotation_confidence,
    DROP COLUMN IF EXISTS accel_rotation_rad;

DROP INDEX IF EXISTS idx_laps_session_quality;
ALTER TABLE laps
    DROP CONSTRAINT IF EXISTS laps_quality_check,
    DROP COLUMN IF EXISTS quality_reason,
    DROP COLUMN IF EXISTS quality;

DROP INDEX IF EXISTS idx_samples_session_lap_dist;
ALTER TABLE telemetry_samples DROP COLUMN IF EXISTS distance_m;
