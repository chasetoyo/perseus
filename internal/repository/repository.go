package repository

import (
	"context"
	"perseus/internal/models"
)

// Repository defines the interface for database operations
type Repository interface {
	// User operations
	CreateUser(ctx context.Context, user *models.User) error
	GetUserByID(ctx context.Context, id string) (*models.User, error)
	GetUserByEmail(ctx context.Context, email string) (*models.User, error)
	UpsertByFirebaseUID(ctx context.Context, firebaseUID, email string) (*models.User, error)
	UpdateUser(ctx context.Context, user *models.User) error
	DeleteUser(ctx context.Context, id string) error
	ListUsers(ctx context.Context, page, limit int) ([]*models.User, error)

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
	ListTracks(ctx context.Context, page, limit int) ([]*models.Track, int64, error)
	UpdateTrack(ctx context.Context, track *models.Track) error
	DeleteTrack(ctx context.Context, id string) error

	// Outline operations
	CreateOutline(ctx context.Context, outline *models.Outline) error
	GetOutlineByID(ctx context.Context, id string) (*models.Outline, error)
	GetOutlinesByTrackID(ctx context.Context, trackID string) ([]*models.Outline, error)
	UpdateOutline(ctx context.Context, outline *models.Outline) error
	DeleteOutline(ctx context.Context, id string) error
}
