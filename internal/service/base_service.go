package service

import (
	_ "context" // Used by services that embed this base service
	"errors"
	"perseus/internal/repository"
	"perseus/pkg/logger"
)

var (
	ErrNotFound      = errors.New("resource not found")
	ErrInvalidInput  = errors.New("invalid input")
	ErrAlreadyExists = errors.New("resource already exists")
	ErrUnauthorized  = errors.New("unauthorized")
	ErrForbidden     = errors.New("forbidden")
)

type BaseService struct {
	repo   repository.Repository
	logger *logger.Logger
}

func NewBaseService(repo repository.Repository, log *logger.Logger) *BaseService {
	return &BaseService{
		repo:   repo,
		logger: log,
	}
}

// handleError handles service-level errors
func (s *BaseService) handleError(err error, operation string) error {
	switch {
	case errors.Is(err, repository.ErrNotFound):
		return ErrNotFound
	case errors.Is(err, repository.ErrDuplicate):
		return ErrAlreadyExists
	case errors.Is(err, repository.ErrInvalidUUID):
		return ErrInvalidInput
	case errors.Is(err, repository.ErrForeignKeyViolation):
		return ErrInvalidInput
	default:
		s.logger.WithError(err).Errorf("Service %s error", operation)
		return err
	}
}
