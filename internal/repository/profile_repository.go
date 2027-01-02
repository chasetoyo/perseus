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
	SavePhoto(ctx context.Context, userID uuid.UUID, photo []byte, photoURL string) (*model.Profile, error)
	GetPhoto(ctx context.Context, userID uuid.UUID) ([]byte, error)
	DeletePhoto(ctx context.Context, userID uuid.UUID) (*model.Profile, error)
}

// CreateProfileParams holds all fields for inserting a new profile row.
type CreateProfileParams struct {
	UserID    uuid.UUID
	FirstName string
	LastName  string
	Username  string
}

// UpdateProfileParams holds optional fields for a partial profile update.
type UpdateProfileParams struct {
	FirstName  *string
	LastName   *string
	Username   *string
	Visibility *string
}

const profileColumns = `
	id, user_id, first_name, last_name, username,
	profile_photo_url, visibility,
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
		INSERT INTO profiles (user_id, first_name, last_name, username)
		VALUES ($1, $2, $3, $4)
		RETURNING %s`, profileColumns)

	tx, err := r.db.BeginTxx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin transaction: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck
	if err := claimUsername(ctx, tx, params.UserID, params.Username); err != nil {
		return nil, err
	}

	var p model.Profile
	if err := tx.QueryRowxContext(ctx, query,
		params.UserID,
		params.FirstName,
		params.LastName,
		params.Username,
	).StructScan(&p); err != nil {
		if code := pgErrCode(err); code == "23505" {
			r.log.Warn("profile conflict", zap.String("user_id", params.UserID.String()))
			return nil, model.ErrConflict
		}
		r.log.Error("failed to create profile", zap.String("user_id", params.UserID.String()), zap.Error(err))
		return nil, err
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit profile: %w", err)
	}

	r.log.Debug("profile created", zap.String("user_id", params.UserID.String()))
	return &p, nil
}

// GetByUserID retrieves a profile by user ID. Returns ErrNotFound if the user or profile does not exist,
// or if the user has been soft-deleted.
func (r *profileRepository) GetByUserID(ctx context.Context, userID uuid.UUID) (*model.Profile, error) {
	const query = `
		SELECT p.id, p.user_id, p.first_name, p.last_name, p.username,
		       p.profile_photo_url, p.visibility,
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

	if params.Visibility != nil {
		setClauses = append(setClauses, fmt.Sprintf("visibility = $%d", idx))
		args = append(args, *params.Visibility)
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

	tx, err := r.db.BeginTxx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin transaction: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck

	if params.Username != nil {
		if err := claimUsername(ctx, tx, userID, *params.Username); err != nil {
			return nil, err
		}
	}

	var p model.Profile
	if err := tx.QueryRowxContext(ctx, query, args...).StructScan(&p); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, model.ErrNotFound
		}
		if code := pgErrCode(err); code == "23505" {
			return nil, model.ErrConflict
		}
		r.log.Error("failed to update profile", zap.String("user_id", userID.String()), zap.Error(err))
		return nil, err
	}

	// Following a public profile needs no approval, so nobody is left waiting
	// for one.
	if params.Visibility != nil && *params.Visibility == model.ProfilePublic {
		if _, err := tx.ExecContext(ctx,
			`UPDATE follows SET status = 'accepted' WHERE followee_id = $1 AND status = 'pending'`,
			userID); err != nil {
			return nil, fmt.Errorf("accept waiting follow requests: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit profile: %w", err)
	}

	r.log.Debug("profile updated", zap.String("user_id", userID.String()))
	return &p, nil
}

// claimUsername refuses a username another driver has in any mix of upper and
// lower case: drivers find each other by it, so "Chase" and "chase" have to be
// one person. The lock, held to the end of the transaction, puts two drivers
// asking for the same name at once in order. A driver keeps the name they have,
// even where two from before this rule differ only in case.
func claimUsername(ctx context.Context, tx *sqlx.Tx, userID uuid.UUID, username string) error {
	if _, err := tx.ExecContext(ctx,
		`SELECT pg_advisory_xact_lock(hashtextextended('username:' || lower($1), 0))`, username); err != nil {
		return fmt.Errorf("lock username: %w", err)
	}
	var taken bool
	if err := tx.GetContext(ctx, &taken, `
		SELECT EXISTS (SELECT 1 FROM profiles WHERE lower(username) = lower($1) AND user_id <> $2)
		   AND NOT EXISTS (SELECT 1 FROM profiles WHERE username = $1 AND user_id = $2)`,
		username, userID); err != nil {
		return fmt.Errorf("check username: %w", err)
	}
	if taken {
		return model.ErrConflict
	}
	return nil
}

// SavePhoto stores the photo and the URL that serves it, replacing any earlier
// one. Returns ErrNotFound if the user has no profile.
func (r *profileRepository) SavePhoto(ctx context.Context, userID uuid.UUID, photo []byte, photoURL string) (*model.Profile, error) {
	return r.changePhoto(ctx, userID, &photoURL, `
		INSERT INTO profile_photos (user_id, data) VALUES ($1, $2)
		ON CONFLICT (user_id) DO UPDATE SET data = EXCLUDED.data, updated_at = NOW()`,
		userID, photo)
}

// DeletePhoto removes the photo. Deleting when there is none is not an error.
func (r *profileRepository) DeletePhoto(ctx context.Context, userID uuid.UUID) (*model.Profile, error) {
	return r.changePhoto(ctx, userID, nil,
		`DELETE FROM profile_photos WHERE user_id = $1`, userID)
}

// changePhoto points the profile at photoURL and runs change, together: a URL
// with no photo behind it would leave clients with a broken picture.
func (r *profileRepository) changePhoto(ctx context.Context, userID uuid.UUID, photoURL *string, change string, args ...any) (*model.Profile, error) {
	tx, err := r.db.BeginTxx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin transaction: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck

	// First, so the row lock puts two changes to one driver's photo in order.
	var p model.Profile
	if err := tx.QueryRowxContext(ctx, fmt.Sprintf(`
		UPDATE profiles SET profile_photo_url = $1, updated_at = NOW()
		WHERE user_id = $2
		RETURNING %s`, profileColumns), photoURL, userID).StructScan(&p); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, model.ErrNotFound
		}
		return nil, fmt.Errorf("update photo url: %w", err)
	}
	if _, err := tx.ExecContext(ctx, change, args...); err != nil {
		return nil, fmt.Errorf("change photo: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit photo: %w", err)
	}
	return &p, nil
}

// GetPhoto returns the stored JPEG, or ErrNotFound if there is none or the user
// has been soft-deleted.
func (r *profileRepository) GetPhoto(ctx context.Context, userID uuid.UUID) ([]byte, error) {
	var photo []byte
	err := r.db.QueryRowxContext(ctx, `
		SELECT pp.data
		FROM profile_photos pp
		JOIN users u ON u.id = pp.user_id
		WHERE pp.user_id = $1 AND u.deleted = false`, userID).Scan(&photo)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, model.ErrNotFound
	}
	return photo, err
}
