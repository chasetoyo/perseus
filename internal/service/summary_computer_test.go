package service_test

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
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
	mu          sync.Mutex
	summaries   map[uuid.UUID]*model.SessionSummary
	laps        []model.Lap
	samples     []model.TelemetrySample
	drivingLine *json.RawMessage
	splitLines  *json.RawMessage
	corners     *json.RawMessage

	// Captured Phase 1 pipeline writes.
	classifiedLaps  []model.Lap
	mappedSamples   []model.TelemetrySample
	frameRotation   *float64
	frameConfidence *float64
	storedSegments  []model.LapSegment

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

func (f *fakeSummaryRepo) UpdateLapQualities(_ context.Context, laps []model.Lap) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.classifiedLaps = laps
	return nil
}

func (f *fakeSummaryRepo) UpdateSampleDistances(_ context.Context, samples []model.TelemetrySample) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.mappedSamples = samples
	return nil
}

func (f *fakeSummaryRepo) UpdateSessionFrameAlignment(_ context.Context, _ uuid.UUID, rotationRad, confidence *float64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.frameRotation, f.frameConfidence = rotationRad, confidence
	return nil
}

func (f *fakeSummaryRepo) GetConfigGeometryForSession(_ context.Context, _ uuid.UUID) (*model.ConfigGeometry, error) {
	return &model.ConfigGeometry{
		DrivingLine: f.drivingLine,
		SplitLines:  f.splitLines,
		Corners:     f.corners,
	}, nil
}

func (f *fakeSummaryRepo) ReplaceSegmentsForSession(_ context.Context, _ uuid.UUID, segments []model.LapSegment) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.storedSegments = segments
	return nil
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

// flyingLapSamples builds a lap's worth of plausible telemetry: enough
// samples, at a real rate, with usable GPS accuracy and a speed that never
// suggests a standing start. The classifier judges coverage, so a fixture that
// wants a clean lap has to look like one.
func flyingLapSamples(sessionID uuid.UUID, lapNum, durationMS int, startElapsedS, topSpeedMPH float64) []model.TelemetrySample {
	const hz = 2.0
	count := int(float64(durationMS) / 1000.0 * hz)
	out := make([]model.TelemetrySample, 0, count)
	for i := 0; i < count; i++ {
		t := startElapsedS + float64(i)/hz
		// A gentle speed oscillation, so the lap has corners and straights
		// rather than reading as a constant-speed cruise.
		speed := topSpeedMPH - 20*math.Abs(math.Sin(float64(i)/8.0))
		s := telemetryAt(sessionID, lapNum, t, speed, 0.3*math.Sin(float64(i)/5.0))
		s.AccuracyM = 4.0
		out = append(out, s)
	}
	return out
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

	computer := service.NewSummaryComputer(repo, repo, rdb, nil)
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

	computer := service.NewSummaryComputer(repo, repo, rdb, nil)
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

	computer := service.NewSummaryComputer(repo, repo, rdb, nil)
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
	repo.samples = nil
	repo.samples = append(repo.samples, flyingLapSamples(sessionID, 1, d1, 0, 110.0)...)
	repo.samples = append(repo.samples, flyingLapSamples(sessionID, 2, d2, 90, 105.0)...)
	repo.samples = append(repo.samples, flyingLapSamples(sessionID, 3, d3, 182, 108.0)...)

	computer := service.NewSummaryComputer(repo, repo, newFakeSummaryRedis(), nil)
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

// ── Compute — the Phase 1 pipeline ────────────────────────────────────────────

func TestCompute_PersistsLapClassification(t *testing.T) {
	t.Parallel()
	sessionID := uuid.New()
	repo := newFakeSummaryRepo()
	repo.laps = []model.Lap{
		closedLap(sessionID, 0, 120000), // out-lap
		closedLap(sessionID, 1, 90000),
		openLap(sessionID, 2), // in-lap
	}

	computer := service.NewSummaryComputer(repo, repo, newFakeSummaryRedis(), nil)
	require.NoError(t, computer.Compute(context.Background(), sessionID))

	repo.mu.Lock()
	classified := repo.classifiedLaps
	repo.mu.Unlock()

	require.Len(t, classified, 3)
	byLap := map[int]string{}
	for _, l := range classified {
		byLap[l.LapNumber] = l.Quality
	}
	assert.Equal(t, model.LapQualityOut, byLap[0])
	assert.Equal(t, model.LapQualityClean, byLap[1])
	assert.Equal(t, model.LapQualityIn, byLap[2])

	// Only the clean lap should reach the summary.
	s := repo.summaries[sessionID]
	require.NotNil(t, s.LapCount)
	assert.Equal(t, 1, *s.LapCount)
}

func TestCompute_ScoresOnlyCleanLaps(t *testing.T) {
	t.Parallel()
	sessionID := uuid.New()
	repo := newFakeSummaryRepo()

	// Six tight laps plus one traffic lap. If the traffic lap reached the
	// scorer it would both wreck consistency and become the average.
	durations := []int{90000, 90500, 89800, 90200, 90100, 89900, 130000}
	for i, d := range durations {
		lapNum := i + 1
		repo.laps = append(repo.laps, closedLap(sessionID, lapNum, d))
		repo.samples = append(repo.samples, flyingLapSamples(sessionID, lapNum, d, float64(i*95), 100)...)
	}

	computer := service.NewSummaryComputer(repo, repo, newFakeSummaryRedis(), nil)
	require.NoError(t, computer.Compute(context.Background(), sessionID))

	s := repo.summaries[sessionID]
	require.NotNil(t, s.LapCount)
	assert.Equal(t, 6, *s.LapCount, "the traffic lap is excluded from the scored set")
	require.NotNil(t, s.AvgLapMS)
	assert.Less(t, *s.AvgLapMS, 91000, "average must not be dragged up by the traffic lap")
}

func TestCompute_PersistsFrameAlignment(t *testing.T) {
	t.Parallel()
	sessionID := uuid.New()
	repo := newFakeSummaryRepo()
	repo.laps = []model.Lap{closedLap(sessionID, 1, 90000)}
	repo.samples = mountedSession(math.Pi/4, 600, 0.5)

	computer := service.NewSummaryComputer(repo, repo, newFakeSummaryRedis(), nil)
	require.NoError(t, computer.Compute(context.Background(), sessionID))

	repo.mu.Lock()
	rotation, confidence := repo.frameRotation, repo.frameConfidence
	repo.mu.Unlock()

	require.NotNil(t, rotation, "a session with real acceleration should yield a rotation")
	require.NotNil(t, confidence)
	assert.InDelta(t, math.Pi/4, *rotation, 0.1)
	assert.Greater(t, *confidence, 0.3)
}

func TestCompute_NoDrivingLine_LeavesDistancesNull(t *testing.T) {
	t.Parallel()
	sessionID := uuid.New()
	repo := newFakeSummaryRepo()
	repo.laps = []model.Lap{closedLap(sessionID, 1, 90000)}
	repo.samples = []model.TelemetrySample{speedSample(sessionID, 1, 80, 0.1)}
	repo.drivingLine = nil // config has no geometry

	computer := service.NewSummaryComputer(repo, repo, newFakeSummaryRedis(), nil)
	require.NoError(t, computer.Compute(context.Background(), sessionID),
		"a config without geometry must never fail the summary")

	repo.mu.Lock()
	mapped := repo.mappedSamples
	repo.mu.Unlock()
	assert.Nil(t, mapped, "no line means no distance write at all")
	assert.NotNil(t, repo.summaries[sessionID], "the summary is still produced")
}

// ── Compute — Phase 2 segments ────────────────────────────────────────────────

// ovalSessionSamples drives a session round the test oval for the given number
// of laps, at a fixed rate, so the pipeline has real geometry to project onto.
func ovalSessionSamples(sessionID uuid.UUID, line []model.GeoPoint, laps, samplesPerLap int) []model.TelemetrySample {
	out := make([]model.TelemetrySample, 0, laps*samplesPerLap)
	elapsed := 0.0
	for lap := 1; lap <= laps; lap++ {
		for i := 0; i < samplesPerLap; i++ {
			p := line[(i*len(line))/samplesPerLap]
			ln := lap
			out = append(out, model.TelemetrySample{
				ID:        uuid.New(),
				SessionID: sessionID,
				LapNumber: &ln,
				ElapsedS:  elapsed,
				Lat:       p.Lat,
				Lng:       p.Lng,
				SpeedMPH:  80,
				AccuracyM: 4,
				AccelY:    0.3,
				AccelZ:    1.0,
			})
			elapsed += 0.1
		}
	}
	return out
}

func TestCompute_WithSplitLines_ProducesSegmentsAndTheoreticalBest(t *testing.T) {
	t.Parallel()
	sessionID := uuid.New()
	line := ovalLine(testCentre, 900, 200, 600)

	const samplesPerLap = 300
	repo := newFakeSummaryRepo()
	repo.samples = ovalSessionSamples(sessionID, line, 4, samplesPerLap)
	repo.drivingLine = rawJSON(t, map[string]any{"points": line})

	// Two split lines placed on the racing line, a third and two thirds round.
	third, twoThirds := line[len(line)/3], line[2*len(line)/3]
	repo.splitLines = rawJSON(t, [][]float64{
		{third.Lat, third.Lng, third.Lat, third.Lng},
		{twoThirds.Lat, twoThirds.Lng, twoThirds.Lat, twoThirds.Lng},
	})

	// Four laps of 30 s each, with lap 2 the quickest through the session.
	for lap := 1; lap <= 4; lap++ {
		l := closedLap(sessionID, lap, (samplesPerLap-1)*100)
		l.Quality = model.LapQualityClean
		repo.laps = append(repo.laps, l)
	}

	computer := service.NewSummaryComputer(repo, repo, newFakeSummaryRedis(), nil)
	require.NoError(t, computer.Compute(context.Background(), sessionID))

	repo.mu.Lock()
	stored := repo.storedSegments
	summary := repo.summaries[sessionID]
	repo.mu.Unlock()

	require.NotNil(t, summary)
	require.NotNil(t, summary.SegmentCount)
	assert.Equal(t, 3, *summary.SegmentCount, "two splits make three segments")
	require.NotNil(t, summary.SegmentSource)
	assert.Equal(t, model.SegmentSourceSplitLines, *summary.SegmentSource)

	assert.Len(t, stored, 12, "three segments on each of four laps")
	require.NotNil(t, summary.TheoreticalBestMS)
	assert.Positive(t, *summary.TheoreticalBestMS)
	require.NotNil(t, summary.BestLapMS)
	assert.LessOrEqual(t, *summary.TheoreticalBestMS, *summary.BestLapMS,
		"the theoretical best can never be slower than the best lap actually driven")

	require.NotNil(t, summary.CleanLapCount)
	assert.Equal(t, 4, *summary.CleanLapCount)
}

func TestCompute_NoSegmentGeometry_StillSummarises(t *testing.T) {
	t.Parallel()
	sessionID := uuid.New()
	line := ovalLine(testCentre, 900, 200, 600)

	// A driving line but no splits and no corners — the common seeded config.
	repo := newFakeSummaryRepo()
	repo.samples = ovalSessionSamples(sessionID, line, 3, 300)
	repo.drivingLine = rawJSON(t, map[string]any{"points": line})
	for lap := 1; lap <= 3; lap++ {
		l := closedLap(sessionID, lap, 29_900)
		l.Quality = model.LapQualityClean
		repo.laps = append(repo.laps, l)
	}

	computer := service.NewSummaryComputer(repo, repo, newFakeSummaryRedis(), nil)
	require.NoError(t, computer.Compute(context.Background(), sessionID),
		"a config without splits must never fail the summary")

	repo.mu.Lock()
	stored, summary := repo.storedSegments, repo.summaries[sessionID]
	repo.mu.Unlock()

	require.NotNil(t, summary)
	assert.Empty(t, stored, "no geometry means no segments, not invented ones")
	assert.Nil(t, summary.TheoreticalBestMS)
	assert.Nil(t, summary.SegmentCount)
	assert.Nil(t, summary.SegmentSource)
	assert.NotNil(t, summary.BestLapMS, "lap-level analysis still works")
}

func TestCompute_ClearsStaleSegments(t *testing.T) {
	t.Parallel()
	sessionID := uuid.New()

	// Recomputing a session whose config lost its geometry must clear the
	// segments a previous run stored, not leave them describing nothing.
	repo := newFakeSummaryRepo()
	repo.storedSegments = []model.LapSegment{{ID: uuid.New(), SegmentIndex: 0, DurationMS: 30_000}}
	repo.laps = []model.Lap{closedLap(sessionID, 1, 90_000)}
	repo.samples = []model.TelemetrySample{speedSample(sessionID, 1, 80, 0.1)}

	computer := service.NewSummaryComputer(repo, repo, newFakeSummaryRedis(), nil)
	require.NoError(t, computer.Compute(context.Background(), sessionID))

	repo.mu.Lock()
	defer repo.mu.Unlock()
	assert.Empty(t, repo.storedSegments)
}

func TestCompute_WithoutSegmentStore_StillSummarises(t *testing.T) {
	t.Parallel()
	sessionID := uuid.New()
	repo := newFakeSummaryRepo()
	repo.laps = []model.Lap{closedLap(sessionID, 1, 90_000), closedLap(sessionID, 2, 91_000)}
	repo.samples = []model.TelemetrySample{speedSample(sessionID, 1, 80, 0.1)}

	// nil segment store — the degradation a deployment without the table gets.
	computer := service.NewSummaryComputer(repo, nil, newFakeSummaryRedis(), nil)
	require.NoError(t, computer.Compute(context.Background(), sessionID))

	repo.mu.Lock()
	defer repo.mu.Unlock()
	require.NotNil(t, repo.summaries[sessionID])
	assert.Nil(t, repo.summaries[sessionID].TheoreticalBestMS)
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

	computer := service.NewSummaryComputer(repo, repo, newFakeSummaryRedis(), nil)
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

	computer := service.NewSummaryComputer(repo, repo, newFakeSummaryRedis(), nil)
	require.NoError(t, computer.Compute(context.Background(), sessionID))

	s := repo.summaries[sessionID]
	assert.Nil(t, s.ScoreConsistency, "one lap has no spread to measure")
	assert.Equal(t, model.ReasonInsufficientLaps, s.ScoreReasons["score_consistency"])
}

func TestCompute_NoScorableInputs_AllScoresNull(t *testing.T) {
	t.Parallel()
	sessionID := uuid.New()
	repo := newFakeSummaryRepo()

	computer := service.NewSummaryComputer(repo, repo, newFakeSummaryRedis(), nil)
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

	computer := service.NewSummaryComputer(repo, repo, newFakeSummaryRedis(), nil)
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

	computer := service.NewSummaryComputer(repo, repo, newFakeSummaryRedis(), nil)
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

		computer := service.NewSummaryComputer(repo, repo, newFakeSummaryRedis(), nil)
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

	computer := service.NewSummaryComputer(repo, repo, newFakeSummaryRedis(), nil)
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

	computer := service.NewSummaryComputer(repo, repo, newFakeSummaryRedis(), nil)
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

	computer := service.NewSummaryComputer(repo, repo, newFakeSummaryRedis(), nil)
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

	computer := service.NewSummaryComputer(repo, repo, newFakeSummaryRedis(), nil)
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
	computer := service.NewSummaryComputer(repo, repo, rdb, nil)
	err := computer.DispatchIfAbsent(context.Background(), sessionID)
	require.NoError(t, err)

	// Give goroutine time to run and fail
	time.Sleep(200 * time.Millisecond)

	assert.False(t, rdb.hasLock("summary:lock:"+sessionID.String()),
		"lock must be released even after compute failure")
}
