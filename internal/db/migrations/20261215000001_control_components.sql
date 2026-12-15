-- migrate:up

-- The two halves of Control, stored beside the score they make up.
--
-- score_control is 0.6 × grip + 0.4 × smoothness, and until now only the total
-- left the scorer. The app's Control screen shows both halves, and the only way
-- it could get them was to solve for smoothness with a copy of the weights —
-- a second implementation of the scorer, free to drift from the first. These
-- columns make the server the one place that arithmetic lives.
--
-- IF NOT EXISTS because schema.sql was once dumped from a database carrying
-- these exact columns from a migration that never reached main; on such a
-- database this is a no-op rather than a failed deploy.
ALTER TABLE session_summaries
    -- 10 × roundness of the friction circle: how much of the grip was used.
    ADD COLUMN IF NOT EXISTS control_grip_score   double precision,
    -- How gently load went on, from normalised jerk.
    ADD COLUMN IF NOT EXISTS control_smooth_score double precision;

COMMENT ON COLUMN session_summaries.control_grip_score IS
    'Grip-use half of score_control, 0-10. Null whenever score_control is.';
COMMENT ON COLUMN session_summaries.control_smooth_score IS
    'Smoothness half of score_control, 0-10. Null whenever score_control is.';

-- migrate:down

ALTER TABLE session_summaries
    DROP COLUMN IF EXISTS control_smooth_score,
    DROP COLUMN IF EXISTS control_grip_score;
