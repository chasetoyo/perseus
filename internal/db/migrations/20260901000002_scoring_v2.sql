-- migrate:up

-- Phase 3 / F5: scoring v2.
--
-- The v1.5 columns stay and keep being written for one release, so the app can
-- migrate to the new fields without a flag day. score_handling and
-- score_performance are dropped once it has.
ALTER TABLE session_summaries
    -- Pace replaces Performance: the driver's best clean lap against their own
    -- benchmark at this configuration, never against an absolute speed.
    ADD COLUMN score_pace            double precision,
    -- Control replaces Handling: how much of the friction circle is used and
    -- how smoothly, both dimensionless and both sample-rate invariant.
    ADD COLUMN score_control         double precision,
    -- Improvement is new: did the driver get faster across the session. The
    -- one score a slow beginner can max out.
    ADD COLUMN score_improvement     double precision,

    -- Confidence is a first-class output, not a footnote. Two clean laps of
    -- 3 Hz GPS cannot support a 9.4, and the overall score is withheld
    -- entirely below the floor rather than reported with a caveat nobody
    -- reads.
    ADD COLUMN score_confidence      double precision,

    -- What Pace was measured against, so the app can say "2.1s off your Laguna
    -- PB in the Miata" instead of showing a bare 6.2.
    ADD COLUMN pace_reference_ms     integer,
    ADD COLUMN pace_reference_source text,

    -- Total ground distance covered, from consecutive GPS fixes. Lap-based
    -- sessions get it for free; for a free drive, which has no laps and so no
    -- Pace, Consistency or Improvement, it is one of the few numbers that
    -- actually describes the session.
    ADD COLUMN total_distance_m      double precision,

    ADD CONSTRAINT session_summaries_pace_reference_source_check CHECK (
        pace_reference_source IS NULL OR pace_reference_source IN (
            'personal_best_vehicle', 'personal_best_scaled')),

    ADD CONSTRAINT session_summaries_score_confidence_check CHECK (
        score_confidence IS NULL OR (score_confidence >= 0 AND score_confidence <= 1));

COMMENT ON COLUMN session_summaries.score_confidence IS
    'Geometric mean of clean-lap-count, GPS-accuracy and sample-rate confidence, 0-1. score_overall is null below the floor.';

COMMENT ON COLUMN session_summaries.pace_reference_source IS
    'Which rung of the Pace reference ladder produced pace_reference_ms.';

-- migrate:down

ALTER TABLE session_summaries
    DROP CONSTRAINT IF EXISTS session_summaries_score_confidence_check,
    DROP CONSTRAINT IF EXISTS session_summaries_pace_reference_source_check,
    DROP COLUMN IF EXISTS total_distance_m,
    DROP COLUMN IF EXISTS pace_reference_source,
    DROP COLUMN IF EXISTS pace_reference_ms,
    DROP COLUMN IF EXISTS score_confidence,
    DROP COLUMN IF EXISTS score_improvement,
    DROP COLUMN IF EXISTS score_control,
    DROP COLUMN IF EXISTS score_pace;
