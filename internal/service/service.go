package service

import (
	"context"
	"perseus/internal/models"
	"perseus/pkg/auth"
)

// Service defines the interface for business logic operations
type Service interface {
	// User operations
	CreateUser(ctx context.Context, user *models.User) error
	GetUserByID(ctx context.Context, id string) (*models.User, error)
	GetUserByEmail(ctx context.Context, email string) (*models.User, error)
	UpdateUser(ctx context.Context, user *models.User) error
	DeleteUser(ctx context.Context, id string) error
	ListUsers(ctx context.Context, page, limit int) ([]*models.User, error)

	// Auth operations
	Authenticate(ctx context.Context, email, password string) (*models.User, error)
	GenerateToken(userID, role string) (string, error)
	ValidateToken(tokenString string) (*auth.Claims, error)

	// Profile operations
	CreateOrUpdateProfile(ctx context.Context, profile *models.Profile) error
	GetProfileByUserID(ctx context.Context, userID string) (*models.Profile, error)

	// Car operations
	CreateCar(ctx context.Context, car *models.Car) error
	GetCarByID(ctx context.Context, id string) (*models.Car, error)
	GetCarsByUserID(ctx context.Context, userID string) ([]*models.Car, error)
	UpdateCar(ctx context.Context, car *models.Car) error
	DeleteCar(ctx context.Context, id string) error

	// Track operations
	CreateTrack(ctx context.Context, track *models.Track) error
	GetTrackByID(ctx context.Context, id string) (*models.Track, error)
	ListTracks(ctx context.Context, page, limit int) ([]*models.Track, error)
	UpdateTrack(ctx context.Context, track *models.Track) error
	DeleteTrack(ctx context.Context, id string) error

	// Outline operations
	CreateOutline(ctx context.Context, outline *models.Outline) error
	GetOutlineByID(ctx context.Context, id string) (*models.Outline, error)
	GetOutlinesByTrackID(ctx context.Context, trackID string) ([]*models.Outline, error)
	UpdateOutline(ctx context.Context, outline *models.Outline) error
	DeleteOutline(ctx context.Context, id string) error
}
