-- migrate:up

ALTER TABLE session_summaries
    ADD COLUMN IF NOT EXISTS score_execution double precision;

COMMENT ON COLUMN session_summaries.score_execution IS
    'How close the best clean lap came to the theoretical best, 0-10. Null when there are too few clean laps or no segments.';

-- migrate:down

ALTER TABLE session_summaries
    DROP COLUMN IF EXISTS score_execution;
