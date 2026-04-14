package service

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap"

	"perseus/internal/model"
	"perseus/internal/repository"
)

// ProfileService defines business logic for user profiles.
type ProfileService interface {
	CreateProfile(ctx context.Context, userID uuid.UUID, input model.CreateProfileInput) (*model.Profile, error)
	GetProfile(ctx context.Context, userID uuid.UUID) (*model.Profile, error)
	UpdateProfile(ctx context.Context, userID uuid.UUID, input model.UpdateProfileInput) (*model.Profile, error)
	UpdateProfilePhoto(ctx context.Context, userID uuid.UUID, photoURL string) (*model.Profile, error)
}

type profileService struct {
	repo repository.ProfileRepository
	log  *zap.Logger
}

// NewProfileService constructs a new ProfileService.
func NewProfileService(repo repository.ProfileRepository, log *zap.Logger) ProfileService {
	return &profileService{repo: repo, log: log}
}

// CreateProfile validates the input and creates a profile for the given user.
func (s *profileService) CreateProfile(ctx context.Context, userID uuid.UUID, input model.CreateProfileInput) (*model.Profile, error) {
	params := repository.CreateProfileParams{
		UserID:    userID,
		FirstName: input.FirstName,
		LastName:  input.LastName,
		Username:  input.Username,
		Birthday:  parseBirthday(input.Birthday),
		Gender:    parseNullableString(input.Gender),
		HeightCM:  parseNullableFloat(input.HeightCM),
		WeightKG:  parseNullableFloat(input.WeightKG),
	}

	profile, err := s.repo.Create(ctx, params)
	if err != nil {
		if !errors.Is(err, model.ErrConflict) {
			s.log.Error("failed to create profile", zap.String("user_id", userID.String()), zap.Error(err))
		}
		return nil, err
	}

	s.log.Info("profile created", zap.String("user_id", userID.String()))
	return profile, nil
}

// GetProfile retrieves the profile for the given user.
func (s *profileService) GetProfile(ctx context.Context, userID uuid.UUID) (*model.Profile, error) {
	profile, err := s.repo.GetByUserID(ctx, userID)
	if err != nil {
		if !errors.Is(err, model.ErrNotFound) {
			s.log.Error("failed to get profile", zap.String("user_id", userID.String()), zap.Error(err))
		}
		return nil, err
	}
	return profile, nil
}

// UpdateProfile applies a partial update to the given user's profile.
func (s *profileService) UpdateProfile(ctx context.Context, userID uuid.UUID, input model.UpdateProfileInput) (*model.Profile, error) {
	params := repository.UpdateProfileParams{
		FirstName: input.FirstName,
		LastName:  input.LastName,
		Username:  input.Username,
		Birthday:  parseBirthdayPtr(input.Birthday),
		Gender:    parseNullableString(input.Gender),
		HeightCM:  parseNullableFloat(input.HeightCM),
		WeightKG:  parseNullableFloat(input.WeightKG),
	}

	profile, err := s.repo.Update(ctx, userID, params)
	if err != nil {
		if !errors.Is(err, model.ErrNotFound) && !errors.Is(err, model.ErrConflict) {
			s.log.Error("failed to update profile", zap.String("user_id", userID.String()), zap.Error(err))
		}
		return nil, err
	}

	s.log.Info("profile updated", zap.String("user_id", userID.String()))
	return profile, nil
}

// UpdateProfilePhoto sets the profile photo URL for the given user.
func (s *profileService) UpdateProfilePhoto(ctx context.Context, userID uuid.UUID, photoURL string) (*model.Profile, error) {
	profile, err := s.repo.UpdatePhoto(ctx, userID, photoURL)
	if err != nil {
		if !errors.Is(err, model.ErrNotFound) {
			s.log.Error("failed to update profile photo", zap.String("user_id", userID.String()), zap.Error(err))
		}
		return nil, err
	}

	s.log.Info("profile photo updated", zap.String("user_id", userID.String()))
	return profile, nil
}

// parseBirthday converts a *string birthday in "2006-01-02" format to *sql.NullTime.
// Returns a valid NullTime if parsing succeeds, or an invalid NullTime if the value is empty.
// Returns nil if the input is nil.
func parseBirthday(value *string) *sql.NullTime {
	if value == nil {
		return &sql.NullTime{Valid: false}
	}
	t, err := time.Parse("2006-01-02", *value)
	if err != nil {
		return &sql.NullTime{Valid: false}
	}
	return &sql.NullTime{Time: t, Valid: true}
}

// parseBirthdayPtr handles the *string → *sql.NullTime conversion for UpdateProfileInput
// where nil means "don't update this field" (distinct from the create case).
func parseBirthdayPtr(value *string) *sql.NullTime {
	if value == nil {
		return nil
	}
	return parseBirthday(value)
}

// parseNullableString converts a *string to *sql.NullString for optional string fields.
func parseNullableString(value *string) *sql.NullString {
	if value == nil {
		return nil
	}
	return &sql.NullString{String: *value, Valid: true}
}

// parseNullableFloat converts a *float64 to *sql.NullFloat64 for optional numeric fields.
func parseNullableFloat(value *float64) *sql.NullFloat64 {
	if value == nil {
		return nil
	}
	return &sql.NullFloat64{Float64: *value, Valid: true}
}
