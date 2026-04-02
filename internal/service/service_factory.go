package service

import (
	"perseus/internal/config"
	postgresRepo "perseus/internal/repository/postgres"
	"perseus/pkg/logger"
)

// ServiceContainer contains all the service interfaces
type ServiceContainer struct {
	*BaseService
	*UserService
	*CarService
	*TrackService
}

// NewService creates a new service instance with all dependencies
func NewService(cfg *config.Config, log *logger.Logger) (*ServiceContainer, error) {
	repo, err := postgresRepo.NewPostgresRepository(cfg, log)
	if err != nil {
		return nil, err
	}

	baseSvc := NewBaseService(repo, log)

	return &ServiceContainer{
		BaseService:  baseSvc,
		UserService:  &UserService{baseSvc},
		CarService:   &CarService{baseSvc},
		TrackService: &TrackService{baseSvc},
	}, nil
}
