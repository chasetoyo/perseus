package scoring_test

import (
	"math"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"perseus/internal/model"
	"perseus/internal/service/scoring"
)

func params() scoring.Params { return scoring.DefaultParams() }

// ── Pace ─────────────────────────────────────────────────────────────────────

func TestPace(t *testing.T) {
	t.Parallel()
	p := params()

	tests := []struct {
		name        string
		bestCleanMS int
		reference   *scoring.Reference
		want        *float64
		wantReason  string
	}{
		{
			name:        "matching the benchmark is the midpoint",
			bestCleanMS: 90000,
			reference:   &scoring.Reference{DurationMS: 90000},
			want:        ptr(5.0),
		},
		{
			name:        "four percent faster than the benchmark",
			bestCleanMS: 90000,
			reference:   &scoring.Reference{DurationMS: 93600},
			want:        ptr(8.8),
		},
		{
			name:        "four percent slower than the benchmark",
			bestCleanMS: 93600,
			reference:   &scoring.Reference{DurationMS: 90000},
			want:        ptr(1.2),
		},
		{
			name:        "no reference is null, never a middle value",
			bestCleanMS: 90000,
			reference:   nil,
			wantReason:  model.ReasonNoReference,
		},
		{
			name:       "no clean lap to score",
			reference:  &scoring.Reference{DurationMS: 90000},
			wantReason: model.ReasonInsufficientLaps,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, reason := scoring.Pace(tt.bestCleanMS, tt.reference, p)
			if tt.want == nil {
				assert.Nil(t, got)
				assert.Equal(t, tt.wantReason, reason)
				return
			}
			require.NotNil(t, got)
			assert.InDelta(t, *tt.want, *got, 0.1)
		})
	}
}

// A benchmark far off the driver's actual pace must not clip at the ends of the
// scale. tanh saturates smoothly, so the ordering survives even where the
// reference is bad — which is the whole reason it was chosen over a clamped
// linear ramp.
func TestPace_SaturatesWithoutClipping(t *testing.T) {
	t.Parallel()
	p := params()

	wildlyFaster, _ := scoring.Pace(45000, &scoring.Reference{DurationMS: 90000}, p)
	slightlyLessFast, _ := scoring.Pace(46000, &scoring.Reference{DurationMS: 90000}, p)

	require.NotNil(t, wildlyFaster)
	require.NotNil(t, slightlyLessFast)
	assert.Less(t, *wildlyFaster, 10.000001)
	assert.GreaterOrEqual(t, *wildlyFaster, *slightlyLessFast)
}

func TestPowerToWeight(t *testing.T) {
	t.Parallel()

	ratio, ok := scoring.PowerToWeight(intPtr(300), intPtr(3000))
	require.True(t, ok)
	assert.InDelta(t, 0.1, ratio, 1e-9)

	// A guessed power-to-weight silently moves the benchmark every other
	// number on the summary is measured against, so a missing figure has to
	// fail rather than default.
	for _, tt := range []struct{ hp, weight *int }{
		{nil, intPtr(3000)},
		{intPtr(300), nil},
		{intPtr(0), intPtr(3000)},
		{intPtr(300), intPtr(0)},
	} {
		_, ok := scoring.PowerToWeight(tt.hp, tt.weight)
		assert.False(t, ok)
	}
}

func TestScaleReference_SlowerCarExpectsSlowerLap(t *testing.T) {
	t.Parallel()
	p := params()

	// The reference was set in a car with twice the power-to-weight, so the
	// benchmark for this car must be a slower lap than the one recorded.
	scaled, ok := scoring.ScaleReference(90000, 0.2, 0.1, p)
	require.True(t, ok)
	assert.Greater(t, scaled, 90000)

	// And the exponent is well below 1: twice the power-to-weight is nothing
	// like twice the pace, because a lap is mostly grip-limited corners.
	assert.Less(t, scaled, 180000)

	same, ok := scoring.ScaleReference(90000, 0.1, 0.1, p)
	require.True(t, ok)
	assert.Equal(t, 90000, same)
}

// ── Consistency ──────────────────────────────────────────────────────────────

func TestConsistency(t *testing.T) {
	t.Parallel()
	p := params()

	tests := []struct {
		name       string
		durations  []int
		want       *float64
		wantReason string
	}{
		{
			name:      "identical laps have no spread",
			durations: []int{90000, 90000, 90000, 90000},
			want:      ptr(10.0),
		},
		{
			name:      "two laps cannot support a distribution",
			durations: []int{90000, 90000},
			want:      nil, wantReason: model.ReasonInsufficientLaps,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, reason := scoring.Consistency(laps(tt.durations...), p)
			if tt.want == nil {
				assert.Nil(t, got)
				assert.Equal(t, tt.wantReason, reason)
				return
			}
			require.NotNil(t, got)
			assert.InDelta(t, *tt.want, *got, 0.05)
		})
	}
}

// The whole reason for moving off the coefficient of variation: one lap that
// survives classification must not dominate the result. A standard deviation
// would be dragged much further by the same outlier.
func TestConsistency_SurvivesOneOutlier(t *testing.T) {
	t.Parallel()
	p := params()

	tight := []int{90000, 90200, 90100, 90050, 89950, 90150, 90000}
	withOutlier := append(append([]int(nil), tight...), 120000)

	base, _ := scoring.Consistency(laps(tight...), p)
	spoiled, _ := scoring.Consistency(laps(withOutlier...), p)
	require.NotNil(t, base)
	require.NotNil(t, spoiled)

	assert.InDelta(t, *base, *spoiled, 1.5,
		"a median absolute deviation should barely notice a single traffic lap")
}

func TestConsistency_TighterSpreadScoresHigher(t *testing.T) {
	t.Parallel()
	p := params()

	tight, _ := scoring.Consistency(laps(90000, 90100, 89900, 90050, 89950), p)
	loose, _ := scoring.Consistency(laps(90000, 93000, 87000, 91500, 88500), p)
	require.NotNil(t, tight)
	require.NotNil(t, loose)
	assert.Greater(t, *tight, *loose)
}

// ── Control ──────────────────────────────────────────────────────────────────

// gSamples builds samples whose acceleration traces a fixed set of directions
// at a fixed magnitude, so the envelope is exactly predictable.
func gSamples(angles []float64, magnitude float64, perAngle int) []model.TelemetrySample {
	lap := 1
	var out []model.TelemetrySample
	elapsed := 0.0
	for i := 0; i < perAngle; i++ {
		for _, angle := range angles {
			out = append(out, model.TelemetrySample{
				ID:        uuid.New(),
				LapNumber: &lap,
				ElapsedS:  elapsed,
				SpeedMPH:  60,
				AccelX:    magnitude * math.Cos(angle),
				AccelY:    magnitude * math.Sin(angle),
			})
			elapsed += 0.1
		}
	}
	return out
}

// allAngles covers every sector of the friction circle; axesOnly covers only
// the four cardinal directions, which is the X-shaped g-g plot of a driver who
// brakes hard and corners hard but never both at once.
func allAngles(n int) []float64 {
	out := make([]float64, n)
	for i := range out {
		out[i] = float64(i) * 2 * math.Pi / float64(n)
	}
	return out
}

func TestGripEnvelope_RoundIsBetterThanXShaped(t *testing.T) {
	t.Parallel()
	p := params()

	round := scoring.ComputeGripEnvelope(gSamples(allAngles(32), 1.0, 10), p)
	require.True(t, round.OK)
	assert.InDelta(t, 1.0, round.Roundness, 0.05,
		"a fully exploited friction circle is round")

	axes := []float64{0, math.Pi / 2, math.Pi, 3 * math.Pi / 2}
	xShaped := scoring.ComputeGripEnvelope(gSamples(axes, 1.0, 40), p)
	require.True(t, xShaped.OK)
	assert.Less(t, xShaped.Roundness, 0.5,
		"loading only the axes leaves the diagonals empty, which is the finding")
}

func TestGripEnvelope_IgnoresStationarySamples(t *testing.T) {
	t.Parallel()
	p := params()

	samples := gSamples(allAngles(32), 1.0, 10)
	// A long paddock crawl. Every sample is below the speed floor and none of
	// them says anything about grip; including them would drag every sector's
	// percentile toward zero.
	lap := 1
	for i := 0; i < 2000; i++ {
		samples = append(samples, model.TelemetrySample{
			ID: uuid.New(), LapNumber: &lap, ElapsedS: float64(i) / 10,
			SpeedMPH: 1.0, AccelX: 0.01, AccelY: 0.01,
		})
	}

	envelope := scoring.ComputeGripEnvelope(samples, p)
	require.True(t, envelope.OK)
	assert.InDelta(t, 1.0, envelope.Roundness, 0.05)
	assert.InDelta(t, 1.0, envelope.PeakG, 0.05)
}

func TestControl_TooFewSamplesIsNull(t *testing.T) {
	t.Parallel()
	score, reason, _ := scoring.Control(gSamples(allAngles(4), 1.0, 2), params())
	assert.Nil(t, score)
	assert.Equal(t, model.ReasonInsufficientSamples, reason)
}

func TestControl_RoundEnvelopeOutscoresXShaped(t *testing.T) {
	t.Parallel()
	p := params()

	round, _, _ := scoring.Control(gSamples(allAngles(32), 1.0, 10), p)
	axes := []float64{0, math.Pi / 2, math.Pi, 3 * math.Pi / 2}
	xShaped, _, _ := scoring.Control(gSamples(axes, 1.0, 40), p)

	require.NotNil(t, round)
	require.NotNil(t, xShaped)
	assert.Greater(t, *round, *xShaped)
}

// The components are what the app shows under the score, so they have to be
// the exact inputs the score was built from: recombining them with the
// weights gives the score back, and a missing score carries no components.
func TestScoreControl_ComponentsRecombineToScore(t *testing.T) {
	t.Parallel()
	p := params()

	r := scoring.ScoreControl(gSamples(allAngles(32), 1.0, 10), p)
	require.NotNil(t, r.Score)
	require.NotNil(t, r.Grip)
	require.NotNil(t, r.Smoothness)
	assert.InDelta(t, 10*r.Envelope.Roundness, *r.Grip, 1e-9)
	assert.InDelta(t, *r.Score, p.ControlGripWeight**r.Grip+p.ControlSmoothWeight**r.Smoothness, 1e-9)
	for _, v := range []float64{*r.Grip, *r.Smoothness} {
		assert.GreaterOrEqual(t, v, 0.0)
		assert.LessOrEqual(t, v, 10.0)
	}

	missing := scoring.ScoreControl(gSamples(allAngles(4), 1.0, 2), p)
	assert.Nil(t, missing.Score)
	assert.Nil(t, missing.Grip)
	assert.Nil(t, missing.Smoothness)
}

// Smoothness divides by elapsed time, which is what makes it invariant to the
// device's sample rate — the defect that made the v1.5 handling score punish a
// 20 Hz phone for the driving a 10 Hz phone got away with.
func TestSmoothness_IndependentOfSampleRate(t *testing.T) {
	t.Parallel()
	p := params()

	sweep := func(hz float64) []model.TelemetrySample {
		lap := 1
		var out []model.TelemetrySample
		for t := 0.0; t <= 10.0; t += 1 / hz {
			out = append(out, model.TelemetrySample{
				ID: uuid.New(), LapNumber: &lap, ElapsedS: t,
				SpeedMPH: 60, AccelY: math.Sin(t),
			})
		}
		return out
	}

	at10, ok10 := scoring.Smoothness(sweep(10), 1.0, p)
	at20, ok20 := scoring.Smoothness(sweep(20), 1.0, p)
	require.True(t, ok10)
	require.True(t, ok20)
	assert.InDelta(t, at10, at20, 0.05,
		"identical driving must score identically at any sample rate")
}

// ── Improvement ──────────────────────────────────────────────────────────────

func TestImprovement(t *testing.T) {
	t.Parallel()
	p := params()

	flat := []scoring.LapTime{
		{LapNumber: 1, DurationMS: 90000}, {LapNumber: 2, DurationMS: 90000},
		{LapNumber: 3, DurationMS: 90000}, {LapNumber: 4, DurationMS: 90000},
	}
	score, _ := scoring.Improvement(flat, p)
	require.NotNil(t, score)
	assert.InDelta(t, 5.0, *score, 0.01, "a flat session is the midpoint")

	// Two percent quicker from first lap to last.
	improving := []scoring.LapTime{
		{LapNumber: 1, DurationMS: 90000}, {LapNumber: 2, DurationMS: 89400},
		{LapNumber: 3, DurationMS: 88800}, {LapNumber: 4, DurationMS: 88200},
	}
	score, _ = scoring.Improvement(improving, p)
	require.NotNil(t, score)
	assert.InDelta(t, 8.8, *score, 0.3)

	slowing := []scoring.LapTime{
		{LapNumber: 1, DurationMS: 88200}, {LapNumber: 2, DurationMS: 88800},
		{LapNumber: 3, DurationMS: 89400}, {LapNumber: 4, DurationMS: 90000},
	}
	score, _ = scoring.Improvement(slowing, p)
	require.NotNil(t, score)
	assert.Less(t, *score, 5.0)

	_, reason := scoring.Improvement(flat[:3], p)
	assert.Equal(t, model.ReasonInsufficientLaps, reason,
		"three laps is a mood, not a trend")
}

// A robust fit is the entire reason Theil–Sen was chosen: telling a driver who
// got faster that they got slower is worse than telling them nothing, and one
// traffic lap is enough to make least squares do exactly that.
func TestImprovement_OneOutlierDoesNotFlipTheSign(t *testing.T) {
	t.Parallel()
	p := params()

	laps := []scoring.LapTime{
		{LapNumber: 1, DurationMS: 92000}, {LapNumber: 2, DurationMS: 91500},
		{LapNumber: 3, DurationMS: 91000}, {LapNumber: 4, DurationMS: 90500},
		{LapNumber: 5, DurationMS: 90000}, {LapNumber: 6, DurationMS: 130000},
	}
	score, _ := scoring.Improvement(laps, p)
	require.NotNil(t, score)
	assert.Greater(t, *score, 5.0,
		"the driver got steadily quicker; one lap behind a backmarker does not undo that")
}

// Ordinary lap-to-lap variation is not a trend. These are real laps whose
// middle slope alone reads as a 3.6% gain (9.7), though shuffling them gives
// one as steep 40% of the time.
func TestImprovement_NoiseIsNotATrend(t *testing.T) {
	t.Parallel()
	p := params()

	toLaps := func(ms ...int) []scoring.LapTime {
		laps := make([]scoring.LapTime, len(ms))
		for i, d := range ms {
			laps[i] = scoring.LapTime{LapNumber: i + 1, DurationMS: d}
		}
		return laps
	}

	noisy, _ := scoring.Improvement(toLaps(146900, 141200, 145200, 146300, 137200, 143700, 141800), p)
	require.NotNil(t, noisy)
	assert.InDelta(t, 7.0, *noisy, 0.2, "only the part that stands out from the noise counts")

	unclear, _ := scoring.Improvement(toLaps(137500, 138600, 142500, 143300, 140300, 142500, 140100), p)
	require.NotNil(t, unclear)
	assert.Equal(t, 5.0, *unclear, "a range that includes no change is no change")

	clear, _ := scoring.Improvement(toLaps(147000, 139700, 134900, 132900, 132600, 129100, 129900, 129900), p)
	require.NotNil(t, clear)
	assert.Greater(t, *clear, 9.5, "a clear gain keeps its score")

	fading, _ := scoring.Improvement(toLaps(129900, 129900, 129100, 132600, 132900, 134900, 139700, 147000), p)
	require.NotNil(t, fading)
	assert.InDelta(t, 10-*clear, *fading, 0.2, "slowing down is judged the same way")
}

// ── Confidence & overall ─────────────────────────────────────────────────────

func TestConfidence_OneBadInputDragsTheWholeFigureDown(t *testing.T) {
	t.Parallel()
	p := params()

	good := scoring.Confidence(scoring.ConfidenceInputs{
		CleanLaps: 12, GPSAccuracyP75M: 4, SampleRateHz: 10,
	}, p)
	assert.InDelta(t, 1.0, good, 0.01)

	// Twenty laps of 3 Hz GPS at 40 m accuracy should not read as trustworthy
	// just because the lap count is high: the position data underneath cannot
	// support any of it.
	lotsOfBadData := scoring.Confidence(scoring.ConfidenceInputs{
		CleanLaps: 20, GPSAccuracyP75M: 40, SampleRateHz: 3,
	}, p)
	assert.InDelta(t, 0.0, lotsOfBadData, 0.001)
	assert.Less(t, lotsOfBadData, p.MinConfidence)
}

func TestOverall(t *testing.T) {
	t.Parallel()
	p := params()

	// Pace null: its weight is redistributed rather than treated as a zero.
	overall, reason := scoring.Overall([]scoring.Weighted{
		{Score: nil, Weight: p.WeightPace},
		{Score: ptr(8.0), Weight: p.WeightConsistency},
		{Score: ptr(6.0), Weight: p.WeightControl},
		{Score: ptr(4.0), Weight: p.WeightExecution},
	}, 0.9, p)
	require.NotNil(t, overall)
	assert.Empty(t, reason)

	want := (8.0*p.WeightConsistency + 6.0*p.WeightControl + 4.0*p.WeightExecution) /
		(p.WeightConsistency + p.WeightControl + p.WeightExecution)
	assert.InDelta(t, want, *overall, 0.001)

	// The confidence gate is stricter than the null policy: every sub-score
	// can be present and the overall still withheld.
	gated, reason := scoring.Overall([]scoring.Weighted{
		{Score: ptr(9.0), Weight: p.WeightPace},
		{Score: ptr(9.0), Weight: p.WeightConsistency},
	}, 0.1, p)
	assert.Nil(t, gated)
	assert.Equal(t, model.ReasonLowConfidence, reason)

	none, reason := scoring.Overall([]scoring.Weighted{
		{Score: nil, Weight: p.WeightPace},
	}, 0.9, p)
	assert.Nil(t, none)
	assert.Equal(t, model.ReasonNoSubscores, reason)
}

func ptr(v float64) *float64 { return &v }
func intPtr(v int) *int      { return &v }

// laps numbers durations 1..n.
func laps(ms ...int) []scoring.LapTime {
	out := make([]scoring.LapTime, len(ms))
	for i, d := range ms {
		out[i] = scoring.LapTime{LapNumber: i + 1, DurationMS: d}
	}
	return out
}

func TestExecution(t *testing.T) {
	t.Parallel()
	p := params()
	ms := func(v int) *int { return &v }

	tests := []struct {
		name       string
		best       int
		theo       *int
		laps       int
		want       *float64
		wantReason string
	}{
		{"no gap", 90000, ms(90000), 5, ptr(10.0), ""},
		{"1.5% gap halves", 91350, ms(90000), 5, ptr(5.0), ""},
		{"best below theoretical clamps", 89990, ms(90000), 5, ptr(10.0), ""},
		{"no segments", 90000, nil, 5, nil, model.ReasonNoSegments},
		{"two laps", 90000, ms(90000), 2, nil, model.ReasonInsufficientLaps},
	}
	for _, tt := range tests {
		got, reason := scoring.Execution(tt.best, tt.theo, tt.laps, p)
		if tt.want == nil {
			assert.Nil(t, got, tt.name)
			assert.Equal(t, tt.wantReason, reason, tt.name)
			continue
		}
		require.NotNil(t, got, tt.name)
		assert.InDelta(t, *tt.want, *got, 0.01, tt.name)
	}
}
