package service_test

import (
	"testing"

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

	got := qualityByLap(service.ClassifyLaps(laps, samples, 0, service.DefaultLapClassifierParams()))
	assert.Equal(t, model.LapQualityOut, got[0])
	assert.Equal(t, model.LapQualityClean, got[1])
}

func TestClassifyLaps_UnclosedLapIsAnInLap(t *testing.T) {
	t.Parallel()
	sessionID := uuid.New()
	laps := []model.Lap{lapWith(sessionID, 1, 90000), openLap(sessionID, 2)}

	got := qualityByLap(service.ClassifyLaps(laps, nil, 0, service.DefaultLapClassifierParams()))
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

	got := qualityByLap(service.ClassifyLaps(laps, samples, 0, service.DefaultLapClassifierParams()))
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

	got := qualityByLap(service.ClassifyLaps(laps, samples, 0, service.DefaultLapClassifierParams()))
	assert.Equal(t, model.LapQualityClean, got[1])
	assert.Equal(t, model.LapQualityInvalid, got[2])
	assert.Equal(t, model.LapReasonPoorGPSAccuracy, codeByLap(service.ClassifyLaps(laps, samples, 0, service.DefaultLapClassifierParams()))[2])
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

	got := qualityByLap(service.ClassifyLaps(laps, samples, 0, service.DefaultLapClassifierParams()))
	assert.Equal(t, model.LapQualityInvalid, got[2])
	assert.Equal(t, model.LapReasonLowSampleRate, codeByLap(service.ClassifyLaps(laps, samples, 0, service.DefaultLapClassifierParams()))[2])
}

// A phone that reports exactly once a second puts 36 samples in a 36.8-second
// lap: 0.98 Hz, with nothing missing.
func TestClassifyLaps_OnceASecondIsEnough(t *testing.T) {
	t.Parallel()
	sessionID := uuid.New()
	laps := []model.Lap{lapWith(sessionID, 1, 36800), lapWith(sessionID, 2, 36800)}

	onceASecond := func(lapNum int) []model.TelemetrySample {
		var out []model.TelemetrySample
		for i, s := range goodSamples(sessionID, lapNum, 36800) {
			if i%10 == 9 {
				out = append(out, s)
			}
		}
		return out
	}
	samples := map[int][]model.TelemetrySample{1: onceASecond(1), 2: onceASecond(2)}
	require.Len(t, samples[1], 36)

	got := qualityByLap(service.ClassifyLaps(laps, samples, 0, service.DefaultLapClassifierParams()))
	assert.Equal(t, model.LapQualityClean, got[1])
	assert.Equal(t, model.LapQualityClean, got[2])
}

// Only an invalid lap carries a code.
func TestClassifyLaps_TooFewSamplesHasItsOwnCode(t *testing.T) {
	t.Parallel()
	id := uuid.New()
	laps := []model.Lap{lapWith(id, 1, 90000), lapWith(id, 2, 90000)}
	samples := map[int][]model.TelemetrySample{1: goodSamples(id, 1, 90000), 2: goodSamples(id, 2, 90000)[:5]}
	got := codeByLap(service.ClassifyLaps(laps, samples, 0, service.DefaultLapClassifierParams()))
	assert.Equal(t, map[int]string{2: model.LapReasonTooFewSamples}, got)
}

func codeByLap(laps []model.Lap) map[int]string {
	out := map[int]string{}
	for _, l := range laps {
		if l.QualityReasonCode != nil {
			out[l.LapNumber] = *l.QualityReasonCode
		}
	}
	return out
}

func TestClassifyLaps_OutlierLapTimeIsTraffic(t *testing.T) {
	t.Parallel()
	sessionID := uuid.New()

	// Six consistent laps and one much slower — the shape of getting stuck
	// behind someone for a lap.
	durations := []int{90000, 90500, 89800, 115000, 90200, 90100, 89900}
	var laps []model.Lap
	samples := map[int][]model.TelemetrySample{}
	for i, d := range durations {
		lapNum := i + 1
		laps = append(laps, lapWith(sessionID, lapNum, d))
		samples[lapNum] = goodSamples(sessionID, lapNum, d)
	}

	got := qualityByLap(service.ClassifyLaps(laps, samples, 0, service.DefaultLapClassifierParams()))
	assert.Equal(t, model.LapQualityTraffic, got[4], "the outlier lap")
	for _, lap := range []int{1, 2, 3, 5, 6, 7} {
		assert.Equal(t, model.LapQualityClean, got[lap], "lap %d", lap)
	}
}

func TestClassifyLaps_TooFewLapsForOutlierRules(t *testing.T) {
	t.Parallel()
	sessionID := uuid.New()

	// Three laps, one slow. With this few, the quartiles are the laps
	// themselves and calling one traffic would be noise, not judgement.
	durations := []int{90000, 115000, 90500}
	var laps []model.Lap
	samples := map[int][]model.TelemetrySample{}
	for i, d := range durations {
		lapNum := i + 1
		laps = append(laps, lapWith(sessionID, lapNum, d))
		samples[lapNum] = goodSamples(sessionID, lapNum, d)
	}

	got := qualityByLap(service.ClassifyLaps(laps, samples, 0, service.DefaultLapClassifierParams()))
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
	got := qualityByLap(service.ClassifyLaps(laps, nil, 0, service.DefaultLapClassifierParams()))
	assert.Equal(t, model.LapQualityClean, got[1])
	assert.Equal(t, model.LapQualityClean, got[2])
}

func TestClassifyLaps_MissingSamplesForOneLapIsInvalid(t *testing.T) {
	t.Parallel()
	sessionID := uuid.New()
	laps := []model.Lap{lapWith(sessionID, 1, 90000), lapWith(sessionID, 2, 90000)}

	// Once other laps have telemetry, a lap with none is a real coverage hole.
	samples := map[int][]model.TelemetrySample{1: goodSamples(sessionID, 1, 90000)}

	got := qualityByLap(service.ClassifyLaps(laps, samples, 0, service.DefaultLapClassifierParams()))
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

	for _, l := range service.ClassifyLaps(laps, nil, 0, service.DefaultLapClassifierParams()) {
		require.NotNil(t, l.QualityReason, "lap %d", l.LapNumber)
		assert.NotEmpty(t, *l.QualityReason, "lap %d", l.LapNumber)
	}
}

func TestClassifyLaps_DoesNotMutateInput(t *testing.T) {
	t.Parallel()
	sessionID := uuid.New()
	laps := []model.Lap{lapWith(sessionID, 0, 120000)}

	service.ClassifyLaps(laps, nil, 0, service.DefaultLapClassifierParams())
	assert.Empty(t, laps[0].Quality, "input laps must be left alone")
}

func cooldownLaps(sessionID uuid.UUID, durations ...int) ([]model.Lap, map[int][]model.TelemetrySample) {
	var laps []model.Lap
	samples := map[int][]model.TelemetrySample{}
	for i, d := range durations {
		laps = append(laps, lapWith(sessionID, i+1, d))
		samples[i+1] = goodSamples(sessionID, i+1, d)
	}
	return laps, samples
}

// Too few laps for quartiles, but a lap at three times the others was a stop.
func TestClassifyLaps_StoppedLapInShortSessionIsTraffic(t *testing.T) {
	t.Parallel()
	id := uuid.New()
	p := service.DefaultLapClassifierParams()

	laps, samples := cooldownLaps(id, 138300, 137400, 427200, 140100)
	got := qualityByLap(service.ClassifyLaps(laps, samples, 0, p))
	assert.Equal(t, map[int]string{
		1: model.LapQualityClean, 2: model.LapQualityClean,
		3: model.LapQualityTraffic, 4: model.LapQualityClean,
	}, got)

	laps, samples = cooldownLaps(id, 427200, 138300)
	got = qualityByLap(service.ClassifyLaps(laps, samples, 0, p))
	assert.Equal(t, model.LapQualityClean, got[1], "two laps cannot say which one is wrong")
}

func TestClassifyLaps_CooldownLap(t *testing.T) {
	t.Parallel()
	id := uuid.New()
	p := service.DefaultLapClassifierParams()

	laps, samples := cooldownLaps(id, 90000, 90200, 89900, 90100, 120000)
	got := service.ClassifyLaps(laps, samples, 0, p)
	assert.Equal(t, model.LapQualityIn, got[4].Quality)
	assert.Contains(t, *got[4].QualityReason, "cool-down")

	laps, samples = cooldownLaps(id, 90000, 90200, 89900, 90100, 90300)
	assert.Equal(t, model.LapQualityClean, qualityByLap(service.ClassifyLaps(laps, samples, 0, p))[5])

	laps, samples = cooldownLaps(id, 90000, 90200, 120000)
	assert.Equal(t, model.LapQualityIn, qualityByLap(service.ClassifyLaps(laps, samples, 0, p))[3], "works without a fence")

	laps, samples = cooldownLaps(id, 90000, 120000)
	assert.Equal(t, model.LapQualityClean, qualityByLap(service.ClassifyLaps(laps, samples, 0, p))[2])
}

func TestClassifyLaps_SlowLapBeforeStandingStartIsInLap(t *testing.T) {
	t.Parallel()
	id := uuid.New()
	laps, samples := cooldownLaps(id, 90000, 90200, 89900, 115000, 90100, 90000, 90100, 90200)
	for i := 0; i < 3; i++ {
		samples[5][i].SpeedMPH = 0.5
	}
	got := qualityByLap(service.ClassifyLaps(laps, samples, 0, service.DefaultLapClassifierParams()))
	assert.Equal(t, model.LapQualityIn, got[4])
	assert.Equal(t, model.LapQualityOut, got[5])
}

// movingSamples is goodSamples spread northward over roughly metres of ground.
func movingSamples(sessionID uuid.UUID, lapNum, durationMS int, metres float64) []model.TelemetrySample {
	s := goodSamples(sessionID, lapNum, durationMS)
	const metresPerDegLat = 111_195.0
	for i := range s {
		s[i].Lat = metres / metresPerDegLat * float64(i) / float64(len(s)-1)
	}
	return s
}

func TestClassifyLaps_ShortLapIsInvalid(t *testing.T) {
	t.Parallel()
	id := uuid.New()
	tests := []struct {
		name      string
		distances map[int]float64 // lap → metres covered
		want      map[int]string
	}{
		{"pit-lane cut-through among full laps",
			map[int]float64{1: 4100, 2: 4170, 3: 4080, 4: 228},
			map[int]string{1: model.LapQualityClean, 2: model.LapQualityClean, 3: model.LapQualityClean, 4: model.LapQualityInvalid}},
		{"a lap just over the fraction stays clean",
			map[int]float64{1: 4100, 2: 4170, 3: 4080, 4: 3000},
			map[int]string{4: model.LapQualityClean}},
		{"a leftover after a single full lap",
			map[int]float64{1: 4100, 2: 228},
			map[int]string{1: model.LapQualityClean, 2: model.LapQualityInvalid}},
		{"two laps cannot say an earlier one is short",
			map[int]float64{1: 2200, 2: 4100},
			map[int]string{1: model.LapQualityClean, 2: model.LapQualityClean}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var laps []model.Lap
			samples := map[int][]model.TelemetrySample{}
			for n, d := range tc.distances {
				laps = append(laps, lapWith(id, n, 90000))
				samples[n] = movingSamples(id, n, 90000, d)
			}
			got := service.ClassifyLaps(laps, samples, 0, service.DefaultLapClassifierParams())
			byLap := qualityByLap(got)
			for n, want := range tc.want {
				assert.Equal(t, want, byLap[n], "lap %d", n)
			}
			for _, l := range got {
				if l.Quality == model.LapQualityInvalid {
					assert.Contains(t, *l.QualityReason, "covered 228 m of a")
					assert.Equal(t, model.LapReasonShortDistance, *l.QualityReasonCode)
				}
			}
		})
	}
}

// An out-lap and a leftover have no full lap to compare with, only the layout.
func TestClassifyLaps_LoneLeftoverIsJudgedByLayoutLength(t *testing.T) {
	t.Parallel()
	id := uuid.New()
	laps := []model.Lap{lapWith(id, 0, 160000), lapWith(id, 1, 8000)}
	samples := map[int][]model.TelemetrySample{
		0: movingSamples(id, 0, 160000, 3900), 1: movingSamples(id, 1, 8000, 228),
	}
	p := service.DefaultLapClassifierParams()
	assert.Equal(t, model.LapQualityInvalid, qualityByLap(service.ClassifyLaps(laps, samples, 4100, p))[1])
	assert.Equal(t, model.LapQualityClean, qualityByLap(service.ClassifyLaps(laps, samples, 0, p))[1], "unknown layout length")
}

// The recorder ran on past the line, so the cool-down lap is not the last one.
func TestClassifyLaps_CooldownLapBeforeALeftover(t *testing.T) {
	t.Parallel()
	id := uuid.New()
	var laps []model.Lap
	samples := map[int][]model.TelemetrySample{}
	for i, lap := range []struct {
		ms     int
		metres float64
	}{{90000, 4100}, {90200, 4100}, {89900, 4100}, {90100, 4100}, {120000, 4100}, {8000, 228}} {
		laps = append(laps, lapWith(id, i+1, lap.ms))
		samples[i+1] = movingSamples(id, i+1, lap.ms, lap.metres)
	}
	got := qualityByLap(service.ClassifyLaps(laps, samples, 0, service.DefaultLapClassifierParams()))
	assert.Equal(t, model.LapQualityIn, got[5])
	assert.Equal(t, model.LapQualityInvalid, got[6])
}

// A driver this steady has a spread of tenths, and under 1% off it is not traffic.
func TestClassifyLaps_SteadyDriverIsNotHeldUpByTenths(t *testing.T) {
	t.Parallel()
	id := uuid.New()
	p := service.DefaultLapClassifierParams()
	laps, samples := cooldownLaps(id, 148000, 147100, 147400, 147300, 147500, 146900, 147200, 147100)
	assert.Equal(t, model.LapQualityClean, qualityByLap(service.ClassifyLaps(laps, samples, 0, p))[1])

	laps, samples = cooldownLaps(id, 152000, 147100, 147400, 147300, 147500, 146900, 147200, 147100)
	assert.Equal(t, model.LapQualityTraffic, qualityByLap(service.ClassifyLaps(laps, samples, 0, p))[1], "3% off still is")
}

func TestGroupSamplesByLap(t *testing.T) {
	t.Parallel()
	lap := func(n int) *int { return &n }
	tests := []struct {
		name string
		laps []*int
		want map[int][]float64 // lap → elapsed values in order
	}{
		{"contiguous runs", []*int{lap(0), lap(1), lap(1), lap(2)},
			map[int][]float64{0: {0}, 1: {1, 2}, 2: {3}}},
		{"a lap that reappears is joined in order", []*int{lap(1), lap(2), lap(1)},
			map[int][]float64{1: {0, 2}, 2: {1}}},
		{"samples without a lap are dropped", []*int{nil, lap(1), nil, lap(1)},
			map[int][]float64{1: {1, 3}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			samples := make([]model.TelemetrySample, len(tc.laps))
			for i, l := range tc.laps {
				samples[i] = model.TelemetrySample{LapNumber: l, ElapsedS: float64(i)}
			}
			got := service.GroupSamplesByLap(samples)
			require.Len(t, got, len(tc.want))
			for n, want := range tc.want {
				var elapsed []float64
				for _, s := range got[n] {
					elapsed = append(elapsed, s.ElapsedS)
				}
				assert.Equal(t, want, elapsed, "lap %d", n)
			}

			// A bucket is capped at its run: appending must not overwrite
			// the samples behind it.
			before := append([]model.TelemetrySample(nil), samples...)
			for n := range got {
				_ = append(got[n], model.TelemetrySample{ElapsedS: -1})
			}
			assert.Equal(t, before, samples)
		})
	}
}
