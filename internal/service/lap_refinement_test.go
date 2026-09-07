package service_test

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"perseus/internal/model"
	"perseus/internal/service"
)

// Segment-aware refinement of the lap classifier: the sharpening F2 was
// deferred until segment times existed, and Phase 3's scores are only as clean
// as the lap set they run on.
//
// The distinction it exists to draw: a lap slow in one or two segments and
// normal everywhere else was held up, and excluding it protects the driver's
// record; a lap slow everywhere was driven badly, and excluding it would delete
// the driver's worst laps from their own consistency score.

// refinementFixture builds a session of laps whose segment times are supplied
// per lap, and returns the laps and their segments.
func refinementFixture(t *testing.T, perLapSegmentMS [][]int, quality []string) ([]model.Lap, []model.LapSegment) {
	t.Helper()
	require.Len(t, quality, len(perLapSegmentMS))

	sessionID := uuid.New()
	var laps []model.Lap
	var segments []model.LapSegment

	for i, segmentTimes := range perLapSegmentMS {
		total := 0
		for _, ms := range segmentTimes {
			total += ms
		}
		lap := cleanLap(i+1, total)
		lap.Quality = quality[i]
		laps = append(laps, lap)

		offset := 0
		for k, ms := range segmentTimes {
			// Minimum speed falls with segment time, which is what a car being
			// slowed actually does; the incident rule needs a speed to read.
			speed := 60.0 * float64(segmentTimes[0]) / float64(ms)
			segments = append(segments, model.LapSegment{
				ID: uuid.New(), LapID: lap.ID, SessionID: sessionID,
				SegmentIndex: k, EntryOffsetMS: offset, DurationMS: ms,
				MinSpeedMPH: &speed, LapNumber: lap.LapNumber,
			})
			offset += ms
		}
	}
	return laps, segments
}

// A lap held up in a single corner keeps the traffic label: it is not evidence
// about the driver and must stay out of their record.
func TestRefineLapQualities_SlowInOneSegmentStaysTraffic(t *testing.T) {
	t.Parallel()

	base := []int{30000, 30000, 30000}
	perLap := [][]int{base, base, base, base, base, base, base, base}
	quality := []string{
		model.LapQualityClean, model.LapQualityClean, model.LapQualityClean,
		model.LapQualityClean, model.LapQualityClean, model.LapQualityClean,
		model.LapQualityClean, model.LapQualityClean,
	}
	// Introduce a little natural spread so the segments have a measurable one.
	for i := range perLap[:7] {
		perLap[i] = []int{30000 + i*80, 30000 - i*60, 30000 + i*40}
	}
	// The last lap loses six seconds in one segment only.
	perLap[7] = []int{30000, 36000, 30000}
	quality[7] = model.LapQualityTraffic

	laps, segments := refinementFixture(t, perLap, quality)
	refined := service.RefineLapQualities(laps, segments, service.DefaultLapClassifierParams())

	assert.Equal(t, model.LapQualityTraffic, qualityByLap(refined)[8],
		"slow in one segment and normal in the rest is being held up")
}

// A lap slow everywhere was the driver, and reverting it to clean is what stops
// the classifier quietly deleting a driver's worst laps from their own
// consistency score.
func TestRefineLapQualities_SlowEverywhereRevertsToClean(t *testing.T) {
	t.Parallel()

	perLap := [][]int{
		{30000, 30000, 30000},
		{30080, 29940, 30040},
		{30160, 29880, 30080},
		{30040, 29970, 30020},
		{29960, 30030, 29980},
		{30120, 29910, 30060},
		{30000, 30000, 30000},
		// Two seconds down in every segment: a bad lap, not a blocked one.
		{32000, 32000, 32000},
	}
	quality := make([]string, len(perLap))
	for i := range quality {
		quality[i] = model.LapQualityClean
	}
	quality[7] = model.LapQualityTraffic

	laps, segments := refinementFixture(t, perLap, quality)
	refined := service.RefineLapQualities(laps, segments, service.DefaultLapClassifierParams())

	assert.Equal(t, model.LapQualityClean, qualityByLap(refined)[8],
		"a lap slow in every segment is the driver's own, however slow it was")
	require.NotNil(t, refined[7].QualityReason)
	assert.Contains(t, *refined[7].QualityReason, "not traffic")
}

// incident was never assignable before segment times existed; such laps landed
// as traffic — the right exclusion under the wrong name.
func TestRefineLapQualities_SpeedCollapseIsAnIncident(t *testing.T) {
	t.Parallel()

	perLap := [][]int{
		{30000, 30000, 30000},
		{30080, 29940, 30040},
		{30160, 29880, 30080},
		{30040, 29970, 30020},
		{29960, 30030, 29980},
		{30120, 29910, 30060},
		{30000, 30000, 30000},
		// A spin: one segment far slower than any other lap's, with the car's
		// minimum speed inside it collapsing to a crawl.
		{30000, 90000, 30000},
	}
	quality := make([]string, len(perLap))
	for i := range quality {
		quality[i] = model.LapQualityClean
	}
	quality[7] = model.LapQualityTraffic

	laps, segments := refinementFixture(t, perLap, quality)
	refined := service.RefineLapQualities(laps, segments, service.DefaultLapClassifierParams())

	assert.Equal(t, model.LapQualityIncident, qualityByLap(refined)[8])
	require.NotNil(t, refined[7].QualityReason)
	assert.Contains(t, *refined[7].QualityReason, "speed collapse")
}

// out, in and invalid describe the lap's structure and telemetry, not its pace.
// Segment times say nothing about any of them and must not revisit them.
func TestRefineLapQualities_LeavesStructuralVerdictsAlone(t *testing.T) {
	t.Parallel()

	perLap := [][]int{
		{30000, 30000, 30000},
		{30080, 29940, 30040},
		{30160, 29880, 30080},
		{30040, 29970, 30020},
		{29960, 30030, 29980},
		{30120, 29910, 30060},
		{60000, 60000, 60000}, // an out-lap, slow everywhere
	}
	quality := []string{
		model.LapQualityClean, model.LapQualityClean, model.LapQualityClean,
		model.LapQualityClean, model.LapQualityClean, model.LapQualityClean,
		model.LapQualityOut,
	}

	laps, segments := refinementFixture(t, perLap, quality)
	refined := service.RefineLapQualities(laps, segments, service.DefaultLapClassifierParams())

	assert.Equal(t, model.LapQualityOut, qualityByLap(refined)[7])
}

// An unsegmentable config must not silently reclassify a session it cannot see
// into.
func TestRefineLapQualities_NoSegmentsChangesNothing(t *testing.T) {
	t.Parallel()

	laps := []model.Lap{cleanLap(1, 90000), cleanLap(2, 120000)}
	laps[1].Quality = model.LapQualityTraffic

	refined := service.RefineLapQualities(laps, nil, service.DefaultLapClassifierParams())
	assert.Equal(t, model.LapQualityClean, refined[0].Quality)
	assert.Equal(t, model.LapQualityTraffic, refined[1].Quality)
}

// With too few laps timed on a segment there is no spread to judge against, and
// every lap would look abnormal against a baseline of one.
func TestRefineLapQualities_TooFewLapsPerSegmentChangesNothing(t *testing.T) {
	t.Parallel()

	perLap := [][]int{
		{30000, 30000, 30000},
		{30000, 60000, 30000},
	}
	quality := []string{model.LapQualityClean, model.LapQualityTraffic}

	laps, segments := refinementFixture(t, perLap, quality)
	refined := service.RefineLapQualities(laps, segments, service.DefaultLapClassifierParams())
	assert.Equal(t, model.LapQualityTraffic, qualityByLap(refined)[2])
}
