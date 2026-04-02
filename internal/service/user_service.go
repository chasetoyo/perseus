package service

import (
	"context"
	"strings"

	"github.com/google/uuid"
	"perseus/internal/models"
	"perseus/internal/repository"
	"perseus/pkg/logger"
)

type UserService struct {
	*BaseService
}

func NewUserService(repo repository.Repository, log *logger.Logger) *UserService {
	return &UserService{
		BaseService: NewBaseService(repo, log),
	}
}

// CreateUser creates a new user
func (s *UserService) CreateUser(ctx context.Context, user *models.User) error {
	// Validate input
	if user.Email == "" || user.Username == "" {
		return ErrInvalidInput
	}

	// Normalize email
	user.Email = strings.ToLower(strings.TrimSpace(user.Email))

	// Set default role if not provided
	if user.Role == "" {
		user.Role = models.RoleUser
	}

	// Create the user in the repository
	err := s.repo.CreateUser(ctx, user)
	return s.handleError(err, "create user")
}

// GetUserByID retrieves a user by their ID
func (s *UserService) GetUserByID(ctx context.Context, id string) (*models.User, error) {
	user, err := s.repo.GetUserByID(ctx, id)
	if err != nil {
		return nil, s.handleError(err, "get user by ID")
	}

	// In a real application, you might want to add authorization checks here
	// to ensure the requesting user has permission to view this user's data

	return user, nil
}

// UpsertByFirebaseUID finds or creates a user for the given Firebase UID, updating last_login_at each time.
func (s *UserService) UpsertByFirebaseUID(ctx context.Context, firebaseUID, email string) (*models.User, error) {
	if firebaseUID == "" || email == "" {
		return nil, ErrInvalidInput
	}

	user, err := s.repo.UpsertByFirebaseUID(ctx, firebaseUID, email)
	if err != nil {
		return nil, s.handleError(err, "upsert by firebase uid")
	}

	return user, nil
}

// GetUserByEmail retrieves a user by their email
func (s *UserService) GetUserByEmail(ctx context.Context, email string) (*models.User, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	if email == "" {
		return nil, ErrInvalidInput
	}

	user, err := s.repo.GetUserByEmail(ctx, email)
	if err != nil {
		return nil, s.handleError(err, "get user by email")
	}

	return user, nil
}

// UpdateUser updates an existing user
func (s *UserService) UpdateUser(ctx context.Context, user *models.User) error {
	if user.ID == uuid.Nil {
		return ErrInvalidInput
	}

	// In a real application, you would add authorization checks here
	// to ensure the requesting user has permission to update this user

	err := s.repo.UpdateUser(ctx, user)
	return s.handleError(err, "update user")
}

// DeleteUser deletes a user by their ID
func (s *UserService) DeleteUser(ctx context.Context, id string) error {
	if id == "" {
		return ErrInvalidInput
	}

	// In a real application, you would add authorization checks here

	err := s.repo.DeleteUser(ctx, id)
	return s.handleError(err, "delete user")
}

// ListUsers retrieves a paginated list of users
func (s *UserService) ListUsers(ctx context.Context, page, limit int) ([]*models.User, error) {
	// In a real application, you would add authorization checks here
	// to ensure the requesting user has permission to list users

	users, err := s.repo.ListUsers(ctx, page, limit)
	if err != nil {
		return nil, s.handleError(err, "list users")
	}

	return users, nil
}

// CreateOrUpdateProfile creates or updates a user profile
func (s *UserService) CreateOrUpdateProfile(ctx context.Context, profile *models.Profile) error {
	if profile.UserID == uuid.Nil {
		return ErrInvalidInput
	}

	// In a real application, you would add authorization checks here
	// to ensure the requesting user has permission to update this profile

	err := s.repo.CreateOrUpdateProfile(ctx, profile)
	return s.handleError(err, "create or update profile")
}

// GetProfileByUserID retrieves a profile by user ID
func (s *UserService) GetProfileByUserID(ctx context.Context, userID string) (*models.Profile, error) {
	if userID == "" {
		return nil, ErrInvalidInput
	}

	// In a real application, you would add authorization checks here

	profile, err := s.repo.GetProfileByUserID(ctx, userID)
	if err != nil {
		return nil, s.handleError(err, "get profile by user ID")
	}

	return profile, nil
}
