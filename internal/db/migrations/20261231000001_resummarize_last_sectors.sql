-- migrate:up

-- A finished lap lost its last sector when the last GPS position was more than
-- 30 m short of the line, as it can be on a phone that reports once a second.
-- Recompute the sessions with a timed lap that has no last sector. Some lost it
-- to a GPS dropout and come out the same. Each job re-scores its layout
-- afterwards.
--
-- Deploys migrate before the new code is live, and the old code would drop the
-- sector again, so the jobs wait half an hour.
INSERT INTO analysis_jobs (kind, user_id, session_id, run_after)
SELECT 'summarize_session', s.user_id, s.id, now() + interval '30 minutes'
FROM session_summaries ss
JOIN sessions s ON s.id = ss.session_id
JOIN users u ON u.id = s.user_id AND u.deleted = false
WHERE s.deleted = false
  AND s.status IN ('closed', 'historical')
  AND s.session_type <> 'free_drive'
  AND ss.segment_count > 0
  AND EXISTS (
    SELECT 1
    FROM laps l
    WHERE l.session_id = s.id
      AND l.lap_number > 0
      AND l.duration_ms > 0
      AND NOT EXISTS (
        SELECT 1
        FROM lap_segments g
        WHERE g.lap_id = l.id
          AND g.segment_index = ss.segment_count - 1
      )
  )
ORDER BY s.started_at
ON CONFLICT (session_id) WHERE kind = 'summarize_session' AND status = 'pending' DO NOTHING;

-- migrate:down

-- Irreversible data fix: the jobs only recompute derived data.
SELECT 1;
