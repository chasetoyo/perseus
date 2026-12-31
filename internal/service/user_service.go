package service

import (
	"context"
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
	EnsureUser(ctx context.Context, firebaseUID string, signedInAt time.Time) (*model.User, error)
	GetUserByFirebaseID(ctx context.Context, firebaseUID string) (*model.User, error)
	DeleteUser(ctx context.Context, id uuid.UUID) error
}

type userService struct {
	repo     repository.UserRepository
	identity IdentityProvider
	log      *zap.Logger
}

// NewUserService constructs a new UserService.
func NewUserService(repo repository.UserRepository, identity IdentityProvider, log *zap.Logger) UserService {
	return &userService{repo: repo, identity: identity, log: log}
}

// CreateUser creates a new user identity record. The endpoint is admin-only;
// validation of firebase_auth_id against the caller's token is not performed here.
// If a soft-deleted record exists for the Firebase UID (user previously deleted their
// account and re-registered), it is restored with a clean profile instead of 409ing.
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

	// Check for a soft-deleted row — user deleted their account and is re-registering.
	deleted, err := s.repo.GetDeletedByFirebaseID(ctx, input.FirebaseAuthID)
	if err == nil {
		restored, err := s.repo.Restore(ctx, deleted.ID)
		if err != nil {
			s.log.Error("failed to restore deleted user", zap.String("firebase_uid", input.FirebaseAuthID), zap.Error(err))
			return nil, err
		}
		s.log.Info("user restored", zap.String("user_id", restored.ID.String()), zap.String("firebase_uid", input.FirebaseAuthID))
		return restored, nil
	}
	if !errors.Is(err, model.ErrNotFound) {
		s.log.Error("failed to check deleted user", zap.String("firebase_uid", input.FirebaseAuthID), zap.Error(err))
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

// EnsureUser returns the account for a verified Firebase UID, creating it on
// first sight. A deleted account comes back, without its data, only for a
// sign-in made after the deletion: a token issued before it stays valid for up
// to an hour and must not undo the delete.
func (s *userService) EnsureUser(ctx context.Context, firebaseUID string, signedInAt time.Time) (*model.User, error) {
	if firebaseUID == "" {
		return nil, model.ErrBadRequest
	}

	user, err := s.repo.GetByFirebaseID(ctx, firebaseUID)
	if !errors.Is(err, model.ErrNotFound) {
		return user, err
	}

	deleted, err := s.repo.GetDeletedByFirebaseID(ctx, firebaseUID)
	switch {
	case err == nil:
		if deleted.DeletedAt == nil || !signedInAt.After(*deleted.DeletedAt) {
			return nil, model.ErrNotFound
		}
		user, err = s.repo.Restore(ctx, deleted.ID)
	case errors.Is(err, model.ErrNotFound):
		user, err = s.repo.Create(ctx, repository.CreateUserParams{FirebaseAuthID: firebaseUID})
	default:
		return nil, err
	}

	// A concurrent request created or restored the row first.
	if errors.Is(err, model.ErrConflict) || errors.Is(err, model.ErrNotFound) {
		return s.repo.GetByFirebaseID(ctx, firebaseUID)
	}
	return user, err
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

// DeleteUser removes the user's sign-in and marks the user, their sessions and
// their tracks as deleted. ErasureService removes the rows later.
//
// The sign-in goes last and its failure isn't the caller's: the account is gone
// for them either way, they could no longer ask again, and ErasureService tries
// it once more before it erases the row.
func (s *userService) DeleteUser(ctx context.Context, id uuid.UUID) error {
	user, err := s.repo.GetByID(ctx, id)
	if err != nil {
		return err
	}
	if err := s.repo.SoftDelete(ctx, id); err != nil {
		if !errors.Is(err, model.ErrNotFound) {
			s.log.Error("failed to delete user", zap.String("user_id", id.String()), zap.Error(err))
		}
		return err
	}
	if err := deleteIdentity(ctx, s.identity, user.FirebaseAuthID); err != nil {
		s.log.Error("deleted a user but not their sign-in", zap.String("user_id", id.String()), zap.Error(err))
	}
	s.log.Info("user soft-deleted", zap.String("user_id", id.String()))
	return nil
}
