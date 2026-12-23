-- migrate:up

ALTER TABLE session_summaries
    ADD COLUMN IF NOT EXISTS max_lat_g  double precision,
    ADD COLUMN IF NOT EXISTS max_long_g double precision;

COMMENT ON COLUMN session_summaries.max_lat_g IS
    'Peak lateral load in G while moving. Null when the accelerometer frame was not aligned.';
COMMENT ON COLUMN session_summaries.max_long_g IS
    'Peak longitudinal load in G while moving, braking or accelerating. Null when the accelerometer frame was not aligned.';

-- Only a recompute can fill these for existing sessions, free drives included.
--
-- Deploys migrate before the new code is live, and the old code would leave the
-- columns null, so the jobs wait half an hour.
INSERT INTO analysis_jobs (kind, user_id, session_id, run_after)
SELECT 'summarize_session', s.user_id, s.id, now() + interval '30 minutes'
FROM sessions s
JOIN users u ON u.id = s.user_id AND u.deleted = false
WHERE s.deleted = false
  AND s.status IN ('closed', 'historical')
ORDER BY s.started_at
ON CONFLICT (session_id) WHERE kind = 'summarize_session' AND status = 'pending' DO NOTHING;

-- migrate:down

ALTER TABLE session_summaries
    DROP COLUMN IF EXISTS max_long_g,
    DROP COLUMN IF EXISTS max_lat_g;
