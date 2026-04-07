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

// UserService defines business logic for user management.
type UserService interface {
	CreateUser(ctx context.Context, input model.CreateUserInput) (*model.User, error)
	GetUserByFirebaseID(ctx context.Context, firebaseUID string) (*model.User, error)
	DeleteUser(ctx context.Context, id uuid.UUID) error
}

type userService struct {
	repo repository.UserRepository
	log  *zap.Logger
}

// NewUserService constructs a new UserService.
func NewUserService(repo repository.UserRepository, log *zap.Logger) UserService {
	return &userService{repo: repo, log: log}
}

// CreateUser creates a new user identity record. The endpoint is admin-only;
// validation of firebase_auth_id against the caller's token is not performed here.
func (s *userService) CreateUser(ctx context.Context, input model.CreateUserInput) (*model.User, error) {
	if input.FirebaseAuthID == "" {
		return nil, model.ErrBadRequest
	}

	existing, err := s.repo.GetByFirebaseID(ctx, input.FirebaseAuthID)
	if err == nil {
		s.log.Warn("user already exists", zap.String("firebase_uid", input.FirebaseAuthID))
		return existing, model.ErrConflict
	}
	if !errors.Is(err, model.ErrNotFound) {
		s.log.Error("failed to check existing user", zap.String("firebase_uid", input.FirebaseAuthID), zap.Error(err))
		return nil, err
	}

	user, err := s.repo.Create(ctx, repository.CreateUserParams{
		FirebaseAuthID: input.FirebaseAuthID,
	})
	if err != nil {
		s.log.Error("failed to create user", zap.String("firebase_uid", input.FirebaseAuthID), zap.Error(err))
		return nil, err
	}

	s.log.Info("user created", zap.String("user_id", user.ID.String()), zap.String("firebase_uid", input.FirebaseAuthID))
	return user, nil
}

// GetUserByFirebaseID retrieves a non-deleted user by their Firebase UID.
func (s *userService) GetUserByFirebaseID(ctx context.Context, firebaseUID string) (*model.User, error) {
	if firebaseUID == "" {
		return nil, model.ErrBadRequest
	}

	user, err := s.repo.GetByFirebaseID(ctx, firebaseUID)
	if err != nil {
		if !errors.Is(err, model.ErrNotFound) {
			s.log.Error("failed to get user by firebase id", zap.String("firebase_uid", firebaseUID), zap.Error(err))
		}
		return nil, err
	}

	s.log.Debug("user retrieved", zap.String("user_id", user.ID.String()), zap.String("firebase_uid", firebaseUID))
	return user, nil
}

// DeleteUser soft-deletes a user and cascades to their sessions and tracks.
func (s *userService) DeleteUser(ctx context.Context, id uuid.UUID) error {
	if err := s.repo.SoftDelete(ctx, id); err != nil {
		s.log.Error("failed to delete user", zap.String("user_id", id.String()), zap.Error(err))
		return err
	}
	s.log.Info("user soft-deleted", zap.String("user_id", id.String()))
	return nil
}

func parseBirthday(value *string) *sql.NullTime {
	if value == nil || *value == "" {
		return nil
	}

	t, err := time.Parse("2006-01-02", *value)
	if err != nil {
		return nil
	}

	return &sql.NullTime{Time: t, Valid: true}
}

func parseNullableString(value *string) *sql.NullString {
	if value == nil || *value == "" {
		return nil
	}
	return &sql.NullString{String: *value, Valid: true}
}

func parseNullableFloat(value *float64) *sql.NullFloat64 {
	if value == nil {
		return nil
	}
	return &sql.NullFloat64{Float64: *value, Valid: true}
}
