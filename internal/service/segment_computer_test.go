package service_test

import (
	"encoding/json"
	"fmt"
	"math"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"perseus/internal/model"
	"perseus/internal/service"
)

// ── Helpers ───────────────────────────────────────────────────────────────────

// straightLine builds a north-running line of the given length, which makes
// arc length along it easy to reason about: at this latitude one degree of
// latitude is ~111 km, so the points are placed by metres directly.
func straightLine(lengthM float64, points int) []model.GeoPoint {
	const metresPerDegLat = 111_320.0
	out := make([]model.GeoPoint, points)
	for i := range out {
		frac := float64(i) / float64(points-1)
		out[i] = model.GeoPoint{Lat: 36.0 + (lengthM*frac)/metresPerDegLat, Lng: -121.0}
	}
	return out
}

func rawJSON(t *testing.T, v any) *json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	require.NoError(t, err)
	raw := json.RawMessage(b)
	return &raw
}

// lapSamples builds one lap's samples advancing at a constant metresPerSample
// per interval, so segment times are exactly predictable.
func lapSamples(lapNumber int, count int, intervalS, metresPerSample, speedMPH float64) []model.TelemetrySample {
	out := make([]model.TelemetrySample, count)
	for i := range out {
		d := float64(i) * metresPerSample
		out[i] = model.TelemetrySample{
			ID:        uuid.New(),
			ElapsedS:  float64(i) * intervalS,
			LapNumber: &lapNumber,
			SpeedMPH:  speedMPH,
			DistanceM: &d,
		}
	}
	return out
}

func cleanLap(number int, durationMS int) model.Lap {
	d := durationMS
	return model.Lap{
		ID:         uuid.New(),
		LapNumber:  number,
		DurationMS: &d,
		Quality:    model.LapQualityClean,
	}
}

// ── DeriveSegmentPlan ─────────────────────────────────────────────────────────

func TestDeriveSegmentPlanPrefersSplitLines(t *testing.T) {
	line := straightLine(900, 200)
	mapper := service.NewDistanceMapper(line, service.DefaultDistanceMapperParams())
	require.NotNil(t, mapper)

	// Two split lines, each a short east-west span whose midpoint sits on the
	// racing line at roughly 300 m and 600 m.
	const metresPerDegLat = 111_320.0
	at := func(m float64) float64 { return 36.0 + m/metresPerDegLat }
	geom := model.ConfigGeometry{
		DrivingLine: rawJSON(t, map[string]any{"points": line}),
		SplitLines: rawJSON(t, [][]float64{
			{at(300), -121.0001, at(300), -120.9999},
			{at(600), -121.0001, at(600), -120.9999},
		}),
		// Corners are present too, and must be ignored: an authored split is
		// what the driver knows as a sector.
		Corners: rawJSON(t, [][]float64{{at(100), -121.0}, {at(500), -121.0}, {at(800), -121.0}}),
	}

	plan := service.DeriveSegmentPlan(geom, mapper, service.DefaultSegmentComputerParams())
	require.NotNil(t, plan)
	assert.Equal(t, model.SegmentSourceSplitLines, plan.Source)
	assert.Equal(t, 3, plan.Count(), "two splits divide the lap into three segments")

	require.Len(t, plan.Boundaries, 4)
	assert.InDelta(t, 0, plan.Boundaries[0], 1)
	assert.InDelta(t, 300, plan.Boundaries[1], 10)
	assert.InDelta(t, 600, plan.Boundaries[2], 10)
	assert.InDelta(t, 900, plan.Boundaries[3], 10)
}

func TestDeriveSegmentPlanFallsBackToCorners(t *testing.T) {
	line := straightLine(900, 200)
	mapper := service.NewDistanceMapper(line, service.DefaultDistanceMapperParams())
	const metresPerDegLat = 111_320.0
	at := func(m float64) float64 { return 36.0 + m/metresPerDegLat }

	// Corners at 100, 500 and 800 m put boundaries at their midpoints, 300 and
	// 650, so each of the three segments holds exactly one corner.
	geom := model.ConfigGeometry{
		DrivingLine: rawJSON(t, map[string]any{"points": line}),
		Corners:     rawJSON(t, [][]float64{{at(100), -121.0}, {at(500), -121.0}, {at(800), -121.0}}),
	}

	plan := service.DeriveSegmentPlan(geom, mapper, service.DefaultSegmentComputerParams())
	require.NotNil(t, plan)
	assert.Equal(t, model.SegmentSourceCorners, plan.Source)
	assert.Equal(t, 3, plan.Count())
	assert.InDelta(t, 300, plan.Boundaries[1], 10)
	assert.InDelta(t, 650, plan.Boundaries[2], 10)
}

func TestDeriveSegmentPlanWithoutGeometry(t *testing.T) {
	line := straightLine(900, 200)
	mapper := service.NewDistanceMapper(line, service.DefaultDistanceMapperParams())
	p := service.DefaultSegmentComputerParams()

	// The common case: a config with a driving line and nothing else. Most of
	// the seeded configs are here, and inventing boundaries for them would be
	// worse than leaving the session on lap-level analysis.
	assert.Nil(t, service.DeriveSegmentPlan(
		model.ConfigGeometry{DrivingLine: rawJSON(t, map[string]any{"points": line})}, mapper, p))

	// A single corner has no midpoint to split at.
	const metresPerDegLat = 111_320.0
	assert.Nil(t, service.DeriveSegmentPlan(model.ConfigGeometry{
		DrivingLine: rawJSON(t, map[string]any{"points": line}),
		Corners:     rawJSON(t, [][]float64{{36.0 + 400/metresPerDegLat, -121.0}}),
	}, mapper, p))

	// No mapper at all — a config with no driving line to project onto.
	assert.Nil(t, service.DeriveSegmentPlan(model.ConfigGeometry{}, nil, p))
}

func TestDeriveSegmentPlanDropsCrowdedBoundaries(t *testing.T) {
	line := straightLine(900, 200)
	mapper := service.NewDistanceMapper(line, service.DefaultDistanceMapperParams())
	const metresPerDegLat = 111_320.0
	at := func(m float64) float64 { return 36.0 + m/metresPerDegLat }

	// Three splits: one at 300 m, a duplicate 10 m later, and one 20 m before
	// the finish line. Only the first survives — the duplicate is nearer than
	// MinSegmentLengthM, and the last would leave a 20 m final segment.
	geom := model.ConfigGeometry{
		DrivingLine: rawJSON(t, map[string]any{"points": line}),
		SplitLines: rawJSON(t, [][]float64{
			{at(300), -121.0001, at(300), -120.9999},
			{at(310), -121.0001, at(310), -120.9999},
			{at(880), -121.0001, at(880), -120.9999},
		}),
	}

	plan := service.DeriveSegmentPlan(geom, mapper, service.DefaultSegmentComputerParams())
	require.NotNil(t, plan)
	assert.Equal(t, 2, plan.Count(), "crowded boundaries are dropped, not merged")
	assert.InDelta(t, 300, plan.Boundaries[1], 10)
}

func TestParseSplitLineMidpoints(t *testing.T) {
	// The flat [lat1,lng1,lat2,lng2] contract shape.
	mids := service.ParseSplitLineMidpoints(rawJSON(t, [][]float64{{36.0, -121.0, 36.2, -121.4}}))
	require.Len(t, mids, 1)
	assert.InDelta(t, 36.1, mids[0].Lat, 1e-9)
	assert.InDelta(t, -121.2, mids[0].Lng, 1e-9)

	// The object wrapper.
	mids = service.ParseSplitLineMidpoints(rawJSON(t, map[string]any{
		"lines": [][]float64{{36.0, -121.0, 36.2, -121.4}},
	}))
	require.Len(t, mids, 1)
	assert.InDelta(t, 36.1, mids[0].Lat, 1e-9)

	// Malformed input yields nothing rather than a partial line.
	assert.Empty(t, service.ParseSplitLineMidpoints(rawJSON(t, [][]float64{{36.0, -121.0}})))
	assert.Empty(t, service.ParseSplitLineMidpoints(nil))
}

// ── Segment timing ────────────────────────────────────────────────────────────

func TestComputeLapSegmentsTimesEachSegment(t *testing.T) {
	// 901 samples at 10 Hz advancing 1 m each: a 900 m lap in 90 s.
	samples := lapSamples(1, 901, 0.1, 1.0, 22.4)
	lap := cleanLap(1, 90_000)
	plan := &service.SegmentPlan{Boundaries: []float64{0, 300, 600, 900}, LengthM: 900}

	segments := service.ComputeLapSegments(uuid.New(), lap, samples, plan, service.DefaultSegmentComputerParams())
	require.Len(t, segments, 3)

	for i, seg := range segments {
		assert.Equal(t, i, seg.SegmentIndex)
		assert.Equal(t, lap.ID, seg.LapID)
		assert.Equal(t, 1, seg.LapNumber)
		assert.Equal(t, 30_000, seg.DurationMS, "each third of a constant-speed lap takes a third of the time")
		assert.Equal(t, i*30_000, seg.EntryOffsetMS)
	}

	// Segment times sum to the lap time, which is what makes the theoretical
	// best comparable to the actual best lap.
	total := 0
	for _, seg := range segments {
		total += seg.DurationMS
	}
	assert.Equal(t, *lap.DurationMS, total)
}

func TestComputeLapSegmentsInterpolatesBoundaryCrossings(t *testing.T) {
	// Samples every 10 m, so a boundary at 305 m falls squarely between two of
	// them. Quantising to the sample grid would give 30.0 s; interpolating
	// gives 30.5 s.
	samples := lapSamples(1, 91, 1.0, 10.0, 22.4)
	lap := cleanLap(1, 90_000)
	plan := &service.SegmentPlan{Boundaries: []float64{0, 305, 900}, LengthM: 900}

	segments := service.ComputeLapSegments(uuid.New(), lap, samples, plan, service.DefaultSegmentComputerParams())
	require.Len(t, segments, 2)
	assert.Equal(t, 30_500, segments[0].DurationMS,
		"the crossing is interpolated between samples, not snapped to one")
	assert.Equal(t, 30_500, segments[1].EntryOffsetMS)
}

func TestComputeLapSegmentsIsInvariantToSampleRate(t *testing.T) {
	// The same 900 m lap in 90 s, recorded at 10 Hz and at 2 Hz. Segment times
	// must not depend on the device.
	plan := &service.SegmentPlan{Boundaries: []float64{0, 300, 600, 900}, LengthM: 900}
	p := service.DefaultSegmentComputerParams()

	fast := service.ComputeLapSegments(uuid.New(), cleanLap(1, 90_000),
		lapSamples(1, 901, 0.1, 1.0, 22.4), plan, p)
	slow := service.ComputeLapSegments(uuid.New(), cleanLap(1, 90_000),
		lapSamples(1, 181, 0.5, 5.0, 22.4), plan, p)

	require.Len(t, fast, 3)
	require.Len(t, slow, 3)
	for i := range fast {
		assert.InDelta(t, fast[i].DurationMS, slow[i].DurationMS, 1,
			"segment %d should time the same at 10 Hz and 2 Hz", i)
	}
}

func TestComputeLapSegmentsTruncatesAbandonedLap(t *testing.T) {
	// The lap stops at 500 m of 900. The segments it never entered have no
	// time, and must not be zero-filled.
	samples := lapSamples(1, 501, 0.1, 1.0, 22.4)
	lap := cleanLap(1, 50_000)
	plan := &service.SegmentPlan{Boundaries: []float64{0, 300, 600, 900}, LengthM: 900}

	segments := service.ComputeLapSegments(uuid.New(), lap, samples, plan, service.DefaultSegmentComputerParams())
	require.Len(t, segments, 1, "only the segment the lap completed is timed")
	assert.Equal(t, 0, segments[0].SegmentIndex)
	assert.Equal(t, 30_000, segments[0].DurationMS)
}

func TestComputeLapSegmentsAnchorsFinalSegmentToLapDuration(t *testing.T) {
	// The last sample falls 4 m short of the finish line, as it does on any
	// real lap. The final segment must still be timed, and to the recorded
	// lap duration rather than to the short sample.
	samples := lapSamples(1, 897, 0.1, 1.0, 22.4) // reaches 896 m of 900
	lap := cleanLap(1, 90_000)
	plan := &service.SegmentPlan{Boundaries: []float64{0, 300, 600, 900}, LengthM: 900}

	segments := service.ComputeLapSegments(uuid.New(), lap, samples, plan, service.DefaultSegmentComputerParams())
	require.Len(t, segments, 3)

	total := 0
	for _, seg := range segments {
		total += seg.DurationMS
	}
	assert.Equal(t, 90_000, total, "the anchored lap still sums to its recorded duration")
}

func TestComputeLapSegmentsTimesTheLastSectorOfAOnceASecondLap(t *testing.T) {
	// 100 mph is 44.7 m a second, so the last sample can be that far short of a
	// line the car did cross.
	const mps = 44.704
	plan := &service.SegmentPlan{Boundaries: []float64{0, 1000, 2000, 3000}, LengthM: 3000}
	lapMS := int(math.Round(3000 / mps * 1000)) // 67.1 s

	tests := map[string]struct {
		lastSecond int // the last sample the lap has
		durationMS int
		want       int
	}{
		"last sample 5 m short":                                {67, lapMS, 3},
		"last sample 49 m short":                               {66, lapMS, 3},
		"abandoned 49 m short of the line":                     {66, 66_000, 2},
		"abandoned 500 m short of the line":                    {56, 56_000, 2},
		"lap time runs on after the car stopped being tracked": {56, 58_000, 2},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			samples := lapSamples(1, tt.lastSecond+1, 1, mps, 100)
			segments := service.ComputeLapSegments(uuid.New(), cleanLap(1, tt.durationMS), samples, plan, service.DefaultSegmentComputerParams())
			require.Len(t, segments, tt.want)
			if tt.want == 3 {
				last := segments[2]
				assert.InDelta(t, 1000/mps*1000, last.DurationMS, 2)
				assert.InDelta(t, tt.durationMS, last.EntryOffsetMS+last.DurationMS, 1, "the sectors add up to the lap")
			}
		})
	}
}

func TestComputeLapSegmentsSkipsThinLap(t *testing.T) {
	// Too few distance-mapped samples to say anything about where time went.
	samples := lapSamples(1, 5, 0.1, 1.0, 22.4)
	plan := &service.SegmentPlan{Boundaries: []float64{0, 2, 4}, LengthM: 4}

	assert.Empty(t, service.ComputeLapSegments(uuid.New(), cleanLap(1, 500), samples, plan,
		service.DefaultSegmentComputerParams()))
}

func TestComputeLapSegmentsWithoutPlan(t *testing.T) {
	samples := lapSamples(1, 901, 0.1, 1.0, 22.4)
	assert.Empty(t, service.ComputeLapSegments(uuid.New(), cleanLap(1, 90_000), samples, nil,
		service.DefaultSegmentComputerParams()))
}

func TestComputeLapSegmentsCapturesInteriorMetrics(t *testing.T) {
	samples := lapSamples(1, 901, 0.1, 1.0, 100.0)
	// A braking-and-cornering event in the middle segment only.
	for i := 350; i < 400; i++ {
		samples[i].SpeedMPH = 40.0
		samples[i].AccelX = -1.1 // braking
		samples[i].AccelY = 0.9  // lateral
	}
	plan := &service.SegmentPlan{Boundaries: []float64{0, 300, 600, 900}, LengthM: 900}

	segments := service.ComputeLapSegments(uuid.New(), cleanLap(1, 90_000), samples, plan,
		service.DefaultSegmentComputerParams())
	require.Len(t, segments, 3)

	require.NotNil(t, segments[1].MinSpeedMPH)
	assert.InDelta(t, 40.0, *segments[1].MinSpeedMPH, 0.01)
	assert.InDelta(t, 1.1, *segments[1].MaxBrakeG, 0.01)
	assert.InDelta(t, 0.9, *segments[1].MaxLatG, 0.01)

	// The clean segments saw none of it.
	assert.InDelta(t, 100.0, *segments[0].MinSpeedMPH, 0.01)
	assert.InDelta(t, 0.0, *segments[0].MaxBrakeG, 0.01)
}

// ── Opportunities & theoretical best ──────────────────────────────────────────

// sessionWithSegmentTimes builds laps and their segments directly from a table
// of per-lap segment durations, so the ranking can be tested without going
// through geometry.
func sessionWithSegmentTimes(times [][]int, quality string) ([]model.Lap, []model.LapSegment) {
	sessionID := uuid.New()
	laps := make([]model.Lap, len(times))
	var segments []model.LapSegment

	for i, lapTimes := range times {
		total := 0
		for _, d := range lapTimes {
			total += d
		}
		lap := cleanLap(i+1, total)
		lap.Quality = quality
		laps[i] = lap

		offset := 0
		for k, d := range lapTimes {
			segments = append(segments, model.LapSegment{
				ID:            uuid.New(),
				LapID:         lap.ID,
				SessionID:     sessionID,
				SegmentIndex:  k,
				EntryOffsetMS: offset,
				DurationMS:    d,
				LapNumber:     lap.LapNumber,
			})
			offset += d
		}
	}
	return laps, segments
}

func TestRankOpportunitiesOrdersByTimeAvailable(t *testing.T) {
	// Segment 1 is where this driver is inconsistent: their median is 2.0 s off
	// their best there, against 0.2 s in segment 0 and 0.5 s in segment 2.
	laps, segments := sessionWithSegmentTimes([][]int{
		{30_000, 30_000, 30_000},
		{30_200, 32_000, 30_500},
		{30_400, 32_400, 31_000},
	}, model.LapQualityClean)

	ranked := service.RankOpportunities(segments, laps, service.DefaultSegmentComputerParams())
	require.Len(t, ranked, 3)

	assert.Equal(t, 1, ranked[0].SegmentIndex, "the biggest gap ranks first")
	assert.Equal(t, 30_000, ranked[0].BestMS)
	assert.Equal(t, 32_000, ranked[0].MedianMS)
	assert.Equal(t, 2_000, ranked[0].LossMS)
	assert.Equal(t, 3, ranked[0].LapCount)
	assert.Equal(t, laps[0].ID, ranked[0].BestLapID)
	assert.Equal(t, 1, ranked[0].BestLapNumber)

	assert.Equal(t, 2, ranked[1].SegmentIndex)
	assert.Equal(t, 500, ranked[1].LossMS)
	assert.Equal(t, 0, ranked[2].SegmentIndex)
	assert.Equal(t, 200, ranked[2].LossMS)
}

func TestRankOpportunitiesIgnoresDirtyLaps(t *testing.T) {
	// A traffic lap that is 10 s slow in one segment must not become the
	// median that segment is judged against.
	laps, segments := sessionWithSegmentTimes([][]int{
		{30_000, 30_000},
		{30_100, 30_200},
		{30_050, 30_100},
		{30_000, 40_000},
	}, model.LapQualityClean)
	laps[3].Quality = model.LapQualityTraffic

	ranked := service.RankOpportunities(segments, laps, service.DefaultSegmentComputerParams())
	require.Len(t, ranked, 2)
	for _, opp := range ranked {
		assert.Equal(t, 3, opp.LapCount, "only the three clean laps are counted")
		assert.Less(t, opp.LossMS, 1_000, "the traffic lap does not drag the median out")
	}
}

func TestRankOpportunitiesNeedsEnoughCleanLaps(t *testing.T) {
	// With two laps the "median" is an average of the only two laps driven,
	// and every gap is half the difference between them — a ranking of noise.
	laps, segments := sessionWithSegmentTimes([][]int{
		{30_000, 30_000},
		{31_000, 32_000},
	}, model.LapQualityClean)

	assert.Nil(t, service.RankOpportunities(segments, laps, service.DefaultSegmentComputerParams()))
}

func TestTheoreticalBestSumsSegmentBests(t *testing.T) {
	// Best segment times are 30.0, 30.5 and 30.2 across three laps: a 90.7 s
	// lap the driver demonstrably had in them, against a 91.0 s actual best.
	laps, segments := sessionWithSegmentTimes([][]int{
		{30_000, 31_000, 30_500}, // 91.5
		{30_300, 30_500, 30_200}, // 91.0
		{30_400, 30_800, 30_400}, // 91.6
	}, model.LapQualityClean)
	plan := &service.SegmentPlan{Boundaries: []float64{0, 300, 600, 900}}

	best := service.TheoreticalBestMS(segments, laps, plan, service.DefaultSegmentComputerParams())
	require.NotNil(t, best)
	assert.Equal(t, 30_000+30_500+30_200, *best)
	assert.Less(t, *best, 91_000, "the theoretical best beats the actual best lap")
}

func TestTheoreticalBestNeedsEverySegment(t *testing.T) {
	// A sum over a subset is not a lap time. Dropping every row for the last
	// segment must yield nil, not a flatteringly short "lap".
	laps, segments := sessionWithSegmentTimes([][]int{
		{30_000, 31_000, 30_500},
		{30_300, 30_500, 30_200},
	}, model.LapQualityClean)

	var partial []model.LapSegment
	for _, s := range segments {
		if s.SegmentIndex != 2 {
			partial = append(partial, s)
		}
	}
	plan := &service.SegmentPlan{Boundaries: []float64{0, 300, 600, 900}}

	assert.Nil(t, service.TheoreticalBestMS(partial, laps, plan, service.DefaultSegmentComputerParams()))
}

func TestTheoreticalBestWithoutCleanLaps(t *testing.T) {
	laps, segments := sessionWithSegmentTimes([][]int{
		{30_000, 31_000},
		{30_300, 30_500},
	}, model.LapQualityTraffic)
	plan := &service.SegmentPlan{Boundaries: []float64{0, 300, 600}}

	assert.Nil(t, service.TheoreticalBestMS(segments, laps, plan, service.DefaultSegmentComputerParams()))
	assert.Nil(t, service.TheoreticalBestMS(segments, laps, nil, service.DefaultSegmentComputerParams()))
}

// ── Session-level ─────────────────────────────────────────────────────────────

func TestComputeSessionSegmentsCoversEveryLap(t *testing.T) {
	plan := &service.SegmentPlan{Boundaries: []float64{0, 300, 600, 900}, LengthM: 900}
	laps := []model.Lap{cleanLap(1, 90_000), cleanLap(2, 90_000)}
	byLap := map[int][]model.TelemetrySample{
		1: lapSamples(1, 901, 0.1, 1.0, 22.4),
		2: lapSamples(2, 901, 0.1, 1.0, 22.4),
	}

	segments := service.ComputeSessionSegments(uuid.New(), laps, byLap, plan,
		service.DefaultSegmentComputerParams())
	assert.Len(t, segments, 6, "three segments on each of two laps")

	// One lap with no telemetry costs only its own rows.
	delete(byLap, 2)
	segments = service.ComputeSessionSegments(uuid.New(), laps, byLap, plan,
		service.DefaultSegmentComputerParams())
	assert.Len(t, segments, 3)
}

func TestComputeSessionSegmentsWithoutPlan(t *testing.T) {
	laps := []model.Lap{cleanLap(1, 90_000)}
	byLap := map[int][]model.TelemetrySample{1: lapSamples(1, 901, 0.1, 1.0, 22.4)}

	assert.Empty(t, service.ComputeSessionSegments(uuid.New(), laps, byLap, nil,
		service.DefaultSegmentComputerParams()))
}

func TestSegmentPlanCount(t *testing.T) {
	for _, tc := range []struct {
		plan *service.SegmentPlan
		want int
	}{
		{nil, 0},
		{&service.SegmentPlan{}, 0},
		{&service.SegmentPlan{Boundaries: []float64{0}}, 0},
		{&service.SegmentPlan{Boundaries: []float64{0, 900}}, 1},
		{&service.SegmentPlan{Boundaries: []float64{0, 300, 900}}, 2},
	} {
		t.Run(fmt.Sprint(tc.want), func(t *testing.T) {
			assert.Equal(t, tc.want, tc.plan.Count())
		})
	}
}

// ── GPS dropouts ──────────────────────────────────────────────────────────────

// drivenLap is a 900 m lap in 90 s at 10 Hz whose samples also carry positions,
// which is what a dropout is recognised by.
func drivenLap() []model.TelemetrySample {
	const metresPerDegLat = 111_320.0
	samples := lapSamples(1, 901, 0.1, 1.0, 22.4)
	for i := range samples {
		samples[i].Lat, samples[i].Lng = 36.0+*samples[i].DistanceM/metresPerDegLat, -121.0
	}
	return samples
}

func TestComputeLapSegmentsLeavesOutSectorsTimedAcrossADropout(t *testing.T) {
	// freeze repeats sample from's position on every sample up to to.
	freeze := func(s []model.TelemetrySample, from, to int) []model.TelemetrySample {
		for i := from + 1; i < to; i++ {
			s[i].Lat, s[i].Lng, s[i].DistanceM = s[from].Lat, s[from].Lng, s[from].DistanceM
		}
		return s
	}

	tests := map[string]struct {
		samples func() []model.TelemetrySample
		want    []int
	}{
		"no rows for 20 s around the first boundary": {
			func() []model.TelemetrySample {
				s := drivenLap()
				return append(s[:200:200], s[400:]...)
			}, []int{2, 3},
		},
		"last position repeated for 20 s while moving": {
			func() []model.TelemetrySample { return freeze(drivenLap(), 200, 400) }, []int{2, 3},
		},
		"stale fix after the dropout, then a jump to the real position": {
			func() []model.TelemetrySample {
				s := drivenLap()
				stale := s[219]
				stale.ElapsedS = s[399].ElapsedS
				return append(append(s[:200:200], stale), s[400:]...)
			}, []int{2, 3},
		},
		"dropout inside one sector": {
			func() []model.TelemetrySample {
				s := drivenLap()
				return append(s[:30:30], s[170:]...)
			}, []int{0, 1, 2, 3},
		},
		"one missed fix at 1 Hz": {
			func() []model.TelemetrySample {
				s := drivenLap()
				return append(s[:215:215], s[235:]...)
			}, []int{0, 1, 2, 3},
		},
	}

	plan := &service.SegmentPlan{Boundaries: []float64{0, 225, 450, 675, 900}, LengthM: 900}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			segments := service.ComputeLapSegments(uuid.New(), cleanLap(1, 90_000), tt.samples(), plan, service.DefaultSegmentComputerParams())
			var got []int
			for _, s := range segments {
				got = append(got, s.SegmentIndex)
				assert.InDelta(t, 22_500, s.DurationMS, 150)
				assert.InDelta(t, s.SegmentIndex*22_500, s.EntryOffsetMS, 150)
			}
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestComputeLapSegmentsTimesALapThatStopsInOnePlace(t *testing.T) {
	// Stopped for 20 s, 1 m before the boundary. The position repeats because
	// the car is still, not because the GPS was lost.
	samples := drivenLap()
	var stopped []model.TelemetrySample
	for i := 1; i <= 200; i++ {
		s := samples[224]
		s.ElapsedS += float64(i) * 0.1
		s.SpeedMPH = 0
		stopped = append(stopped, s)
	}
	rest := samples[225:]
	for i := range rest {
		rest[i].ElapsedS += 20
	}
	lap := append(append(samples[:225:225], stopped...), rest...)
	plan := &service.SegmentPlan{Boundaries: []float64{0, 225, 900}, LengthM: 900}

	segments := service.ComputeLapSegments(uuid.New(), cleanLap(1, 110_000), lap, plan, service.DefaultSegmentComputerParams())
	require.Len(t, segments, 2)
	assert.InDelta(t, 42_500, segments[0].DurationMS, 1)
}
