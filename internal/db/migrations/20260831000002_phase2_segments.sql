-- migrate:up

-- Phase 2: time-loss attribution.
--
-- One row per segment per lap is the primitive the whole analysis layer has
-- been missing. Comparing lap totals says a lap was slow; comparing segments
-- says *where* it was slow, which is the only form of that information a driver
-- can act on. Per-segment consistency, theoretical best, sharpened traffic
-- detection and corner metrics all become queries against this table.
CREATE TABLE lap_segments (
    id              uuid PRIMARY KEY DEFAULT uuid_generate_v4(),
    lap_id          uuid NOT NULL REFERENCES laps(id) ON DELETE CASCADE,
    session_id      uuid NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
    segment_index   smallint NOT NULL,

    -- Both relative to the lap's first sample, not to the session.
    entry_offset_ms integer NOT NULL,
    duration_ms     integer NOT NULL,

    -- Nullable because a segment can be timed from boundary crossings alone
    -- while carrying too few interior samples to describe what happened in it.
    entry_speed_mph double precision,
    min_speed_mph   double precision,
    exit_speed_mph  double precision,
    max_lat_g       double precision,
    max_brake_g     double precision,

    created_at      timestamptz NOT NULL DEFAULT now(),
    UNIQUE (lap_id, segment_index)
);

-- The two read patterns are "every segment in this session" (the lap x segment
-- matrix) and "this segment across laps" (the opportunities ranking).
CREATE INDEX idx_lap_segments_session ON lap_segments (session_id, segment_index);

-- F4 theoretical best: the sum of the driver's best time in each segment, and
-- the clean-lap count it was computed over. Both null when the session has no
-- segment geometry or too few clean laps to make the number mean anything.
-- segment_count and segment_source record how this session was divided. They
-- are stored rather than re-derived on read because deriving them means
-- resampling the driving line and projecting every boundary onto it — a
-- read-path cost, and a second place for the answer to drift from the segments
-- actually stored.
ALTER TABLE session_summaries
    ADD COLUMN theoretical_best_ms integer,
    ADD COLUMN clean_lap_count     integer,
    ADD COLUMN segment_count       smallint,
    ADD COLUMN segment_source      text,
    ADD CONSTRAINT session_summaries_segment_source_check CHECK (
        segment_source IS NULL OR segment_source IN ('split_lines', 'corners'));

COMMENT ON COLUMN session_summaries.theoretical_best_ms IS
    'Sum of the best clean-lap time in each segment. Null when segments are unavailable.';

-- migrate:down

ALTER TABLE session_summaries
    DROP CONSTRAINT IF EXISTS session_summaries_segment_source_check,
    DROP COLUMN IF EXISTS segment_source,
    DROP COLUMN IF EXISTS segment_count,
    DROP COLUMN IF EXISTS clean_lap_count,
    DROP COLUMN IF EXISTS theoretical_best_ms;

DROP TABLE IF EXISTS lap_segments;
