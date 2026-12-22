-- migrate:up

-- Free drives stopped being scored without a score_version bump, so summaries
-- computed before that kept their old scores and reasons. Rewrite them to what
-- the scorer stores today. Measurements (distance, speed, laps) are untouched.
-- sessions.updated_at moves too, so GET /sessions/changes sends the rows again.
WITH unscored AS (
    UPDATE session_summaries ss
    SET score_overall         = NULL,
        score_pace            = NULL,
        score_consistency     = NULL,
        score_execution       = NULL,
        score_improvement     = NULL,
        score_control         = NULL,
        score_handling        = NULL,
        score_confidence      = NULL,
        control_grip_score    = NULL,
        control_smooth_score  = NULL,
        pace_reference_ms     = NULL,
        pace_reference_source = NULL,
        score_reasons         = r.reasons,
        computed_at           = NOW(),
        updated_at            = NOW()
    FROM sessions s,
         (SELECT jsonb_object_agg(key, 'not_scored_free_drive') AS reasons
          FROM unnest(ARRAY[
              'score_overall', 'score_pace', 'score_consistency', 'score_execution',
              'score_improvement', 'score_control', 'score_handling'
          ]) AS key) r
    WHERE s.id = ss.session_id
      AND s.session_type = 'free_drive'
      AND ss.score_reasons IS DISTINCT FROM r.reasons
    RETURNING ss.session_id
)
UPDATE sessions SET updated_at = NOW()
WHERE id IN (SELECT session_id FROM unscored);

-- migrate:down

-- Irreversible data fix: the old scores are not kept, and nothing reads them.
SELECT 1;
