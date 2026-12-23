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
	overlapSess     *model.Session        // returned by FindOverlappingSession
	upsertedSummary *model.SessionSummary // captured by UpsertSummary
	summaries       map[uuid.UUID]*model.SessionSummary
	chunks          map[string]bool // key: sessionID + ":" + chunkIndex
	classifiedLaps  []model.Lap     // captured by UpdateLapQualities
	changes         []model.Session // returned by ListSessionChanges
	deletions       []uuid.UUID     // returned by ListSessionDeletions

	// Fault injection for IngestBackfillChunk. beforeCommit runs after the
	// claim, laps and samples have been staged but before they are made
	// durable, which is the window a real request can die in.
	beforeCommit func() error
	// raceCreate makes the next CreateBackfillSession lose to a concurrent
	// request: the winner's session is stored and ErrConflict is returned.
	raceCreate bool
}

func newFakeRepo() *fakeTelemetryRepo {
	return &fakeTelemetryRepo{
		sessions:  make(map[uuid.UUID]*model.Session),
		laps:      make(map[string]*model.Lap),
		summaries: make(map[uuid.UUID]*model.SessionSummary),
		chunks:    make(map[string]bool),
	}
}

func lapKey(sessionID uuid.UUID, lapNumber int) string {
	return sessionID.String() + ":" + fmt.Sprintf("%d", lapNumber)
}

func (f *fakeTelemetryRepo) CreateSession(_ context.Context, userID uuid.UUID, trackConfigID, vehicleID *uuid.UUID, sessionType model.SessionType, status model.SessionStatus, startedAt time.Time) (*model.Session, error) {
	s := &model.Session{ID: uuid.New(), UserID: userID, TrackConfigID: trackConfigID, VehicleID: vehicleID, SessionType: sessionType, Status: status, StartedAt: startedAt}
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
func (f *fakeTelemetryRepo) ListSessionChanges(_ context.Context, _ uuid.UUID, _ time.Time, afterID uuid.UUID, limit int) ([]model.Session, error) {
	rows := f.changes
	if afterID != uuid.Nil {
		for i, row := range rows {
			if row.ID == afterID {
				rows = rows[i+1:]
				break
			}
		}
	}
	if len(rows) > limit {
		rows = rows[:limit]
	}
	return rows, nil
}
func (f *fakeTelemetryRepo) ListSessionDeletions(_ context.Context, _ uuid.UUID, _ time.Time, _ int) ([]uuid.UUID, error) {
	return f.deletions, nil
}
func (f *fakeTelemetryRepo) PurgeSessionDeletions(_ context.Context, _ time.Time) (int64, error) {
	return 0, nil
}
func (f *fakeTelemetryRepo) ListSummaryBriefs(_ context.Context, _ []uuid.UUID) ([]model.SessionSummaryBrief, error) {
	return nil, nil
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
func (f *fakeTelemetryRepo) FindSessionByUploadID(_ context.Context, userID uuid.UUID, uploadID string) (*model.Session, error) {
	for _, s := range f.sessions {
		if s.UserID == userID && s.UploadID != nil && *s.UploadID == uploadID {
			return s, nil
		}
	}
	return nil, model.ErrNotFound
}
func (f *fakeTelemetryRepo) CreateBackfillSession(_ context.Context, userID uuid.UUID, trackConfigID, vehicleID *uuid.UUID, sessionType model.SessionType, startedAt time.Time, uploadID *string) (*model.Session, error) {
	if f.raceCreate {
		f.raceCreate = false
		winner := &model.Session{
			ID: uuid.New(), UserID: userID, TrackConfigID: trackConfigID, VehicleID: vehicleID,
			SessionType: sessionType, Status: model.SessionStatusHistorical,
			StartedAt: startedAt, UploadID: uploadID,
		}
		f.sessions[winner.ID] = winner
		return nil, fmt.Errorf("create backfill session: %w", model.ErrConflict)
	}
	s := &model.Session{
		ID:            uuid.New(),
		UserID:        userID,
		TrackConfigID: trackConfigID,
		VehicleID:     vehicleID,
		SessionType:   sessionType,
		Status:        model.SessionStatusHistorical,
		StartedAt:     startedAt,
		UploadID:      uploadID,
	}
	f.sessions[s.ID] = s
	return s, nil
}

// IngestBackfillChunk mirrors the real transaction: the claim, the laps and the
// samples become visible together or not at all. Everything is staged locally
// and only published once nothing can fail, so an error or a cancelled context
// leaves the fake exactly as it was found.
func (f *fakeTelemetryRepo) IngestBackfillChunk(ctx context.Context, sessionID uuid.UUID, chunkIndex int, lapStarts map[int]time.Time, rows []model.TelemetrySample) (bool, error) {
	key := fmt.Sprintf("%s:%d", sessionID, chunkIndex)
	if f.chunks[key] {
		return false, nil
	}

	stagedLaps := map[int]*model.Lap{}
	for n, start := range lapStarts {
		if existing, ok := f.laps[lapKey(sessionID, n)]; ok {
			stagedLaps[n] = existing
			continue
		}
		stagedLaps[n] = &model.Lap{ID: uuid.New(), SessionID: sessionID, LapNumber: n, StartedAt: start}
	}
	staged := make([]model.TelemetrySample, len(rows))
	copy(staged, rows)
	for i := range staged {
		lap, ok := stagedLaps[*staged[i].LapNumber]
		if !ok {
			return false, fmt.Errorf("sample names undeclared lap %d", *staged[i].LapNumber)
		}
		id := lap.ID
		staged[i].LapID = &id
	}

	if f.beforeCommit != nil {
		if err := f.beforeCommit(); err != nil {
			return false, err
		}
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}

	f.chunks[key] = true
	for n, lap := range stagedLaps {
		f.laps[lapKey(sessionID, n)] = lap
	}
	f.samples = append(f.samples, staged...)
	return true, nil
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

// SetLapTimings stores each lap's timing as given, nils included — an unclosed
// lap is written as an unclosed lap rather than left at whatever it held before.
func (f *fakeTelemetryRepo) SetLapTimings(_ context.Context, laps []model.Lap) error {
	for _, in := range laps {
		for _, l := range f.laps {
			if l.ID == in.ID {
				l.StartedAt, l.EndedAt, l.DurationMS = in.StartedAt, in.EndedAt, in.DurationMS
			}
		}
	}
	return nil
}

// LapBoundsBySessionID mirrors the real GROUP BY: bounds come from the stored
// samples, so a lap whose samples arrived across two chunks reports the span of
// both rather than of whichever request finished last.
func (f *fakeTelemetryRepo) LapBoundsBySessionID(_ context.Context, sessionID uuid.UUID) (map[int]model.LapBounds, error) {
	bounds := map[int]model.LapBounds{}
	for _, s := range f.samples {
		if s.SessionID != sessionID || s.LapNumber == nil {
			continue
		}
		b, seen := bounds[*s.LapNumber]
		if !seen {
			bounds[*s.LapNumber] = model.LapBounds{StartedAt: s.RecordedAt, EndedAt: s.RecordedAt}
			continue
		}
		if s.RecordedAt.Before(b.StartedAt) {
			b.StartedAt = s.RecordedAt
		}
		if s.RecordedAt.After(b.EndedAt) {
			b.EndedAt = s.RecordedAt
		}
		bounds[*s.LapNumber] = b
	}
	return bounds, nil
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

func (f *fakeTelemetryRepo) GetLapByID(_ context.Context, lapID uuid.UUID) (*model.Lap, error) {
	for _, l := range f.laps {
		if l.ID == lapID {
			return l, nil
		}
	}
	return nil, model.ErrNotFound
}

func (f *fakeTelemetryRepo) GetSamplesForLap(_ context.Context, lapID uuid.UUID) ([]model.TelemetrySample, error) {
	var out []model.TelemetrySample
	for _, s := range f.samples {
		if s.LapID != nil && *s.LapID == lapID {
			out = append(out, s)
		}
	}
	return out, nil
}
func (f *fakeTelemetryRepo) BulkInsertSamples(_ context.Context, samples []model.TelemetrySample) error {
	f.samples = append(f.samples, samples...)
	return nil
}
func (f *fakeTelemetryRepo) ListSamples(_ context.Context, _ uuid.UUID, _ model.TelemetryQueryParams) ([]model.TelemetrySample, *int, error) {
	n := len(f.samples)
	return f.samples, &n, nil
}
func (f *fakeTelemetryRepo) GetSummaryBySessionID(_ context.Context, id uuid.UUID) (*model.SessionSummary, error) {
	if s, ok := f.summaries[id]; ok {
		return s, nil
	}
	return nil, model.ErrNotFound
}
func (f *fakeTelemetryRepo) ListSummariesBySessionIDs(_ context.Context, ids []uuid.UUID) (map[uuid.UUID]*model.SessionSummary, error) {
	out := map[uuid.UUID]*model.SessionSummary{}
	for _, id := range ids {
		if s, ok := f.summaries[id]; ok {
			out[id] = s
		}
	}
	return out, nil
}
func (f *fakeTelemetryRepo) UpsertSummary(_ context.Context, s *model.SessionSummary) error {
	f.upsertedSummary = s
	f.summaries[s.SessionID] = s
	return nil
}
func (f *fakeTelemetryRepo) GetAllSamplesForSession(_ context.Context, _ uuid.UUID) ([]model.TelemetrySample, error) {
	return f.samples, nil
}
func (f *fakeTelemetryRepo) GetMotionSamples(_ context.Context, _ uuid.UUID, _ *int) ([]model.TelemetrySample, error) {
	return f.samples, nil
}

// Phase 1 analysis writes. This fake records them so a test can assert on
// them, but none of the telemetry-service tests exercise the pipeline —
// summary_computer_test.go owns that.
func (f *fakeTelemetryRepo) UpdateLapQualities(_ context.Context, laps []model.Lap) error {
	f.classifiedLaps = laps
	return nil
}
func (f *fakeTelemetryRepo) RescaleSessionAccel(_ context.Context, _ uuid.UUID, _ float64) error {
	return nil
}

func (f *fakeTelemetryRepo) UpdateSampleDistances(_ context.Context, _ []model.TelemetrySample) error {
	return nil
}
func (f *fakeTelemetryRepo) UpdateSessionFrameAlignment(_ context.Context, _ uuid.UUID, _, _ *float64) error {
	return nil
}
func (f *fakeTelemetryRepo) GetConfigGeometryForSession(_ context.Context, _ uuid.UUID) (*model.ConfigGeometry, error) {
	return nil, nil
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
	svc := service.NewTelemetryService(service.TelemetryServiceDeps{Repo: repo})
	sessionID := uuid.New()

	err := svc.IngestSamples(context.Background(), sessionID, []model.IngestSampleInput{sampleInput(1)})
	require.NoError(t, err)

	assert.Len(t, repo.laps, 1, "expected one lap row created")
	assert.Len(t, repo.samples, 1, "expected one sample inserted")
}

func TestIngestSamples_DoesNotDuplicateLapRow(t *testing.T) {
	t.Parallel()
	repo := newFakeRepo()
	svc := service.NewTelemetryService(service.TelemetryServiceDeps{Repo: repo})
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
	svc := service.NewTelemetryService(service.TelemetryServiceDeps{Repo: repo})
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
	svc := service.NewTelemetryService(service.TelemetryServiceDeps{Repo: repo})
	userID := uuid.New()
	now := time.Now()

	sess, err := svc.Backfill(context.Background(), userID, model.BackfillSessionInput{
		SessionType: model.SessionTypeCircuit,
		StartedAt:   now.Add(-30 * time.Minute),
		EndedAt:     now,
		Samples:     []model.IngestSampleInput{sampleInput(1)},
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

	svc := service.NewTelemetryService(service.TelemetryServiceDeps{Repo: repo})
	now := time.Now()

	sess, err := svc.Backfill(context.Background(), userID, model.BackfillSessionInput{
		SessionType: model.SessionTypeCircuit,
		StartedAt:   now.Add(-30 * time.Minute),
		EndedAt:     now,
		Samples:     []model.IngestSampleInput{sampleInput(1), sampleInput(1)},
	})
	require.NoError(t, err)
	assert.Equal(t, existing.ID, sess.ID, "should return existing session, not create new")
	assert.Len(t, repo.samples, 2)
}

func TestBackfill_RejectsEndedAtBeforeStartedAt(t *testing.T) {
	t.Parallel()
	svc := service.NewTelemetryService(service.TelemetryServiceDeps{Repo: newFakeRepo()})
	now := time.Now()

	_, err := svc.Backfill(context.Background(), uuid.New(), model.BackfillSessionInput{
		SessionType: model.SessionTypeCircuit,
		StartedAt:   now,
		EndedAt:     now.Add(-1 * time.Minute),
		Samples:     []model.IngestSampleInput{sampleInput(1)},
	})
	require.Error(t, err)
	assert.True(t, errors.Is(err, model.ErrBadRequest))
}

func TestBackfill_RejectsEmptySamples(t *testing.T) {
	t.Parallel()
	svc := service.NewTelemetryService(service.TelemetryServiceDeps{Repo: newFakeRepo()})
	now := time.Now()

	_, err := svc.Backfill(context.Background(), uuid.New(), model.BackfillSessionInput{
		SessionType: model.SessionTypeCircuit,
		StartedAt:   now.Add(-5 * time.Minute),
		EndedAt:     now,
		Samples:     []model.IngestSampleInput{},
	})
	require.Error(t, err)
	assert.True(t, errors.Is(err, model.ErrBadRequest))
}

func TestBackfill_ClosesLapsUsingMaxSampleTimestamp(t *testing.T) {
	t.Parallel()
	repo := newFakeRepo()
	svc := service.NewTelemetryService(service.TelemetryServiceDeps{Repo: repo})
	userID := uuid.New()
	now := time.Now()

	lapStart := now.Add(-5 * time.Minute)
	lapEnd := now.Add(-1 * time.Minute)

	samples := []model.IngestSampleInput{
		{LapNumber: 1, RecordedAt: lapStart, ElapsedS: 0},
		{LapNumber: 1, RecordedAt: lapEnd, ElapsedS: 240},
	}

	_, err := svc.Backfill(context.Background(), userID, model.BackfillSessionInput{
		SessionType: model.SessionTypeCircuit,
		StartedAt:   now.Add(-10 * time.Minute),
		EndedAt:     now,
		Samples:     samples,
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

// Backfill enqueues the summary rather than computing it inline. Scoring
// reads back every sample just inserted, and holding the request open for that
// is what forced a five-minute client timeout on large uploads.
func TestBackfill_EnqueuesSummary(t *testing.T) {
	t.Parallel()
	repo := newFakeRepo()
	queue := &fakeQueue{}
	svc := service.NewTelemetryService(service.TelemetryServiceDeps{
		Repo: repo, Computer: &fakeComputer{repo: repo}, Queue: queue,
	})
	userID := uuid.New()
	now := time.Now()

	sess, err := svc.Backfill(context.Background(), userID, model.BackfillSessionInput{
		SessionType: model.SessionTypeCircuit,
		StartedAt:   now.Add(-10 * time.Minute),
		EndedAt:     now,
		Samples:     []model.IngestSampleInput{sampleInput(1)},
	})
	require.NoError(t, err)

	assert.Equal(t, []uuid.UUID{sess.ID}, queue.summaries,
		"the summary should be enqueued for the job runner")
	_, err = repo.GetSummaryBySessionID(context.Background(), sess.ID)
	assert.ErrorIs(t, err, model.ErrNotFound,
		"the request must not wait on scoring before returning")
}

func TestBackfill_NoSummaryComputedWhenComputerNil(t *testing.T) {
	t.Parallel()
	repo := newFakeRepo()
	svc := service.NewTelemetryService(service.TelemetryServiceDeps{Repo: repo})
	userID := uuid.New()
	now := time.Now()

	sess, err := svc.Backfill(context.Background(), userID, model.BackfillSessionInput{
		SessionType: model.SessionTypeCircuit,
		StartedAt:   now.Add(-10 * time.Minute),
		EndedAt:     now,
		Samples:     []model.IngestSampleInput{sampleInput(1)},
	})
	require.NoError(t, err)

	_, err = repo.GetSummaryBySessionID(context.Background(), sess.ID)
	assert.True(t, errors.Is(err, model.ErrNotFound), "no summary should be stored when computer is nil")
}

// ── ListSamples pagination clamp ──────────────────────────────────────────────

func TestListSamples_ClampsLimitTo1000(t *testing.T) {
	t.Parallel()
	repo := newFakeRepo()
	svc := service.NewTelemetryService(service.TelemetryServiceDeps{Repo: repo})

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
	svc := service.NewTelemetryService(service.TelemetryServiceDeps{Repo: repo})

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
	svc := service.NewTelemetryService(service.TelemetryServiceDeps{Repo: repo})

	_, err := svc.GetSessionByID(context.Background(), sess.ID, uuid.New())
	assert.True(t, errors.Is(err, model.ErrNotFound))
}

func TestGetSessionByID_MissingSession_ReturnsNotFound(t *testing.T) {
	t.Parallel()
	svc := service.NewTelemetryService(service.TelemetryServiceDeps{Repo: newFakeRepo()})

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
	svc := service.NewTelemetryService(service.TelemetryServiceDeps{Repo: repo})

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
	svc := service.NewTelemetryService(service.TelemetryServiceDeps{Repo: repo})

	err := svc.DeleteSession(context.Background(), sess.ID, uuid.New())
	assert.True(t, errors.Is(err, model.ErrNotFound))

	// Ensure not deleted
	_, err = repo.GetSessionByID(context.Background(), sess.ID)
	assert.NoError(t, err)
}

func TestDeleteSession_MissingSession_ReturnsNotFound(t *testing.T) {
	t.Parallel()
	svc := service.NewTelemetryService(service.TelemetryServiceDeps{Repo: newFakeRepo()})

	err := svc.DeleteSession(context.Background(), uuid.New(), uuid.New())
	assert.True(t, errors.Is(err, model.ErrNotFound))
}

// ── GetSummary ────────────────────────────────────────────────────────────────

func TestGetSummary_NotFound_ReturnsErrNotFound(t *testing.T) {
	t.Parallel()
	svc := service.NewTelemetryService(service.TelemetryServiceDeps{Repo: newFakeRepo()})

	_, err := svc.GetSummary(context.Background(), uuid.New())
	assert.True(t, errors.Is(err, model.ErrNotFound))
}

// ── ComputeSummary ────────────────────────────────────────────────────────────

func TestComputeSummary_NilComputer_ReturnsNotImplemented(t *testing.T) {
	t.Parallel()
	svc := service.NewTelemetryService(service.TelemetryServiceDeps{Repo: newFakeRepo()})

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

// fakeQueue records analysis requests without running them, standing in for
// the job runner.
type fakeQueue struct {
	summaries []uuid.UUID
	woken     int
}

func (q *fakeQueue) EnqueueSummary(_ context.Context, _, sessionID uuid.UUID) error {
	q.summaries = append(q.summaries, sessionID)
	return nil
}

func (q *fakeQueue) EnqueueRescore(context.Context, uuid.UUID, uuid.UUID, *time.Time) error {
	return nil
}

func (q *fakeQueue) Wake()            { q.woken++ }
func (q *fakeQueue) MaxAttempts() int { return 3 }

func TestComputeSummary_WithComputer_ReturnsSummary(t *testing.T) {
	t.Parallel()
	repo := newFakeRepo()
	computer := &fakeComputer{repo: repo}
	svc := service.NewTelemetryService(service.TelemetryServiceDeps{Repo: repo, Computer: computer})
	sessionID := uuid.New()

	result, err := svc.ComputeSummary(context.Background(), sessionID)
	require.NoError(t, err)
	require.NotNil(t, result)
	assert.Equal(t, sessionID, result.SessionID)
}

// ── Backfill: idempotency and chunking ───────────────────────────────────────

// sampleAt builds a sample for a lap at a specific instant, so a test can state
// exactly which timestamps a lap should be derived from.
func sampleAt(lapNumber int, recordedAt time.Time) model.IngestSampleInput {
	return model.IngestSampleInput{
		ElapsedS:   1.0,
		LapNumber:  lapNumber,
		RecordedAt: recordedAt,
	}
}

func TestIngestSamples_LapStartsAtEarliestSampleNotArrayOrder(t *testing.T) {
	t.Parallel()
	repo := newFakeRepo()
	svc := service.NewTelemetryService(service.TelemetryServiceDeps{Repo: repo})
	sessionID := uuid.New()
	base := time.Now().Truncate(time.Second)

	// Deliberately out of order: the earliest sample is last in the array.
	err := svc.IngestSamples(context.Background(), sessionID, []model.IngestSampleInput{
		sampleAt(1, base.Add(30*time.Second)),
		sampleAt(1, base.Add(10*time.Second)),
		sampleAt(1, base),
	})
	require.NoError(t, err)

	lap, err := repo.GetLapBySessionAndNumber(context.Background(), sessionID, 1)
	require.NoError(t, err)
	assert.True(t, lap.StartedAt.Equal(base),
		"lap should start at the earliest recorded_at, got %s", lap.StartedAt)
}

func TestBackfill_SameUploadIDReturnsTheOriginalSession(t *testing.T) {
	t.Parallel()
	repo := newFakeRepo()
	svc := service.NewTelemetryService(service.TelemetryServiceDeps{Repo: repo})
	userID := uuid.New()
	now := time.Now()
	uploadID := "recording-abc"

	input := model.BackfillSessionInput{
		SessionType: model.SessionTypeCircuit,
		UploadID:    &uploadID,
		StartedAt:   now.Add(-10 * time.Minute),
		EndedAt:     now,
		Samples:     []model.IngestSampleInput{sampleInput(1)},
	}

	first, err := svc.Backfill(context.Background(), userID, input)
	require.NoError(t, err)

	// The retry a client makes when it cannot tell whether the original landed.
	second, err := svc.Backfill(context.Background(), userID, input)
	require.NoError(t, err)

	assert.Equal(t, first.ID, second.ID, "a retried upload must not create a second session")
	assert.Len(t, repo.sessions, 1)
	assert.Len(t, repo.samples, 1, "the retried chunk's samples must not be inserted twice")
}

func TestBackfill_WithoutUploadIDKeepsOverlapBehaviour(t *testing.T) {
	t.Parallel()
	repo := newFakeRepo()
	svc := service.NewTelemetryService(service.TelemetryServiceDeps{Repo: repo})
	userID := uuid.New()
	now := time.Now()

	input := model.BackfillSessionInput{
		SessionType: model.SessionTypeCircuit,
		StartedAt:   now.Add(-10 * time.Minute),
		EndedAt:     now,
		Samples:     []model.IngestSampleInput{sampleInput(1)},
	}

	first, err := svc.Backfill(context.Background(), userID, input)
	require.NoError(t, err)
	second, err := svc.Backfill(context.Background(), userID, input)
	require.NoError(t, err)

	// Unchanged, and the reason upload ids exist: with no key to match on, the
	// overlap check cannot see historical sessions, so this really is two.
	assert.NotEqual(t, first.ID, second.ID)
	assert.Len(t, repo.sessions, 2)
}

func TestBackfill_ChunkedUploadFinalizesOnlyOnTheLastChunk(t *testing.T) {
	t.Parallel()
	repo := newFakeRepo()
	queue := &fakeQueue{}
	svc := service.NewTelemetryService(service.TelemetryServiceDeps{
		Repo: repo, Computer: &fakeComputer{repo: repo}, Queue: queue,
	})
	userID := uuid.New()
	base := time.Now().Truncate(time.Second)
	uploadID := "recording-chunked"

	chunk := func(index int, final bool, samples ...model.IngestSampleInput) model.BackfillSessionInput {
		return model.BackfillSessionInput{
			SessionType: model.SessionTypeCircuit,
			UploadID:    &uploadID,
			ChunkIndex:  &index,
			Final:       &final,
			StartedAt:   base,
			EndedAt:     base.Add(2 * time.Minute),
			Samples:     samples,
		}
	}

	// Lap 1 spans the boundary: half its samples in each chunk.
	first, err := svc.Backfill(context.Background(), userID, chunk(0, false,
		sampleAt(1, base), sampleAt(1, base.Add(20*time.Second))))
	require.NoError(t, err)

	require.Empty(t, queue.summaries, "a non-final chunk must not trigger scoring")
	for _, l := range repo.laps {
		assert.Nil(t, l.EndedAt, "laps stay open until the upload completes")
	}

	second, err := svc.Backfill(context.Background(), userID, chunk(1, true,
		sampleAt(1, base.Add(40*time.Second)), sampleAt(2, base.Add(60*time.Second))))
	require.NoError(t, err)

	assert.Equal(t, first.ID, second.ID, "every chunk belongs to one session")
	assert.Len(t, repo.sessions, 1)
	assert.Equal(t, []uuid.UUID{first.ID}, queue.summaries)

	// The whole point of deriving bounds from stored samples: lap 1 ran from
	// the first chunk's earliest sample to the second chunk's latest, so its
	// duration must span the boundary rather than stop at it.
	lap1, err := repo.GetLapBySessionAndNumber(context.Background(), first.ID, 1)
	require.NoError(t, err)
	require.NotNil(t, lap1.EndedAt)
	require.NotNil(t, lap1.DurationMS)
	assert.True(t, lap1.StartedAt.Equal(base))
	assert.True(t, lap1.EndedAt.Equal(base.Add(40*time.Second)))
	assert.Equal(t, 40_000, *lap1.DurationMS)
}

func TestBackfill_ReplayedChunkDoesNotDuplicateSamples(t *testing.T) {
	t.Parallel()
	repo := newFakeRepo()
	svc := service.NewTelemetryService(service.TelemetryServiceDeps{Repo: repo})
	userID := uuid.New()
	base := time.Now().Truncate(time.Second)
	uploadID := "recording-replay"
	index, notFinal := 0, false

	input := model.BackfillSessionInput{
		SessionType: model.SessionTypeCircuit,
		UploadID:    &uploadID,
		ChunkIndex:  &index,
		Final:       &notFinal,
		StartedAt:   base,
		EndedAt:     base.Add(time.Minute),
		Samples:     []model.IngestSampleInput{sampleAt(1, base), sampleAt(1, base.Add(time.Second))},
	}

	_, err := svc.Backfill(context.Background(), userID, input)
	require.NoError(t, err)
	_, err = svc.Backfill(context.Background(), userID, input)
	require.NoError(t, err)

	assert.Len(t, repo.samples, 2, "a replayed chunk must be a no-op, not a second insert")
}

// finalChunk builds a one-request upload (chunk 0, final) for upload id.
func finalChunk(uploadID string, base time.Time, samples ...model.IngestSampleInput) model.BackfillSessionInput {
	index, final := 0, true
	return model.BackfillSessionInput{
		SessionType: model.SessionTypeCircuit,
		UploadID:    &uploadID,
		ChunkIndex:  &index,
		Final:       &final,
		StartedAt:   base,
		EndedAt:     base.Add(time.Minute),
		Samples:     samples,
	}
}

// The bug this guards: a request that dies after claiming its chunk but before
// inserting must not leave the chunk marked done. The app retries after a
// timeout, and a retry that skips the insert reports success for a session with
// no samples — whereupon the app deletes its only copy of the drive.
func TestBackfill_FailureAfterClaimLeavesNothingClaimed(t *testing.T) {
	t.Parallel()
	repo := newFakeRepo()
	queue := &fakeQueue{}
	svc := service.NewTelemetryService(service.TelemetryServiceDeps{Repo: repo, Queue: queue})
	userID := uuid.New()
	base := time.Now().Truncate(time.Second)
	input := finalChunk("recording-crash", base, sampleAt(1, base), sampleAt(1, base.Add(time.Second)))

	repo.beforeCommit = func() error { return errors.New("connection reset") }
	_, err := svc.Backfill(context.Background(), userID, input)
	require.Error(t, err)

	assert.Empty(t, repo.chunks, "a failed ingest must not leave its chunk claimed")
	assert.Empty(t, repo.samples)
	assert.Empty(t, queue.summaries, "nothing landed, so nothing may be scored")

	// The retry the app makes: same request, now healthy.
	repo.beforeCommit = nil
	sess, err := svc.Backfill(context.Background(), userID, input)
	require.NoError(t, err)

	assert.Len(t, repo.samples, 2, "the retry inserts the samples exactly once")
	assert.Equal(t, []uuid.UUID{sess.ID}, queue.summaries)
}

// Same failure, but the trigger is the client giving up: the request context is
// cancelled while the chunk is being ingested.
func TestBackfill_CancelledContextLeavesNothingClaimed(t *testing.T) {
	t.Parallel()
	repo := newFakeRepo()
	queue := &fakeQueue{}
	svc := service.NewTelemetryService(service.TelemetryServiceDeps{Repo: repo, Queue: queue})
	userID := uuid.New()
	base := time.Now().Truncate(time.Second)
	input := finalChunk("recording-cancel", base, sampleAt(1, base))

	ctx, cancel := context.WithCancel(context.Background())
	repo.beforeCommit = func() error { cancel(); return nil }
	_, err := svc.Backfill(ctx, userID, input)
	require.ErrorIs(t, err, context.Canceled)

	assert.Empty(t, repo.chunks)
	assert.Empty(t, repo.samples)

	repo.beforeCommit = nil
	_, err = svc.Backfill(context.Background(), userID, input)
	require.NoError(t, err)
	assert.Len(t, repo.samples, 1)
	assert.Len(t, queue.summaries, 1)
}

// Two requests carrying one upload id can both miss the lookup and race to
// create the session. The loser must adopt the winner's session, not 500.
func TestBackfill_LosingTheFirstSeenRaceAdoptsTheWinner(t *testing.T) {
	t.Parallel()
	repo := newFakeRepo()
	svc := service.NewTelemetryService(service.TelemetryServiceDeps{Repo: repo})
	userID := uuid.New()
	base := time.Now().Truncate(time.Second)

	repo.raceCreate = true
	sess, err := svc.Backfill(context.Background(), userID,
		finalChunk("recording-race", base, sampleAt(1, base)))
	require.NoError(t, err)

	assert.Len(t, repo.sessions, 1, "exactly one session for the one recording")
	assert.Contains(t, repo.sessions, sess.ID)
	assert.Len(t, repo.samples, 1)
}

// A session that has a claimed chunk but no samples is the damage the original
// bug produced. Finalizing it must fail loudly so the app keeps its copy.
func TestBackfill_FinalizingASessionWithNoSamplesFails(t *testing.T) {
	t.Parallel()
	repo := newFakeRepo()
	queue := &fakeQueue{}
	svc := service.NewTelemetryService(service.TelemetryServiceDeps{Repo: repo, Queue: queue})
	userID := uuid.New()
	base := time.Now().Truncate(time.Second)
	input := finalChunk("recording-hollow", base, sampleAt(1, base))

	// Hand-build the damaged state: session and claimed chunk, no samples.
	uploadID := "recording-hollow"
	hollow, err := repo.CreateBackfillSession(context.Background(), userID, nil, nil, model.SessionTypeCircuit, base, &uploadID)
	require.NoError(t, err)
	repo.chunks[fmt.Sprintf("%s:%d", hollow.ID, 0)] = true

	_, err = svc.Backfill(context.Background(), userID, input)
	require.Error(t, err, "a 2xx here is what makes the app delete the drive")
	assert.Empty(t, queue.summaries)
}

func TestListSessionChanges_ResyncWhenTheServerCannotVouchForADelta(t *testing.T) {
	svc := service.NewTelemetryService(service.TelemetryServiceDeps{Repo: newFakeRepo()})
	user := uuid.New()
	now := time.Now()
	tooOld := now.Add(-model.SessionDeletionRetention - time.Hour)
	future := now.Add(time.Hour)

	for name, since := range map[string]*time.Time{
		"no since":        nil,
		"older than 30 d": &tooOld,
		"in the future":   &future,
	} {
		resp, err := svc.ListSessionChanges(context.Background(), user, since, "")
		require.NoError(t, err, name)
		assert.True(t, resp.ResyncRequired, name)
		assert.Empty(t, resp.Sessions, name)
		assert.Empty(t, resp.DeletedIDs, name)
		assert.WithinDuration(t, now, resp.ServerTime, time.Minute, name)
	}
}

func TestListSessionChanges_ReturnsTheDeltaAndServerTime(t *testing.T) {
	repo := newFakeRepo()
	gone := uuid.New()
	repo.changes = []model.Session{{ID: uuid.New()}}
	repo.deletions = []uuid.UUID{gone}
	svc := service.NewTelemetryService(service.TelemetryServiceDeps{Repo: repo})
	since := time.Now().Add(-48 * time.Hour)

	resp, err := svc.ListSessionChanges(context.Background(), uuid.New(), &since, "")

	require.NoError(t, err)
	assert.False(t, resp.ResyncRequired)
	assert.Len(t, resp.Sessions, 1)
	assert.Equal(t, []uuid.UUID{gone}, resp.DeletedIDs)
	assert.True(t, resp.ServerTime.After(since))
}

func TestListSessionChanges_PagesAndKeepsOneServerTimeAcrossThem(t *testing.T) {
	repo := newFakeRepo()
	for i := 0; i < 450; i++ {
		repo.changes = append(repo.changes, model.Session{ID: uuid.New(), UpdatedAt: time.Now()})
	}
	repo.deletions = []uuid.UUID{uuid.New()}
	svc := service.NewTelemetryService(service.TelemetryServiceDeps{Repo: repo})
	since := time.Now().Add(-time.Hour)
	ctx := context.Background()

	first, err := svc.ListSessionChanges(ctx, uuid.New(), &since, "")
	require.NoError(t, err)
	require.False(t, first.ResyncRequired)
	assert.Len(t, first.Sessions, 200)
	assert.Len(t, first.DeletedIDs, 1, "deletions come with the first page")
	require.NotEmpty(t, first.NextCursor)

	second, err := svc.ListSessionChanges(ctx, uuid.New(), &since, first.NextCursor)
	require.NoError(t, err)
	assert.Len(t, second.Sessions, 200)
	assert.Empty(t, second.DeletedIDs, "and only with the first")
	assert.Equal(t, first.ServerTime, second.ServerTime, "one walk reports one server time")
	assert.Equal(t, repo.changes[200].ID, second.Sessions[0].ID, "no row repeated or skipped at the boundary")
	require.NotEmpty(t, second.NextCursor)

	third, err := svc.ListSessionChanges(ctx, uuid.New(), &since, second.NextCursor)
	require.NoError(t, err)
	assert.Len(t, third.Sessions, 50)
	assert.Empty(t, third.NextCursor, "the last page says there is no more")
	assert.Equal(t, first.ServerTime, third.ServerTime)
}

func TestListSessionChanges_AnUnreadableCursorIsABadRequest(t *testing.T) {
	svc := service.NewTelemetryService(service.TelemetryServiceDeps{Repo: newFakeRepo()})

	_, err := svc.ListSessionChanges(context.Background(), uuid.New(), nil, "not-a-cursor")

	assert.ErrorIs(t, err, model.ErrBadRequest)
}

func TestListSessionChanges_ResyncWhenTooManyWereDeletedForOneResponse(t *testing.T) {
	repo := newFakeRepo()
	for i := 0; i < 10001; i++ {
		repo.deletions = append(repo.deletions, uuid.New())
	}
	svc := service.NewTelemetryService(service.TelemetryServiceDeps{Repo: repo})
	since := time.Now().Add(-time.Hour)

	resp, err := svc.ListSessionChanges(context.Background(), uuid.New(), &since, "")

	require.NoError(t, err)
	assert.True(t, resp.ResyncRequired)
	assert.Empty(t, resp.DeletedIDs)
}

// ── Client-supplied lap timing ───────────────────────────────────────────────

// lapOf builds one closed lap of client timing.
func lapOf(number int, startedAt time.Time, duration time.Duration) model.BackfillLapInput {
	ended := startedAt.Add(duration)
	ms := int(duration.Milliseconds())
	return model.BackfillLapInput{
		LapNumber:  number,
		StartedAt:  startedAt,
		EndedAt:    &ended,
		DurationMS: &ms,
	}
}

// The device timed the lap at full GPS rate; the samples are a sparse record of
// it. Where the two disagree the device wins, or the API reports a lap time the
// driver never saw.
func TestBackfill_ClientLapTimingOverridesSampleBounds(t *testing.T) {
	t.Parallel()
	repo := newFakeRepo()
	svc := service.NewTelemetryService(service.TelemetryServiceDeps{Repo: repo})
	now := time.Now()

	lapStart := now.Add(-5 * time.Minute)
	lastSample := lapStart.Add(90 * time.Second)

	// The crossing happened 120ms after the final sample was written.
	const trueLap = 90*time.Second + 120*time.Millisecond

	_, err := svc.Backfill(context.Background(), uuid.New(), model.BackfillSessionInput{
		SessionType: model.SessionTypeCircuit,
		StartedAt:   now.Add(-10 * time.Minute),
		EndedAt:     now,
		Laps:        []model.BackfillLapInput{lapOf(1, lapStart, trueLap)},
		Samples: []model.IngestSampleInput{
			{LapNumber: 1, RecordedAt: lapStart, ElapsedS: 0},
			{LapNumber: 1, RecordedAt: lastSample, ElapsedS: 90},
		},
	})
	require.NoError(t, err)

	lap := findLap(t, repo, 1)
	require.NotNil(t, lap.DurationMS)
	assert.Equal(t, int(trueLap.Milliseconds()), *lap.DurationMS,
		"the device's own duration should be stored, not the span of its samples")
	require.NotNil(t, lap.EndedAt)
	assert.True(t, lap.EndedAt.After(lastSample), "the lap ends at the crossing, after the last sample")
}

// The in-lap: the client says this lap never closed, and only the client can.
func TestBackfill_UnclosedClientLapStaysOpenAndClassifiesAsIn(t *testing.T) {
	t.Parallel()
	repo := newFakeRepo()
	svc := service.NewTelemetryService(service.TelemetryServiceDeps{Repo: repo})
	now := time.Now()

	lap1Start := now.Add(-5 * time.Minute)
	inLapStart := lap1Start.Add(90 * time.Second)

	_, err := svc.Backfill(context.Background(), uuid.New(), model.BackfillSessionInput{
		SessionType: model.SessionTypeCircuit,
		StartedAt:   now.Add(-10 * time.Minute),
		EndedAt:     now,
		Laps: []model.BackfillLapInput{
			lapOf(1, lap1Start, 90*time.Second),
			{LapNumber: 2, StartedAt: inLapStart},
		},
		Samples: []model.IngestSampleInput{
			{LapNumber: 1, RecordedAt: lap1Start, ElapsedS: 0},
			{LapNumber: 1, RecordedAt: inLapStart, ElapsedS: 90},
			{LapNumber: 2, RecordedAt: inLapStart, ElapsedS: 90},
			{LapNumber: 2, RecordedAt: inLapStart.Add(40 * time.Second), ElapsedS: 130},
		},
	})
	require.NoError(t, err)

	in := findLap(t, repo, 2)
	assert.Nil(t, in.EndedAt, "an unclosed lap must not be given an end")
	assert.Nil(t, in.DurationMS, "an unclosed lap has no duration")

	// And the classifier must call it what it is. Left closed, its 40s would
	// undercut the 90s racing lap and become the session's best.
	quality, _ := classifyOne(in)
	assert.Equal(t, model.LapQualityIn, quality)

	assert.NotNil(t, findLap(t, repo, 1).EndedAt, "the completed lap still closes")
}

// Absent laps are the older-client path, and must keep working exactly as before.
func TestBackfill_WithoutClientLapsFallsBackToSampleBounds(t *testing.T) {
	t.Parallel()
	repo := newFakeRepo()
	svc := service.NewTelemetryService(service.TelemetryServiceDeps{Repo: repo})
	now := time.Now()

	lapStart := now.Add(-5 * time.Minute)
	lapEnd := lapStart.Add(90 * time.Second)

	_, err := svc.Backfill(context.Background(), uuid.New(), model.BackfillSessionInput{
		SessionType: model.SessionTypeCircuit,
		StartedAt:   now.Add(-10 * time.Minute),
		EndedAt:     now,
		Samples: []model.IngestSampleInput{
			{LapNumber: 1, RecordedAt: lapStart, ElapsedS: 0},
			{LapNumber: 1, RecordedAt: lapEnd, ElapsedS: 90},
		},
	})
	require.NoError(t, err)

	lap := findLap(t, repo, 1)
	require.NotNil(t, lap.EndedAt)
	assert.True(t, lap.EndedAt.Equal(lapEnd))
	require.NotNil(t, lap.DurationMS)
	assert.Equal(t, 90_000, *lap.DurationMS)
}

// A recording that stops one sample past the line leaves a lap with no time.
func TestBackfill_SingleSampleLapStaysUnclosed(t *testing.T) {
	t.Parallel()
	repo := newFakeRepo()
	svc := service.NewTelemetryService(service.TelemetryServiceDeps{Repo: repo})
	now := time.Now()
	start := now.Add(-5 * time.Minute)
	tail := start.Add(90 * time.Second)

	_, err := svc.Backfill(context.Background(), uuid.New(), model.BackfillSessionInput{
		SessionType: model.SessionTypeCircuit,
		StartedAt:   start,
		EndedAt:     now,
		Samples: []model.IngestSampleInput{
			{LapNumber: 1, RecordedAt: start, ElapsedS: 0},
			{LapNumber: 1, RecordedAt: tail.Add(-100 * time.Millisecond), ElapsedS: 89.9},
			{LapNumber: 2, RecordedAt: tail, ElapsedS: 90},
		},
	})
	require.NoError(t, err)

	require.NotNil(t, findLap(t, repo, 1).DurationMS)
	last := findLap(t, repo, 2)
	assert.Nil(t, last.EndedAt)
	assert.Nil(t, last.DurationMS)
}

// A lap the client did not describe still gets its bounds from the samples, so
// a partial laps array cannot leave laps untimed.
func TestBackfill_LapsNotDescribedByTheClientFallBackIndividually(t *testing.T) {
	t.Parallel()
	repo := newFakeRepo()
	svc := service.NewTelemetryService(service.TelemetryServiceDeps{Repo: repo})
	now := time.Now()

	lap1Start := now.Add(-5 * time.Minute)
	lap2Start := lap1Start.Add(90 * time.Second)
	lap2End := lap2Start.Add(88 * time.Second)

	_, err := svc.Backfill(context.Background(), uuid.New(), model.BackfillSessionInput{
		SessionType: model.SessionTypeCircuit,
		StartedAt:   now.Add(-10 * time.Minute),
		EndedAt:     now,
		Laps:        []model.BackfillLapInput{lapOf(1, lap1Start, 90*time.Second)},
		Samples: []model.IngestSampleInput{
			{LapNumber: 1, RecordedAt: lap1Start, ElapsedS: 0},
			{LapNumber: 1, RecordedAt: lap2Start, ElapsedS: 90},
			{LapNumber: 2, RecordedAt: lap2Start, ElapsedS: 90},
			{LapNumber: 2, RecordedAt: lap2End, ElapsedS: 178},
		},
	})
	require.NoError(t, err)

	lap2 := findLap(t, repo, 2)
	require.NotNil(t, lap2.EndedAt, "an undescribed lap still closes from its samples")
	assert.True(t, lap2.EndedAt.Equal(lap2End))
}

// Bad timing does not stay in its own session: it writes a personal best and
// becomes the benchmark later sessions are scored against. Reject it loudly.
func TestBackfill_RejectsMalformedClientLaps(t *testing.T) {
	t.Parallel()
	now := time.Now()
	start := now.Add(-5 * time.Minute)
	ended := start.Add(90 * time.Second)
	negative, positive := -1, 90_000

	cases := map[string][]model.BackfillLapInput{
		"negative lap number": {{LapNumber: -1, StartedAt: start}},
		"missing start":       {{LapNumber: 1}},
		"duplicate lap":       {lapOf(1, start, time.Minute), lapOf(1, start, time.Minute)},
		"end before start": {{
			LapNumber: 1, StartedAt: ended, EndedAt: &start,
		}},
		// A duration is a claim the lap closed, so it cannot come without one.
		"duration without end": {{
			LapNumber: 1, StartedAt: start, DurationMS: &positive,
		}},
		"non-positive duration": {{
			LapNumber: 1, StartedAt: start, EndedAt: &ended, DurationMS: &negative,
		}},
		// An unclosed lap ends the session, so one in the middle means the
		// client mislabelled a crossing and a real lap would vanish.
		"unclosed lap in the middle": {
			{LapNumber: 1, StartedAt: start},
			lapOf(2, ended, time.Minute),
		},
		"two unclosed laps": {
			{LapNumber: 1, StartedAt: start},
			{LapNumber: 2, StartedAt: ended},
		},
	}

	for name, laps := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			svc := service.NewTelemetryService(service.TelemetryServiceDeps{Repo: newFakeRepo()})
			_, err := svc.Backfill(context.Background(), uuid.New(), model.BackfillSessionInput{
				SessionType: model.SessionTypeCircuit,
				StartedAt:   now.Add(-10 * time.Minute),
				EndedAt:     now,
				Laps:        laps,
				Samples:     []model.IngestSampleInput{sampleInput(1)},
			})
			require.Error(t, err)
			assert.True(t, errors.Is(err, model.ErrBadRequest), "want ErrBadRequest, got %v", err)
		})
	}
}

// findLap returns the stored lap with the given number, failing the test if the
// backfill never created it.
func findLap(t *testing.T, repo *fakeTelemetryRepo, lapNumber int) *model.Lap {
	t.Helper()
	for _, l := range repo.laps {
		if l.LapNumber == lapNumber {
			return l
		}
	}
	t.Fatalf("lap %d was never created", lapNumber)
	return nil
}

// classifyOne runs the real classifier over a single lap. The telemetry rules
// are skipped for a lap with no samples, which leaves the timing rules — the
// ones that decide out and in — deciding on their own.
func classifyOne(lap *model.Lap) (quality, reason string) {
	out := service.ClassifyLaps([]model.Lap{*lap}, nil, 0, service.DefaultLapClassifierParams())
	if out[0].QualityReason != nil {
		reason = *out[0].QualityReason
	}
	return out[0].Quality, reason
}
