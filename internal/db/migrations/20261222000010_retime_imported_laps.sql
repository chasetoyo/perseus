-- migrate:up

-- Laps of an imported file were timed from their first sample to their last, so
-- each lost the time around the start line, and a GPS dropout there could make a
-- lap look seconds faster. They are now timed from line to line when a session is
-- scored, so score every imported session again. Each job re-scores its layout
-- and rebuilds the personal bests there afterwards.
--
-- Deploys migrate before the new code is live, and the old code would keep the
-- old times, so the jobs wait half an hour.
INSERT INTO analysis_jobs (kind, user_id, session_id, run_after)
SELECT 'summarize_session', s.user_id, s.id, now() + interval '30 minutes'
FROM sessions s
JOIN users u ON u.id = s.user_id AND u.deleted = false
WHERE s.deleted = false
  AND s.status IN ('closed', 'historical')
  AND s.session_type <> 'free_drive'
  AND s.upload_id LIKE 'racerender:%'
ORDER BY s.started_at
ON CONFLICT (session_id) WHERE kind = 'summarize_session' AND status = 'pending' DO NOTHING;

-- migrate:down

-- Irreversible data fix: the jobs only recompute derived data.
SELECT 1;
