package scoring_test

import (
	"math"
	"math/rand"
	"sort"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"perseus/internal/model"
	"perseus/internal/service/scoring"
)

// The distribution check the plan makes a prerequisite for releasing v2.
//
// Every constant in Params is a defensible starting point rather than a
// measured one, and the specific way a wrong constant fails is silent: the
// score still returns a plausible number, but every driver gets nearly the same
// one. A scale on which everybody scores 5.0 is worse than no scale, because it
// looks like a measurement.
//
// So these tests sweep each sub-score across the range of driving it is meant
// to distinguish and assert that the output actually spreads: it uses most of
// the scale, it does not clump at the midpoint, and it does not pin at the ends.
// They are calibration tests, not correctness tests — a failure here means a
// constant needs moving, not that the formula is wrong.

// distributionBounds is what a usable sub-score distribution has to satisfy.
type distributionBounds struct {
	// minSpread is how much of the 0–10 scale the sweep must cover.
	minSpread float64
	// maxNearMidpoint is the largest share of results allowed within 0.5 of
	// 5.0. A score that clumps at the midpoint is reporting "average" for
	// everyone, which is what the fabricated 5.0 defaults did.
	maxNearMidpoint float64
	// maxPinned is the largest share allowed within 0.1 of either end, where
	// the score has stopped distinguishing anything.
	maxPinned float64
}

func assertDistribution(t *testing.T, name string, scores []float64, want distributionBounds) {
	t.Helper()
	require.NotEmpty(t, scores, "%s produced no scores at all", name)

	sorted := append([]float64(nil), scores...)
	sort.Float64s(sorted)
	spread := sorted[len(sorted)-1] - sorted[0]

	nearMidpoint, pinned := 0, 0
	for _, s := range scores {
		if math.Abs(s-5.0) < 0.5 {
			nearMidpoint++
		}
		if s < 0.1 || s > 9.9 {
			pinned++
		}
	}
	midpointShare := float64(nearMidpoint) / float64(len(scores))
	pinnedShare := float64(pinned) / float64(len(scores))

	t.Logf("%s: n=%d min=%.2f median=%.2f max=%.2f spread=%.2f midpoint=%.0f%% pinned=%.0f%%",
		name, len(scores), sorted[0], sorted[len(sorted)/2], sorted[len(sorted)-1],
		spread, midpointShare*100, pinnedShare*100)

	assert.GreaterOrEqual(t, spread, want.minSpread,
		"%s uses too little of the scale to distinguish drivers", name)
	assert.LessOrEqual(t, midpointShare, want.maxNearMidpoint,
		"%s clumps at the midpoint, which is what a fabricated default looks like", name)
	assert.LessOrEqual(t, pinnedShare, want.maxPinned,
		"%s pins at the ends, where it has stopped measuring anything", name)
}

// Pace across the range of lap times a driver plausibly returns against their
// own benchmark: roughly 5% either side of it, since a driver who is 20% off
// their own PB at the same track in the same car had a different kind of day.
func TestCalibration_PaceSpreadsAcrossPlausiblePace(t *testing.T) {
	t.Parallel()
	p := params()
	const referenceMS = 90000

	var scores []float64
	for offsetPct := -5.0; offsetPct <= 5.0; offsetPct += 0.25 {
		best := int(float64(referenceMS) * (1 + offsetPct/100))
		score, _ := scoring.Pace(best, &scoring.Reference{DurationMS: referenceMS}, p)
		require.NotNil(t, score)
		scores = append(scores, *score)
	}

	assertDistribution(t, "pace", scores, distributionBounds{
		minSpread: 8.0, maxNearMidpoint: 0.20, maxPinned: 0.35,
	})
}

// Consistency across the lap-time spreads a real session shows, from a
// metronomic driver to one who is still learning the track.
func TestCalibration_ConsistencySpreadsAcrossRealSpreads(t *testing.T) {
	t.Parallel()
	p := params()
	rng := rand.New(rand.NewSource(1))

	var scores []float64
	for targetRMAD := 0.000; targetRMAD <= 0.040; targetRMAD += 0.001 {
		durations := make([]int, 0, 12)
		for i := 0; i < 12; i++ {
			// Normal noise at the target relative spread. The 1.4826 factor in
			// rMAD makes it comparable to a standard deviation, so generating
			// from one lands close to the other.
			durations = append(durations, int(90000*(1+rng.NormFloat64()*targetRMAD)))
		}
		score, _ := scoring.Consistency(durations, p)
		require.NotNil(t, score)
		scores = append(scores, *score)
	}

	assertDistribution(t, "consistency", scores, distributionBounds{
		minSpread: 8.0, maxNearMidpoint: 0.25, maxPinned: 0.35,
	})
}

// Improvement across the session-long gains a driver actually makes, from
// slowing down as tyres go off to finding two seconds over an afternoon.
func TestCalibration_ImprovementSpreadsAcrossRealTrends(t *testing.T) {
	t.Parallel()
	p := params()

	var scores []float64
	for gainPct := -4.0; gainPct <= 4.0; gainPct += 0.2 {
		const n = 10
		laps := make([]scoring.LapTime, 0, n)
		for i := 0; i < n; i++ {
			f := float64(i) / float64(n-1)
			laps = append(laps, scoring.LapTime{
				LapNumber:  i + 1,
				DurationMS: int(90000 * (1 - gainPct/100*f)),
			})
		}
		score, _ := scoring.Improvement(laps, p)
		require.NotNil(t, score)
		scores = append(scores, *score)
	}

	assertDistribution(t, "improvement", scores, distributionBounds{
		minSpread: 8.0, maxNearMidpoint: 0.25, maxPinned: 0.35,
	})
}

// Control across driving styles, from a driver who only ever loads the car on
// one axis at a time to one filling the friction circle.
func TestCalibration_ControlSpreadsAcrossDrivingStyles(t *testing.T) {
	t.Parallel()
	p := params()
	rng := rand.New(rand.NewSource(2))

	var scores []float64
	for combination := 0.0; combination <= 1.0; combination += 0.05 {
		samples := combinedLoadSamples(rng, combination, 800)
		score, _, _ := scoring.Control(samples, p)
		require.NotNil(t, score)
		scores = append(scores, *score)
	}

	assertDistribution(t, "control", scores, distributionBounds{
		minSpread: 3.0, maxNearMidpoint: 0.40, maxPinned: 0.35,
	})
}

// combinedLoadSamples fakes a driver who combines braking and cornering to a
// given degree.
//
// The load direction sweeps continuously around the circle, as it does in a
// car — a driver rolls off the brake and into the steering, they do not
// teleport between axes. What varies is how much load the driver carries in the
// directions *between* the axes: at combination 0 the diagonals are empty, the
// X-shaped g-g plot of someone braking in a straight line and then turning; at
// 1 the envelope is round.
//
// Sweeping rather than jumping matters for more than realism. A fixture that
// stepped between axes on consecutive samples would carry enormous jerk and
// score zero on smoothness for every driver, which would hide whatever the grip
// component was doing behind a constant.
func combinedLoadSamples(rng *rand.Rand, combination float64, count int) []model.TelemetrySample {
	lap := 1
	const revolutions = 4

	out := make([]model.TelemetrySample, 0, count)
	for i := 0; i < count; i++ {
		angle := 2 * math.Pi * revolutions * float64(i) / float64(count)

		// |cos(2θ)| raised to a power is 1 on the axes and falls away sharply
		// off them, so this interpolates between a genuine X — a driver who
		// releases the brake before turning, carrying almost nothing on the
		// diagonals — and a circle.
		axisAlignment := math.Pow(math.Abs(math.Cos(2*angle)), 6)
		magnitude := combination + (1-combination)*axisAlignment
		magnitude *= 0.95 + rng.Float64()*0.1

		out = append(out, model.TelemetrySample{
			ID:        uuid.New(),
			LapNumber: &lap,
			ElapsedS:  float64(i) / 10,
			SpeedMPH:  60,
			AccelX:    magnitude * math.Cos(angle),
			AccelY:    magnitude * math.Sin(angle),
		})
	}
	return out
}

// Confidence must separate the sessions worth trusting from the ones that are
// not, rather than passing or failing everything.
func TestCalibration_ConfidenceSeparatesGoodSessionsFromBad(t *testing.T) {
	t.Parallel()
	p := params()

	var below, above int
	for _, laps := range []int{1, 3, 5, 8, 12, 20} {
		for _, accuracy := range []float64{3, 8, 14, 25} {
			for _, hz := range []float64{1, 5, 10, 20} {
				c := scoring.Confidence(scoring.ConfidenceInputs{
					CleanLaps: laps, GPSAccuracyP75M: accuracy, SampleRateHz: hz,
				}, p)
				assert.GreaterOrEqual(t, c, 0.0)
				assert.LessOrEqual(t, c, 1.0)
				if c < p.MinConfidence {
					below++
				} else {
					above++
				}
			}
		}
	}

	t.Logf("confidence: %d sessions below the floor, %d above", below, above)
	assert.Greater(t, below, 0, "the floor must exclude something or it is not a floor")
	assert.Greater(t, above, 0, "a floor that excludes every session excludes the product")
}
