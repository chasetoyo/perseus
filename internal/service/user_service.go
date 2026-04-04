package service

import (
	"context"
	"database/sql"
	"time"

	"go.uber.org/zap"

	"perseus/internal/model"
	"perseus/internal/repository"
)

// UserService defines business logic for user management.
type UserService interface {
	CreateUser(ctx context.Context, input model.CreateUserInput, firebaseUID string) (*model.User, error)
	GetUserByFirebaseID(ctx context.Context, firebaseUID string) (*model.User, error)
}

type userService struct {
	repo repository.UserRepository
	log  *zap.Logger
}

// NewUserService constructs a new UserService.
func NewUserService(repo repository.UserRepository, log *zap.Logger) UserService {
	return &userService{repo: repo, log: log}
}

func (s *userService) CreateUser(ctx context.Context, input model.CreateUserInput, firebaseUID string) (*model.User, error) {
	if firebaseUID == "" {
		return nil, model.ErrBadRequest
	}

	if input.FirebaseAuthID != firebaseUID {
		s.log.Warn("firebase uid mismatch during user creation",
			zap.String("token_uid", firebaseUID),
			zap.String("payload_uid", input.FirebaseAuthID),
		)
		return nil, model.ErrBadRequest
	}

	existing, err := s.repo.GetByFirebaseID(ctx, firebaseUID)
	if err == nil {
		s.log.Warn("user already exists", zap.String("firebase_uid", firebaseUID))
		return existing, model.ErrConflict
	}
	if err != model.ErrNotFound {
		s.log.Error("failed to check existing user", zap.String("firebase_uid", firebaseUID), zap.Error(err))
		return nil, err
	}

	params := repository.CreateUserParams{
		FirebaseAuthID: firebaseUID,
		FirstName:      input.FirstName,
		LastName:       input.LastName,
		Birthday:       parseBirthday(input.Birthday),
		Gender:         parseNullableString(input.Gender),
		HeightCM:       parseNullableFloat(input.HeightCM),
		WeightKG:       parseNullableFloat(input.WeightKG),
	}

	user, err := s.repo.Create(ctx, params)
	if err != nil {
		s.log.Error("failed to create user", zap.String("firebase_uid", firebaseUID), zap.Error(err))
		return nil, err
	}

	s.log.Info("user created", zap.String("user_id", user.ID.String()), zap.String("firebase_uid", firebaseUID))
	return user, nil
}

func (s *userService) GetUserByFirebaseID(ctx context.Context, firebaseUID string) (*model.User, error) {
	if firebaseUID == "" {
		return nil, model.ErrBadRequest
	}

	user, err := s.repo.GetByFirebaseID(ctx, firebaseUID)
	if err != nil {
		if err != model.ErrNotFound {
			s.log.Error("failed to get user by firebase id", zap.String("firebase_uid", firebaseUID), zap.Error(err))
		}
		return nil, err
	}

	s.log.Debug("user retrieved", zap.String("user_id", user.ID.String()), zap.String("firebase_uid", firebaseUID))
	return user, nil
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
