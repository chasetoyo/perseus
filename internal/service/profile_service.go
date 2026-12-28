package service

import (
	"context"
	"errors"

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
