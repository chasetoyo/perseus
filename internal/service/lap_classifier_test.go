package service_test

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"perseus/internal/model"
	"perseus/internal/service"
)

// lapWith builds a closed lap of the given duration.
func lapWith(sessionID uuid.UUID, lapNum, durationMS int) model.Lap {
	return closedLap(sessionID, lapNum, durationMS)
}

// goodSamples is telemetry that clears every quality rule: enough of it, at a
// real rate, accurate, and at speed throughout.
func goodSamples(sessionID uuid.UUID, lapNum, durationMS int) []model.TelemetrySample {
	return flyingLapSamples(sessionID, lapNum, durationMS, 0, 100)
}

func qualityByLap(laps []model.Lap) map[int]string {
	out := make(map[int]string, len(laps))
	for _, l := range laps {
		out[l.LapNumber] = l.Quality
	}
	return out
}

func TestClassifyLaps_LapZeroIsAlwaysTheOutLap(t *testing.T) {
	t.Parallel()
	sessionID := uuid.New()
	laps := []model.Lap{lapWith(sessionID, 0, 120000), lapWith(sessionID, 1, 90000)}
	samples := map[int][]model.TelemetrySample{
		0: goodSamples(sessionID, 0, 120000),
		1: goodSamples(sessionID, 1, 90000),
	}

	got := qualityByLap(service.ClassifyLaps(laps, samples, service.DefaultLapClassifierParams()))
	assert.Equal(t, model.LapQualityOut, got[0])
	assert.Equal(t, model.LapQualityClean, got[1])
}

func TestClassifyLaps_UnclosedLapIsAnInLap(t *testing.T) {
	t.Parallel()
	sessionID := uuid.New()
	laps := []model.Lap{lapWith(sessionID, 1, 90000), openLap(sessionID, 2)}

	got := qualityByLap(service.ClassifyLaps(laps, nil, service.DefaultLapClassifierParams()))
	assert.Equal(t, model.LapQualityClean, got[1])
	assert.Equal(t, model.LapQualityIn, got[2])
}

func TestClassifyLaps_StandingStartIsAnOutLapWhateverItsNumber(t *testing.T) {
	t.Parallel()
	sessionID := uuid.New()
	laps := []model.Lap{lapWith(sessionID, 1, 90000), lapWith(sessionID, 5, 90000)}

	// Lap 5 begins from rest — the driver rejoined after a break in the pits.
	fromRest := goodSamples(sessionID, 5, 90000)
	for i := 0; i < 3; i++ {
		fromRest[i].SpeedMPH = 0.5
	}

	samples := map[int][]model.TelemetrySample{
		1: goodSamples(sessionID, 1, 90000),
		5: fromRest,
	}

	got := qualityByLap(service.ClassifyLaps(laps, samples, service.DefaultLapClassifierParams()))
	assert.Equal(t, model.LapQualityClean, got[1])
	assert.Equal(t, model.LapQualityOut, got[5], "a mid-session standing start is still an out-lap")
}

func TestClassifyLaps_PoorGPSAccuracyIsInvalid(t *testing.T) {
	t.Parallel()
	sessionID := uuid.New()
	laps := []model.Lap{lapWith(sessionID, 1, 90000), lapWith(sessionID, 2, 90000)}

	noisy := goodSamples(sessionID, 2, 90000)
	for i := range noisy {
		noisy[i].AccuracyM = 60
	}

	samples := map[int][]model.TelemetrySample{
		1: goodSamples(sessionID, 1, 90000),
		2: noisy,
	}

	got := qualityByLap(service.ClassifyLaps(laps, samples, service.DefaultLapClassifierParams()))
	assert.Equal(t, model.LapQualityClean, got[1])
	assert.Equal(t, model.LapQualityInvalid, got[2])
}

func TestClassifyLaps_SparseCoverageIsInvalid(t *testing.T) {
	t.Parallel()
	sessionID := uuid.New()
	laps := []model.Lap{lapWith(sessionID, 1, 90000), lapWith(sessionID, 2, 90000)}

	// 20 samples across a 90-second lap: 0.2 Hz, wide enough to hide a corner.
	sparse := goodSamples(sessionID, 2, 90000)[:20]

	samples := map[int][]model.TelemetrySample{
		1: goodSamples(sessionID, 1, 90000),
		2: sparse,
	}

	got := qualityByLap(service.ClassifyLaps(laps, samples, service.DefaultLapClassifierParams()))
	assert.Equal(t, model.LapQualityInvalid, got[2])
}

func TestClassifyLaps_OutlierLapTimeIsTraffic(t *testing.T) {
	t.Parallel()
	sessionID := uuid.New()

	// Six consistent laps and one much slower — the shape of getting stuck
	// behind someone for a lap.
	durations := []int{90000, 90500, 89800, 90200, 90100, 89900, 115000}
	var laps []model.Lap
	samples := map[int][]model.TelemetrySample{}
	for i, d := range durations {
		lapNum := i + 1
		laps = append(laps, lapWith(sessionID, lapNum, d))
		samples[lapNum] = goodSamples(sessionID, lapNum, d)
	}

	got := qualityByLap(service.ClassifyLaps(laps, samples, service.DefaultLapClassifierParams()))
	assert.Equal(t, model.LapQualityTraffic, got[7], "the outlier lap")
	for lap := 1; lap <= 6; lap++ {
		assert.Equal(t, model.LapQualityClean, got[lap], "lap %d", lap)
	}
}

func TestClassifyLaps_TooFewLapsForOutlierRules(t *testing.T) {
	t.Parallel()
	sessionID := uuid.New()

	// Three laps, one slow. With this few, the quartiles are the laps
	// themselves and calling one traffic would be noise, not judgement.
	durations := []int{90000, 90500, 115000}
	var laps []model.Lap
	samples := map[int][]model.TelemetrySample{}
	for i, d := range durations {
		lapNum := i + 1
		laps = append(laps, lapWith(sessionID, lapNum, d))
		samples[lapNum] = goodSamples(sessionID, lapNum, d)
	}

	got := qualityByLap(service.ClassifyLaps(laps, samples, service.DefaultLapClassifierParams()))
	for lap := 1; lap <= 3; lap++ {
		assert.Equal(t, model.LapQualityClean, got[lap], "lap %d", lap)
	}
}

func TestClassifyLaps_NoTelemetryAtAllJudgesOnTimingAlone(t *testing.T) {
	t.Parallel()
	sessionID := uuid.New()
	laps := []model.Lap{lapWith(sessionID, 1, 90000), lapWith(sessionID, 2, 90000)}

	// A session whose samples were never uploaded is not evidence about the
	// driving, so the telemetry rules are skipped rather than failing it.
	got := qualityByLap(service.ClassifyLaps(laps, nil, service.DefaultLapClassifierParams()))
	assert.Equal(t, model.LapQualityClean, got[1])
	assert.Equal(t, model.LapQualityClean, got[2])
}

func TestClassifyLaps_MissingSamplesForOneLapIsInvalid(t *testing.T) {
	t.Parallel()
	sessionID := uuid.New()
	laps := []model.Lap{lapWith(sessionID, 1, 90000), lapWith(sessionID, 2, 90000)}

	// Once other laps have telemetry, a lap with none is a real coverage hole.
	samples := map[int][]model.TelemetrySample{1: goodSamples(sessionID, 1, 90000)}

	got := qualityByLap(service.ClassifyLaps(laps, samples, service.DefaultLapClassifierParams()))
	assert.Equal(t, model.LapQualityClean, got[1])
	assert.Equal(t, model.LapQualityInvalid, got[2])
}

func TestClassifyLaps_EveryLapGetsAReason(t *testing.T) {
	t.Parallel()
	sessionID := uuid.New()
	laps := []model.Lap{
		lapWith(sessionID, 0, 120000),
		lapWith(sessionID, 1, 90000),
		openLap(sessionID, 2),
	}

	for _, l := range service.ClassifyLaps(laps, nil, service.DefaultLapClassifierParams()) {
		require.NotNil(t, l.QualityReason, "lap %d", l.LapNumber)
		assert.NotEmpty(t, *l.QualityReason, "lap %d", l.LapNumber)
	}
}

func TestClassifyLaps_DoesNotMutateInput(t *testing.T) {
	t.Parallel()
	sessionID := uuid.New()
	laps := []model.Lap{lapWith(sessionID, 0, 120000)}

	service.ClassifyLaps(laps, nil, service.DefaultLapClassifierParams())
	assert.Empty(t, laps[0].Quality, "input laps must be left alone")
}

func TestGroupSamplesByLap(t *testing.T) {
	t.Parallel()
	sessionID := uuid.New()
	unassigned := model.TelemetrySample{ID: uuid.New(), SessionID: sessionID, RecordedAt: time.Now()}

	samples := []model.TelemetrySample{
		telemetryAt(sessionID, 1, 0, 60, 0),
		telemetryAt(sessionID, 1, 0.1, 61, 0),
		telemetryAt(sessionID, 2, 0.2, 62, 0),
		unassigned,
	}

	grouped := service.GroupSamplesByLap(samples)
	assert.Len(t, grouped[1], 2)
	assert.Len(t, grouped[2], 1)
	assert.Len(t, grouped, 2, "a sample with no lap number belongs to no lap")
}
