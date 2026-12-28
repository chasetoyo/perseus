package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"

	"perseus/internal/model"
)

// DriverStatsRepository saves and reads drivers' all-time totals.
type DriverStatsRepository interface {
	// Get returns the saved totals, or model.ErrNotFound when none are saved.
	Get(ctx context.Context, userID uuid.UUID) (*model.DriverStats, error)

	// Refresh works the totals out again from the driver's sessions and saves
	// them.
	Refresh(ctx context.Context, userID uuid.UUID) error
}

type driverStatsRepository struct {
	db *sqlx.DB
}

// NewDriverStatsRepository constructs a DriverStatsRepository backed by sqlx.
func NewDriverStatsRepository(db *sqlx.DB) DriverStatsRepository {
	return &driverStatsRepository{db: db}
}

func (r *driverStatsRepository) Get(ctx context.Context, userID uuid.UUID) (*model.DriverStats, error) {
	var s model.DriverStats
	// analysis_jobs holds only unfinished work, so the EXISTS stays cheap.
	err := r.db.GetContext(ctx, &s, `
		SELECT user_id, session_count, scored_session_count, distance_m, driving_time_ms,
		       lap_count, track_count, layout_count, highest_score, average_score, updated_at,
		       EXISTS (SELECT 1 FROM analysis_jobs j
		               WHERE j.user_id = driver_stats.user_id AND j.status = 'pending') AS updating
		FROM driver_stats
		WHERE user_id = $1`, userID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, model.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get driver stats: %w", err)
	}
	return &s, nil
}

func (r *driverStatsRepository) Refresh(ctx context.Context, userID uuid.UUID) error {
	tx, err := r.db.BeginTxx(ctx, nil)
	if err != nil {
		return fmt.Errorf("refresh driver stats: begin: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck

	if err := refreshDriverStats(ctx, tx, userID); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("refresh driver stats: commit: %w", err)
	}
	return nil
}

// refreshDriverStatsSQL adds everything up again rather than adjusting the old
// totals, so a mistake cannot outlive the next session. $1 is the driver.
//
// Average speed is distance over moving time, so dividing distance by it gives
// the moving time back. 2.2369362920544 is mph per metre a second.
const refreshDriverStatsSQL = `
	WITH mine AS (
		SELECT s.id, s.track_config_id, ss.total_distance_m, ss.avg_speed_mph, ss.score_overall
		FROM sessions s
		JOIN session_summaries ss ON ss.session_id = s.id
		WHERE s.user_id = $1 AND s.deleted = false
	)
	INSERT INTO driver_stats (
		user_id, session_count, scored_session_count, distance_m, driving_time_ms,
		lap_count, track_count, layout_count, highest_score, average_score, updated_at
	)
	SELECT $1, COUNT(*), COUNT(m.score_overall),
	       COALESCE(SUM(m.total_distance_m), 0),
	       COALESCE(ROUND(SUM(
	           m.total_distance_m / (NULLIF(m.avg_speed_mph, 0) / 2.2369362920544) * 1000)), 0),
	       (SELECT COUNT(*)
	        FROM laps l JOIN mine ON mine.id = l.session_id
	        WHERE l.lap_number > 0 AND l.ended_at IS NOT NULL
	          AND l.duration_ms > 0 AND l.quality <> 'invalid'),
	       COUNT(DISTINCT tc.track_id), COUNT(DISTINCT tc.id),
	       MAX(m.score_overall), AVG(m.score_overall), clock_timestamp()
	FROM mine m
	LEFT JOIN track_configs tc ON tc.id = m.track_config_id
	ON CONFLICT (user_id) DO UPDATE SET
		session_count        = EXCLUDED.session_count,
		scored_session_count = EXCLUDED.scored_session_count,
		distance_m           = EXCLUDED.distance_m,
		driving_time_ms      = EXCLUDED.driving_time_ms,
		lap_count            = EXCLUDED.lap_count,
		track_count          = EXCLUDED.track_count,
		layout_count         = EXCLUDED.layout_count,
		highest_score        = EXCLUDED.highest_score,
		average_score        = EXCLUDED.average_score,
		updated_at           = EXCLUDED.updated_at`

// refreshDriverStats runs inside the caller's transaction. The lock comes in a
// statement of its own: without it, a refresh that read the sessions first
// could save its older totals last.
func refreshDriverStats(ctx context.Context, tx *sqlx.Tx, userID uuid.UUID) error {
	if _, err := tx.ExecContext(ctx,
		`SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`,
		"driver_stats"+userID.String()); err != nil {
		return fmt.Errorf("refresh driver stats: lock: %w", err)
	}
	if _, err := tx.ExecContext(ctx, refreshDriverStatsSQL, userID); err != nil {
		return fmt.Errorf("refresh driver stats: %w", err)
	}
	return nil
}
