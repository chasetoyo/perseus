package repository

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"go.uber.org/zap"

	"perseus/internal/model"
)

// SegmentRepository persists per-lap segment times.
type SegmentRepository interface {
	// ReplaceSegmentsForSession makes the stored segments for a session
	// exactly the ones given, atomically.
	ReplaceSegmentsForSession(ctx context.Context, sessionID uuid.UUID, segments []model.LapSegment) error
	// ListSegmentsBySessionID returns every segment of every lap, ordered so
	// the result reads as a lap x segment matrix.
	ListSegmentsBySessionID(ctx context.Context, sessionID uuid.UUID) ([]model.LapSegment, error)
}

const segmentColumns = `s.id, s.lap_id, s.session_id, s.segment_index,
	s.entry_offset_ms, s.duration_ms, s.entry_speed_mph, s.min_speed_mph,
	s.exit_speed_mph, s.max_lat_g, s.max_brake_g, s.created_at`

type segmentRepository struct {
	db  *sqlx.DB
	log *zap.Logger
}

// NewSegmentRepository constructs a SegmentRepository backed by sqlx.
func NewSegmentRepository(db *sqlx.DB, log *zap.Logger) SegmentRepository {
	if log == nil {
		log = zap.NewNop()
	}
	return &segmentRepository{db: db, log: log}
}

// analysisInsertBatch caps rows per multi-row insert of segments and corners,
// keeping 12 columns a row well under Postgres's 65,535 bind parameters.
const analysisInsertBatch = 1000

// ReplaceSegmentsForSession deletes the session's existing segments and writes
// the new set in one transaction.
//
// Replace rather than upsert: recomputing a session against better geometry can
// change how many segments the lap has, and an upsert would leave the tail of a
// previous, finer segmentation behind as rows that belong to no current plan.
// The delete runs even when the new set is empty, which is what clears stale
// segments from a session whose config lost its geometry.
func (r *segmentRepository) ReplaceSegmentsForSession(ctx context.Context, sessionID uuid.UUID, segments []model.LapSegment) error {
	tx, err := r.db.BeginTxx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin transaction: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck

	if _, err := tx.ExecContext(ctx, `DELETE FROM lap_segments WHERE session_id = $1`, sessionID); err != nil {
		return fmt.Errorf("clear segments: %w", err)
	}

	// Multi-row inserts, analysisInsertBatch rows at a time: one statement
	// per row cost a round trip each inside the job.
	for from := 0; from < len(segments); from += analysisInsertBatch {
		to := min(from+analysisInsertBatch, len(segments))
		if _, err := tx.NamedExecContext(ctx, `
			INSERT INTO lap_segments (
				id, lap_id, session_id, segment_index, entry_offset_ms, duration_ms,
				entry_speed_mph, min_speed_mph, exit_speed_mph, max_lat_g, max_brake_g
			) VALUES (:id, :lap_id, :session_id, :segment_index, :entry_offset_ms, :duration_ms,
				:entry_speed_mph, :min_speed_mph, :exit_speed_mph, :max_lat_g, :max_brake_g)`,
			segments[from:to]); err != nil {
			return fmt.Errorf("insert segments %d-%d: %w", from, to, err)
		}
	}

	return tx.Commit()
}

// ListSegmentsBySessionID returns the session's segments with each row's lap
// number joined in, ordered by lap then segment so the result reads directly as
// a matrix without the caller having to sort it.
func (r *segmentRepository) ListSegmentsBySessionID(ctx context.Context, sessionID uuid.UUID) ([]model.LapSegment, error) {
	var segments []model.LapSegment
	err := r.db.SelectContext(ctx, &segments, `
		SELECT `+segmentColumns+`, l.lap_number
		FROM lap_segments s
		JOIN laps l ON l.id = s.lap_id
		WHERE s.session_id = $1
		ORDER BY l.lap_number ASC, s.segment_index ASC`, sessionID)
	if err != nil {
		return nil, fmt.Errorf("list segments: %w", err)
	}
	return segments, nil
}
