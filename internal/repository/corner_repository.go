package repository

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"go.uber.org/zap"

	"perseus/internal/model"
)

// CornerRepository persists per-lap corner metrics.
type CornerRepository interface {
	// ReplaceCornersForSession makes the stored corners for a session exactly
	// the ones given, atomically.
	ReplaceCornersForSession(ctx context.Context, sessionID uuid.UUID, corners []model.LapCorner) error
	// ListCornersBySessionID returns every corner of every lap, ordered so the
	// result reads as a lap x corner matrix.
	ListCornersBySessionID(ctx context.Context, sessionID uuid.UUID) ([]model.LapCorner, error)
}

const cornerColumns = `c.id, c.lap_id, c.session_id, c.corner_index,
	c.apex_distance_m, c.min_speed_mph, c.entry_speed_mph, c.exit_speed_mph,
	c.brake_point_m, c.max_brake_g, c.max_lat_g, c.exit_accel_time_ms, c.created_at`

type cornerRepository struct {
	db  *sqlx.DB
	log *zap.Logger
}

// NewCornerRepository constructs a CornerRepository backed by sqlx.
func NewCornerRepository(db *sqlx.DB, log *zap.Logger) CornerRepository {
	if log == nil {
		log = zap.NewNop()
	}
	return &cornerRepository{db: db, log: log}
}

// ReplaceCornersForSession deletes the session's existing corners and writes
// the new set in one transaction.
//
// Replace rather than upsert, for the same reason lap_segments replaces:
// recomputing a session against a config whose corners were re-authored can
// change how many there are, and an upsert would leave the tail of a previous,
// longer list behind as rows belonging to no current plan. The delete runs even
// when the new set is empty, which is what clears stale corners from a session
// whose config lost its geometry.
func (r *cornerRepository) ReplaceCornersForSession(ctx context.Context, sessionID uuid.UUID, corners []model.LapCorner) error {
	tx, err := r.db.BeginTxx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin transaction: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck

	if _, err := tx.ExecContext(ctx, `DELETE FROM lap_corners WHERE session_id = $1`, sessionID); err != nil {
		return fmt.Errorf("clear corners: %w", err)
	}

	if len(corners) > 0 {
		stmt, err := tx.PrepareContext(ctx, `
			INSERT INTO lap_corners (
				id, lap_id, session_id, corner_index, apex_distance_m,
				min_speed_mph, entry_speed_mph, exit_speed_mph,
				brake_point_m, max_brake_g, max_lat_g, exit_accel_time_ms
			) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)`)
		if err != nil {
			return fmt.Errorf("prepare statement: %w", err)
		}
		defer stmt.Close()

		for i := range corners {
			c := &corners[i]
			if _, err := stmt.ExecContext(ctx,
				c.ID, c.LapID, c.SessionID, c.CornerIndex, c.ApexDistanceM,
				c.MinSpeedMPH, c.EntrySpeedMPH, c.ExitSpeedMPH,
				c.BrakePointM, c.MaxBrakeG, c.MaxLatG, c.ExitAccelTimeMS,
			); err != nil {
				return fmt.Errorf("insert corner %d: %w", i, err)
			}
		}
	}

	return tx.Commit()
}

// ListCornersBySessionID returns the session's corners with each row's lap
// number joined in, ordered by lap then corner so the result reads directly as
// a matrix without the caller having to sort it.
func (r *cornerRepository) ListCornersBySessionID(ctx context.Context, sessionID uuid.UUID) ([]model.LapCorner, error) {
	var corners []model.LapCorner
	err := r.db.SelectContext(ctx, &corners, `
		SELECT `+cornerColumns+`, l.lap_number
		FROM lap_corners c
		JOIN laps l ON l.id = c.lap_id
		WHERE c.session_id = $1
		ORDER BY l.lap_number ASC, c.corner_index ASC`, sessionID)
	if err != nil {
		return nil, fmt.Errorf("list corners: %w", err)
	}
	return corners, nil
}
