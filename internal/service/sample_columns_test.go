package service_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"perseus/internal/model"
	"perseus/internal/service"
)

func columnsOf(t *testing.T, samples []model.TelemetrySample, hz int) *model.SampleColumnsResponse {
	t.Helper()
	out, err := service.NewAnalysisService(&fakeAnalysisRepo{samples: samples}, nil).
		GetSampleColumns(context.Background(), uuid.New(), hz)
	require.NoError(t, err)
	return out
}

func TestGetSampleColumns_LeavesTenHzAlone(t *testing.T) {
	samples := loadedSamples(500, 1)
	// Clock jitter of a real logger.
	for i := range samples {
		if i%3 == 0 {
			samples[i].ElapsedS += 0.004
		}
	}
	out := columnsOf(t, samples, 0)
	assert.Len(t, out.ElapsedS, 500)
	assert.Len(t, out.Lat, 500)
	assert.Equal(t, 60.0, out.SpeedMPH[7])
}

func TestGetSampleColumns_ThinsKeepingFixesLapEndsAndReadings(t *testing.T) {
	one, two := 1, 2
	reading := json.RawMessage(`{"Engine RPM": 4200}`)
	samples := make([]model.TelemetrySample, 1000) // 20 s at 50 Hz, two laps
	for i := range samples {
		lap := &one
		if i >= 503 {
			lap = &two
		}
		samples[i] = model.TelemetrySample{
			ElapsedS:  float64(i) / 50,
			LapNumber: lap,
			GPSUpdate: i%5 == 2,
		}
	}
	samples[104].OBD, samples[104].OBDUpdate = &reading, true

	out := columnsOf(t, samples, 10)

	assert.InDelta(t, 200, len(out.ElapsedS), 15)

	fixes, readings := 0, 0
	for i, fix := range out.GPSUpdate {
		if fix {
			fixes++
		}
		if v := out.OBD["Engine RPM"][i]; v != nil {
			readings++
			assert.Equal(t, 4200.0, *v)
			assert.InDelta(t, 2.08, out.ElapsedS[i], 0.1)
		}
	}
	assert.InDelta(t, 200, fixes, 5, "a kept row is the fix, not a repeat of it")
	assert.Equal(t, 1, readings)

	// Both laps keep the exact times they started and ended at.
	for _, end := range []float64{0, 10.04, 10.06, 19.98} {
		assert.Contains(t, out.ElapsedS, end)
	}
}

func TestGetSampleColumns_EmptySessionHasEmptyArrays(t *testing.T) {
	body, err := json.Marshal(columnsOf(t, nil, 10))
	require.NoError(t, err)
	assert.Contains(t, string(body), `"elapsed_s":[]`)
	assert.Contains(t, string(body), `"obd":{}`)
}
