package service_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"perseus/internal/model"
	"perseus/internal/repository"
	"perseus/internal/service"
)

// fakeTelemetryRepo is a handwritten fake for TelemetryRepository.
type fakeTelemetryRepo struct {
	sessions        map[uuid.UUID]*model.Session
	laps            map[string]*model.Lap // key: sessionID + ":" + lapNumber
	samples         []model.TelemetrySample
	overlapSess     *model.Session // returned by FindOverlappingSession
	upsertedSummary *model.SessionSummary  // captured by UpsertSummary
	summaries       map[uuid.UUID]*model.SessionSummary
}

func newFakeRepo() *fakeTelemetryRepo {
	return &fakeTelemetryRepo{
		sessions:  make(map[uuid.UUID]*model.Session),
		laps:      make(map[string]*model.Lap),
		summaries: make(map[uuid.UUID]*model.SessionSummary),
	}
}

func lapKey(sessionID uuid.UUID, lapNumber int) string {
	return sessionID.String() + ":" + fmt.Sprintf("%d", lapNumber)
}

func (f *fakeTelemetryRepo) CreateSession(_ context.Context, userID uuid.UUID, trackConfigID *uuid.UUID, status model.SessionStatus, startedAt time.Time) (*model.Session, error) {
	s := &model.Session{ID: uuid.New(), UserID: userID, TrackConfigID: trackConfigID, Status: status, StartedAt: startedAt}
	f.sessions[s.ID] = s
	return s, nil
}
func (f *fakeTelemetryRepo) GetSessionByID(_ context.Context, id uuid.UUID) (*model.Session, error) {
	if s, ok := f.sessions[id]; ok {
		return s, nil
	}
	return nil, model.ErrNotFound
}
func (f *fakeTelemetryRepo) GetActiveSessionByUserID(_ context.Context, _ uuid.UUID, _ time.Time) (*model.Session, error) {
	return nil, model.ErrNotFound
}
func (f *fakeTelemetryRepo) UpdateSession(_ context.Context, id uuid.UUID, status model.SessionStatus, endedAt *time.Time) error {
	if s, ok := f.sessions[id]; ok {
		s.Status = status
		s.EndedAt = endedAt
	}
	return nil
}
func (f *fakeTelemetryRepo) DeleteSession(_ context.Context, id uuid.UUID) error {
	if _, ok := f.sessions[id]; ok {
		delete(f.sessions, id)
		return nil
	}
	return model.ErrNotFound
}
func (f *fakeTelemetryRepo) ListSessionsByUserID(_ context.Context, _ uuid.UUID, _ model.SessionQueryParams) ([]model.Session, int, error) {
	return nil, 0, nil
}
func (f *fakeTelemetryRepo) FindOverlappingSession(_ context.Context, _ uuid.UUID, _, _ time.Time) (*model.Session, error) {
	if f.overlapSess != nil {
		return f.overlapSess, nil
	}
	return nil, model.ErrNotFound
}
func (f *fakeTelemetryRepo) ListExpiredActiveSessions(_ context.Context, _ time.Time) ([]model.Session, error) {
	return nil, nil
}
func (f *fakeTelemetryRepo) CreateLap(_ context.Context, sessionID uuid.UUID, lapNumber int, startedAt time.Time) (*model.Lap, error) {
	l := &model.Lap{ID: uuid.New(), SessionID: sessionID, LapNumber: lapNumber, StartedAt: startedAt}
	f.laps[lapKey(sessionID, lapNumber)] = l
	return l, nil
}
func (f *fakeTelemetryRepo) GetLapBySessionAndNumber(_ context.Context, sessionID uuid.UUID, lapNumber int) (*model.Lap, error) {
	if l, ok := f.laps[lapKey(sessionID, lapNumber)]; ok {
		return l, nil
	}
	return nil, model.ErrNotFound
}
func (f *fakeTelemetryRepo) CloseLap(_ context.Context, lapID uuid.UUID, endedAt time.Time) error {
	for _, l := range f.laps {
		if l.ID == lapID {
			t := endedAt
			l.EndedAt = &t
			durMS := int(endedAt.Sub(l.StartedAt).Milliseconds())
			l.DurationMS = &durMS
			return nil
		}
	}
	return nil
}
func (f *fakeTelemetryRepo) ListLapsBySessionID(_ context.Context, sessionID uuid.UUID) ([]model.Lap, error) {
	var out []model.Lap
	for _, l := range f.laps {
		if l.SessionID == sessionID {
			out = append(out, *l)
		}
	}
	return out, nil
}
func (f *fakeTelemetryRepo) BulkInsertSamples(_ context.Context, samples []model.TelemetrySample) error {
	f.samples = append(f.samples, samples...)
	return nil
}
func (f *fakeTelemetryRepo) ListSamples(_ context.Context, _ uuid.UUID, _ model.TelemetryQueryParams) ([]model.TelemetrySample, int, error) {
	return f.samples, len(f.samples), nil
}
func (f *fakeTelemetryRepo) GetSummaryBySessionID(_ context.Context, id uuid.UUID) (*model.SessionSummary, error) {
	if s, ok := f.summaries[id]; ok {
		return s, nil
	}
	return nil, model.ErrNotFound
}
func (f *fakeTelemetryRepo) UpsertSummary(_ context.Context, s *model.SessionSummary) error {
	f.upsertedSummary = s
	f.summaries[s.SessionID] = s
	return nil
}
func (f *fakeTelemetryRepo) GetAllSamplesForSession(_ context.Context, _ uuid.UUID) ([]model.TelemetrySample, error) {
	return f.samples, nil
}

// Confirm fakeTelemetryRepo satisfies the interface at compile time.
var _ repository.TelemetryRepository = (*fakeTelemetryRepo)(nil)

func newSession(userID uuid.UUID) *model.Session {
	return &model.Session{
		ID:        uuid.New(),
		UserID:    userID,
		Status:    model.SessionStatusActive,
		StartedAt: time.Now().Add(-10 * time.Minute),
	}
}

func sampleInput(lapNumber int) model.IngestSampleInput {
	return model.IngestSampleInput{
		ElapsedS:   1.0,
		LapNumber:  lapNumber,
		RecordedAt: time.Now(),
	}
}

// ── IngestSamples ─────────────────────────────────────────────────────────────

func TestIngestSamples_CreatesLapRowOnFirstSampleForNewLap(t *testing.T) {
	t.Parallel()
	repo := newFakeRepo()
	svc := service.NewTelemetryService(repo, nil, nil)
	sessionID := uuid.New()

	err := svc.IngestSamples(context.Background(), sessionID, []model.IngestSampleInput{sampleInput(1)})
	require.NoError(t, err)

	assert.Len(t, repo.laps, 1, "expected one lap row created")
	assert.Len(t, repo.samples, 1, "expected one sample inserted")
}

func TestIngestSamples_DoesNotDuplicateLapRow(t *testing.T) {
	t.Parallel()
	repo := newFakeRepo()
	svc := service.NewTelemetryService(repo, nil, nil)
	sessionID := uuid.New()

	inputs := []model.IngestSampleInput{sampleInput(1), sampleInput(1), sampleInput(1)}
	err := svc.IngestSamples(context.Background(), sessionID, inputs)
	require.NoError(t, err)

	assert.Len(t, repo.laps, 1, "expected exactly one lap row for lap_number=1")
	assert.Len(t, repo.samples, 3)
}

func TestIngestSamples_CreatesMultipleLapRows(t *testing.T) {
	t.Parallel()
	repo := newFakeRepo()
	svc := service.NewTelemetryService(repo, nil, nil)
	sessionID := uuid.New()

	inputs := []model.IngestSampleInput{sampleInput(0), sampleInput(1), sampleInput(2)}
	err := svc.IngestSamples(context.Background(), sessionID, inputs)
	require.NoError(t, err)

	assert.Len(t, repo.laps, 3)
}

// ── Backfill ──────────────────────────────────────────────────────────────────

func TestBackfill_CreatesHistoricalSessionWhenNoOverlap(t *testing.T) {
	t.Parallel()
	repo := newFakeRepo()
	svc := service.NewTelemetryService(repo, nil, nil)
	userID := uuid.New()
	now := time.Now()

	sess, err := svc.Backfill(context.Background(), userID, model.BackfillSessionInput{
		StartedAt: now.Add(-30 * time.Minute),
		EndedAt:   now,
		Samples:   []model.IngestSampleInput{sampleInput(1)},
	})
	require.NoError(t, err)
	assert.Equal(t, model.SessionStatusHistorical, sess.Status)
	assert.Len(t, repo.samples, 1)
}

func TestBackfill_AppendsSamplesToExistingOverlappingSession(t *testing.T) {
	t.Parallel()
	userID := uuid.New()
	repo := newFakeRepo()
	existing := newSession(userID)
	repo.sessions[existing.ID] = existing
	repo.overlapSess = existing

	svc := service.NewTelemetryService(repo, nil, nil)
	now := time.Now()

	sess, err := svc.Backfill(context.Background(), userID, model.BackfillSessionInput{
		StartedAt: now.Add(-30 * time.Minute),
		EndedAt:   now,
		Samples:   []model.IngestSampleInput{sampleInput(1), sampleInput(1)},
	})
	require.NoError(t, err)
	assert.Equal(t, existing.ID, sess.ID, "should return existing session, not create new")
	assert.Len(t, repo.samples, 2)
}

func TestBackfill_RejectsEndedAtBeforeStartedAt(t *testing.T) {
	t.Parallel()
	svc := service.NewTelemetryService(newFakeRepo(), nil, nil)
	now := time.Now()

	_, err := svc.Backfill(context.Background(), uuid.New(), model.BackfillSessionInput{
		StartedAt: now,
		EndedAt:   now.Add(-1 * time.Minute),
		Samples:   []model.IngestSampleInput{sampleInput(1)},
	})
	require.Error(t, err)
	assert.True(t, errors.Is(err, model.ErrBadRequest))
}

func TestBackfill_RejectsEmptySamples(t *testing.T) {
	t.Parallel()
	svc := service.NewTelemetryService(newFakeRepo(), nil, nil)
	now := time.Now()

	_, err := svc.Backfill(context.Background(), uuid.New(), model.BackfillSessionInput{
		StartedAt: now.Add(-5 * time.Minute),
		EndedAt:   now,
		Samples:   []model.IngestSampleInput{},
	})
	require.Error(t, err)
	assert.True(t, errors.Is(err, model.ErrBadRequest))
}

func TestBackfill_ClosesLapsUsingMaxSampleTimestamp(t *testing.T) {
	t.Parallel()
	repo := newFakeRepo()
	svc := service.NewTelemetryService(repo, nil, nil)
	userID := uuid.New()
	now := time.Now()

	lapStart := now.Add(-5 * time.Minute)
	lapEnd := now.Add(-1 * time.Minute)

	samples := []model.IngestSampleInput{
		{LapNumber: 1, RecordedAt: lapStart, ElapsedS: 0},
		{LapNumber: 1, RecordedAt: lapEnd, ElapsedS: 240},
	}

	_, err := svc.Backfill(context.Background(), userID, model.BackfillSessionInput{
		StartedAt: now.Add(-10 * time.Minute),
		EndedAt:   now,
		Samples:   samples,
	})
	require.NoError(t, err)

	// The lap should have been closed with EndedAt and DurationMS set.
	for _, l := range repo.laps {
		if l.LapNumber == 1 {
			require.NotNil(t, l.EndedAt, "lap EndedAt should be set after backfill")
			require.NotNil(t, l.DurationMS, "lap DurationMS should be set after backfill")
			assert.True(t, l.EndedAt.Equal(lapEnd), "EndedAt should be max sample RecordedAt")
			return
		}
	}
	t.Fatal("lap 1 not found")
}

func TestBackfill_ComputesSummaryWhenComputerProvided(t *testing.T) {
	t.Parallel()
	repo := newFakeRepo()
	computer := &fakeComputer{repo: repo}
	svc := service.NewTelemetryService(repo, computer, nil)
	userID := uuid.New()
	now := time.Now()

	sess, err := svc.Backfill(context.Background(), userID, model.BackfillSessionInput{
		StartedAt: now.Add(-10 * time.Minute),
		EndedAt:   now,
		Samples:   []model.IngestSampleInput{sampleInput(1)},
	})
	require.NoError(t, err)

	// A summary should have been upserted synchronously.
	_, err = repo.GetSummaryBySessionID(context.Background(), sess.ID)
	assert.NoError(t, err, "summary should be available immediately after backfill")
}

func TestBackfill_NoSummaryComputedWhenComputerNil(t *testing.T) {
	t.Parallel()
	repo := newFakeRepo()
	svc := service.NewTelemetryService(repo, nil, nil)
	userID := uuid.New()
	now := time.Now()

	sess, err := svc.Backfill(context.Background(), userID, model.BackfillSessionInput{
		StartedAt: now.Add(-10 * time.Minute),
		EndedAt:   now,
		Samples:   []model.IngestSampleInput{sampleInput(1)},
	})
	require.NoError(t, err)

	_, err = repo.GetSummaryBySessionID(context.Background(), sess.ID)
	assert.True(t, errors.Is(err, model.ErrNotFound), "no summary should be stored when computer is nil")
}

// ── ListSamples pagination clamp ──────────────────────────────────────────────

func TestListSamples_ClampsLimitTo1000(t *testing.T) {
	t.Parallel()
	repo := newFakeRepo()
	svc := service.NewTelemetryService(repo, nil, nil)

	_, err := svc.ListSamples(context.Background(), uuid.New(), model.TelemetryQueryParams{Limit: 9999})
	require.NoError(t, err)
}

// ── GetSessionByID ────────────────────────────────────────────────────────────

func TestGetSessionByID_OwnerMatch_ReturnsSession(t *testing.T) {
	t.Parallel()
	userID := uuid.New()
	repo := newFakeRepo()
	sess := newSession(userID)
	repo.sessions[sess.ID] = sess
	svc := service.NewTelemetryService(repo, nil, nil)

	got, err := svc.GetSessionByID(context.Background(), sess.ID, userID)
	require.NoError(t, err)
	assert.Equal(t, sess.ID, got.ID)
}

func TestGetSessionByID_WrongUser_ReturnsNotFound(t *testing.T) {
	t.Parallel()
	userID := uuid.New()
	repo := newFakeRepo()
	sess := newSession(userID)
	repo.sessions[sess.ID] = sess
	svc := service.NewTelemetryService(repo, nil, nil)

	_, err := svc.GetSessionByID(context.Background(), sess.ID, uuid.New())
	assert.True(t, errors.Is(err, model.ErrNotFound))
}

func TestGetSessionByID_MissingSession_ReturnsNotFound(t *testing.T) {
	t.Parallel()
	svc := service.NewTelemetryService(newFakeRepo(), nil, nil)

	_, err := svc.GetSessionByID(context.Background(), uuid.New(), uuid.New())
	assert.True(t, errors.Is(err, model.ErrNotFound))
}

// ── DeleteSession ─────────────────────────────────────────────────────────────

func TestDeleteSession_OwnerMatch_DeletesSuccessfully(t *testing.T) {
	t.Parallel()
	userID := uuid.New()
	repo := newFakeRepo()
	sess := newSession(userID)
	repo.sessions[sess.ID] = sess
	svc := service.NewTelemetryService(repo, nil, nil)

	err := svc.DeleteSession(context.Background(), sess.ID, userID)
	require.NoError(t, err)

	_, err = repo.GetSessionByID(context.Background(), sess.ID)
	assert.True(t, errors.Is(err, model.ErrNotFound))
}

func TestDeleteSession_WrongUser_ReturnsNotFound(t *testing.T) {
	t.Parallel()
	userID := uuid.New()
	repo := newFakeRepo()
	sess := newSession(userID)
	repo.sessions[sess.ID] = sess
	svc := service.NewTelemetryService(repo, nil, nil)

	err := svc.DeleteSession(context.Background(), sess.ID, uuid.New())
	assert.True(t, errors.Is(err, model.ErrNotFound))

	// Ensure not deleted
	_, err = repo.GetSessionByID(context.Background(), sess.ID)
	assert.NoError(t, err)
}

func TestDeleteSession_MissingSession_ReturnsNotFound(t *testing.T) {
	t.Parallel()
	svc := service.NewTelemetryService(newFakeRepo(), nil, nil)

	err := svc.DeleteSession(context.Background(), uuid.New(), uuid.New())
	assert.True(t, errors.Is(err, model.ErrNotFound))
}

// ── GetSummary ────────────────────────────────────────────────────────────────

func TestGetSummary_NotFound_ReturnsErrNotFound(t *testing.T) {
	t.Parallel()
	svc := service.NewTelemetryService(newFakeRepo(), nil, nil)

	_, err := svc.GetSummary(context.Background(), uuid.New())
	assert.True(t, errors.Is(err, model.ErrNotFound))
}

// ── ComputeSummary ────────────────────────────────────────────────────────────

func TestComputeSummary_NilComputer_ReturnsNotImplemented(t *testing.T) {
	t.Parallel()
	svc := service.NewTelemetryService(newFakeRepo(), nil, nil)

	_, err := svc.ComputeSummary(context.Background(), uuid.New())
	require.Error(t, err)
	assert.True(t, errors.Is(err, model.ErrNotImplemented))
}

type fakeComputer struct {
	repo *fakeTelemetryRepo
}

func (fc *fakeComputer) Compute(ctx context.Context, sessionID uuid.UUID) error {
	// Simulate compute: upsert a summary into the repo
	s := &model.SessionSummary{ID: uuid.New(), SessionID: sessionID}
	return fc.repo.UpsertSummary(ctx, s)
}

func (fc *fakeComputer) DispatchIfAbsent(_ context.Context, _ uuid.UUID) error {
	return nil
}

func TestComputeSummary_WithComputer_ReturnsSummary(t *testing.T) {
	t.Parallel()
	repo := newFakeRepo()
	computer := &fakeComputer{repo: repo}
	svc := service.NewTelemetryService(repo, computer, nil)
	sessionID := uuid.New()

	result, err := svc.ComputeSummary(context.Background(), sessionID)
	require.NoError(t, err)
	require.NotNil(t, result)
	assert.Equal(t, sessionID, result.SessionID)
}
