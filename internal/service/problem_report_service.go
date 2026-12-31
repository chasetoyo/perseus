package service

import (
	"context"

	"github.com/google/uuid"
	"go.uber.org/zap"

	"perseus/internal/model"
	"perseus/internal/repository"
)

// ProblemReportService takes in the reports drivers send.
type ProblemReportService interface {
	Create(ctx context.Context, userID uuid.UUID, report model.ProblemReportInput) error
}

type problemReportService struct {
	repo repository.ProblemReportRepository
	log  *zap.Logger
}

// NewProblemReportService constructs a ProblemReportService.
func NewProblemReportService(repo repository.ProblemReportRepository, log *zap.Logger) ProblemReportService {
	return &problemReportService{repo: repo, log: log}
}

func (s *problemReportService) Create(ctx context.Context, userID uuid.UUID, report model.ProblemReportInput) error {
	if err := report.Clean(); err != nil {
		return err
	}
	if err := s.repo.Create(ctx, userID, report); err != nil {
		return err
	}
	// A Cloud Logging alert can watch for this line. The note itself stays in the
	// database.
	s.log.Info("problem report received",
		zap.String("report_id", report.ID.String()), zap.String("user_id", userID.String()))
	return nil
}
