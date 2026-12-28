-- migrate:up

-- A driver's all-time totals, one row each, so reading a profile never adds up
-- sessions. The layout re-score rewrites the row; the first read creates it.
CREATE TABLE driver_stats (
    user_id              uuid             PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    session_count        integer          NOT NULL,
    scored_session_count integer          NOT NULL,
    distance_m           double precision NOT NULL,
    driving_time_ms      bigint           NOT NULL,
    lap_count            integer          NOT NULL,
    track_count          integer          NOT NULL,
    layout_count         integer          NOT NULL,
    highest_score        double precision,
    average_score        double precision,
    updated_at           timestamptz      NOT NULL DEFAULT now()
);

COMMENT ON COLUMN driver_stats.driving_time_ms IS
    'Time above the moving-speed floor. Time parked with the recorder on is not counted.';
COMMENT ON COLUMN driver_stats.lap_count IS
    'Laps finished at the line, clean or not, except the out-lap and invalid laps.';

-- Driving time comes from the average speed, which summaries made before it
-- existed do not have. Recompute those; each job updates the totals.
INSERT INTO analysis_jobs (kind, user_id, session_id)
SELECT 'summarize_session', s.user_id, s.id
FROM session_summaries ss
JOIN sessions s ON s.id = ss.session_id
JOIN users u ON u.id = s.user_id AND u.deleted = false
WHERE s.deleted = false
  AND s.status IN ('closed', 'historical')
  AND ss.duration_ms IS NULL
  AND ss.avg_speed_mph IS NULL
ORDER BY s.started_at
ON CONFLICT (session_id) WHERE kind = 'summarize_session' AND status = 'pending' DO NOTHING;

-- migrate:down

DROP TABLE IF EXISTS driver_stats;
