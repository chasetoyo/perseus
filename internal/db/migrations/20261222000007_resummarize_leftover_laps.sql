-- migrate:up

-- Three lap labels were wrong: a few seconds recorded past the line could be the
-- best lap of a one-lap session, a cool-down lap before such a leftover counted
-- as clean, and a very steady driver's ordinary laps were called traffic.
-- Recompute the sessions with a traffic lap, an unusable last lap, or a clean
-- last lap that is under half as long as another lap or is the only one. Each
-- job re-scores its layout afterwards, which rebuilds the personal bests.
--
-- Deploys migrate before the new code is live, and the old code would redo the
-- old labels, so the jobs wait half an hour.
INSERT INTO analysis_jobs (kind, user_id, session_id, run_after)
SELECT 'summarize_session', s.user_id, s.id, now() + interval '30 minutes'
FROM sessions s
JOIN users u ON u.id = s.user_id AND u.deleted = false
WHERE s.deleted = false
  AND s.status IN ('closed', 'historical')
  AND s.session_type <> 'free_drive'
  AND (
    EXISTS (SELECT 1 FROM laps l WHERE l.session_id = s.id AND l.quality = 'traffic')
    OR EXISTS (
        SELECT 1
        FROM (
            SELECT quality, duration_ms, lap_number
            FROM laps
            WHERE session_id = s.id
            ORDER BY lap_number DESC
            LIMIT 1
        ) tail
        WHERE tail.quality = 'invalid'
           OR (tail.quality = 'clean' AND (
                tail.lap_number = 1
                OR tail.duration_ms * 2 < (SELECT max(o.duration_ms) FROM laps o WHERE o.session_id = s.id AND o.lap_number > 0)))
    )
  )
ORDER BY s.started_at
ON CONFLICT (session_id) WHERE kind = 'summarize_session' AND status = 'pending' DO NOTHING;

-- migrate:down

-- Irreversible data fix: the jobs only recompute derived data.
SELECT 1;
