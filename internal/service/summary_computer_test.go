package service_test

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"perseus/internal/model"
	"perseus/internal/service"
)

// ── Fakes ─────────────────────────────────────────────────────────────────────

type fakeSummaryRepo struct {
	mu           sync.Mutex
	summaries    map[uuid.UUID]*model.SessionSummary
	laps         []model.Lap
	samples      []model.TelemetrySample
	upsertCh     chan struct{}
	upsertedOnce sync.Once
}

func newFakeSummaryRepo() *fakeSummaryRepo {
	return &fakeSummaryRepo{
		summaries: make(map[uuid.UUID]*model.SessionSummary),
		upsertCh:  make(chan struct{}),
	}
}

func (f *fakeSummaryRepo) GetSummaryBySessionID(_ context.Context, id uuid.UUID) (*model.SessionSummary, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if s, ok := f.summaries[id]; ok {
		return s, nil
	}
	return nil, model.ErrNotFound
}

func (f *fakeSummaryRepo) UpsertSummary(_ context.Context, s *model.SessionSummary) error {
	f.mu.Lock()
	f.summaries[s.SessionID] = s
	f.mu.Unlock()
	f.upsertedOnce.Do(func() { close(f.upsertCh) })
	return nil
}

func (f *fakeSummaryRepo) GetAllSamplesForSession(_ context.Context, _ uuid.UUID) ([]model.TelemetrySample, error) {
	return f.samples, nil
}

func (f *fakeSummaryRepo) ListLapsBySessionID(_ context.Context, _ uuid.UUID) ([]model.Lap, error) {
	return f.laps, nil
}

type fakeSummaryRedis struct {
	mu    sync.Mutex
	locks map[string]bool
}

func newFakeSummaryRedis() *fakeSummaryRedis {
	return &fakeSummaryRedis{locks: make(map[string]bool)}
}

func (f *fakeSummaryRedis) SetNX(_ context.Context, key string, _ interface{}, _ time.Duration) *redis.BoolCmd {
	f.mu.Lock()
	defer f.mu.Unlock()
	cmd := redis.NewBoolCmd(context.Background())
	if f.locks[key] {
		cmd.SetVal(false)
		return cmd
	}
	f.locks[key] = true
	cmd.SetVal(true)
	return cmd
}

func (f *fakeSummaryRedis) Del(_ context.Context, keys ...string) *redis.IntCmd {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, k := range keys {
		delete(f.locks, k)
	}
	cmd := redis.NewIntCmd(context.Background())
	cmd.SetVal(int64(len(keys)))
	return cmd
}

func (f *fakeSummaryRedis) hasLock(key string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.locks[key]
}

// ── Helpers ───────────────────────────────────────────────────────────────────

func closedLap(sessionID uuid.UUID, lapNum, durationMS int) model.Lap {
	now := time.Now()
	return model.Lap{
		ID:         uuid.New(),
		SessionID:  sessionID,
		LapNumber:  lapNum,
		StartedAt:  now.Add(-time.Duration(durationMS) * time.Millisecond),
		EndedAt:    &now,
		DurationMS: &durationMS,
	}
}

func speedSample(sessionID uuid.UUID, lapNum int, speedMPH, accelY float64) model.TelemetrySample {
	ln := lapNum
	return model.TelemetrySample{
		ID:        uuid.New(),
		SessionID: sessionID,
		LapNumber: &ln,
		SpeedMPH:  speedMPH,
		AccelY:    accelY,
		AccelZ:    1.0,
	}
}

// ── DispatchIfAbsent ──────────────────────────────────────────────────────────

func TestDispatchIfAbsent_SummaryAlreadyExists_NoOp(t *testing.T) {
	t.Parallel()
	sessionID := uuid.New()
	repo := newFakeSummaryRepo()
	rdb := newFakeSummaryRedis()

	existing := &model.SessionSummary{ID: uuid.New(), SessionID: sessionID}
	repo.summaries[sessionID] = existing

	computer := service.NewSummaryComputer(repo, rdb, nil)
	err := computer.DispatchIfAbsent(context.Background(), sessionID)
	require.NoError(t, err)
	assert.False(t, rdb.hasLock("summary:lock:"+sessionID.String()), "lock should not be acquired when summary exists")
}

func TestDispatchIfAbsent_LockAlreadyHeld_NoOp(t *testing.T) {
	t.Parallel()
	sessionID := uuid.New()
	repo := newFakeSummaryRepo()
	rdb := newFakeSummaryRedis()
	rdb.locks["summary:lock:"+sessionID.String()] = true

	computer := service.NewSummaryComputer(repo, rdb, nil)
	err := computer.DispatchIfAbsent(context.Background(), sessionID)
	require.NoError(t, err)

	select {
	case <-repo.upsertCh:
		t.Fatal("UpsertSummary should not be called when lock is already held")
	case <-time.After(100 * time.Millisecond):
	}
}

func TestDispatchIfAbsent_AcquiresLock_ComputesAndReleasesLock(t *testing.T) {
	t.Parallel()
	sessionID := uuid.New()
	repo := newFakeSummaryRepo()
	repo.laps = []model.Lap{closedLap(sessionID, 1, 90000)}
	repo.samples = []model.TelemetrySample{speedSample(sessionID, 1, 80.0, 0.1)}
	rdb := newFakeSummaryRedis()

	computer := service.NewSummaryComputer(repo, rdb, nil)
	err := computer.DispatchIfAbsent(context.Background(), sessionID)
	require.NoError(t, err)

	select {
	case <-repo.upsertCh:
	case <-time.After(2 * time.Second):
		t.Fatal("compute goroutine did not complete within 2s")
	}

	assert.False(t, rdb.hasLock("summary:lock:"+sessionID.String()), "lock should be released after successful compute")

	repo.mu.Lock()
	summary := repo.summaries[sessionID]
	repo.mu.Unlock()
	require.NotNil(t, summary)
	assert.Equal(t, sessionID, summary.SessionID)
}

// ── Compute — stats ───────────────────────────────────────────────────────────

func TestCompute_NormalSession_CorrectStats(t *testing.T) {
	t.Parallel()
	sessionID := uuid.New()
	repo := newFakeSummaryRepo()
	d1, d2, d3 := 90000, 92000, 88000
	repo.laps = []model.Lap{
		closedLap(sessionID, 1, d1),
		closedLap(sessionID, 2, d2),
		closedLap(sessionID, 3, d3),
	}
	repo.samples = []model.TelemetrySample{
		speedSample(sessionID, 1, 110.0, 0.0),
		speedSample(sessionID, 1, 75.0, 0.5),
		speedSample(sessionID, 2, 95.0, -0.3),
	}

	computer := service.NewSummaryComputer(repo, newFakeSummaryRedis(), nil)
	err := computer.Compute(context.Background(), sessionID)
	require.NoError(t, err)

	s := repo.summaries[sessionID]
	require.NotNil(t, s)

	require.NotNil(t, s.BestLapMS)
	assert.Equal(t, 88000, *s.BestLapMS)

	require.NotNil(t, s.AvgLapMS)
	assert.Equal(t, 90000, *s.AvgLapMS)

	require.NotNil(t, s.LapCount)
	assert.Equal(t, 3, *s.LapCount)

	require.NotNil(t, s.TotalTimeMS)
	assert.Equal(t, 270000, *s.TotalTimeMS)

	require.NotNil(t, s.TopSpeedMPH)
	assert.InDelta(t, 110.0, *s.TopSpeedMPH, 0.001)

	require.NotNil(t, s.ScoreConsistency)
	require.NotNil(t, s.ScoreHandling)
	require.NotNil(t, s.ScorePerformance)
	require.NotNil(t, s.ScoreOverall)
	assert.GreaterOrEqual(t, *s.ScoreConsistency, 0.0)
	assert.LessOrEqual(t, *s.ScoreConsistency, 10.0)
	assert.GreaterOrEqual(t, *s.ScoreOverall, 0.0)
	assert.LessOrEqual(t, *s.ScoreOverall, 10.0)
	assert.NotNil(t, s.ComputedAt)
}

func TestCompute_OneLap_ConsistencyIsNeutral(t *testing.T) {
	t.Parallel()
	sessionID := uuid.New()
	repo := newFakeSummaryRepo()
	repo.laps = []model.Lap{closedLap(sessionID, 1, 90000)}
	repo.samples = []model.TelemetrySample{speedSample(sessionID, 1, 80.0, 0.0)}

	computer := service.NewSummaryComputer(repo, newFakeSummaryRedis(), nil)
	require.NoError(t, computer.Compute(context.Background(), sessionID))

	s := repo.summaries[sessionID]
	require.NotNil(t, s.ScoreConsistency)
	assert.InDelta(t, 5.0, *s.ScoreConsistency, 0.001, "single lap → consistency neutral 5.0")
}

func TestCompute_NoRacingLaps_StatsAreNil(t *testing.T) {
	t.Parallel()
	sessionID := uuid.New()
	repo := newFakeSummaryRepo()
	repo.laps = []model.Lap{{ID: uuid.New(), SessionID: sessionID, LapNumber: 0, StartedAt: time.Now()}}
	repo.samples = []model.TelemetrySample{speedSample(sessionID, 0, 20.0, 0.0)}

	computer := service.NewSummaryComputer(repo, newFakeSummaryRedis(), nil)
	require.NoError(t, computer.Compute(context.Background(), sessionID))

	s := repo.summaries[sessionID]
	assert.Nil(t, s.BestLapMS, "no racing laps → BestLapMS nil")
	assert.Nil(t, s.LapCount, "no racing laps → LapCount nil")
	require.NotNil(t, s.ScoreConsistency)
	assert.InDelta(t, 5.0, *s.ScoreConsistency, 0.001)
	require.NotNil(t, s.ScorePerformance)
	assert.InDelta(t, 5.0, *s.ScorePerformance, 0.001, "no racing-lap samples → performance neutral")
}

func TestCompute_NoSamples_TopStatsAreNil(t *testing.T) {
	t.Parallel()
	sessionID := uuid.New()
	repo := newFakeSummaryRepo()
	repo.laps = []model.Lap{closedLap(sessionID, 1, 90000)}

	computer := service.NewSummaryComputer(repo, newFakeSummaryRedis(), nil)
	require.NoError(t, computer.Compute(context.Background(), sessionID))

	s := repo.summaries[sessionID]
	assert.Nil(t, s.TopSpeedMPH)
	assert.Nil(t, s.TopAccelG)
	require.NotNil(t, s.ScoreHandling)
	assert.InDelta(t, 5.0, *s.ScoreHandling, 0.001, "no samples → handling neutral")
}

func TestCompute_ConsistencyScore_ZeroVariance_Returns10(t *testing.T) {
	t.Parallel()
	sessionID := uuid.New()
	repo := newFakeSummaryRepo()
	repo.laps = []model.Lap{
		closedLap(sessionID, 1, 90000),
		closedLap(sessionID, 2, 90000),
		closedLap(sessionID, 3, 90000),
	}

	computer := service.NewSummaryComputer(repo, newFakeSummaryRedis(), nil)
	require.NoError(t, computer.Compute(context.Background(), sessionID))

	s := repo.summaries[sessionID]
	require.NotNil(t, s.ScoreConsistency)
	assert.InDelta(t, 10.0, *s.ScoreConsistency, 0.001)
}

// ── failingUpsertRepo ─────────────────────────────────────────────────────────

type failingUpsertRepo struct {
	*fakeSummaryRepo
}

func (f *failingUpsertRepo) UpsertSummary(_ context.Context, _ *model.SessionSummary) error {
	return fmt.Errorf("simulated upsert failure")
}

func TestDispatchIfAbsent_ComputeFails_LockReleased(t *testing.T) {
	t.Parallel()
	sessionID := uuid.New()
	base := newFakeSummaryRepo()
	base.laps = []model.Lap{closedLap(sessionID, 1, 90000)}
	repo := &failingUpsertRepo{base}
	rdb := newFakeSummaryRedis()

	// failingUpsertRepo.UpsertSummary always errors, so Compute will fail.
	// The lock should still be released via defer.
	computer := service.NewSummaryComputer(repo, rdb, nil)
	err := computer.DispatchIfAbsent(context.Background(), sessionID)
	require.NoError(t, err)

	// Give goroutine time to run and fail
	time.Sleep(200 * time.Millisecond)

	assert.False(t, rdb.hasLock("summary:lock:"+sessionID.String()),
		"lock must be released even after compute failure")
}

func TestCompute_PerformanceScore_At85MphAvg_Returns10(t *testing.T) {
	t.Parallel()
	sessionID := uuid.New()
	repo := newFakeSummaryRepo()
	repo.laps = []model.Lap{closedLap(sessionID, 1, 90000)}
	repo.samples = []model.TelemetrySample{
		speedSample(sessionID, 1, 85.0, 0.0),
		speedSample(sessionID, 1, 85.0, 0.0),
	}

	computer := service.NewSummaryComputer(repo, newFakeSummaryRedis(), nil)
	require.NoError(t, computer.Compute(context.Background(), sessionID))

	s := repo.summaries[sessionID]
	require.NotNil(t, s.ScorePerformance)
	assert.InDelta(t, 10.0, *s.ScorePerformance, 0.001)
}
