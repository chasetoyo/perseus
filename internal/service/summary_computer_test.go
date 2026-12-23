package service_test

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"perseus/internal/model"
	"perseus/internal/service"
	"perseus/internal/service/scoring"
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
	accelFactor     float64 // 0 until RescaleSessionAccel is called
	rescaleErr      error
	storedSegments  []model.LapSegment
	storedCorners   []model.LapCorner

	timedLaps []model.Lap
	startLine *json.RawMessage

	// session is what GetSessionByID returns. Nil means the lookup fails,
	// which the pipeline must survive: a session it cannot read still gets a
	// summary, just without a Pace reference or a personal best.
	session *model.Session

	upsertCh     chan struct{}
	upsertedOnce sync.Once
}

func newFakeSummaryRepo() *fakeSummaryRepo {
	return &fakeSummaryRepo{
		summaries: make(map[uuid.UUID]*model.SessionSummary),
		upsertCh:  make(chan struct{}),
	}
}

func (f *fakeSummaryRepo) GetSessionByID(_ context.Context, id uuid.UUID) (*model.Session, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.session != nil {
		return f.session, nil
	}
	return &model.Session{ID: id, UserID: uuid.New(), StartedAt: time.Now()}, nil
}

func (f *fakeSummaryRepo) ReplaceCornersForSession(_ context.Context, _ uuid.UUID, corners []model.LapCorner) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.storedCorners = corners
	return nil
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

func (f *fakeSummaryRepo) SetLapTimings(_ context.Context, laps []model.Lap) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.timedLaps = laps
	return nil
}

func (f *fakeSummaryRepo) UpdateSampleDistances(_ context.Context, samples []model.TelemetrySample) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.mappedSamples = samples
	return nil
}

func (f *fakeSummaryRepo) RescaleSessionAccel(_ context.Context, _ uuid.UUID, factor float64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.accelFactor = factor
	return f.rescaleErr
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
		StartLine:   f.startLine,
	}, nil
}

func (f *fakeSummaryRepo) ReplaceSegmentsForSession(_ context.Context, _ uuid.UUID, segments []model.LapSegment) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.storedSegments = segments
	return nil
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
// The rate matters as well as the count: v2's confidence is a geometric mean
// over lap count, GPS accuracy and effective sample rate, and a fixture
// recorded at the rate below which a session is untrustworthy would have every
// overall score withheld for reasons that have nothing to do with what the
// test is checking. 10 Hz is what a phone actually records at.
func flyingLapSamples(sessionID uuid.UUID, lapNum, durationMS int, startElapsedS, topSpeedMPH float64) []model.TelemetrySample {
	const hz = 10.0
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

	computer := service.NewSummaryComputer(repo, repo, repo, nil, nil)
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
	assert.Equal(t, model.ScoreVersionV5, s.ScoreVersion)

	require.NotNil(t, s.ScoreConfidence)
	assert.Greater(t, *s.ScoreConfidence, 0.0,
		"three clean laps of 10 Hz data with good GPS should carry some confidence")
}

func TestCompute_TotalDistance_SumsGroundCovered(t *testing.T) {
	t.Parallel()
	sessionID := uuid.New()
	repo := newFakeSummaryRepo()
	repo.laps = []model.Lap{closedLap(sessionID, 1, 10000)}

	// Eleven fixes a tenth of a second apart, each 0.0001 degrees of latitude
	// north of the last — about 11.1 m per step at the equator.
	for i := 0; i <= 10; i++ {
		s := telemetryAt(sessionID, 1, float64(i)/10, 60.0, 0.0)
		s.Lat = float64(i) * 0.0001
		repo.samples = append(repo.samples, s)
	}

	computer := service.NewSummaryComputer(repo, repo, repo, nil, nil)
	require.NoError(t, computer.Compute(context.Background(), sessionID))

	s := repo.summaries[sessionID]
	require.NotNil(t, s.TotalDistanceM)
	assert.InDelta(t, 111.2, *s.TotalDistanceM, 1.0)
}

// A free drive has no laps, so its duration and average speed must come from
// the samples. The first second is spent parked and must not dilute the
// average: moving time, not elapsed time, is the divisor.
func TestCompute_FreeDrive_DurationAndMovingAverageSpeed(t *testing.T) {
	t.Parallel()
	sessionID := uuid.New()
	repo := newFakeSummaryRepo()

	// 2 s parked, then 10 steps of 0.1 s, each ~11.1 m north.
	for i := 0; i <= 20; i++ {
		speed, lat := 0.0, 0.0
		if i > 10 {
			speed, lat = 60.0, float64(i-10)*0.0001
		}
		s := telemetryAt(sessionID, 0, float64(i)/10, speed, 0.0)
		s.Lat = lat
		repo.samples = append(repo.samples, s)
	}

	computer := service.NewSummaryComputer(repo, repo, repo, nil, nil)
	require.NoError(t, computer.Compute(context.Background(), sessionID))

	s := repo.summaries[sessionID]
	require.NotNil(t, s.DurationMS)
	assert.Equal(t, 2000, *s.DurationMS)
	require.NotNil(t, s.AvgSpeedMPH)
	assert.InDelta(t, 111.2/1.0*2.2369, *s.AvgSpeedMPH, 1.0)
}

// A free drive has no laps at all, which is its defining shape rather than a
// defect. The three lap-based scores must be null with a reason that says so,
// and the summary must still carry the measurements that describe the drive.
func TestCompute_FreeDrive_NoLaps_ReportsDistanceAndReasons(t *testing.T) {
	t.Parallel()
	sessionID := uuid.New()
	repo := newFakeSummaryRepo()

	for i := 0; i <= 200; i++ {
		s := telemetryAt(sessionID, 0, float64(i)/10, 55.0, 0.2*math.Sin(float64(i)/6))
		s.Lat = float64(i) * 0.0001
		s.AccuracyM = 4.0
		repo.samples = append(repo.samples, s)
	}

	computer := service.NewSummaryComputer(repo, repo, repo, nil, nil)
	require.NoError(t, computer.Compute(context.Background(), sessionID))

	s := repo.summaries[sessionID]
	assert.Nil(t, s.BestLapMS)
	assert.Nil(t, s.ScorePace)
	assert.Nil(t, s.ScoreConsistency)
	assert.Nil(t, s.ScoreImprovement)
	assert.Equal(t, model.ReasonNoLaps, s.ScoreReasons["score_pace"])
	assert.Equal(t, model.ReasonNoLaps, s.ScoreReasons["score_consistency"])
	assert.Equal(t, model.ReasonNoLaps, s.ScoreReasons["score_improvement"])

	require.NotNil(t, s.TotalDistanceM)
	assert.Greater(t, *s.TotalDistanceM, 0.0)
	require.NotNil(t, s.TopSpeedMPH)
	assert.InDelta(t, 55.0, *s.TopSpeedMPH, 0.001)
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

	computer := service.NewSummaryComputer(repo, repo, repo, nil, nil)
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

func TestCompute_Control_UsesCleanLapSamplesOnly(t *testing.T) {
	t.Parallel()
	sessionID := uuid.New()
	repo := newFakeSummaryRepo()

	var cleanSamples []model.TelemetrySample
	for lapNum := 1; lapNum <= 5; lapNum++ {
		repo.laps = append(repo.laps, closedLap(sessionID, lapNum, 90000))
		lapSamples := flyingLapSamples(sessionID, lapNum, 90000, float64(lapNum*95), 100)
		cleanSamples = append(cleanSamples, lapSamples...)
		repo.samples = append(repo.samples, lapSamples...)
	}
	// An out-lap of jerky, high-g driving that must not reach Control.
	repo.laps = append(repo.laps, closedLap(sessionID, 0, 90000))
	for i := 0; i < 900; i++ {
		g := 1.5
		if i%2 == 0 {
			g = -1.5
		}
		repo.samples = append(repo.samples, telemetryAt(sessionID, 0, float64(i)/10, 60, g))
	}

	computer := service.NewSummaryComputer(repo, repo, repo, nil, nil)
	require.NoError(t, computer.Compute(context.Background(), sessionID))

	want := scoring.ScoreControl(cleanSamples, service.DefaultAnalysisParams().Scoring)
	s := repo.summaries[sessionID]
	require.NotNil(t, want.Score)
	require.NotNil(t, s.ScoreControl)
	assert.InDelta(t, *want.Score, *s.ScoreControl, 1e-9)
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

	computer := service.NewSummaryComputer(repo, repo, repo, nil, nil)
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

	computer := service.NewSummaryComputer(repo, repo, repo, nil, nil)
	require.NoError(t, computer.Compute(context.Background(), sessionID))

	repo.mu.Lock()
	rotation, confidence := repo.frameRotation, repo.frameConfidence
	repo.mu.Unlock()

	require.NotNil(t, rotation, "a session with real acceleration should yield a rotation")
	require.NotNil(t, confidence)
	assert.InDelta(t, math.Pi/4, *rotation, 0.1)
	assert.Greater(t, *confidence, 0.3)
}

func TestCompute_MaxLatLongG_AreMeasuredInTheVehicleFrame(t *testing.T) {
	t.Parallel()
	sessionID := uuid.New()
	repo := newFakeSummaryRepo()
	repo.laps = []model.Lap{closedLap(sessionID, 1, 90000)}
	// Mounted at 45 degrees, so neither device axis reads lat or long directly.
	repo.samples = mountedSession(math.Pi/4, 3000, 0.9)

	// One hard corner and one hard stop, each a single sample and negative: a
	// strided scan would miss them, and so would a signed maximum.
	setLoad := func(i int, long, lat float64) {
		sin, cos := math.Sincos(math.Pi / 4)
		repo.samples[i].AccelX = long*cos - lat*sin
		repo.samples[i].AccelY = long*sin + lat*cos
	}
	setLoad(1501, 0, -1.3)
	setLoad(1801, -1.1, 0)
	// Handling the phone while parked is not driving.
	setLoad(2999, 5, 5)
	repo.samples[2999].SpeedMPH = 0
	repo.samples[2999].ElapsedS += 60 // a gap, so the stop is not read as a crash

	computer := service.NewSummaryComputer(repo, repo, repo, nil, nil)
	require.NoError(t, computer.Compute(context.Background(), sessionID))

	s := repo.summaries[sessionID]
	require.NotNil(t, s)
	require.NotNil(t, s.MaxLatG)
	require.NotNil(t, s.MaxLongG)
	assert.InDelta(t, 1.3, *s.MaxLatG, 0.05)
	assert.InDelta(t, 1.1, *s.MaxLongG, 0.05)
}

func TestCompute_CorrectsAccelDividedByGravity(t *testing.T) {
	t.Parallel()
	const g = 9.80665
	compute := func(divisor float64, rescaleErr error) (*fakeSummaryRepo, *model.SessionSummary, error) {
		sessionID := uuid.New()
		repo := newFakeSummaryRepo()
		repo.rescaleErr = rescaleErr
		repo.samples = mountedSession(math.Pi/4, 3000, 0.9)
		for i := range repo.samples {
			repo.samples[i].AccelX /= divisor
			repo.samples[i].AccelY /= divisor
		}
		err := service.NewSummaryComputer(repo, repo, repo, nil, nil).Compute(context.Background(), sessionID)
		return repo, repo.summaries[sessionID], err
	}

	good, want, err := compute(1, nil)
	require.NoError(t, err)
	assert.Zero(t, good.accelFactor, "a recording already in G is left alone")

	fixed, got, err := compute(g, nil)
	require.NoError(t, err)
	assert.Equal(t, g, fixed.accelFactor)
	require.NotNil(t, got.MaxLatG)
	assert.InDelta(t, *want.MaxLatG, *got.MaxLatG, 1e-6)
	assert.InDelta(t, *want.MaxLongG, *got.MaxLongG, 1e-6)

	_, unsaved, err := compute(g, assert.AnError)
	require.ErrorIs(t, err, assert.AnError)
	assert.Nil(t, unsaved, "no summary that disagrees with the stored samples")
}

func TestCompute_MaxLatG_NullWhenAxisNotRecorded(t *testing.T) {
	t.Parallel()
	sessionID := uuid.New()
	repo := newFakeSummaryRepo()
	repo.samples = mountedSession(0, 3000, 0) // no lateral channel, only zeros

	computer := service.NewSummaryComputer(repo, repo, repo, nil, nil)
	require.NoError(t, computer.Compute(context.Background(), sessionID))

	s := repo.summaries[sessionID]
	require.NotNil(t, s)
	assert.Nil(t, s.MaxLatG)
	assert.NotNil(t, s.MaxLongG)
}

func TestCompute_MaxLatLongG_NullWhenFrameNotAligned(t *testing.T) {
	t.Parallel()
	sessionID := uuid.New()
	repo := newFakeSummaryRepo()
	// Constant speed: nothing says which way the device points.
	repo.samples = lateralSweep(sessionID, 10, 60, 1.0)

	computer := service.NewSummaryComputer(repo, repo, repo, nil, nil)
	require.NoError(t, computer.Compute(context.Background(), sessionID))

	s := repo.summaries[sessionID]
	require.NotNil(t, s)
	require.NotNil(t, s.TopAccelG)
	assert.Nil(t, s.MaxLatG)
	assert.Nil(t, s.MaxLongG)
}

// The app shows both numbers for one session, so they must be the same number,
// whether or not the session earned a Control score.
func TestCompute_PeakG_MatchesTheGGEndpoint(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name        string
		laps        int
		sessionType model.SessionType
		scored      bool
	}{
		{name: "scored", laps: 3, sessionType: model.SessionTypeCircuit, scored: true},
		{name: "control withheld", laps: 1, sessionType: model.SessionTypeCircuit},
		{name: "free drive", sessionType: model.SessionTypeFreeDrive},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			sessionID := uuid.New()
			sess := &model.Session{ID: sessionID, UserID: uuid.New(), StartedAt: time.Now(), SessionType: tt.sessionType}
			repo := newFakeSummaryRepo()
			repo.session = sess
			for i := 1; i <= tt.laps; i++ {
				repo.laps = append(repo.laps, closedLap(sessionID, i, 90000))
				repo.samples = append(repo.samples, flyingLapSamples(sessionID, i, 90000, float64((i-1)*91), 108)...)
			}
			// Driven off any clean lap, and harder: Control ignores it, the g-g
			// diagram does not.
			outLap := flyingLapSamples(sessionID, 0, 60000, float64(tt.laps*91), 100)
			for i := range outLap {
				outLap[i].AccelY *= 3
			}
			repo.samples = append(repo.samples, outLap...)
			stored := slices.Clone(repo.samples) // Compute rotates its samples in place

			computer := service.NewSummaryComputer(repo, repo, repo, nil, nil)
			require.NoError(t, computer.Compute(context.Background(), sessionID))
			sess.AccelRotationRad, sess.AccelRotationConfidence = repo.frameRotation, repo.frameConfidence
			gg, err := service.NewAnalysisService(&fakeAnalysisRepo{session: sess, samples: stored}, nil).
				GetGG(context.Background(), sessionID)
			require.NoError(t, err)

			s := repo.summaries[sessionID]
			assert.Equal(t, tt.scored, s.ScoreControl != nil)
			require.NotNil(t, s.PeakG)
			assert.Positive(t, *s.PeakG)
			assert.InDelta(t, gg.PeakG, *s.PeakG, 1e-9)
		})
	}
}

func TestCompute_PeakG_NullWithoutAnEnvelope(t *testing.T) {
	t.Parallel()
	sessionID := uuid.New()
	for name, samples := range map[string][]model.TelemetrySample{
		"no samples":       nil,
		"too few samples":  flyingLapSamples(sessionID, 1, 1000, 0, 100),
		"no acceleration":  lateralSweep(sessionID, 10, 60, 0),
		"too few a sector": loadedSamples(service.DefaultAnalysisParams().Scoring.MinSamplesForControl, 1.0),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			repo := newFakeSummaryRepo()
			repo.samples = samples
			computer := service.NewSummaryComputer(repo, repo, repo, nil, nil)
			require.NoError(t, computer.Compute(context.Background(), sessionID))
			require.NotNil(t, repo.summaries[sessionID])
			assert.Nil(t, repo.summaries[sessionID].PeakG)
		})
	}
}

func TestCompute_NoDrivingLine_LeavesDistancesNull(t *testing.T) {
	t.Parallel()
	sessionID := uuid.New()
	repo := newFakeSummaryRepo()
	repo.laps = []model.Lap{closedLap(sessionID, 1, 90000)}
	repo.samples = []model.TelemetrySample{speedSample(sessionID, 1, 80, 0.1)}
	repo.drivingLine = nil // config has no geometry

	computer := service.NewSummaryComputer(repo, repo, repo, nil, nil)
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

	computer := service.NewSummaryComputer(repo, repo, repo, nil, nil)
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

	computer := service.NewSummaryComputer(repo, repo, repo, nil, nil)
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

	computer := service.NewSummaryComputer(repo, repo, repo, nil, nil)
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
	computer := service.NewSummaryComputer(repo, nil, nil, nil, nil)
	require.NoError(t, computer.Compute(context.Background(), sessionID))

	repo.mu.Lock()
	defer repo.mu.Unlock()
	require.NotNil(t, repo.summaries[sessionID])
	assert.Nil(t, repo.summaries[sessionID].TheoreticalBestMS)
}

// ── Compute — the null policy ─────────────────────────────────────────────────

// Pace is what replaced the deleted Performance score, and it inherits the
// property that mattered: with no benchmark it is null with a stated reason
// rather than a number. Performance itself is gone — the 85 mph constant
// measured track length rather than driving, and the field held a literal null
// from Phase 0 until it was dropped.
func TestCompute_Pace_NoReference_IsNullWithReason(t *testing.T) {
	t.Parallel()
	sessionID := uuid.New()
	repo := newFakeSummaryRepo()
	// Real flying laps, so the session has a best clean lap and Pace reaches
	// the reference check rather than stopping at "too few laps".
	for i := 1; i <= 3; i++ {
		repo.laps = append(repo.laps, closedLap(sessionID, i, 90000))
		repo.samples = append(repo.samples,
			flyingLapSamples(sessionID, i, 90000, float64((i-1)*91), 108.0)...)
	}

	// Nil progress service: no rung of the ladder can hit, which is the honest
	// state of a driver's first-ever visit to a track.
	computer := service.NewSummaryComputer(repo, repo, repo, nil, nil)
	require.NoError(t, computer.Compute(context.Background(), sessionID))

	s := repo.summaries[sessionID]
	assert.Nil(t, s.ScorePace, "no benchmark exists → Pace is null, never a middle value")
	assert.Equal(t, model.ReasonNoReference, s.ScoreReasons["score_pace"])
	assert.Nil(t, s.PaceReferenceMS)
	assert.Nil(t, s.PaceReferenceSource)
}

func TestCompute_OneLap_ConsistencyIsNullNotNeutral(t *testing.T) {
	t.Parallel()
	sessionID := uuid.New()
	repo := newFakeSummaryRepo()
	repo.laps = []model.Lap{closedLap(sessionID, 1, 90000)}
	repo.samples = []model.TelemetrySample{speedSample(sessionID, 1, 80.0, 0.0)}

	computer := service.NewSummaryComputer(repo, repo, repo, nil, nil)
	require.NoError(t, computer.Compute(context.Background(), sessionID))

	s := repo.summaries[sessionID]
	assert.Nil(t, s.ScoreConsistency, "one lap has no spread to measure")
	assert.Equal(t, model.ReasonInsufficientLaps, s.ScoreReasons["score_consistency"])
}

func TestCompute_NoScorableInputs_AllScoresNull(t *testing.T) {
	t.Parallel()
	sessionID := uuid.New()
	repo := newFakeSummaryRepo()

	computer := service.NewSummaryComputer(repo, repo, repo, nil, nil)
	require.NoError(t, computer.Compute(context.Background(), sessionID))

	s := repo.summaries[sessionID]
	assert.Nil(t, s.ScoreConsistency)
	assert.Nil(t, s.ScorePace)
	assert.Nil(t, s.ScoreControl)
	assert.Nil(t, s.ControlGripScore, "no Control, so no halves of it")
	assert.Nil(t, s.ControlSmoothScore)
	assert.Nil(t, s.ScoreImprovement)
	assert.Nil(t, s.ScoreHandling)
	assert.Nil(t, s.ScoreOverall, "overall with no inputs is null, never a middle value")

	// Confidence gates the overall before the sub-scores are even consulted,
	// so its reason is the one recorded. It is the more specific of the two:
	// "we cannot trust anything about this session" says more than "nothing
	// was computed".
	assert.Equal(t, model.ReasonLowConfidence, s.ScoreReasons["score_overall"])

	// A session with no laps at all is a free drive, not a circuit session
	// that went wrong, and the reasons have to let the app tell them apart.
	assert.Equal(t, model.ReasonNoLaps, s.ScoreReasons["score_pace"])
	assert.Equal(t, model.ReasonNoLaps, s.ScoreReasons["score_consistency"])
	assert.Equal(t, model.ReasonNoLaps, s.ScoreReasons["score_improvement"])
}

func TestCompute_UnclosedFinalLap_ExcludedFromStatsAndScores(t *testing.T) {
	t.Parallel()
	sessionID := uuid.New()
	repo := newFakeSummaryRepo()
	repo.laps = []model.Lap{
		openLap(sessionID, 0), // out-lap
		closedLap(sessionID, 1, 90000),
		closedLap(sessionID, 2, 90000),
		closedLap(sessionID, 3, 90000),
		openLap(sessionID, 4), // driver stopped the timer mid-lap
	}

	computer := service.NewSummaryComputer(repo, repo, repo, nil, nil)
	require.NoError(t, computer.Compute(context.Background(), sessionID))

	s := repo.summaries[sessionID]
	require.NotNil(t, s.LapCount)
	assert.Equal(t, 3, *s.LapCount, "out-lap and unclosed final lap are not scorable laps")
	require.NotNil(t, s.ScoreConsistency)
	assert.InDelta(t, 10.0, *s.ScoreConsistency, 0.001,
		"identical laps have no spread at all, whatever statistic measures it")
}

func TestCompute_OverallRenormalisesOverNonNullSubscores(t *testing.T) {
	t.Parallel()
	sessionID := uuid.New()
	repo := newFakeSummaryRepo()

	// A first-ever visit to a track: no reference, so Pace is null. Its 0.35
	// weight must be redistributed across the sub-scores that survived rather
	// than treated as a zero, which is the difference between showing three
	// scores and showing a wrong fourth.
	const laps = 6
	for i := 1; i <= laps; i++ {
		duration := 90000 + i*200
		repo.laps = append(repo.laps, closedLap(sessionID, i, duration))
		repo.samples = append(repo.samples,
			flyingLapSamples(sessionID, i, duration, float64((i-1)*91), 108.0)...)
	}

	computer := service.NewSummaryComputer(repo, repo, repo, nil, nil)
	require.NoError(t, computer.Compute(context.Background(), sessionID))

	s := repo.summaries[sessionID]
	require.Nil(t, s.ScorePace, "no prior session at this configuration, so no benchmark")
	assert.Equal(t, model.ReasonNoReference, s.ScoreReasons["score_pace"])

	p := service.DefaultAnalysisParams().Scoring
	var weighted, total float64
	for _, part := range []struct {
		score  *float64
		weight float64
	}{
		{s.ScoreConsistency, p.WeightConsistency},
		{s.ScoreControl, p.WeightControl},
		{s.ScoreExecution, p.WeightExecution},
	} {
		if part.score == nil {
			continue
		}
		weighted += *part.score * part.weight
		total += part.weight
	}
	require.Greater(t, total, 0.0, "at least one sub-score must survive for this to test anything")

	require.NotNil(t, s.ScoreOverall)
	assert.InDelta(t, weighted/total, *s.ScoreOverall, 0.001,
		"the overall is the mean over surviving weights, not over all four")

	// The halves of Control travel with it, and recombine to it.
	require.NotNil(t, s.ScoreControl)
	require.NotNil(t, s.ControlGripScore)
	require.NotNil(t, s.ControlSmoothScore)
	assert.InDelta(t, *s.ScoreControl,
		p.ControlGripWeight**s.ControlGripScore+p.ControlSmoothWeight**s.ControlSmoothScore, 1e-9)
}

// ── Compute — handling is sample-rate invariant ───────────────────────────────

func TestCompute_HandlingScore_IndependentOfSampleRate(t *testing.T) {
	t.Parallel()

	score := func(hz float64) float64 {
		sessionID := uuid.New()
		repo := newFakeSummaryRepo()
		repo.laps = []model.Lap{closedLap(sessionID, 1, 90000)}
		repo.samples = lateralSweep(sessionID, hz, 4.0, 1.0)

		computer := service.NewSummaryComputer(repo, repo, repo, nil, nil)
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

	computer := service.NewSummaryComputer(repo, repo, repo, nil, nil)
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

	computer := service.NewSummaryComputer(repo, repo, repo, nil, nil)
	require.NoError(t, computer.Compute(context.Background(), sessionID))

	s := repo.summaries[sessionID]
	assert.Nil(t, s.BestLapMS, "no racing laps → BestLapMS nil")
	assert.Nil(t, s.LapCount, "no racing laps → LapCount nil")
	assert.Nil(t, s.ScoreConsistency, "no racing laps → consistency null, not neutral")
	assert.Equal(t, model.ReasonInsufficientLaps, s.ScoreReasons["score_consistency"])
}

func TestCompute_NoSamples_TopStatsAreNil(t *testing.T) {
	t.Parallel()
	sessionID := uuid.New()
	repo := newFakeSummaryRepo()
	repo.laps = []model.Lap{closedLap(sessionID, 1, 90000)}

	computer := service.NewSummaryComputer(repo, repo, repo, nil, nil)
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

	computer := service.NewSummaryComputer(repo, repo, repo, nil, nil)
	require.NoError(t, computer.Compute(context.Background(), sessionID))

	s := repo.summaries[sessionID]
	require.NotNil(t, s.ScoreConsistency)
	assert.InDelta(t, 10.0, *s.ScoreConsistency, 0.001)
}

// ── RescorePace ──────────────────────────────────────────────────────────────

func rescoreFixture() *model.SessionSummary {
	best, consistency, control, confidence := 90_000, 7.0, 6.0, 0.9
	return &model.SessionSummary{
		SessionID:        uuid.New(),
		BestLapMS:        &best,
		ScoreConsistency: &consistency,
		ScoreControl:     &control,
		ScoreConfidence:  &confidence,
		ScoreReasons:     model.ScoreReasons{"score_improvement": model.ReasonInsufficientLaps},
	}
}

// A re-score is the first score's arithmetic again: Pace against the new
// reference, the overall re-weighted around it, nothing else touched.
func TestRescorePace_GainsAndLosesAReference(t *testing.T) {
	t.Parallel()
	p := service.DefaultAnalysisParams().Scoring
	s := rescoreFixture()

	ref := &scoring.Reference{DurationMS: 89_000, Source: model.PaceReferencePersonalBestVehicle}
	require.True(t, service.RescorePace(s, ref, p))
	require.NotNil(t, s.ScorePace)
	require.NotNil(t, s.PaceReferenceMS)
	assert.Equal(t, 89_000, *s.PaceReferenceMS)
	require.NotNil(t, s.ScoreOverall)
	withPace := *s.ScoreOverall
	want := (*s.ScorePace*p.WeightPace + 7.0*p.WeightConsistency + 6.0*p.WeightControl) /
		(p.WeightPace + p.WeightConsistency + p.WeightControl)
	assert.InDelta(t, want, withPace, 1e-9)

	require.False(t, service.RescorePace(s, ref, p), "the same reference changes nothing")

	require.True(t, service.RescorePace(s, nil, p))
	assert.Nil(t, s.ScorePace)
	assert.Nil(t, s.PaceReferenceMS)
	assert.Equal(t, model.ReasonNoReference, s.ScoreReasons["score_pace"])
	require.NotNil(t, s.ScoreOverall)
	assert.InDelta(t, (7.0*p.WeightConsistency+6.0*p.WeightControl)/(p.WeightConsistency+p.WeightControl),
		*s.ScoreOverall, 1e-9, "the overall re-weights over the survivors")
	assert.Equal(t, model.ReasonInsufficientLaps, s.ScoreReasons["score_improvement"],
		"other reasons are left as they were")
}

// A lap-less session's Pace keeps saying "no laps" through a re-score.
func TestRescorePace_KeepsNoLaps(t *testing.T) {
	t.Parallel()
	p := service.DefaultAnalysisParams().Scoring
	s := rescoreFixture()
	s.BestLapMS = nil
	s.ScoreReasons["score_pace"] = model.ReasonNoLaps

	service.RescorePace(s, nil, p)
	assert.Equal(t, model.ReasonNoLaps, s.ScoreReasons["score_pace"])
}

// The payoff of letting the client report an unclosed lap.
//
// A partial lap is *shorter* than a real one, so nothing in the classifier
// catches it: the traffic fence is an upper bound, and the segment rules only
// demote laps that were slow. Closed, it would win the best-lap comparison
// outright and go on to write a personal best and set the Pace benchmark for
// every later session at the track. Left open, it is an in-lap and never
// reaches the comparison at all.
func TestCompute_UnclosedFinalLapCannotBecomeTheBestLap(t *testing.T) {
	t.Parallel()
	sessionID := uuid.New()
	repo := newFakeSummaryRepo()

	d1, d2, d3 := 90_000, 92_000, 88_000
	repo.laps = []model.Lap{
		closedLap(sessionID, 1, d1),
		closedLap(sessionID, 2, d2),
		closedLap(sessionID, 3, d3),
		openLap(sessionID, 4), // peeled off into the pits, half a lap in
	}
	repo.samples = append(repo.samples, flyingLapSamples(sessionID, 1, d1, 0, 110.0)...)
	repo.samples = append(repo.samples, flyingLapSamples(sessionID, 2, d2, 90, 105.0)...)
	repo.samples = append(repo.samples, flyingLapSamples(sessionID, 3, d3, 182, 108.0)...)
	repo.samples = append(repo.samples, flyingLapSamples(sessionID, 4, 40_000, 270, 95.0)...)

	computer := service.NewSummaryComputer(repo, repo, repo, nil, nil)
	require.NoError(t, computer.Compute(context.Background(), sessionID))

	s := repo.summaries[sessionID]
	require.NotNil(t, s)
	require.NotNil(t, s.BestLapMS)
	assert.Equal(t, d3, *s.BestLapMS, "the quickest complete lap is the best lap")
	require.NotNil(t, s.LapCount)
	assert.Equal(t, 3, *s.LapCount, "the in-lap is not a timed effort")

	for _, l := range repo.classifiedLaps {
		if l.LapNumber == 4 {
			assert.Equal(t, model.LapQualityIn, l.Quality)
			return
		}
	}
	t.Fatal("lap 4 was never classified")
}

// A free drive is measured but never scored, even though its samples would give
// Control a value. Every score must be null with the free-drive reason, and the
// measurements must still be set.
func TestCompute_FreeDrive_IsNotScored(t *testing.T) {
	t.Parallel()
	sessionID := uuid.New()
	repo := newFakeSummaryRepo()
	repo.session = &model.Session{ID: sessionID, UserID: uuid.New(), StartedAt: time.Now(),
		SessionType: model.SessionTypeFreeDrive}

	for i := 0; i <= 200; i++ {
		s := telemetryAt(sessionID, 0, float64(i)/10, 55.0, 0.2*math.Sin(float64(i)/6))
		s.Lat = float64(i) * 0.0001
		s.AccuracyM = 4.0
		repo.samples = append(repo.samples, s)
	}

	computer := service.NewSummaryComputer(repo, repo, repo, nil, nil)
	require.NoError(t, computer.Compute(context.Background(), sessionID))

	s := repo.summaries[sessionID]
	assert.Nil(t, s.ScoreOverall)
	assert.Nil(t, s.ScoreControl)
	assert.Nil(t, s.ScorePace)
	assert.Nil(t, s.ScoreConsistency)
	assert.Nil(t, s.ScoreExecution)
	assert.Nil(t, s.ScoreImprovement)
	assert.Equal(t, model.ReasonNotScoredFreeDrive, s.ScoreReasons["score_overall"])
	assert.Equal(t, model.ReasonNotScoredFreeDrive, s.ScoreReasons["score_control"])

	require.NotNil(t, s.TotalDistanceM)
	assert.Greater(t, *s.TotalDistanceM, 0.0)
	require.NotNil(t, s.TopSpeedMPH)
	assert.InDelta(t, 55.0, *s.TopSpeedMPH, 0.001)
}

// Two laps that disagree cannot say which of them is wrong, so nothing built on
// them is scored, whether or not a benchmark exists. Three can be.
func TestCompute_ScoresNeedThreeCleanLaps(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		laps   int
		scored bool
	}{{1, false}, {2, false}, {3, true}} {
		t.Run(fmt.Sprintf("%d laps", tt.laps), func(t *testing.T) {
			t.Parallel()
			sessionID := uuid.New()
			repo := newFakeSummaryRepo()
			for i := 1; i <= tt.laps; i++ {
				repo.laps = append(repo.laps, closedLap(sessionID, i, 90000))
				repo.samples = append(repo.samples,
					flyingLapSamples(sessionID, i, 90000, float64((i-1)*91), 108.0)...)
			}
			computer := service.NewSummaryComputer(repo, repo, repo, nil, nil)
			require.NoError(t, computer.Compute(context.Background(), sessionID))

			s := repo.summaries[sessionID]
			require.NotNil(t, s.BestLapMS, "the lap time itself is still reported")
			if tt.scored {
				assert.NotNil(t, s.ScoreControl)
				assert.Equal(t, model.ReasonNoReference, s.ScoreReasons["score_pace"])
				return
			}
			assert.Nil(t, s.ScoreControl)
			assert.Nil(t, s.ControlGripScore)
			assert.Nil(t, s.ControlSmoothScore)
			assert.Nil(t, s.ScoreOverall)
			for _, key := range []string{"score_pace", "score_control", "score_consistency", "score_execution"} {
				assert.Equal(t, model.ReasonInsufficientLaps, s.ScoreReasons[key], key)
			}
		})
	}
}

// A later re-score must not hand a two-lap session the Pace it was denied.
func TestRescorePace_TooFewCleanLapsStaysUnscored(t *testing.T) {
	t.Parallel()
	s := rescoreFixture()
	two := 2
	s.CleanLapCount = &two

	ref := &scoring.Reference{DurationMS: 89_000, Source: model.PaceReferencePersonalBestVehicle}
	service.RescorePace(s, ref, service.DefaultAnalysisParams().Scoring)
	assert.Nil(t, s.ScorePace)
	assert.Equal(t, model.ReasonInsufficientLaps, s.ScoreReasons["score_pace"])
}
