-- migrate:up

-- Pace and Control used to be scored from one or two clean laps. Recompute the
-- sessions still showing one.
--
-- Deploys migrate before the new code is live, and the old code would redo the
-- old scores, so the jobs wait half an hour.
INSERT INTO analysis_jobs (kind, user_id, session_id, run_after)
SELECT 'summarize_session', s.user_id, s.id, now() + interval '30 minutes'
FROM session_summaries ss
JOIN sessions s ON s.id = ss.session_id
JOIN users u ON u.id = s.user_id AND u.deleted = false
WHERE s.deleted = false
  AND s.status IN ('closed', 'historical')
  AND s.session_type <> 'free_drive'
  AND ss.clean_lap_count < 3
  AND (ss.score_pace IS NOT NULL OR ss.score_control IS NOT NULL)
ORDER BY s.started_at
ON CONFLICT (session_id) WHERE kind = 'summarize_session' AND status = 'pending' DO NOTHING;

-- migrate:down

-- Irreversible data fix: the jobs only recompute derived data.
SELECT 1;
