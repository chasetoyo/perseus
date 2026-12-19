-- migrate:up

ALTER TABLE session_summaries
    ADD COLUMN IF NOT EXISTS duration_ms   integer,
    ADD COLUMN IF NOT EXISTS avg_speed_mph double precision;

COMMENT ON COLUMN session_summaries.duration_ms IS
    'Elapsed time from first to last sample. Present for free drives, which have no lap times.';
COMMENT ON COLUMN session_summaries.avg_speed_mph IS
    'Distance over time spent above the moving-speed floor.';

-- migrate:down

ALTER TABLE session_summaries
    DROP COLUMN IF EXISTS avg_speed_mph,
    DROP COLUMN IF EXISTS duration_ms;
