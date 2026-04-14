package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"go.uber.org/zap"

	"perseus/internal/model"
)

// ProfileRepository describes persistence operations for user profiles.
type ProfileRepository interface {
	Create(ctx context.Context, params CreateProfileParams) (*model.Profile, error)
	GetByUserID(ctx context.Context, userID uuid.UUID) (*model.Profile, error)
	Update(ctx context.Context, userID uuid.UUID, params UpdateProfileParams) (*model.Profile, error)
	UpdatePhoto(ctx context.Context, userID uuid.UUID, photoURL string) (*model.Profile, error)
}

// CreateProfileParams holds all fields for inserting a new profile row.
type CreateProfileParams struct {
	UserID    uuid.UUID
	FirstName string
	LastName  string
	Username  string
	Birthday  *sql.NullTime
	Gender    *sql.NullString
	HeightCM  *sql.NullFloat64
	WeightKG  *sql.NullFloat64
}

// UpdateProfileParams holds optional fields for a partial profile update.
type UpdateProfileParams struct {
	FirstName *string
	LastName  *string
	Username  *string
	Birthday  *sql.NullTime
	Gender    *sql.NullString
	HeightCM  *sql.NullFloat64
	WeightKG  *sql.NullFloat64
}

const profileColumns = `
	id, user_id, first_name, last_name, username,
	birthday, gender, height_cm, weight_kg, profile_photo_url,
	created_at, updated_at`

type profileRepository struct {
	db  *sqlx.DB
	log *zap.Logger
}

// NewProfileRepository constructs a ProfileRepository backed by sqlx.
func NewProfileRepository(db *sqlx.DB, log *zap.Logger) ProfileRepository {
	return &profileRepository{db: db, log: log}
}

// Create inserts a new profile row and returns the created profile.
func (r *profileRepository) Create(ctx context.Context, params CreateProfileParams) (*model.Profile, error) {
	query := fmt.Sprintf(`
		INSERT INTO profiles (user_id, first_name, last_name, username, birthday, gender, height_cm, weight_kg)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		RETURNING %s`, profileColumns)

	var p model.Profile
	if err := r.db.QueryRowxContext(ctx, query,
		params.UserID,
		params.FirstName,
		params.LastName,
		params.Username,
		nullableTimeValue(params.Birthday),
		nullableStringValue(params.Gender),
		nullableFloatValue(params.HeightCM),
		nullableFloatValue(params.WeightKG),
	).StructScan(&p); err != nil {
		if code := pgErrCode(err); code == "23505" {
			r.log.Warn("profile conflict", zap.String("user_id", params.UserID.String()))
			return nil, model.ErrConflict
		}
		r.log.Error("failed to create profile", zap.String("user_id", params.UserID.String()), zap.Error(err))
		return nil, err
	}

	r.log.Debug("profile created", zap.String("user_id", params.UserID.String()))
	return &p, nil
}

// GetByUserID retrieves a profile by user ID. Returns ErrNotFound if the user or profile does not exist,
// or if the user has been soft-deleted.
func (r *profileRepository) GetByUserID(ctx context.Context, userID uuid.UUID) (*model.Profile, error) {
	const query = `
		SELECT p.id, p.user_id, p.first_name, p.last_name, p.username,
		       p.birthday, p.gender, p.height_cm, p.weight_kg, p.profile_photo_url,
		       p.created_at, p.updated_at
		FROM profiles p
		JOIN users u ON u.id = p.user_id
		WHERE p.user_id = $1 AND u.deleted = false`

	var p model.Profile
	if err := r.db.QueryRowxContext(ctx, query, userID).StructScan(&p); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, model.ErrNotFound
		}
		r.log.Error("failed to get profile", zap.String("user_id", userID.String()), zap.Error(err))
		return nil, err
	}

	return &p, nil
}

// Update applies a partial update to the profile identified by userID.
// If no fields are provided, returns the current profile without touching the DB.
func (r *profileRepository) Update(ctx context.Context, userID uuid.UUID, params UpdateProfileParams) (*model.Profile, error) {
	setClauses := make([]string, 0)
	args := make([]interface{}, 0)
	idx := 1

	if params.FirstName != nil {
		setClauses = append(setClauses, fmt.Sprintf("first_name = $%d", idx))
		args = append(args, *params.FirstName)
		idx++
	}
	if params.LastName != nil {
		setClauses = append(setClauses, fmt.Sprintf("last_name = $%d", idx))
		args = append(args, *params.LastName)
		idx++
	}
	if params.Username != nil {
		setClauses = append(setClauses, fmt.Sprintf("username = $%d", idx))
		args = append(args, *params.Username)
		idx++
	}
	if params.Birthday != nil {
		setClauses = append(setClauses, fmt.Sprintf("birthday = $%d", idx))
		args = append(args, nullableTimeValue(params.Birthday))
		idx++
	}
	if params.Gender != nil {
		setClauses = append(setClauses, fmt.Sprintf("gender = $%d", idx))
		args = append(args, nullableStringValue(params.Gender))
		idx++
	}
	if params.HeightCM != nil {
		setClauses = append(setClauses, fmt.Sprintf("height_cm = $%d", idx))
		args = append(args, nullableFloatValue(params.HeightCM))
		idx++
	}
	if params.WeightKG != nil {
		setClauses = append(setClauses, fmt.Sprintf("weight_kg = $%d", idx))
		args = append(args, nullableFloatValue(params.WeightKG))
		idx++
	}

	if len(setClauses) == 0 {
		return r.GetByUserID(ctx, userID)
	}

	setClauses = append(setClauses, "updated_at = NOW()")
	query := fmt.Sprintf(`
		UPDATE profiles SET %s WHERE user_id = $%d
		RETURNING %s`,
		strings.Join(setClauses, ", "), idx, profileColumns)

	args = append(args, userID)

	var p model.Profile
	if err := r.db.QueryRowxContext(ctx, query, args...).StructScan(&p); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, model.ErrNotFound
		}
		if code := pgErrCode(err); code == "23505" {
			return nil, model.ErrConflict
		}
		r.log.Error("failed to update profile", zap.String("user_id", userID.String()), zap.Error(err))
		return nil, err
	}

	r.log.Debug("profile updated", zap.String("user_id", userID.String()))
	return &p, nil
}

// UpdatePhoto sets the profile_photo_url for the given user's profile.
func (r *profileRepository) UpdatePhoto(ctx context.Context, userID uuid.UUID, photoURL string) (*model.Profile, error) {
	query := fmt.Sprintf(`
		UPDATE profiles SET profile_photo_url = $1, updated_at = NOW()
		WHERE user_id = $2
		RETURNING %s`, profileColumns)

	var p model.Profile
	if err := r.db.QueryRowxContext(ctx, query, photoURL, userID).StructScan(&p); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, model.ErrNotFound
		}
		r.log.Error("failed to update profile photo", zap.String("user_id", userID.String()), zap.Error(err))
		return nil, err
	}

	r.log.Debug("profile photo updated", zap.String("user_id", userID.String()))
	return &p, nil
}
