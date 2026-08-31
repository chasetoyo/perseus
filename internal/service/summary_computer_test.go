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

// openLap is a lap the timer never closed — no finish-line crossing, so no
// EndedAt and no duration.
func openLap(sessionID uuid.UUID, lapNum int) model.Lap {
	return model.Lap{
		ID:        uuid.New(),
		SessionID: sessionID,
		LapNumber: lapNum,
		StartedAt: time.Now(),
	}
}

func speedSample(sessionID uuid.UUID, lapNum int, speedMPH, accelY float64) model.TelemetrySample {
	return telemetryAt(sessionID, lapNum, 0, speedMPH, accelY)
}

func telemetryAt(sessionID uuid.UUID, lapNum int, elapsedS, speedMPH, accelY float64) model.TelemetrySample {
	ln := lapNum
	return model.TelemetrySample{
		ID:        uuid.New(),
		SessionID: sessionID,
		LapNumber: &ln,
		ElapsedS:  elapsedS,
		SpeedMPH:  speedMPH,
		AccelY:    accelY,
		AccelZ:    1.0,
	}
}

// lateralSweep builds one lap of samples at the given rate whose lateral
// acceleration follows the same physical ramp regardless of sample rate: the
// same total load applied over the same duration, just sampled more or less
// finely.
func lateralSweep(sessionID uuid.UUID, hz float64, durationS, peakG float64) []model.TelemetrySample {
	dt := 1.0 / hz
	var out []model.TelemetrySample
	for t := 0.0; t <= durationS; t += dt {
		out = append(out, telemetryAt(sessionID, 1, t, 60.0, peakG*t/durationS))
	}
	return out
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
	require.NotNil(t, s.ScoreOverall)
	assert.GreaterOrEqual(t, *s.ScoreConsistency, 0.0)
	assert.LessOrEqual(t, *s.ScoreConsistency, 10.0)
	assert.GreaterOrEqual(t, *s.ScoreOverall, 0.0)
	assert.LessOrEqual(t, *s.ScoreOverall, 10.0)
	assert.NotNil(t, s.ComputedAt)
	assert.Equal(t, model.ScoreVersionV15, s.ScoreVersion)
}

// ── Compute — the null policy ─────────────────────────────────────────────────

func TestCompute_Performance_AlwaysNullWithReason(t *testing.T) {
	t.Parallel()
	sessionID := uuid.New()
	repo := newFakeSummaryRepo()
	repo.laps = []model.Lap{closedLap(sessionID, 1, 90000), closedLap(sessionID, 2, 90000)}
	repo.samples = []model.TelemetrySample{
		telemetryAt(sessionID, 1, 0.0, 85.0, 0.0),
		telemetryAt(sessionID, 1, 0.1, 85.0, 0.0),
	}

	computer := service.NewSummaryComputer(repo, newFakeSummaryRedis(), nil)
	require.NoError(t, computer.Compute(context.Background(), sessionID))

	s := repo.summaries[sessionID]
	assert.Nil(t, s.ScorePerformance,
		"no honest reference exists in v1.5 — the 85 mph constant measured track length, not driving")
	assert.Equal(t, model.ReasonNoReference, s.ScoreReasons["score_performance"])
}

func TestCompute_OneLap_ConsistencyIsNullNotNeutral(t *testing.T) {
	t.Parallel()
	sessionID := uuid.New()
	repo := newFakeSummaryRepo()
	repo.laps = []model.Lap{closedLap(sessionID, 1, 90000)}
	repo.samples = []model.TelemetrySample{speedSample(sessionID, 1, 80.0, 0.0)}

	computer := service.NewSummaryComputer(repo, newFakeSummaryRedis(), nil)
	require.NoError(t, computer.Compute(context.Background(), sessionID))

	s := repo.summaries[sessionID]
	assert.Nil(t, s.ScoreConsistency, "one lap has no spread to measure")
	assert.Equal(t, model.ReasonInsufficientLaps, s.ScoreReasons["score_consistency"])
}

func TestCompute_NoScorableInputs_AllScoresNull(t *testing.T) {
	t.Parallel()
	sessionID := uuid.New()
	repo := newFakeSummaryRepo()

	computer := service.NewSummaryComputer(repo, newFakeSummaryRedis(), nil)
	require.NoError(t, computer.Compute(context.Background(), sessionID))

	s := repo.summaries[sessionID]
	assert.Nil(t, s.ScoreConsistency)
	assert.Nil(t, s.ScoreHandling)
	assert.Nil(t, s.ScorePerformance)
	assert.Nil(t, s.ScoreOverall, "overall with no inputs is null, never a middle value")
	assert.Equal(t, model.ReasonNoSubscores, s.ScoreReasons["score_overall"])
}

func TestCompute_UnclosedFinalLap_ExcludedFromStatsAndScores(t *testing.T) {
	t.Parallel()
	sessionID := uuid.New()
	repo := newFakeSummaryRepo()
	repo.laps = []model.Lap{
		openLap(sessionID, 0), // out-lap
		closedLap(sessionID, 1, 90000),
		closedLap(sessionID, 2, 90000),
		openLap(sessionID, 3), // driver stopped the timer mid-lap
	}

	computer := service.NewSummaryComputer(repo, newFakeSummaryRedis(), nil)
	require.NoError(t, computer.Compute(context.Background(), sessionID))

	s := repo.summaries[sessionID]
	require.NotNil(t, s.LapCount)
	assert.Equal(t, 2, *s.LapCount, "out-lap and unclosed final lap are not scorable laps")
	require.NotNil(t, s.ScoreConsistency)
	assert.InDelta(t, 10.0, *s.ScoreConsistency, 0.001)
}

func TestCompute_OverallRenormalisesOverNonNullSubscores(t *testing.T) {
	t.Parallel()
	sessionID := uuid.New()
	repo := newFakeSummaryRepo()
	// Identical laps → consistency 10. No samples → handling null. Performance
	// is always null in v1.5, so consistency is the only surviving sub-score
	// and overall must equal it rather than being dragged toward a default.
	repo.laps = []model.Lap{
		closedLap(sessionID, 1, 90000),
		closedLap(sessionID, 2, 90000),
	}

	computer := service.NewSummaryComputer(repo, newFakeSummaryRedis(), nil)
	require.NoError(t, computer.Compute(context.Background(), sessionID))

	s := repo.summaries[sessionID]
	require.NotNil(t, s.ScoreOverall)
	assert.InDelta(t, 10.0, *s.ScoreOverall, 0.001)
}

// ── Compute — handling is sample-rate invariant ───────────────────────────────

func TestCompute_HandlingScore_IndependentOfSampleRate(t *testing.T) {
	t.Parallel()

	score := func(hz float64) float64 {
		sessionID := uuid.New()
		repo := newFakeSummaryRepo()
		repo.laps = []model.Lap{closedLap(sessionID, 1, 90000)}
		repo.samples = lateralSweep(sessionID, hz, 4.0, 1.0)

		computer := service.NewSummaryComputer(repo, newFakeSummaryRedis(), nil)
		require.NoError(t, computer.Compute(context.Background(), sessionID))
		s := repo.summaries[sessionID]
		require.NotNil(t, s.ScoreHandling)
		return *s.ScoreHandling
	}

	at10Hz, at20Hz := score(10), score(20)
	assert.InDelta(t, at10Hz, at20Hz, 0.001,
		"identical driving must score identically on a 10 Hz and a 20 Hz device")
}

func TestCompute_HandlingScore_IgnoresPairsAcrossSampleGaps(t *testing.T) {
	t.Parallel()
	sessionID := uuid.New()
	repo := newFakeSummaryRepo()
	repo.laps = []model.Lap{closedLap(sessionID, 1, 90000)}
	repo.samples = []model.TelemetrySample{
		telemetryAt(sessionID, 1, 0.0, 60.0, 0.0),
		telemetryAt(sessionID, 1, 0.1, 60.0, 0.0),
		// A 30-second dropout. The lateral load differs across it, but that
		// difference is not a rate of change.
		telemetryAt(sessionID, 1, 30.1, 60.0, 1.0),
	}

	computer := service.NewSummaryComputer(repo, newFakeSummaryRedis(), nil)
	require.NoError(t, computer.Compute(context.Background(), sessionID))

	s := repo.summaries[sessionID]
	require.NotNil(t, s.ScoreHandling)
	assert.InDelta(t, 10.0, *s.ScoreHandling, 0.001,
		"only the one steady in-window pair counts")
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
	assert.Nil(t, s.ScoreConsistency, "no racing laps → consistency null, not neutral")
	assert.Equal(t, model.ReasonInsufficientLaps, s.ScoreReasons["score_consistency"])
	assert.Nil(t, s.ScorePerformance, "no racing-lap samples → performance null, not neutral")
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
	assert.Nil(t, s.ScoreHandling, "no samples → handling null, not neutral")
	assert.Equal(t, model.ReasonInsufficientSamples, s.ScoreReasons["score_handling"])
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
