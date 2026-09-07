-- migrate:up

-- Phase 4 / F6: corner metrics.
--
-- A separate table rather than more columns on lap_segments. A segment is
-- wherever the config says to split, which may be a sector spanning four
-- corners; a corner is a corner. Where segmentation happens to be derived from
-- corners the two align one-to-one, but making that coincidence structural
-- would mean a config with authored split lines could never carry corner
-- metrics at all.
--
-- Minimum apex speed is the most predictive single input to lap time and the
-- most directly coachable number in the whole analysis layer: "your apex speed
-- in T3 is 4 mph below your best lap of the day" is an instruction, where
-- "you are 0.4s off in sector 2" is only a diagnosis.
CREATE TABLE lap_corners (
    id             uuid PRIMARY KEY DEFAULT uuid_generate_v4(),
    lap_id         uuid NOT NULL REFERENCES laps(id) ON DELETE CASCADE,
    session_id     uuid NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,

    -- Index into the config's corners array, so a client can label it "T3"
    -- consistently across every lap and every session at this configuration.
    corner_index   smallint NOT NULL,

    -- Where the driver actually reached minimum speed, in metres along the
    -- racing line. The authored apex is where the corner is; this is where the
    -- driver put theirs, and the difference is itself coaching.
    apex_distance_m double precision,

    min_speed_mph  double precision,
    entry_speed_mph double precision,
    exit_speed_mph double precision,

    -- Metres before the apex at which sustained braking began. Larger means an
    -- earlier brake point. Null when no braking was detected in the window,
    -- which is the honest answer for a flat-out kink.
    brake_point_m  double precision,

    max_brake_g    double precision,
    max_lat_g      double precision,

    -- Time from the apex to the end of the corner window spent under sustained
    -- positive longitudinal acceleration. A proxy for time at full throttle:
    -- the real signal is a throttle channel, which arrives with OBD (F10), and
    -- until then the accelerometer is what there is.
    exit_accel_time_ms integer,

    created_at     timestamptz NOT NULL DEFAULT now(),
    UNIQUE (lap_id, corner_index)
);

-- The two read patterns match lap_segments: every corner in this session, and
-- one corner across laps.
CREATE INDEX idx_lap_corners_session ON lap_corners (session_id, corner_index);

COMMENT ON COLUMN lap_corners.brake_point_m IS
    'Metres before the apex where sustained braking began; larger is earlier. Requires accelerometer frame alignment.';

-- How many corners the config offered this session. Stored alongside
-- segment_count for the same reason: deriving it on read means reprojecting
-- every corner onto the racing line, and gives a second place for the answer
-- to drift from the rows actually stored.
ALTER TABLE session_summaries
    ADD COLUMN corner_count smallint;

-- migrate:down

ALTER TABLE session_summaries
    DROP COLUMN IF EXISTS corner_count;

DROP TABLE IF EXISTS lap_corners;
