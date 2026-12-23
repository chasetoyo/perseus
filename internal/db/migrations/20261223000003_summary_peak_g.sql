-- migrate:up

ALTER TABLE session_summaries
    ADD COLUMN IF NOT EXISTS peak_g double precision;

COMMENT ON COLUMN session_summaries.peak_g IS
    '95th-percentile combined lateral and longitudinal load in G while moving, gravity excluded. Null when there was no grip envelope.';

-- Only a recompute can fill this for existing sessions, free drives included.
--
-- Deploys migrate before the new code is live, and the old code would leave the
-- column null, so the jobs wait half an hour. The insert below skips sessions
-- that already have a pending job, so those jobs are made to wait as well.
-- Dropping the lease covers a job the old code is running right now: it can no
-- longer complete the job, which then runs again on the new code.
UPDATE analysis_jobs
SET run_after    = now() + interval '30 minutes',
    locked_until = NULL,
    attempts     = 0,
    updated_at   = clock_timestamp()
WHERE kind = 'summarize_session' AND status = 'pending';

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
    DROP COLUMN IF EXISTS peak_g;
