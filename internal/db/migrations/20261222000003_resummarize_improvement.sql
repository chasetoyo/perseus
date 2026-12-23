-- migrate:up

-- Improvement now scores only the part of a lap-time trend that stands out from
-- lap-to-lap variation (score_version 5). Recompute every session that has an
-- Improvement score.
--
-- Deploys migrate before the new code is live, and the old code would redo the
-- old scores, so the jobs wait half an hour.
INSERT INTO analysis_jobs (kind, user_id, session_id, run_after)
SELECT 'summarize_session', s.user_id, s.id, now() + interval '30 minutes'
FROM sessions s
JOIN users u              ON u.id = s.user_id AND u.deleted = false
JOIN session_summaries ss ON ss.session_id = s.id
WHERE s.deleted = false
  AND s.status IN ('closed', 'historical')
  AND ss.score_improvement IS NOT NULL
ORDER BY s.started_at
ON CONFLICT (session_id) WHERE kind = 'summarize_session' AND status = 'pending' DO NOTHING;

-- migrate:down

-- Irreversible data fix: the jobs only recompute derived data.
SELECT 1;
