package service_test

import (
	"math"
	"testing"

	"github.com/google/uuid"

	"perseus/internal/model"
	"perseus/internal/service"
)

// The plan names summary compute cost as a Phase 1 risk worth measuring before
// it becomes a production incident: GetAllSamplesForSession loads every sample
// into memory, and the Phase 1 pipeline passes over them several times.
//
// The worst realistic case named there is a 40-minute session at 20 Hz —
// ~48,000 samples — so that is what these benchmarks size to.
const (
	benchSampleCount = 48_000
	benchHz          = 20.0
)

func benchSamples(n int) []model.TelemetrySample {
	sessionID := uuid.New()
	line := ovalLine(testCentre, 900, 200, n/10)
	out := make([]model.TelemetrySample, 0, n)

	for i := 0; i < n; i++ {
		lap := i/(n/12) + 1
		p := line[i%len(line)]
		out = append(out, model.TelemetrySample{
			ID:        uuid.New(),
			SessionID: sessionID,
			LapNumber: &lap,
			ElapsedS:  float64(i) / benchHz,
			Lat:       p.Lat,
			Lng:       p.Lng,
			SpeedMPH:  90 + 30*math.Sin(float64(i)/50.0),
			AccuracyM: 4,
			AccelX:    0.4 * math.Sin(float64(i)/6.0),
			AccelY:    0.5 * math.Cos(float64(i)/6.0),
			AccelZ:    1.0,
		})
	}
	return out
}

func BenchmarkAlignFrame(b *testing.B) {
	samples := benchSamples(benchSampleCount)
	p := service.DefaultFrameAlignmentParams()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		service.AlignFrame(samples, p)
	}
}

// BenchmarkDistanceMapper_MapSession is the one to watch: it is the only stage
// whose cost is superlinear in anything, since each sample searches a window of
// line points.
func BenchmarkDistanceMapper_MapSession(b *testing.B) {
	samples := benchSamples(benchSampleCount)
	mapper := service.NewDistanceMapper(ovalLine(testCentre, 900, 200, 2000), service.DefaultDistanceMapperParams())
	if mapper == nil {
		b.Fatal("mapper should build")
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		mapper.MapSession(samples)
	}
}

func BenchmarkClassifyLaps(b *testing.B) {
	samples := benchSamples(benchSampleCount)
	grouped := service.GroupSamplesByLap(samples)

	sessionID := samples[0].SessionID
	var laps []model.Lap
	for lapNumber := range grouped {
		laps = append(laps, closedLapForBench(sessionID, lapNumber, 200_000))
	}

	p := service.DefaultLapClassifierParams()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		service.ClassifyLaps(laps, grouped, p)
	}
}

func closedLapForBench(sessionID uuid.UUID, lapNumber, durationMS int) model.Lap {
	return closedLap(sessionID, lapNumber, durationMS)
}

// BenchmarkComputeSessionSegments measures the pass Phase 2 adds to the
// pipeline. The §6 risk row deferred the streaming rework on the condition that
// it be re-measured when F3 added passes over the samples — this is that
// measurement.
//
// The work is one walk over each lap's samples to find boundary crossings plus
// one walk per segment for the interior metrics, so it is linear in samples and
// in segments, and cheap next to distance mapping.
func BenchmarkComputeSessionSegments(b *testing.B) {
	samples := benchSamples(benchSampleCount)
	mapper := service.NewDistanceMapper(ovalLine(testCentre, 900, 200, 2000), service.DefaultDistanceMapperParams())
	if mapper == nil {
		b.Fatal("mapper should build")
	}
	mapper.MapSession(samples)

	grouped := service.GroupSamplesByLap(samples)
	sessionID := samples[0].SessionID
	var laps []model.Lap
	for lapNumber := range grouped {
		laps = append(laps, closedLapForBench(sessionID, lapNumber, 200_000))
	}

	// A 12-segment lap, the shape a config with authored split lines gives.
	boundaries := make([]float64, 0, 13)
	length := mapper.LengthM()
	for i := 0; i <= 12; i++ {
		boundaries = append(boundaries, length*float64(i)/12)
	}
	plan := &service.SegmentPlan{Boundaries: boundaries, Source: model.SegmentSourceSplitLines, LengthM: length}

	p := service.DefaultSegmentComputerParams()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		service.ComputeSessionSegments(sessionID, laps, grouped, plan, p)
	}
}

// BenchmarkRankOpportunities covers the read path: the opportunities endpoint
// recomputes the ranking on every request rather than storing it, so its cost
// is a per-request cost rather than a per-session one.
func BenchmarkRankOpportunities(b *testing.B) {
	laps := make([]model.Lap, 0, 12)
	var segments []model.LapSegment
	sessionID := uuid.New()

	for lapNumber := 1; lapNumber <= 12; lapNumber++ {
		lap := closedLapForBench(sessionID, lapNumber, 200_000)
		lap.Quality = model.LapQualityClean
		laps = append(laps, lap)
		for k := 0; k < 12; k++ {
			segments = append(segments, model.LapSegment{
				ID: uuid.New(), LapID: lap.ID, SessionID: sessionID,
				SegmentIndex: k, DurationMS: 16_000 + (lapNumber*k)%700,
				LapNumber: lapNumber,
			})
		}
	}

	p := service.DefaultSegmentComputerParams()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		service.RankOpportunities(segments, laps, p)
	}
}
