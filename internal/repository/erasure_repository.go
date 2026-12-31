package repository

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
)

// ErasureRepository removes for good what was only marked as deleted. Every
// method takes the time before which something must have been deleted.
type ErasureRepository interface {
	// DeletedSessions lists sessions due to be erased, oldest first.
	DeletedSessions(ctx context.Context, before time.Time, limit int) ([]uuid.UUID, error)
	// EraseSession removes one, with its laps, samples and analysis.
	EraseSession(ctx context.Context, id uuid.UUID, before time.Time) error
	// EraseTracksAndVehicles leaves any that a session the driver kept still
	// uses: erasing it would take the track or car off that session.
	EraseTracksAndVehicles(ctx context.Context, before time.Time) (int64, error)
	// EraseProblemReports removes reports sent before the given time.
	EraseProblemReports(ctx context.Context, before time.Time) (int64, error)
	// DeletedUsers lists accounts due to be erased whose sessions already are.
	DeletedUsers(ctx context.Context, before time.Time, limit int) ([]DeletedUser, error)
	// EraseUser removes the account and everything still held with it.
	EraseUser(ctx context.Context, id uuid.UUID, before time.Time) error
}

// DeletedUser names an account in both places it lives.
type DeletedUser struct {
	ID             uuid.UUID `db:"id"`
	FirebaseAuthID string    `db:"firebase_auth_id"`
}

type erasureRepository struct {
	db *sqlx.DB
}

// NewErasureRepository constructs an ErasureRepository backed by sqlx.
func NewErasureRepository(db *sqlx.DB) ErasureRepository {
	return &erasureRepository{db: db}
}

// Rows marked as deleted before deleted_at existed have only updated_at.
const deletedBefore = `deleted = true AND COALESCE(deleted_at, updated_at) < `

func (r *erasureRepository) DeletedSessions(ctx context.Context, before time.Time, limit int) ([]uuid.UUID, error) {
	var ids []uuid.UUID
	if err := r.db.SelectContext(ctx, &ids, `
		SELECT id FROM sessions WHERE `+deletedBefore+`$1
		ORDER BY COALESCE(deleted_at, updated_at) LIMIT $2`, before, limit); err != nil {
		return nil, fmt.Errorf("list deleted sessions: %w", err)
	}
	return ids, nil
}

func (r *erasureRepository) EraseSession(ctx context.Context, id uuid.UUID, before time.Time) error {
	if _, err := r.db.ExecContext(ctx,
		`DELETE FROM sessions WHERE id = $1 AND `+deletedBefore+`$2`, id, before); err != nil {
		return fmt.Errorf("erase session: %w", err)
	}
	return nil
}

func (r *erasureRepository) EraseTracksAndVehicles(ctx context.Context, before time.Time) (int64, error) {
	var erased int64
	for _, query := range []string{
		// Never the built-in catalog, whose removed tracks can be brought back.
		`DELETE FROM tracks t
		 WHERE ` + deletedBefore + `$1 AND official = false AND user_id IS NOT NULL
		   AND NOT EXISTS (
			SELECT 1 FROM sessions s JOIN track_configs tc ON tc.id = s.track_config_id
			WHERE tc.track_id = t.id AND s.deleted = false)`,
		`DELETE FROM vehicles v
		 WHERE ` + deletedBefore + `$1
		   AND NOT EXISTS (
			SELECT 1 FROM sessions s WHERE s.vehicle_id = v.id AND s.deleted = false)`,
	} {
		res, err := r.db.ExecContext(ctx, query, before)
		if err != nil {
			return erased, fmt.Errorf("erase tracks and vehicles: %w", err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return erased, fmt.Errorf("erase tracks and vehicles: rows: %w", err)
		}
		erased += n
	}
	return erased, nil
}

func (r *erasureRepository) EraseProblemReports(ctx context.Context, before time.Time) (int64, error) {
	res, err := r.db.ExecContext(ctx, `DELETE FROM problem_reports WHERE created_at < $1`, before)
	if err != nil {
		return 0, fmt.Errorf("erase problem reports: %w", err)
	}
	return res.RowsAffected()
}

func (r *erasureRepository) DeletedUsers(ctx context.Context, before time.Time, limit int) ([]DeletedUser, error) {
	var users []DeletedUser
	if err := r.db.SelectContext(ctx, &users, `
		SELECT id, firebase_auth_id FROM users u
		WHERE `+deletedBefore+`$1
		  AND NOT EXISTS (SELECT 1 FROM sessions s WHERE s.user_id = u.id)
		ORDER BY COALESCE(deleted_at, updated_at) LIMIT $2`, before, limit); err != nil {
		return nil, fmt.Errorf("list deleted users: %w", err)
	}
	return users, nil
}

func (r *erasureRepository) EraseUser(ctx context.Context, id uuid.UUID, before time.Time) error {
	tx, err := r.db.BeginTxx(ctx, nil)
	if err != nil {
		return fmt.Errorf("erase user: begin: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck

	// Locked, so that signing in again can't bring the account back halfway.
	var due bool
	if err := tx.GetContext(ctx, &due, `
		SELECT EXISTS (SELECT 1 FROM users WHERE id = $1 AND `+deletedBefore+`$2 FOR UPDATE)`,
		id, before); err != nil {
		return fmt.Errorf("erase user: lock: %w", err)
	}
	if !due {
		return nil
	}

	// The user row takes the rest with it. These three don't follow: a track or
	// layout would stay behind without an owner, and the last has no foreign key.
	for _, query := range []string{
		`DELETE FROM tracks WHERE user_id = $1 AND official = false`,
		`DELETE FROM track_configs WHERE created_by = $1 AND official = false`,
		`DELETE FROM session_deletions WHERE user_id = $1`,
		`DELETE FROM users WHERE id = $1`,
	} {
		if _, err := tx.ExecContext(ctx, query, id); err != nil {
			return fmt.Errorf("erase user: %w", err)
		}
	}
	return tx.Commit()
}
