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

// UserRepository describes persistence operations for users.
type UserRepository interface {
	Create(ctx context.Context, params CreateUserParams) (*model.User, error)
	GetByFirebaseID(ctx context.Context, firebaseID string) (*model.User, error)
	GetDeletedByFirebaseID(ctx context.Context, firebaseID string) (*model.User, error)
	GetByID(ctx context.Context, id uuid.UUID) (*model.User, error)
	SoftDelete(ctx context.Context, id uuid.UUID) error
	Restore(ctx context.Context, id uuid.UUID) (*model.User, error)
}

// CreateUserParams captures inputs to create a user identity record.
type CreateUserParams struct {
	FirebaseAuthID string
}

// userRepository is a sqlx-backed implementation of UserRepository.
type userRepository struct {
	db  *sqlx.DB
	log *zap.Logger
}

// NewUserRepository constructs a UserRepository backed by sqlx.
func NewUserRepository(db *sqlx.DB, log *zap.Logger) UserRepository {
	return &userRepository{db: db, log: log}
}

// Create inserts a new user identity record and returns it.
func (r *userRepository) Create(ctx context.Context, params CreateUserParams) (*model.User, error) {
	const query = `
		INSERT INTO users (firebase_auth_id)
		VALUES ($1)
		RETURNING id, firebase_auth_id, deleted, deleted_at, created_at, updated_at
	`

	var user model.User
	if err := r.db.QueryRowxContext(ctx, query, params.FirebaseAuthID).StructScan(&user); err != nil {
		if pgErrCode(err) == "23505" {
			r.log.Warn("conflict creating user", zap.String("firebase_auth_id", params.FirebaseAuthID))
			return nil, model.ErrConflict
		}
		r.log.Error("failed to create user", zap.String("firebase_auth_id", params.FirebaseAuthID), zap.Error(err))
		return nil, err
	}

	r.log.Debug("user created", zap.String("firebase_auth_id", params.FirebaseAuthID), zap.String("user_id", user.ID.String()))
	return &user, nil
}

// GetByFirebaseID retrieves a non-deleted user by their Firebase UID.
func (r *userRepository) GetByFirebaseID(ctx context.Context, firebaseID string) (*model.User, error) {
	const query = `
		SELECT id, firebase_auth_id, deleted, deleted_at, created_at, updated_at
		FROM users
		WHERE firebase_auth_id = $1 AND deleted = false
	`

	var user model.User
	if err := r.db.GetContext(ctx, &user, query, firebaseID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, model.ErrNotFound
		}
		r.log.Error("failed to retrieve user by firebase id", zap.String("firebase_id", firebaseID), zap.Error(err))
		return nil, err
	}

	return &user, nil
}

// GetByID retrieves a non-deleted user by their internal UUID.
func (r *userRepository) GetByID(ctx context.Context, id uuid.UUID) (*model.User, error) {
	const query = `
		SELECT id, firebase_auth_id, deleted, deleted_at, created_at, updated_at
		FROM users
		WHERE id = $1 AND deleted = false
	`

	var user model.User
	if err := r.db.GetContext(ctx, &user, query, id); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, model.ErrNotFound
		}
		r.log.Error("failed to retrieve user by id", zap.String("user_id", id.String()), zap.Error(err))
		return nil, err
	}

	return &user, nil
}

// GetDeletedByFirebaseID retrieves a soft-deleted user by their Firebase UID.
func (r *userRepository) GetDeletedByFirebaseID(ctx context.Context, firebaseID string) (*model.User, error) {
	const query = `
		SELECT id, firebase_auth_id, deleted, deleted_at, created_at, updated_at
		FROM users
		WHERE firebase_auth_id = $1 AND deleted = true
	`

	var user model.User
	if err := r.db.GetContext(ctx, &user, query, firebaseID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, model.ErrNotFound
		}
		r.log.Error("failed to retrieve deleted user by firebase id", zap.String("firebase_id", firebaseID), zap.Error(err))
		return nil, err
	}

	return &user, nil
}

// Restore un-soft-deletes a user and removes their profile so they start fresh.
// Sessions and tracks from the previous account remain soft-deleted.
func (r *userRepository) Restore(ctx context.Context, id uuid.UUID) (*model.User, error) {
	tx, err := r.db.BeginTxx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin transaction: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck

	var user model.User
	if err := tx.QueryRowxContext(ctx,
		`UPDATE users SET deleted = false, deleted_at = NULL, updated_at = NOW()
		 WHERE id = $1 AND deleted = true
		 RETURNING id, firebase_auth_id, deleted, deleted_at, created_at, updated_at`,
		id,
	).StructScan(&user); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, model.ErrNotFound
		}
		return nil, fmt.Errorf("restore user: %w", err)
	}

	if _, err = tx.ExecContext(ctx,
		`DELETE FROM profiles WHERE user_id = $1`, id,
	); err != nil {
		return nil, fmt.Errorf("clear profile on restore: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit restore: %w", err)
	}

	r.log.Debug("user restored", zap.String("user_id", id.String()))
	return &user, nil
}

// SoftDelete marks a user as deleted and cascades to their sessions, tracks
// and vehicles in a single transaction.
func (r *userRepository) SoftDelete(ctx context.Context, id uuid.UUID) error {
	tx, err := r.db.BeginTxx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin transaction: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck

	now := time.Now().UTC()

	res, err := tx.ExecContext(ctx,
		`UPDATE users SET deleted = true, deleted_at = $1, updated_at = $1 WHERE id = $2 AND deleted = false`,
		now, id,
	)
	if err != nil {
		return fmt.Errorf("soft delete user: %w", err)
	}
	if rows, err := res.RowsAffected(); err != nil {
		return fmt.Errorf("rows affected: %w", err)
	} else if rows == 0 {
		return model.ErrNotFound
	}

	if _, err = tx.ExecContext(ctx,
		`UPDATE sessions SET deleted = true, deleted_at = $1, updated_at = $1 WHERE user_id = $2 AND deleted = false`,
		now, id,
	); err != nil {
		return fmt.Errorf("cascade sessions: %w", err)
	}

	// Every session is gone, so every best is too: there is nothing left to
	// re-elect one from. Restore brings the account back without its sessions,
	// and leaving these would hand a returning driver a shelf of bests over an
	// empty session list.
	if _, err = tx.ExecContext(ctx,
		`DELETE FROM personal_bests WHERE user_id = $1`, id,
	); err != nil {
		return fmt.Errorf("cascade personal bests: %w", err)
	}
	// The rollups they are built from, and any analysis still queued for them,
	// go the same way.
	if _, err = tx.ExecContext(ctx,
		`DELETE FROM daily_lap_rollups WHERE user_id = $1`, id,
	); err != nil {
		return fmt.Errorf("cascade rollups: %w", err)
	}
	if _, err = tx.ExecContext(ctx,
		`DELETE FROM driver_stats WHERE user_id = $1`, id,
	); err != nil {
		return fmt.Errorf("cascade driver stats: %w", err)
	}
	if _, err = tx.ExecContext(ctx,
		`DELETE FROM analysis_jobs WHERE user_id = $1`, id,
	); err != nil {
		return fmt.Errorf("cascade analysis jobs: %w", err)
	}

	if _, err = tx.ExecContext(ctx,
		`UPDATE tracks SET deleted = true, deleted_at = $1, updated_at = $1 WHERE user_id = $2 AND deleted = false`,
		now, id,
	); err != nil {
		return fmt.Errorf("cascade tracks: %w", err)
	}

	// Vehicles follow their owner. is_default is cleared alongside so a
	// restored account does not come back holding a default on a car it can
	// no longer see, and so the partial unique index stops counting these
	// rows the moment the user is gone.
	if _, err = tx.ExecContext(ctx,
		`UPDATE vehicles SET deleted = true, deleted_at = $1, is_default = false, updated_at = $1
		 WHERE user_id = $2 AND deleted = false`,
		now, id,
	); err != nil {
		return fmt.Errorf("cascade vehicles: %w", err)
	}

	// Everyone else stops seeing the account at once. A restored account starts
	// over, so its followers and shares do not come back. Blocks against it do
	// stay: signing up again is not a way around one.
	for _, query := range []string{
		`DELETE FROM follows WHERE follower_id = $1 OR followee_id = $1`,
		`DELETE FROM blocks WHERE blocker_id = $1`,
		`DELETE FROM session_shares
		 WHERE user_id = $1 OR session_id IN (SELECT id FROM sessions WHERE user_id = $1)`,
	} {
		if _, err = tx.ExecContext(ctx, query, id); err != nil {
			return fmt.Errorf("cascade sharing: %w", err)
		}
	}

	// So do the links to its sessions, and the pictures on them.
	if _, err = tx.ExecContext(ctx,
		`DELETE FROM session_links WHERE session_id IN (SELECT id FROM sessions WHERE user_id = $1)`, id,
	); err != nil {
		return fmt.Errorf("cascade session links: %w", err)
	}

	// The rest of the profile stays until a restore clears it, but the photo is a
	// picture of a person, so it goes with the account.
	if _, err = tx.ExecContext(ctx,
		`DELETE FROM profile_photos WHERE user_id = $1`, id,
	); err != nil {
		return fmt.Errorf("cascade profile photo: %w", err)
	}
	if _, err = tx.ExecContext(ctx,
		`UPDATE profiles SET profile_photo_url = NULL, updated_at = $1 WHERE user_id = $2`,
		now, id,
	); err != nil {
		return fmt.Errorf("cascade profile photo url: %w", err)
	}

	// Reports hold the driver's own words and what their phone was doing.
	if _, err = tx.ExecContext(ctx,
		`DELETE FROM problem_reports WHERE user_id = $1`, id,
	); err != nil {
		return fmt.Errorf("cascade problem reports: %w", err)
	}

	// track_configs are accessed only through their parent tracks; since tracks are
	// soft-deleted above, their configs become unreachable once Task 8's GetWithConfigs
	// filter is applied. No direct cascade to track_configs is needed.

	return tx.Commit()
}
