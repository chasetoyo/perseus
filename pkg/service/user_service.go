package service

import (
	"context"
	"database/sql"
	"time"

	"go.uber.org/zap"

	"track-manager-service/pkg/model"
	"track-manager-service/pkg/repository"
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
		s.log.Warn("firebase uid mismatch during user creation")
		return nil, model.ErrBadRequest
	}

	existing, err := s.repo.GetByFirebaseID(ctx, firebaseUID)
	if err == nil {
		s.log.Warn("user already exists", zap.String("firebase_uid", firebaseUID))
		return existing, model.ErrConflict
	}
	if err != model.ErrNotFound {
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
		return nil, err
	}

	return user, nil
}

func (s *userService) GetUserByFirebaseID(ctx context.Context, firebaseUID string) (*model.User, error) {
	if firebaseUID == "" {
		return nil, model.ErrBadRequest
	}
	return s.repo.GetByFirebaseID(ctx, firebaseUID)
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
