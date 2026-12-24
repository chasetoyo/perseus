package repository

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"go.uber.org/zap"

	"perseus/internal/model"
)

// RollupRepository maintains daily lap rollups and the bests derived from them,
// and reads and writes what a Pace re-score needs.
type RollupRepository interface {
	// RebuildDays recomputes a driver's rollups at one layout for fromDay and
	// every day after it (nil: all of them) from the live sessions' clean laps.
	// Days before fromDay are untouched: nothing that fed them changed.
	RebuildDays(ctx context.Context, userID, trackConfigID uuid.UUID, fromDay *time.Time) error

	// RebuildPersonalBests re-derives the driver's bests at one layout, one per
	// vehicle, as the minimum over the rollups, and flags the best session.
	RebuildPersonalBests(ctx context.Context, userID, trackConfigID uuid.UUID) error

	// ListSessionsForRescore returns the live, summarised sessions at a layout
	// that started on or after fromDay (nil: all), oldest first.
	ListSessionsForRescore(ctx context.Context, userID, trackConfigID uuid.UUID, fromDay *time.Time) ([]model.Session, error)

	// UpdateSummaryScores writes a re-scored Pace and overall, and bumps the
	// session's updated_at so the change feed carries the new figures.
	UpdateSummaryScores(ctx context.Context, s *model.SessionSummary) error
}

type rollupRepository struct {
	db  *sqlx.DB
	log *zap.Logger
}

// NewRollupRepository constructs a RollupRepository backed by sqlx.
func NewRollupRepository(db *sqlx.DB, log *zap.Logger) RollupRepository {
	if log == nil {
		log = zap.NewNop()
	}
	return &rollupRepository{db: db, log: log}
}

func dayArg(fromDay *time.Time) *time.Time {
	if fromDay == nil {
		return nil
	}
	d := utcDay(*fromDay)
	return &d
}

// RebuildDays deletes and re-inserts in one transaction, so a reader never sees
// the gap between the two.
func (r *rollupRepository) RebuildDays(ctx context.Context, userID, trackConfigID uuid.UUID, fromDay *time.Time) error {
	tx, err := r.db.BeginTxx(ctx, nil)
	if err != nil {
		return fmt.Errorf("rebuild rollups: begin: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck

	day := dayArg(fromDay)
	if _, err := tx.ExecContext(ctx, `
		DELETE FROM daily_lap_rollups
		WHERE user_id = $1 AND track_config_id = $2
		  AND ($3::date IS NULL OR day >= $3::date)`,
		userID, trackConfigID, day); err != nil {
		return fmt.Errorf("rebuild rollups: clear: %w", err)
	}

	if _, err := tx.ExecContext(ctx, `
		WITH clean AS (
			SELECT s.vehicle_id, (s.started_at AT TIME ZONE 'UTC')::date AS day,
			       s.id AS session_id, l.id AS lap_id, l.duration_ms,
			       COALESCE(l.ended_at, s.started_at) AS achieved_at
			FROM sessions s
			JOIN laps l ON l.session_id = s.id AND l.quality = 'clean' AND l.duration_ms > 0
			WHERE s.user_id = $1 AND s.track_config_id = $2 AND s.deleted = false
			  AND ($3::date IS NULL OR (s.started_at AT TIME ZONE 'UTC')::date >= $3::date)
		),
		best AS (
			SELECT DISTINCT ON (vehicle_id, day) *
			FROM clean
			ORDER BY vehicle_id, day, duration_ms ASC, achieved_at ASC
		),
		counts AS (
			SELECT vehicle_id, day,
			       COUNT(DISTINCT session_id) AS session_count, COUNT(*) AS clean_lap_count
			FROM clean
			GROUP BY vehicle_id, day
		)
		INSERT INTO daily_lap_rollups (
			user_id, track_config_id, vehicle_id, day,
			best_lap_ms, best_lap_id, best_session_id, best_achieved_at,
			session_count, clean_lap_count
		)
		SELECT $1, $2, b.vehicle_id, b.day,
		       b.duration_ms, b.lap_id, b.session_id, b.achieved_at,
		       c.session_count, c.clean_lap_count
		FROM best b
		JOIN counts c ON c.vehicle_id IS NOT DISTINCT FROM b.vehicle_id AND c.day = b.day`,
		userID, trackConfigID, day); err != nil {
		return fmt.Errorf("rebuild rollups: insert: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("rebuild rollups: commit: %w", err)
	}
	return nil
}

func (r *rollupRepository) RebuildPersonalBests(ctx context.Context, userID, trackConfigID uuid.UUID) error {
	tx, err := r.db.BeginTxx(ctx, nil)
	if err != nil {
		return fmt.Errorf("rebuild bests: begin: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck

	if err := lockBests(ctx, tx, userID, trackConfigID); err != nil {
		return fmt.Errorf("rebuild bests: %w", err)
	}
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM personal_bests WHERE user_id = $1 AND track_config_id = $2`,
		userID, trackConfigID); err != nil {
		return fmt.Errorf("rebuild bests: clear: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO personal_bests (
			user_id, track_config_id, vehicle_id, lap_id, session_id,
			duration_ms, achieved_at
		)
		SELECT DISTINCT ON (r.vehicle_id)
		       r.user_id, r.track_config_id, r.vehicle_id, r.best_lap_id,
		       r.best_session_id, r.best_lap_ms, r.best_achieved_at
		FROM daily_lap_rollups r
		WHERE r.user_id = $1 AND r.track_config_id = $2
		ORDER BY r.vehicle_id, r.best_lap_ms ASC, r.best_achieved_at ASC`,
		userID, trackConfigID); err != nil {
		return fmt.Errorf("rebuild bests: insert: %w", err)
	}
	if err := flagBestSession(ctx, tx, userID, trackConfigID); err != nil {
		return fmt.Errorf("rebuild bests: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("rebuild bests: commit: %w", err)
	}
	return nil
}

func (r *rollupRepository) ListSessionsForRescore(ctx context.Context, userID, trackConfigID uuid.UUID, fromDay *time.Time) ([]model.Session, error) {
	var out []model.Session
	err := r.db.SelectContext(ctx, &out, `
		SELECT `+prefixed("s.", sessionColumns)+`
		FROM sessions s
		JOIN session_summaries ss ON ss.session_id = s.id
		WHERE s.user_id = $1 AND s.track_config_id = $2 AND s.deleted = false
		  AND ($3::date IS NULL OR (s.started_at AT TIME ZONE 'UTC')::date >= $3::date)
		ORDER BY s.started_at ASC`,
		userID, trackConfigID, dayArg(fromDay))
	if err != nil {
		return nil, fmt.Errorf("list sessions for rescore: %w", err)
	}
	return out, nil
}

func (r *rollupRepository) UpdateSummaryScores(ctx context.Context, s *model.SessionSummary) error {
	tx, err := r.db.BeginTxx(ctx, nil)
	if err != nil {
		return fmt.Errorf("update summary scores: begin: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck

	if _, err := tx.ExecContext(ctx, `
		UPDATE session_summaries
		SET score_pace            = $2,
		    score_overall         = $3,
		    score_reasons         = $4,
		    pace_reference_ms     = $5,
		    pace_reference_source = $6,
		    computed_at           = $7,
		    updated_at            = NOW()
		WHERE session_id = $1`,
		s.SessionID, s.ScorePace, s.ScoreOverall, s.ScoreReasons,
		s.PaceReferenceMS, s.PaceReferenceSource, s.ComputedAt); err != nil {
		return fmt.Errorf("update summary scores: %w", err)
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE sessions SET updated_at = NOW() WHERE id = $1`, s.SessionID); err != nil {
		return fmt.Errorf("update summary scores: touch session: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("update summary scores: commit: %w", err)
	}
	return nil
}
