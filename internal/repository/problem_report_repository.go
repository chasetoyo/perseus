package repository

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"

	"perseus/internal/model"
)

const (
	// problemReportsPerUser bounds what one account can store, at up to 4 MiB each.
	problemReportsPerUser = 20
	// problemReportDays is long enough to act on a report. A log is not worth
	// keeping past that.
	problemReportDays = 90
)

// ProblemReportRepository stores the reports drivers send.
type ProblemReportRepository interface {
	// Create saves a report, once per id, and lets go of old ones.
	Create(ctx context.Context, userID uuid.UUID, report model.ProblemReportInput) error
}

type problemReportRepository struct {
	db *sqlx.DB
}

// NewProblemReportRepository constructs a ProblemReportRepository.
func NewProblemReportRepository(db *sqlx.DB) ProblemReportRepository {
	return &problemReportRepository{db: db}
}

func (r *problemReportRepository) Create(ctx context.Context, userID uuid.UUID, p model.ProblemReportInput) error {
	tx, err := r.db.BeginTxx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin transaction: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO problem_reports (id, user_id, message, app_version, platform, log)
		VALUES ($1, $2, $3, $4, $5, $6)
		ON CONFLICT (id) DO NOTHING`,
		p.ID, userID, p.Message, p.AppVersion, p.Platform, p.Log,
	); err != nil {
		return fmt.Errorf("insert problem report: %w", err)
	}

	// Here rather than on a timer: nothing runs between requests, and the table
	// only grows here.
	if _, err := tx.ExecContext(ctx, `
		DELETE FROM problem_reports
		WHERE created_at < NOW() - make_interval(days => $2)
		   OR id IN (
			SELECT id FROM problem_reports
			WHERE user_id = $1
			ORDER BY created_at DESC
			OFFSET $3)`,
		userID, problemReportDays, problemReportsPerUser,
	); err != nil {
		return fmt.Errorf("prune problem reports: %w", err)
	}
	return tx.Commit()
}
