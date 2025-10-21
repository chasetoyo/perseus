package repository

import (
	"context"
	"database/sql"

	"github.com/jmoiron/sqlx"
	"github.com/lib/pq"
	"go.uber.org/zap"

	"track-manager-service/pkg/model"
)

// UserRepository describes persistence operations for users.
type UserRepository interface {
	Create(ctx context.Context, params CreateUserParams) (*model.User, error)
	GetByFirebaseID(ctx context.Context, firebaseID string) (*model.User, error)
}

// CreateUserParams captures the inputs required to create a user record.
type CreateUserParams struct {
	FirebaseAuthID string
	FirstName      string
	LastName       string
	Birthday       *sql.NullTime
	Gender         *sql.NullString
	HeightCM       *sql.NullFloat64
	WeightKG       *sql.NullFloat64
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
	query := `
		INSERT INTO users (
			firebase_auth_id, first_name, last_name, birthday, gender, height_cm, weight_kg
		) VALUES (
			$1, $2, $3, $4, $5, $6, $7
		) RETURNING id, firebase_auth_id, first_name, last_name, birthday, gender, height_cm, weight_kg, created_at, updated_at
	`

	var user model.User
	if err := r.db.QueryRowxContext(
		ctx,
		query,
		params.FirebaseAuthID,
		params.FirstName,
		params.LastName,
		nullableTimeValue(params.Birthday),
		nullableStringValue(params.Gender),
		nullableFloatValue(params.HeightCM),
		nullableFloatValue(params.WeightKG),
	).StructScan(&user); err != nil {
		if pqErr, ok := err.(*pq.Error); ok && pqErr.Code == "23505" {
			r.log.Warn("conflict creating user", zap.Error(err))
			return nil, model.ErrConflict
		}

		r.log.Error("failed creating user", zap.Error(err))
		return nil, err
	}

	return &user, nil
}

func (r *userRepository) GetByFirebaseID(ctx context.Context, firebaseID string) (*model.User, error) {
	const query = `
		SELECT id, firebase_auth_id, first_name, last_name, birthday, gender, height_cm, weight_kg, created_at, updated_at
		FROM users
		WHERE firebase_auth_id = $1
	`

	var user model.User
	if err := r.db.GetContext(ctx, &user, query, firebaseID); err != nil {
		if err == sql.ErrNoRows {
			return nil, model.ErrNotFound
		}

		r.log.Error("failed retrieving user", zap.Error(err))
		return nil, err
	}

	return &user, nil
}

func nullableTimeValue(val *sql.NullTime) interface{} {
	if val == nil || !val.Valid {
		return nil
	}
	return val.Time
}

func nullableStringValue(val *sql.NullString) interface{} {
	if val == nil || !val.Valid {
		return nil
	}
	return val.String
}

func nullableFloatValue(val *sql.NullFloat64) interface{} {
	if val == nil || !val.Valid {
		return nil
	}
	return val.Float64
}
