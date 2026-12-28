package service

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"

	"perseus/internal/model"
	"perseus/internal/repository"
)

// DriverStatsService serves drivers' all-time totals.
type DriverStatsService interface {
	GetStats(ctx context.Context, userID uuid.UUID) (*model.DriverStats, error)
}

type driverStatsService struct {
	repo repository.DriverStatsRepository
}

// NewDriverStatsService constructs a DriverStatsService.
func NewDriverStatsService(repo repository.DriverStatsRepository) DriverStatsService {
	return &driverStatsService{repo: repo}
}

// GetStats reads the saved totals. A driver with none saved, who is new or has
// not driven since totals were introduced, gets them worked out this once.
func (s *driverStatsService) GetStats(ctx context.Context, userID uuid.UUID) (*model.DriverStats, error) {
	stats, err := s.repo.Get(ctx, userID)
	if !errors.Is(err, model.ErrNotFound) {
		return stats, err
	}
	if err := s.repo.Refresh(ctx, userID); err != nil {
		return nil, fmt.Errorf("first driver stats: %w", err)
	}
	return s.repo.Get(ctx, userID)
}
