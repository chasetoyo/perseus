package service

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"go.uber.org/zap"

	"perseus/internal/model"
	"perseus/internal/photo"
	"perseus/internal/repository"
)

// ProfileService defines business logic for user profiles.
type ProfileService interface {
	CreateProfile(ctx context.Context, userID uuid.UUID, input model.CreateProfileInput) (*model.Profile, error)
	GetProfile(ctx context.Context, userID uuid.UUID) (*model.Profile, error)
	UpdateProfile(ctx context.Context, userID uuid.UUID, input model.UpdateProfileInput) (*model.Profile, error)
	SavePhoto(ctx context.Context, userID uuid.UUID, upload []byte) (*model.Profile, error)
	GetPhoto(ctx context.Context, userID uuid.UUID) ([]byte, error)
	DeletePhoto(ctx context.Context, userID uuid.UUID) (*model.Profile, error)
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
		FirstName:  input.FirstName,
		LastName:   input.LastName,
		Username:   input.Username,
		Visibility: input.Visibility,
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

// SavePhoto stores an uploaded JPEG or PNG as the user's photo.
//
// The URL is a path, not a full address: the server does not know which host
// its clients reach it by, and locally that differs per device. Its v changes
// with the picture.
func (s *profileService) SavePhoto(ctx context.Context, userID uuid.UUID, upload []byte) (*model.Profile, error) {
	jpeg, err := photo.Normalize(upload)
	if err != nil {
		return nil, err
	}
	url := fmt.Sprintf("/api/v1/profiles/%s/photo?v=%x", userID, sha256.Sum256(jpeg))
	return s.repo.SavePhoto(ctx, userID, jpeg, url)
}

// GetPhoto returns the user's photo as a JPEG.
func (s *profileService) GetPhoto(ctx context.Context, userID uuid.UUID) ([]byte, error) {
	return s.repo.GetPhoto(ctx, userID)
}

// DeletePhoto removes the user's photo.
func (s *profileService) DeletePhoto(ctx context.Context, userID uuid.UUID) (*model.Profile, error) {
	return s.repo.DeletePhoto(ctx, userID)
}
