package service_test

import (
	"context"
	"encoding/json"
	"math"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"perseus/internal/model"
	"perseus/internal/service"
	"perseus/internal/service/scoring"
)

type fakeAnalysisRepo struct {
	session *model.Session
	samples []model.TelemetrySample
	loads   int
}

func (f *fakeAnalysisRepo) GetSessionByID(_ context.Context, id uuid.UUID) (*model.Session, error) {
	if f.session != nil {
		return f.session, nil
	}
	return &model.Session{ID: id}, nil
}

func (f *fakeAnalysisRepo) GetAllSamplesForSession(_ context.Context, _ uuid.UUID) ([]model.TelemetrySample, error) {
	f.loads++
	return f.samples, nil
}

// GetMotionSamples mirrors the real query: obd is not read, lap filters.
func (f *fakeAnalysisRepo) GetMotionSamples(_ context.Context, _ uuid.UUID, lap *int) ([]model.TelemetrySample, error) {
	f.loads++
	var out []model.TelemetrySample
	for _, s := range f.samples {
		if lap != nil && (s.LapNumber == nil || *s.LapNumber != *lap) {
			continue
		}
		s.OBD = nil
		out = append(out, s)
	}
	return out, nil
}

// loadedSamples sweeps the acceleration vector round the friction circle at a
// fixed magnitude, so the envelope is round and predictable.
func loadedSamples(count int, magnitude float64) []model.TelemetrySample {
	lap := 1
	out := make([]model.TelemetrySample, count)
	for i := range out {
		angle := 2 * math.Pi * float64(i) / float64(count) * 4
		d := float64(i)
		out[i] = model.TelemetrySample{
			ID:        uuid.New(),
			LapNumber: &lap,
			ElapsedS:  float64(i) / 10,
			SpeedMPH:  60,
			Lat:       36.0 + float64(i)/111_320.0,
			Lng:       -121.0,
			AccelX:    magnitude * math.Cos(angle),
			AccelY:    magnitude * math.Sin(angle),
			DistanceM: &d,
		}
	}
	return out
}

// ── g-g diagram ───────────────────────────────────────────────────────────────

func TestGetGG_ReportsEnvelopeAndScatter(t *testing.T) {
	t.Parallel()
	sessionID := uuid.New()
	repo := &fakeAnalysisRepo{samples: loadedSamples(800, 1.0)}

	svc := service.NewAnalysisService(repo, nil)
	out, err := svc.GetGG(context.Background(), sessionID)
	require.NoError(t, err)

	assert.Len(t, out.Sectors, service.DefaultAnalysisParams().Scoring.GripSectors)
	assert.InDelta(t, 1.0, out.PeakG, 0.05)
	assert.InDelta(t, 1.0, out.Roundness, 0.05,
		"a swept circle is a fully exploited friction circle")

	for _, sector := range out.Sectors {
		assert.Greater(t, sector.SampleCount, 0)
		assert.InDelta(t, 1.0, sector.EnvelopeG, 0.05)
	}
	assert.NotEmpty(t, out.Points)
}

// The score and the picture come from the same function, so a driver who sees a
// round plot and a low grip score would be right to distrust both.
func TestGetGG_RoundnessMatchesTheControlScore(t *testing.T) {
	t.Parallel()
	repo := &fakeAnalysisRepo{samples: loadedSamples(800, 1.0)}

	svc := service.NewAnalysisService(repo, nil)
	out, err := svc.GetGG(context.Background(), uuid.New())
	require.NoError(t, err)

	p := service.DefaultAnalysisParams().Scoring
	control, _, envelope := scoring.Control(repo.samples, p)
	require.NotNil(t, control)
	assert.InDelta(t, envelope.Roundness, out.Roundness, 1e-9)
	assert.InDelta(t, envelope.PeakG, out.PeakG, 1e-9)
}

func TestGetGG_ScatterIsDownsampled(t *testing.T) {
	t.Parallel()
	repo := &fakeAnalysisRepo{samples: loadedSamples(20_000, 1.0)}

	svc := service.NewAnalysisService(repo, nil)
	out, err := svc.GetGG(context.Background(), uuid.New())
	require.NoError(t, err)

	assert.LessOrEqual(t, len(out.Points), 1500,
		"past a couple of thousand points the plot is a solid blob")
	assert.Greater(t, len(out.Points), 500)
}

// A rotated blob scores as though the driver never combined braking with
// turning. The client has to be able to say so rather than let a driver read a
// mounting angle as a driving flaw.
func TestGetGG_ReportsWhetherTheFrameWasAligned(t *testing.T) {
	t.Parallel()
	sessionID := uuid.New()

	unaligned := &fakeAnalysisRepo{
		session: &model.Session{ID: sessionID},
		samples: loadedSamples(400, 1.0),
	}
	out, err := service.NewAnalysisService(unaligned, nil).GetGG(context.Background(), sessionID)
	require.NoError(t, err)
	assert.False(t, out.Aligned)
	assert.Nil(t, out.RotationRad)

	rotation, confidence := math.Pi/4, 0.82
	aligned := &fakeAnalysisRepo{
		session: &model.Session{
			ID:                      sessionID,
			AccelRotationRad:        &rotation,
			AccelRotationConfidence: &confidence,
		},
		samples: loadedSamples(400, 1.0),
	}
	out, err = service.NewAnalysisService(aligned, nil).GetGG(context.Background(), sessionID)
	require.NoError(t, err)
	assert.True(t, out.Aligned)
	require.NotNil(t, out.RotationRad)
	assert.InDelta(t, math.Pi/4, *out.RotationRad, 1e-9)
	require.NotNil(t, out.RotationConfidence)
	assert.InDelta(t, 0.82, *out.RotationConfidence, 1e-9)
}

// ── Track trace ───────────────────────────────────────────────────────────────

func TestGetTrace_DownsamplesAndReportsRange(t *testing.T) {
	t.Parallel()
	repo := &fakeAnalysisRepo{samples: loadedSamples(12_000, 1.0)}

	svc := service.NewAnalysisService(repo, nil)
	out, err := svc.GetTrace(context.Background(), uuid.New(), model.TraceQueryParams{})
	require.NoError(t, err)

	assert.Equal(t, model.TraceChannelSpeed, out.Channel)
	assert.LessOrEqual(t, len(out.Points), 600)
	assert.Greater(t, len(out.Points), 100)
	assert.InDelta(t, 60, out.Min, 0.01)
	assert.InDelta(t, 60, out.Max, 0.01)

	first := out.Points[0]
	assert.InDelta(t, 36.0, first.Lat, 0.01)
	require.NotNil(t, first.DistanceM)
	require.NotNil(t, first.LapNumber)
}

func TestGetTrace_LateralGChannel(t *testing.T) {
	t.Parallel()
	repo := &fakeAnalysisRepo{samples: loadedSamples(800, 1.0)}

	svc := service.NewAnalysisService(repo, nil)
	out, err := svc.GetTrace(context.Background(), uuid.New(),
		model.TraceQueryParams{Channel: model.TraceChannelLatG, Points: 200})
	require.NoError(t, err)

	assert.Equal(t, model.TraceChannelLatG, out.Channel)
	assert.GreaterOrEqual(t, out.Min, 0.0)
	assert.LessOrEqual(t, out.Max, 1.01)
	for _, p := range out.Points {
		assert.GreaterOrEqual(t, p.Value, 0.0, "lateral load is reported as a magnitude")
	}
}

func TestGetTrace_FiltersToOneLap(t *testing.T) {
	t.Parallel()
	samples := loadedSamples(400, 1.0)
	other := 2
	for i := 200; i < len(samples); i++ {
		samples[i].LapNumber = &other
	}
	repo := &fakeAnalysisRepo{samples: samples}

	svc := service.NewAnalysisService(repo, nil)
	lap := 2
	out, err := svc.GetTrace(context.Background(), uuid.New(),
		model.TraceQueryParams{Lap: &lap, Points: 1000})
	require.NoError(t, err)

	require.NotNil(t, out.LapNumber)
	assert.Equal(t, 2, *out.LapNumber)
	assert.Len(t, out.Points, 200)
	for _, p := range out.Points {
		require.NotNil(t, p.LapNumber)
		assert.Equal(t, 2, *p.LapNumber)
	}
}

func TestGetTrace_UnknownChannelIsABadRequest(t *testing.T) {
	t.Parallel()
	repo := &fakeAnalysisRepo{samples: loadedSamples(100, 1.0)}

	svc := service.NewAnalysisService(repo, nil)
	_, err := svc.GetTrace(context.Background(), uuid.New(),
		model.TraceQueryParams{Channel: "rpm"})
	assert.ErrorIs(t, err, model.ErrBadRequest)
}

func TestGetTrace_NoSamplesIsAnEmptyTrace(t *testing.T) {
	t.Parallel()
	svc := service.NewAnalysisService(&fakeAnalysisRepo{}, nil)
	out, err := svc.GetTrace(context.Background(), uuid.New(), model.TraceQueryParams{})
	require.NoError(t, err)

	assert.NotNil(t, out.Points, "an empty trace serialises as [] rather than null")
	assert.Empty(t, out.Points)
}

func TestGetTrace_KeepsEndpointsPeakAndShortStop(t *testing.T) {
	t.Parallel()
	for _, lap := range []bool{false, true} {
		samples := loadedSamples(18_000, 1.0)
		for i := range samples {
			samples[i].SpeedMPH = 40
		}
		for i := 9001; i < 9031; i++ { // 3 s stop at 10 Hz, off any stride
			samples[i].SpeedMPH = 0
		}
		samples[12_347].SpeedMPH = 88.8
		params := model.TraceQueryParams{}
		if lap {
			l := 1
			params.Lap = &l
		}
		out, err := service.NewAnalysisService(&fakeAnalysisRepo{samples: samples}, nil).
			GetTrace(context.Background(), uuid.New(), params)
		require.NoError(t, err)

		require.LessOrEqual(t, len(out.Points), 600)
		assert.Equal(t, samples[0].Lat, out.Points[0].Lat)
		assert.Equal(t, samples[len(samples)-1].Lat, out.Points[len(out.Points)-1].Lat)
		assert.Equal(t, samples[len(samples)-1].ElapsedS, out.Points[len(out.Points)-1].ElapsedS)
		assert.InDelta(t, 88.8, out.Max, 1e-9)
		assert.InDelta(t, 0, out.Min, 1e-9)
		for i := 1; i < len(out.Points); i++ {
			assert.Less(t, out.Points[i-1].ElapsedS, out.Points[i].ElapsedS)
		}
	}
}

func TestGetTrace_LongGChannelIsSigned(t *testing.T) {
	t.Parallel()
	samples := loadedSamples(100, 1.0)
	samples[10].AccelX = -1.9
	samples[20].AccelX = 1.6
	out, err := service.NewAnalysisService(&fakeAnalysisRepo{samples: samples}, nil).
		GetTrace(context.Background(), uuid.New(), model.TraceQueryParams{Channel: model.TraceChannelLongG})
	require.NoError(t, err)

	assert.Equal(t, model.TraceChannelLongG, out.Channel)
	assert.InDelta(t, -1.9, out.Min, 1e-9)
	assert.InDelta(t, 1.6, out.Max, 1e-9)
}

// ── Multi-channel trace ───────────────────────────────────────────────────────

func obdJSON(t *testing.T, reading map[string]float64) *json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(reading)
	require.NoError(t, err)
	rm := json.RawMessage(raw)
	return &rm
}

func TestGetMultiTrace_ValuesMatchSingleChannelCalls(t *testing.T) {
	t.Parallel()
	samples := loadedSamples(5_000, 1.0)
	for i := range samples {
		samples[i].SpeedMPH = 40 + 20*math.Sin(float64(i)/37)
	}
	svc := service.NewAnalysisService(&fakeAnalysisRepo{samples: samples}, nil)
	ctx := context.Background()

	multi, err := svc.GetMultiTrace(ctx, uuid.New(), model.TraceQueryParams{Channels: "speed,lat_g", Points: 800})
	require.NoError(t, err)
	require.Len(t, multi.Channels, 2)
	assert.Equal(t, "mph", multi.Channels[0].Unit)
	assert.Equal(t, "g", multi.Channels[1].Unit)

	for c, channel := range []string{model.TraceChannelSpeed, model.TraceChannelLatG} {
		single, err := svc.GetTrace(ctx, uuid.New(), model.TraceQueryParams{Channel: channel, Points: 800})
		require.NoError(t, err)
		byTime := map[float64]float64{}
		for _, p := range single.Points {
			byTime[p.ElapsedS] = p.Value
		}
		shared := 0
		for _, p := range multi.Points {
			if v, ok := byTime[p.ElapsedS]; ok {
				shared++
				require.NotNil(t, p.Values[c])
				assert.InDelta(t, v, *p.Values[c], 1e-12)
			}
		}
		assert.Greater(t, shared, 50)
		// Global extremes survive the shared downsampling.
		assert.InDelta(t, single.Min, *multi.Channels[c].Min, 1e-12)
		assert.InDelta(t, single.Max, *multi.Channels[c].Max, 1e-12)
	}
	assert.LessOrEqual(t, len(multi.Points), 1000, "the union stays near the budget")
	for i := 1; i < len(multi.Points); i++ {
		assert.Less(t, multi.Points[i-1].ElapsedS, multi.Points[i].ElapsedS)
	}
}

func TestGetMultiTrace_KeepsEachChannelsExtremes(t *testing.T) {
	t.Parallel()
	samples := loadedSamples(18_000, 1.0)
	for i := range samples {
		samples[i].SpeedMPH = 40
		samples[i].AltitudeM = 100
	}
	samples[3_333].SpeedMPH = 99
	samples[14_001].AltitudeM = 250
	samples[7_777].AltitudeM = 12

	out, err := service.NewAnalysisService(&fakeAnalysisRepo{samples: samples}, nil).
		GetMultiTrace(context.Background(), uuid.New(), model.TraceQueryParams{Channels: "speed,altitude", Points: 600})
	require.NoError(t, err)

	assert.InDelta(t, 99, *out.Channels[0].Max, 1e-9)
	assert.InDelta(t, 250, *out.Channels[1].Max, 1e-9)
	assert.InDelta(t, 12, *out.Channels[1].Min, 1e-9)
	assert.Equal(t, samples[0].ElapsedS, out.Points[0].ElapsedS)
	assert.Equal(t, samples[len(samples)-1].ElapsedS, out.Points[len(out.Points)-1].ElapsedS)
}

func TestGetMultiTrace_OBDForwardFillsAndBreaksOnDropout(t *testing.T) {
	t.Parallel()
	samples := loadedSamples(200, 1.0) // 10 Hz, elapsed 0.0 to 19.9
	update := func(i int, rpm float64) {
		samples[i].OBDUpdate = true
		samples[i].OBD = obdJSON(t, map[string]float64{"Engine RPM": rpm})
	}
	update(20, 1000)  // t=2.0
	update(40, 2000)  // t=4.0, then silence past 5 s
	update(150, 3000) // t=15.0

	out, err := service.NewAnalysisService(&fakeAnalysisRepo{samples: samples}, nil).
		GetMultiTrace(context.Background(), uuid.New(), model.TraceQueryParams{Channels: "obd:Engine RPM", Points: 2000})
	require.NoError(t, err)
	require.Len(t, out.Points, 200, "under budget every sample is returned")

	value := func(i int) *float64 { return out.Points[i].Values[0] }
	assert.Nil(t, value(0), "null before the first update")
	assert.Nil(t, value(19))
	assert.InDelta(t, 1000, *value(20), 0)
	assert.InDelta(t, 1000, *value(39), 0, "forward-filled between updates")
	assert.InDelta(t, 2000, *value(90), 0, "t=9.0 is exactly the 5 s hold")
	assert.Nil(t, value(91), "null past the dropout rule")
	assert.Nil(t, value(149))
	assert.InDelta(t, 3000, *value(150), 0)
	assert.Equal(t, "", out.Channels[0].Unit)
	assert.InDelta(t, 1000, *out.Channels[0].Min, 0)
	assert.InDelta(t, 3000, *out.Channels[0].Max, 0)
}

func TestGetMultiTrace_OBDCarriesAcrossALapBoundary(t *testing.T) {
	t.Parallel()
	samples := loadedSamples(100, 1.0)
	two := 2
	for i := 50; i < len(samples); i++ {
		samples[i].LapNumber = &two
	}
	samples[48].OBDUpdate = true
	samples[48].OBD = obdJSON(t, map[string]float64{"Throttle Position (%)": 41})

	out, err := service.NewAnalysisService(&fakeAnalysisRepo{samples: samples}, nil).
		GetMultiTrace(context.Background(), uuid.New(),
			model.TraceQueryParams{Channels: "obd:Throttle Position (%)", Lap: &two})
	require.NoError(t, err)
	require.NotNil(t, out.Points[0].Values[0], "a reading from the end of lap 1 carries into lap 2")
	assert.InDelta(t, 41, *out.Points[0].Values[0], 0)
}

func TestGetMultiTrace_RejectsBadChannelLists(t *testing.T) {
	t.Parallel()
	samples := loadedSamples(100, 1.0)
	samples[5].OBDUpdate = true
	samples[5].OBD = obdJSON(t, map[string]float64{"Engine RPM": 900})
	svc := service.NewAnalysisService(&fakeAnalysisRepo{samples: samples}, nil)

	for _, channels := range []string{
		"rpm",         // unknown
		"speed,",      // empty id
		"obd:",        // no key
		"obd:Boost",   // key never recorded
		"altitude",    // all-zero altitude is not recorded
		"speed,speed", // repeated
		"speed,lat_g,long_g,accel_z,obd:Engine RPM", // 5th channel
	} {
		_, err := svc.GetMultiTrace(context.Background(), uuid.New(), model.TraceQueryParams{Channels: channels})
		assert.ErrorIs(t, err, model.ErrBadRequest, channels)
	}

	_, err := svc.GetMultiTrace(context.Background(), uuid.New(), model.TraceQueryParams{Channels: "obd:Boost"})
	assert.ErrorContains(t, err, `"obd:Boost"`, "the error names the channel")
}

func TestTraceChannels(t *testing.T) {
	t.Parallel()
	samples := loadedSamples(50, 1.0)
	samples[0].AccelZ = 1.2
	assert.Equal(t, []string{"speed", "lat_g", "long_g", "accel_z"}, service.TraceChannels(samples),
		"no OBD adapter and no altitude")

	samples[3].AltitudeM = 12
	samples[7].OBD = obdJSON(t, map[string]float64{"Throttle Position (%)": 3, "Engine RPM": 900})
	samples[9].OBD = obdJSON(t, map[string]float64{"Engine RPM": 950})
	assert.Equal(t, []string{"speed", "lat_g", "long_g", "altitude", "accel_z",
		"obd:Engine RPM", "obd:Throttle Position (%)"}, service.TraceChannels(samples))

	for i := range samples {
		samples[i].AccelX, samples[i].AccelY, samples[i].AccelZ = 0, 0, 0
	}
	assert.NotContains(t, service.TraceChannels(samples), "lat_g", "no accelerometer")
	assert.Empty(t, service.TraceChannels(nil))
}

// A phone has no accelerometer on its GPS path, so the app sends a constant 1 g
// as accel_z. That is a default, not a reading.
func TestTraceChannels_ConstantVerticalGIsNotListed(t *testing.T) {
	t.Parallel()
	samples := loadedSamples(50, 1.0)
	for i := range samples {
		samples[i].AccelZ = 1
	}
	assert.Equal(t, []string{"speed", "lat_g", "long_g"}, service.TraceChannels(samples))

	// Summaries stored before this rule still list it, so a request for it
	// has to keep working or the app loses its other graphs too.
	_, err := service.NewAnalysisService(&fakeAnalysisRepo{samples: samples}, nil).
		GetMultiTrace(context.Background(), uuid.New(), model.TraceQueryParams{Channels: "speed,accel_z"})
	assert.NoError(t, err)
}

func TestAnalysisCache(t *testing.T) {
	t.Parallel()
	ready := &model.Session{ID: uuid.New(), SummaryStatus: model.SummaryStatusReady, UpdatedAt: time.Unix(100, 0)}

	tests := []struct {
		name      string
		session   *model.Session
		change    func(*model.Session)
		wantLoads int
	}{
		{"ready session is served from cache", ready, nil, 1},
		{"session not yet summarised is not cached",
			&model.Session{ID: uuid.New(), SummaryStatus: model.SummaryStatusPending}, nil, 2},
		{"a newer updated_at misses", &model.Session{ID: uuid.New(), SummaryStatus: model.SummaryStatusReady},
			func(s *model.Session) { s.UpdatedAt = s.UpdatedAt.Add(time.Second) }, 2},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			sess := *tc.session
			repo := &fakeAnalysisRepo{session: &sess, samples: loadedSamples(200, 1.0)}
			svc := service.NewAnalysisService(repo, nil)
			ctx := context.Background()

			_, err := svc.GetTrace(ctx, sess.ID, model.TraceQueryParams{})
			require.NoError(t, err)
			if tc.change != nil {
				tc.change(&sess)
			}
			_, err = svc.GetTrace(ctx, sess.ID, model.TraceQueryParams{})
			require.NoError(t, err)
			assert.Equal(t, tc.wantLoads, repo.loads)
		})
	}
}
