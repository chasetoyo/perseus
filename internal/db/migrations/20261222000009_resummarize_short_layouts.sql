-- migrate:up

-- On a short layout the distance mapper could move the car to the far side of
-- the loop, which gave sector times and an Execution score that never happened.
-- The search is now narrower on laps under 1,200 m, so recompute those sessions.
-- The mapped line can be a little shorter than length_m, hence the margin, and
-- layouts with no length are included. Each job re-scores its layout afterwards.
--
-- Deploys migrate before the new code is live, and the old code would redo the
-- old distances, so the jobs wait half an hour.
INSERT INTO analysis_jobs (kind, user_id, session_id, run_after)
SELECT 'summarize_session', s.user_id, s.id, now() + interval '30 minutes'
FROM sessions s
JOIN users u          ON u.id = s.user_id AND u.deleted = false
JOIN track_configs tc ON tc.id = s.track_config_id
WHERE s.deleted = false
  AND s.status IN ('closed', 'historical')
  AND s.session_type <> 'free_drive'
  AND (tc.length_m IS NULL OR tc.length_m < 1500)
ORDER BY s.started_at
ON CONFLICT (session_id) WHERE kind = 'summarize_session' AND status = 'pending' DO NOTHING;

-- migrate:down

-- Irreversible data fix: the jobs only recompute derived data.
SELECT 1;
