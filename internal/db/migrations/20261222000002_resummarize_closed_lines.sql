-- migrate:up

-- Closed driving lines used to be read as open chords starting anywhere on the
-- circuit, so distances, segments, corners and Execution were wrong on the
-- layouts that have one. Recompute every scored session at those layouts.
--
-- Deploys migrate before the new code is live, and the old code would redo the
-- old sums, so the jobs wait half an hour.
INSERT INTO analysis_jobs (kind, user_id, session_id, run_after)
SELECT 'summarize_session', s.user_id, s.id, now() + interval '30 minutes'
FROM sessions s
JOIN users u          ON u.id = s.user_id AND u.deleted = false
JOIN track_configs tc ON tc.id = s.track_config_id
WHERE s.deleted = false
  AND s.status IN ('closed', 'historical')
  AND tc.sample_driving_line->>'closed' = 'true'
ORDER BY s.started_at
ON CONFLICT (session_id) WHERE kind = 'summarize_session' AND status = 'pending' DO NOTHING;

-- migrate:down

-- Irreversible data fix: the jobs only recompute derived data.
SELECT 1;
