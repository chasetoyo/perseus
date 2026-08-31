package service_test

import (
	"math"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"perseus/internal/model"
	"perseus/internal/service"
)

// mountedSession simulates a device rotated by mountAngle relative to the
// vehicle. The car's true acceleration is generated first, then rotated *into*
// the device frame — which is exactly the situation AlignFrame has to undo.
func mountedSession(mountAngle float64, n int, lateralG float64) []model.TelemetrySample {
	sessionID := uuid.New()
	lap := 1
	out := make([]model.TelemetrySample, 0, n)

	speed := 60.0
	for i := 0; i < n; i++ {
		t := float64(i) / 10.0 // 10 Hz

		// True longitudinal acceleration: alternating braking and driving,
		// which is what gives the fit something to correlate against.
		//
		// The lateral signal is deliberately the quadrature of the
		// longitudinal one, so the two are uncorrelated over the window. The
		// estimator is biased when they are not — see AlignFrame's doc
		// comment — and that bias is a separate property from the one this
		// fixture exists to check.
		trueLong := 0.4 * math.Sin(float64(i)/6.0)
		trueLat := lateralG * math.Cos(float64(i)/6.0)

		// Integrate to get the speed a GPS would report.
		if i > 0 {
			speed += trueLong * 9.80665 / 0.44704 * 0.1
		}

		// Rotate the vehicle-frame acceleration into the device frame.
		cos, sin := math.Cos(mountAngle), math.Sin(mountAngle)
		deviceX := trueLong*cos - trueLat*sin
		deviceY := trueLong*sin + trueLat*cos

		out = append(out, model.TelemetrySample{
			ID:        uuid.New(),
			SessionID: sessionID,
			LapNumber: &lap,
			ElapsedS:  t,
			SpeedMPH:  speed,
			AccelX:    deviceX,
			AccelY:    deviceY,
			AccelZ:    1.0,
		})
	}
	return out
}

func TestAlignFrame_RecoversKnownMountAngle(t *testing.T) {
	t.Parallel()

	for _, mount := range []float64{0, math.Pi / 6, math.Pi / 2, -math.Pi / 4, 2.5} {
		samples := mountedSession(mount, 600, 0.5)
		a := service.AlignFrame(samples, service.DefaultFrameAlignmentParams())

		require.True(t, a.OK, "mount %.2f rad: fit should succeed, got %q", mount, a.Reason)

		// The recovered rotation should undo the mount. Compare as angles so
		// that ±2π wrapping does not fail an otherwise correct fit.
		diff := math.Atan2(math.Sin(a.ThetaRad-mount), math.Cos(a.ThetaRad-mount))
		assert.InDelta(t, 0.0, diff, 0.05,
			"mount %.2f rad: recovered %.2f rad", mount, a.ThetaRad)
	}
}

func TestAlignFrame_RotateRestoresVehicleAxes(t *testing.T) {
	t.Parallel()
	const mount = math.Pi / 3

	samples := mountedSession(mount, 600, 0.5)
	a := service.AlignFrame(samples, service.DefaultFrameAlignmentParams())
	require.True(t, a.OK)

	// After rotation, longitudinal acceleration must track GPS-derived
	// acceleration. Checking a mid-session sample avoids the first-sample
	// edge where there is no previous interval.
	i := 300
	dt := samples[i].ElapsedS - samples[i-1].ElapsedS
	expectedLong := ((samples[i].SpeedMPH - samples[i-1].SpeedMPH) * 0.44704 / dt) / 9.80665

	lon, _ := a.Rotate(samples[i])
	assert.InDelta(t, expectedLong, lon, 0.05,
		"rotated longitudinal axis should match GPS-derived acceleration")
}

func TestAlignFrame_ApplyIsANoOpWhenFitRejected(t *testing.T) {
	t.Parallel()

	// A session held at constant speed carries no information about which way
	// the device points — there is no acceleration to correlate against.
	sessionID := uuid.New()
	lap := 1
	var samples []model.TelemetrySample
	for i := 0; i < 600; i++ {
		samples = append(samples, model.TelemetrySample{
			ID:        uuid.New(),
			SessionID: sessionID,
			LapNumber: &lap,
			ElapsedS:  float64(i) / 10.0,
			SpeedMPH:  60.0,
			AccelX:    0.2,
			AccelY:    0.3,
		})
	}

	a := service.AlignFrame(samples, service.DefaultFrameAlignmentParams())
	assert.False(t, a.OK, "constant speed must not produce a confident rotation")
	assert.Equal(t, service.FrameReasonNoSpeedVariation, a.Reason)

	before := samples[10]
	a.Apply(samples)
	assert.Equal(t, before.AccelX, samples[10].AccelX, "rejected fit must not modify samples")
	assert.Equal(t, before.AccelY, samples[10].AccelY)
}

func TestAlignFrame_TooFewSamples(t *testing.T) {
	t.Parallel()
	a := service.AlignFrame(mountedSession(0.5, 10, 0.5), service.DefaultFrameAlignmentParams())
	assert.False(t, a.OK)
	assert.Equal(t, service.FrameReasonInsufficientSamples, a.Reason)
}

func TestAlignFrame_EmptyInput(t *testing.T) {
	t.Parallel()
	a := service.AlignFrame(nil, service.DefaultFrameAlignmentParams())
	assert.False(t, a.OK)
	assert.Equal(t, 0, a.SampleCount)
}
