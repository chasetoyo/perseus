package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"go.uber.org/zap"

	"perseus/internal/model"
)

// ProgressRepository persists personal bests and answers progression queries.
type ProgressRepository interface {
	// UpsertPersonalBest records a lap as the driver's best at this
	// configuration and vehicle, keeping whichever of the two is quicker.
	// Reports whether the stored best changed.
	UpsertPersonalBest(ctx context.Context, pb model.PersonalBest) (bool, error)

	// GetPersonalBest returns the driver's best at one configuration in one
	// vehicle, treating a nil vehicleID as the "no vehicle" category rather
	// than as a wildcard. Returns model.ErrNotFound when there is none.
	GetPersonalBest(ctx context.Context, userID, trackConfigID uuid.UUID, vehicleID *uuid.UUID) (*model.PersonalBest, error)

	// ListConfigBestsBefore returns, one row per vehicle, the driver's quickest
	// clean lap at one configuration in any session that started before the
	// given one. That is the benchmark Pace measures a session against: what
	// the driver had already done when they drove it.
	ListConfigBestsBefore(ctx context.Context, userID, trackConfigID, sessionID uuid.UUID, startedAt time.Time) ([]model.ConfigBest, error)

	// ListPersonalBests returns every best the driver holds, newest first,
	// with track, configuration and vehicle names joined in.
	ListPersonalBests(ctx context.Context, userID uuid.UUID) ([]model.PersonalBestDetail, error)

	// ListProgress returns one point per session at a configuration: that
	// session's quickest clean lap, oldest first. vehicleID nil with
	// filterVehicle true means "sessions recorded without a vehicle"; with
	// filterVehicle false it means "every vehicle".
	ListProgress(ctx context.Context, userID, trackConfigID uuid.UUID, vehicleID *uuid.UUID, filterVehicle bool) ([]model.ProgressPoint, error)

	// RecomputePersonalBestsForSession re-derives every best a session held
	// from the laps that remain. Called after the session is soft-deleted.
	RecomputePersonalBestsForSession(ctx context.Context, sessionID uuid.UUID) error
}

// recomputeBestsForSessionSQL drops every best a session held and re-elects,
// for each, the quickest clean lap left in a live session. Shared by
// RecomputePersonalBestsForSession and by DeleteSession, which runs it in the
// same transaction as the delete. $1 is the session.
const recomputeBestsForSessionSQL = `
		WITH affected AS (
			DELETE FROM personal_bests
			WHERE session_id = $1
			RETURNING user_id, track_config_id, vehicle_id
		)
		INSERT INTO personal_bests (
			user_id, track_config_id, vehicle_id, lap_id, session_id,
			duration_ms, achieved_at
		)
		SELECT DISTINCT ON (a.user_id, a.track_config_id, a.vehicle_id)
		       a.user_id, a.track_config_id, a.vehicle_id,
		       l.id, s.id, l.duration_ms, COALESCE(l.ended_at, s.started_at)
		FROM affected a
		JOIN sessions s ON s.user_id         = a.user_id
		               AND s.track_config_id = a.track_config_id
		               AND s.vehicle_id IS NOT DISTINCT FROM a.vehicle_id
		               AND s.deleted = false
		JOIN laps l ON l.session_id = s.id
		           AND l.quality = 'clean'
		           AND l.duration_ms > 0
		ORDER BY a.user_id, a.track_config_id, a.vehicle_id, l.duration_ms ASC`

const personalBestColumns = `pb.id, pb.user_id, pb.track_config_id, pb.vehicle_id,
	pb.lap_id, pb.session_id, pb.duration_ms, pb.achieved_at, pb.created_at, pb.updated_at`

type progressRepository struct {
	db  *sqlx.DB
	log *zap.Logger
}

// NewProgressRepository constructs a ProgressRepository backed by sqlx.
func NewProgressRepository(db *sqlx.DB, log *zap.Logger) ProgressRepository {
	if log == nil {
		log = zap.NewNop()
	}
	return &progressRepository{db: db, log: log}
}

// UpsertPersonalBest keeps whichever of the stored and offered laps is quicker.
//
// A lap from a deleted session is refused outright. The summary is computed
// in the background after an upload, so a driver can delete the session before
// its scoring finishes — and without this the late write would plant a best
// that no session in their list explains, which is exactly the symptom of a
// shelf full of bests over an empty session list.
//
// The comparison lives in the WHERE of the DO UPDATE rather than in Go, so two
// sessions finishing their summaries at the same moment cannot both read the
// old best and both decide they beat it. The unique constraint is declared
// NULLS NOT DISTINCT, which is what lets a vehicle-less best conflict with
// itself at all — SQL's default would treat every NULL vehicle as a new row.
func (r *progressRepository) UpsertPersonalBest(ctx context.Context, pb model.PersonalBest) (bool, error) {
	res, err := r.db.ExecContext(ctx, `
		INSERT INTO personal_bests (
			id, user_id, track_config_id, vehicle_id, lap_id, session_id,
			duration_ms, achieved_at, created_at, updated_at
		)
		SELECT $1::uuid, $2::uuid, $3::uuid, $4::uuid, $5::uuid, $6::uuid,
		       $7::integer, $8::timestamptz, NOW(), NOW()
		WHERE EXISTS (SELECT 1 FROM sessions WHERE id = $6 AND deleted = false)
		ON CONFLICT (user_id, track_config_id, vehicle_id) DO UPDATE SET
			lap_id      = EXCLUDED.lap_id,
			session_id  = EXCLUDED.session_id,
			duration_ms = EXCLUDED.duration_ms,
			achieved_at = EXCLUDED.achieved_at,
			updated_at  = NOW()
		WHERE personal_bests.duration_ms > EXCLUDED.duration_ms`,
		pb.ID, pb.UserID, pb.TrackConfigID, pb.VehicleID, pb.LapID, pb.SessionID,
		pb.DurationMS, pb.AchievedAt,
	)
	if err != nil {
		return false, fmt.Errorf("upsert personal best: %w", err)
	}
	rows, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("upsert personal best rows: %w", err)
	}
	return rows > 0, nil
}

// GetPersonalBest, like ListPersonalBests, never returns a best whose session
// is deleted. Deletion re-elects the best in the same transaction, so such a
// row should not exist; the join is what keeps one left by an older build from
// reaching a driver or a delta overlay.
//
// It uses IS NOT DISTINCT FROM rather than = so that a nil vehicle
// matches the stored NULL. With plain equality the "no vehicle" best would be
// unreachable, which is exactly the driver who has not filled in their garage
// and most needs a benchmark.
func (r *progressRepository) GetPersonalBest(ctx context.Context, userID, trackConfigID uuid.UUID, vehicleID *uuid.UUID) (*model.PersonalBest, error) {
	var pb model.PersonalBest
	err := r.db.QueryRowxContext(ctx, `
		SELECT `+personalBestColumns+`
		FROM personal_bests pb
		JOIN sessions s ON s.id = pb.session_id AND s.deleted = false
		WHERE pb.user_id = $1
		  AND pb.track_config_id = $2
		  AND pb.vehicle_id IS NOT DISTINCT FROM $3`,
		userID, trackConfigID, vehicleID,
	).StructScan(&pb)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, model.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get personal best: %w", err)
	}
	return &pb, nil
}

// ListConfigBestsBefore reads earlier days from the daily rollups and only the
// session's own day from the laps table, so a regular with years of history
// at a layout costs a handful of rollup rows rather than every lap they have
// driven there.
//
// "Before" rather than "every other session" is what makes the figure stable.
// Against every other session, setting a new best would quietly lower the
// Pace of every older session at the layout; against earlier ones, a score
// only moves when the history it was measured against changes — an earlier
// session deleted — and a re-score always gives the same answer.
func (r *progressRepository) ListConfigBestsBefore(ctx context.Context, userID, trackConfigID, sessionID uuid.UUID, startedAt time.Time) ([]model.ConfigBest, error) {
	var out []model.ConfigBest
	err := r.db.SelectContext(ctx, &out, `
		WITH candidates AS (
			SELECT r.vehicle_id, r.best_lap_id AS lap_id, r.best_session_id AS session_id,
			       r.best_lap_ms AS duration_ms, r.best_achieved_at AS achieved_at
			FROM daily_lap_rollups r
			WHERE r.user_id = $1 AND r.track_config_id = $2
			  AND r.day < ($4::timestamptz AT TIME ZONE 'UTC')::date
			UNION ALL
			SELECT s.vehicle_id, l.id, s.id, l.duration_ms, COALESCE(l.ended_at, s.started_at)
			FROM sessions s
			JOIN laps l ON l.session_id = s.id
			           AND l.quality = 'clean'
			           AND l.duration_ms > 0
			WHERE s.user_id = $1 AND s.track_config_id = $2
			  AND s.deleted = false
			  AND s.id <> $3
			  -- From UTC midnight of the session's day, as a range so the
			  -- started_at index applies.
			  AND s.started_at >= date_trunc('day', $4::timestamptz AT TIME ZONE 'UTC') AT TIME ZONE 'UTC'
			  AND s.started_at < $4
		)
		SELECT DISTINCT ON (c.vehicle_id)
		       c.vehicle_id, c.lap_id, c.session_id, c.duration_ms, c.achieved_at,
		       v.horsepower, v.weight_lbs
		FROM candidates c
		LEFT JOIN vehicles v ON v.id = c.vehicle_id
		ORDER BY c.vehicle_id, c.duration_ms ASC, c.achieved_at ASC`,
		userID, trackConfigID, sessionID, startedAt,
	)
	if err != nil {
		return nil, fmt.Errorf("list config bests before: %w", err)
	}
	return out, nil
}

func (r *progressRepository) ListPersonalBests(ctx context.Context, userID uuid.UUID) ([]model.PersonalBestDetail, error) {
	var out []model.PersonalBestDetail
	err := r.db.SelectContext(ctx, &out, `
		SELECT `+personalBestColumns+`,
		       t.id AS track_id, t.name AS track_name, tc.name AS config_name,
		       v.name AS vehicle_name, l.lap_number
		FROM personal_bests pb
		JOIN track_configs tc ON tc.id = pb.track_config_id
		JOIN tracks t         ON t.id  = tc.track_id
		JOIN laps l           ON l.id  = pb.lap_id
		JOIN sessions s       ON s.id  = pb.session_id AND s.deleted = false
		LEFT JOIN vehicles v  ON v.id  = pb.vehicle_id
		WHERE pb.user_id = $1
		ORDER BY pb.achieved_at DESC`,
		userID,
	)
	if err != nil {
		return nil, fmt.Errorf("list personal bests: %w", err)
	}
	return out, nil
}

// ListProgress groups clean laps by session, which is the unit a driver thinks
// in: "that Saturday at Laguna" rather than "lap 14".
//
// Sessions with no clean lap are absent rather than zero. A session spent
// entirely in traffic is not evidence about pace, and plotting it as a point
// would show a regression the driver did not have.
func (r *progressRepository) ListProgress(ctx context.Context, userID, trackConfigID uuid.UUID, vehicleID *uuid.UUID, filterVehicle bool) ([]model.ProgressPoint, error) {
	args := []interface{}{userID, trackConfigID}
	vehicleFilter := ""
	if filterVehicle {
		args = append(args, vehicleID)
		vehicleFilter = fmt.Sprintf(" AND s.vehicle_id IS NOT DISTINCT FROM $%d", len(args))
	}

	var out []model.ProgressPoint
	err := r.db.SelectContext(ctx, &out, `
		SELECT s.id                                             AS session_id,
		       s.started_at                                     AS session_date,
		       MIN(l.duration_ms)                               AS best_lap_ms,
		       (array_agg(l.id ORDER BY l.duration_ms ASC))[1]  AS lap_id,
		       COUNT(*)                                         AS clean_lap_count
		FROM sessions s
		JOIN laps l ON l.session_id = s.id
		WHERE s.user_id = $1
		  AND s.track_config_id = $2
		  AND s.deleted = false
		  AND l.quality = 'clean'
		  AND l.duration_ms > 0`+vehicleFilter+`
		GROUP BY s.id, s.started_at
		ORDER BY s.started_at ASC`,
		args...,
	)
	if err != nil {
		return nil, fmt.Errorf("list progress: %w", err)
	}
	return out, nil
}

// RecomputePersonalBestsForSession rebuilds, from the laps that remain, every
// best the deleted session held.
//
// Recompute rather than cascade, as the plan requires. Cascading would silently
// erase a driver's personal best at a track because they tidied up one session,
// leaving them with no benchmark where they in fact still hold the second-best
// lap they ever drove there — and, through the Pace ladder, changing the score
// of every session that follows.
//
// One statement so the delete and the replacement cannot be interrupted between
// them. The session must already be marked deleted when this runs; the SELECT
// excludes deleted sessions, which is what stops it re-electing the lap it just
// removed.
func (r *progressRepository) RecomputePersonalBestsForSession(ctx context.Context, sessionID uuid.UUID) error {
	_, err := r.db.ExecContext(ctx, recomputeBestsForSessionSQL,
		sessionID,
	)
	if err != nil {
		return fmt.Errorf("recompute personal bests for session: %w", err)
	}
	return nil
}
