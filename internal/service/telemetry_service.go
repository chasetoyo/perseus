package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap"

	"perseus/internal/model"
	"perseus/internal/repository"
)

// TelemetryService handles sample ingestion, backfill, and read operations.
type TelemetryService interface {
	IngestSamples(ctx context.Context, sessionID uuid.UUID, samples []model.IngestSampleInput) error
	Backfill(ctx context.Context, userID uuid.UUID, input model.BackfillSessionInput) (*model.Session, error)
	ListSamples(ctx context.Context, sessionID uuid.UUID, params model.TelemetryQueryParams) (*model.SampleListResponse, error)
	ListLaps(ctx context.Context, sessionID uuid.UUID) ([]model.Lap, error)
	ListSessions(ctx context.Context, userID uuid.UUID, params model.SessionQueryParams) (*model.SessionListResponse, error)
	GetSessionByID(ctx context.Context, sessionID, userID uuid.UUID) (*model.Session, error)
	GetSummary(ctx context.Context, sessionID uuid.UUID) (*model.SessionSummary, error)
	ComputeSummary(ctx context.Context, sessionID uuid.UUID) (*model.SessionSummary, error)
	DeleteSession(ctx context.Context, sessionID, userID uuid.UUID) error
}

type telemetryService struct {
	repo     repository.TelemetryRepository
	computer SummaryComputer
	log      *zap.Logger
}

// NewTelemetryService constructs a TelemetryService.
// computer may be nil — ComputeSummary returns ErrNotImplemented when nil.
func NewTelemetryService(repo repository.TelemetryRepository, computer SummaryComputer, log *zap.Logger) TelemetryService {
	if log == nil {
		log = zap.NewNop()
	}
	return &telemetryService{repo: repo, computer: computer, log: log}
}

func (s *telemetryService) IngestSamples(ctx context.Context, sessionID uuid.UUID, samples []model.IngestSampleInput) error {
	// Ensure a Lap row exists for every distinct lap_number in the batch.
	lapCache := map[int]*model.Lap{}
	for _, sample := range samples {
		if _, exists := lapCache[sample.LapNumber]; exists {
			continue
		}
		lap, err := s.repo.GetLapBySessionAndNumber(ctx, sessionID, sample.LapNumber)
		if err != nil {
			if !errors.Is(err, model.ErrNotFound) {
				return fmt.Errorf("get lap %d: %w", sample.LapNumber, err)
			}
			lap, err = s.repo.CreateLap(ctx, sessionID, sample.LapNumber, sample.RecordedAt)
			if err != nil {
				return fmt.Errorf("create lap %d: %w", sample.LapNumber, err)
			}
		}
		lapCache[sample.LapNumber] = lap
	}

	rows := make([]model.TelemetrySample, len(samples))
	for i, inp := range samples {
		lap := lapCache[inp.LapNumber]
		var lapID *uuid.UUID
		if lap != nil {
			lapID = &lap.ID
		}

		var obd *json.RawMessage
		if len(inp.OBD) > 0 {
			raw, err := json.Marshal(inp.OBD)
			if err != nil {
				return fmt.Errorf("marshal obd: %w", err)
			}
			rm := json.RawMessage(raw)
			obd = &rm
		}

		lapNum := inp.LapNumber
		rows[i] = model.TelemetrySample{
			ID:         uuid.New(),
			SessionID:  sessionID,
			LapID:      lapID,
			ElapsedS:   inp.ElapsedS,
			LapNumber:  &lapNum,
			GPSUpdate:  inp.GPSUpdate,
			GPSDelayS:  inp.GPSDelayS,
			AccuracyM:  inp.AccuracyM,
			Lat:        inp.Lat,
			Lng:        inp.Lng,
			AltitudeM:  inp.AltitudeM,
			SpeedMPH:   inp.SpeedMPH,
			Heading:    inp.Heading,
			AccelX:     inp.AccelX,
			AccelY:     inp.AccelY,
			AccelZ:     inp.AccelZ,
			OBDUpdate:  inp.OBDUpdate,
			OBD:        obd,
			RecordedAt: inp.RecordedAt,
		}
	}
	return s.repo.BulkInsertSamples(ctx, rows)
}

func (s *telemetryService) Backfill(ctx context.Context, userID uuid.UUID, input model.BackfillSessionInput) (*model.Session, error) {
	if input.EndedAt.Before(input.StartedAt) {
		return nil, fmt.Errorf("ended_at must be after started_at: %w", model.ErrBadRequest)
	}
	if len(input.Samples) == 0 {
		return nil, fmt.Errorf("samples must not be empty: %w", model.ErrBadRequest)
	}

	sess, err := s.repo.FindOverlappingSession(ctx, userID, input.StartedAt, input.EndedAt)
	if err != nil && !errors.Is(err, model.ErrNotFound) {
		return nil, fmt.Errorf("find overlapping session: %w", err)
	}

	if sess == nil {
		sess, err = s.repo.CreateSession(ctx, userID, input.TrackConfigID, model.SessionStatusHistorical, input.StartedAt)
		if err != nil {
			return nil, fmt.Errorf("create session: %w", err)
		}
		endedAt := input.EndedAt
		if err := s.repo.UpdateSession(ctx, sess.ID, model.SessionStatusHistorical, &endedAt); err != nil {
			return nil, fmt.Errorf("set session ended_at: %w", err)
		}
		sess.EndedAt = &endedAt
	}

	if err := s.IngestSamples(ctx, sess.ID, input.Samples); err != nil {
		return nil, fmt.Errorf("ingest backfill samples: %w", err)
	}

	// Close all laps using the last recorded sample time per lap, so that
	// EndedAt and DurationMS are populated without depending on the sweeper.
	if err := s.closeBackfilledLaps(ctx, sess.ID, input.Samples); err != nil {
		return nil, fmt.Errorf("close backfill laps: %w", err)
	}

	// Compute the summary synchronously so it is immediately available.
	if s.computer != nil {
		if err := s.computer.Compute(ctx, sess.ID); err != nil {
			s.log.Error("backfill: compute summary failed",
				zap.String("session_id", sess.ID.String()), zap.Error(err))
			// Non-fatal: the session and its samples are persisted successfully.
		}
	}

	return sess, nil
}

// closeBackfilledLaps determines the last recorded_at timestamp per lap from
// the backfilled samples and calls CloseLap for each open lap. This populates
// ended_at and duration_ms so the summary computer has complete lap data.
func (s *telemetryService) closeBackfilledLaps(ctx context.Context, sessionID uuid.UUID, samples []model.IngestSampleInput) error {
	// Find max RecordedAt per lap number.
	lapEndTimes := make(map[int]time.Time)
	for _, sample := range samples {
		if t, ok := lapEndTimes[sample.LapNumber]; !ok || sample.RecordedAt.After(t) {
			lapEndTimes[sample.LapNumber] = sample.RecordedAt
		}
	}

	laps, err := s.repo.ListLapsBySessionID(ctx, sessionID)
	if err != nil {
		return fmt.Errorf("list laps: %w", err)
	}
	for _, lap := range laps {
		if lap.EndedAt != nil {
			continue // already closed
		}
		endedAt, ok := lapEndTimes[lap.LapNumber]
		if !ok {
			continue
		}
		if err := s.repo.CloseLap(ctx, lap.ID, endedAt); err != nil {
			return fmt.Errorf("close lap %d: %w", lap.LapNumber, err)
		}
	}
	return nil
}

func (s *telemetryService) ListSamples(ctx context.Context, sessionID uuid.UUID, params model.TelemetryQueryParams) (*model.SampleListResponse, error) {
	if params.Offset < 0 {
		params.Offset = 0
	}
	if params.Limit <= 0 {
		params.Limit = 100
	}
	if params.Limit > 1000 {
		params.Limit = 1000
	}

	samples, total, err := s.repo.ListSamples(ctx, sessionID, params)
	if err != nil {
		return nil, fmt.Errorf("list samples: %w", err)
	}
	return &model.SampleListResponse{
		Samples:    samples,
		SessionID:  sessionID,
		Limit:      params.Limit,
		Offset:     params.Offset,
		TotalCount: total,
	}, nil
}

func (s *telemetryService) ListLaps(ctx context.Context, sessionID uuid.UUID) ([]model.Lap, error) {
	laps, err := s.repo.ListLapsBySessionID(ctx, sessionID)
	if err != nil {
		return nil, fmt.Errorf("list laps: %w", err)
	}
	return laps, nil
}

func (s *telemetryService) ListSessions(ctx context.Context, userID uuid.UUID, params model.SessionQueryParams) (*model.SessionListResponse, error) {
	if params.Limit <= 0 {
		params.Limit = 20
	}
	if params.Limit > 100 {
		params.Limit = 100
	}

	sessions, total, err := s.repo.ListSessionsByUserID(ctx, userID, params)
	if err != nil {
		return nil, fmt.Errorf("list sessions: %w", err)
	}
	return &model.SessionListResponse{
		Sessions:   sessions,
		Limit:      params.Limit,
		Offset:     params.Offset,
		TotalCount: total,
	}, nil
}

func (s *telemetryService) GetSessionByID(ctx context.Context, sessionID, userID uuid.UUID) (*model.Session, error) {
	sess, err := s.repo.GetSessionByID(ctx, sessionID)
	if errors.Is(err, model.ErrNotFound) {
		return nil, model.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get session: %w", err)
	}
	if sess.UserID != userID {
		return nil, model.ErrNotFound
	}
	return sess, nil
}

func (s *telemetryService) DeleteSession(ctx context.Context, sessionID, userID uuid.UUID) error {
	// First ensure the session exists and is owned by the user.
	_, err := s.GetSessionByID(ctx, sessionID, userID)
	if err != nil {
		return err
	}
	return s.repo.DeleteSession(ctx, sessionID)
}

func (s *telemetryService) GetSummary(ctx context.Context, sessionID uuid.UUID) (*model.SessionSummary, error) {
	summary, err := s.repo.GetSummaryBySessionID(ctx, sessionID)
	if errors.Is(err, model.ErrNotFound) {
		return nil, model.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get summary: %w", err)
	}
	return summary, nil
}

func (s *telemetryService) ComputeSummary(ctx context.Context, sessionID uuid.UUID) (*model.SessionSummary, error) {
	if s.computer == nil {
		return nil, fmt.Errorf("compute summary: %w", model.ErrNotImplemented)
	}
	if err := s.computer.Compute(ctx, sessionID); err != nil {
		return nil, fmt.Errorf("compute summary: %w", err)
	}
	return s.GetSummary(ctx, sessionID)
}
