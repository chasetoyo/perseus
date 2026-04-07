package repository

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/lib/pq"
	"go.uber.org/zap"

	"perseus/internal/model"
)

// UserRepository describes persistence operations for users.
type UserRepository interface {
	Create(ctx context.Context, params CreateUserParams) (*model.User, error)
	GetByFirebaseID(ctx context.Context, firebaseID string) (*model.User, error)
	GetByID(ctx context.Context, id uuid.UUID) (*model.User, error)
	SoftDelete(ctx context.Context, id uuid.UUID) error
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

func (r *userRepository) Create(ctx context.Context, params CreateUserParams) (*model.User, error) {
	const query = `
		INSERT INTO users (firebase_auth_id)
		VALUES ($1)
		RETURNING id, firebase_auth_id, deleted, deleted_at, created_at, updated_at
	`

	var user model.User
	if err := r.db.QueryRowxContext(ctx, query, params.FirebaseAuthID).StructScan(&user); err != nil {
		if pqErr, ok := err.(*pq.Error); ok && pqErr.Code == "23505" {
			r.log.Warn("conflict creating user", zap.String("firebase_auth_id", params.FirebaseAuthID))
			return nil, model.ErrConflict
		}
		r.log.Error("failed to create user", zap.String("firebase_auth_id", params.FirebaseAuthID), zap.Error(err))
		return nil, err
	}

	r.log.Debug("user created", zap.String("firebase_auth_id", params.FirebaseAuthID), zap.String("user_id", user.ID.String()))
	return &user, nil
}

func (r *userRepository) GetByFirebaseID(ctx context.Context, firebaseID string) (*model.User, error) {
	const query = `
		SELECT id, firebase_auth_id, deleted, deleted_at, created_at, updated_at
		FROM users
		WHERE firebase_auth_id = $1 AND deleted = false
	`

	var user model.User
	if err := r.db.GetContext(ctx, &user, query, firebaseID); err != nil {
		if err == sql.ErrNoRows {
			return nil, model.ErrNotFound
		}
		r.log.Error("failed to retrieve user by firebase id", zap.String("firebase_id", firebaseID), zap.Error(err))
		return nil, err
	}

	return &user, nil
}

func (r *userRepository) GetByID(ctx context.Context, id uuid.UUID) (*model.User, error) {
	const query = `
		SELECT id, firebase_auth_id, deleted, deleted_at, created_at, updated_at
		FROM users
		WHERE id = $1 AND deleted = false
	`

	var user model.User
	if err := r.db.GetContext(ctx, &user, query, id); err != nil {
		if err == sql.ErrNoRows {
			return nil, model.ErrNotFound
		}
		r.log.Error("failed to retrieve user by id", zap.String("user_id", id.String()), zap.Error(err))
		return nil, err
	}

	return &user, nil
}

func (r *userRepository) SoftDelete(ctx context.Context, id uuid.UUID) error {
	tx, err := r.db.BeginTxx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin transaction: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck

	now := time.Now()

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

	if _, err = tx.ExecContext(ctx,
		`UPDATE tracks SET deleted = true, deleted_at = $1, updated_at = $1 WHERE user_id = $2 AND deleted = false`,
		now, id,
	); err != nil {
		return fmt.Errorf("cascade tracks: %w", err)
	}

	return tx.Commit()
}
