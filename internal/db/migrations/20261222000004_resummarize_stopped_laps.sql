-- migrate:up

-- A session of three or four clean laps had no slow-lap rule, so a lap spent
-- stopped counted as clean. Recompute the sessions holding one.
--
-- Deploys migrate before the new code is live, and the old code would redo the
-- old labels, so the jobs wait half an hour.
INSERT INTO analysis_jobs (kind, user_id, session_id, run_after)
SELECT 'summarize_session', s.user_id, s.id, now() + interval '30 minutes'
FROM sessions s
JOIN users u ON u.id = s.user_id AND u.deleted = false
JOIN (
    SELECT session_id
    FROM laps
    WHERE quality = 'clean'
    GROUP BY session_id
    HAVING count(*) IN (3, 4)
       AND max(duration_ms) > 1.5 * percentile_cont(0.5) WITHIN GROUP (ORDER BY duration_ms)
) stopped ON stopped.session_id = s.id
WHERE s.deleted = false
  AND s.status IN ('closed', 'historical')
ORDER BY s.started_at
ON CONFLICT (session_id) WHERE kind = 'summarize_session' AND status = 'pending' DO NOTHING;

-- migrate:down

-- Irreversible data fix: the jobs only recompute derived data.
SELECT 1;
