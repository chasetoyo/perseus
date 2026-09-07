package service_test

import (
	"encoding/json"
	"math"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"perseus/internal/model"
	"perseus/internal/service"
)

// ovalLine is a closed stadium shape: two straights joined by two bends,
// centred on a point, with the given straight length and bend radius in metres.
func ovalLine(centre model.GeoPoint, straightM, radiusM float64, n int) []model.GeoPoint {
	// Metres per degree at this latitude, good enough for a test fixture.
	const mPerDegLat = 111_320.0
	mPerDegLng := mPerDegLat * math.Cos(centre.Lat*math.Pi/180)

	out := make([]model.GeoPoint, 0, n)
	perimeter := 2*straightM + 2*math.Pi*radiusM
	for i := 0; i < n; i++ {
		d := perimeter * float64(i) / float64(n)
		var x, y float64
		switch {
		case d < straightM: // bottom straight, left to right
			x, y = -straightM/2+d, -radiusM
		case d < straightM+math.Pi*radiusM: // right bend
			a := (d - straightM) / radiusM
			x, y = straightM/2+radiusM*math.Sin(a), -radiusM*math.Cos(a)
		case d < 2*straightM+math.Pi*radiusM: // top straight, right to left
			x, y = straightM/2-(d-straightM-math.Pi*radiusM), radiusM
		default: // left bend
			a := (d - 2*straightM - math.Pi*radiusM) / radiusM
			x, y = -straightM/2-radiusM*math.Sin(a), radiusM*math.Cos(a)
		}
		out = append(out, model.GeoPoint{
			Lat: centre.Lat + y/mPerDegLat,
			Lng: centre.Lng + x/mPerDegLng,
		})
	}
	return out
}

var testCentre = model.GeoPoint{Lat: 36.5844, Lng: -121.7533} // Laguna Seca

func sampleAtPoint(sessionID uuid.UUID, lap int, p model.GeoPoint) model.TelemetrySample {
	ln := lap
	return model.TelemetrySample{
		ID:        uuid.New(),
		SessionID: sessionID,
		LapNumber: &ln,
		Lat:       p.Lat,
		Lng:       p.Lng,
		SpeedMPH:  60,
	}
}

func TestNewDistanceMapper_RejectsUnusableLines(t *testing.T) {
	t.Parallel()
	p := service.DefaultDistanceMapperParams()

	assert.Nil(t, service.NewDistanceMapper(nil, p), "no line")
	assert.Nil(t, service.NewDistanceMapper([]model.GeoPoint{testCentre}, p), "single point")
	assert.Nil(t, service.NewDistanceMapper([]model.GeoPoint{testCentre, testCentre}, p),
		"zero-length line")
}

func TestDistanceMapper_LengthMatchesTheLine(t *testing.T) {
	t.Parallel()
	const straight, radius = 600.0, 120.0
	line := ovalLine(testCentre, straight, radius, 400)

	mapper := service.NewDistanceMapper(line, service.DefaultDistanceMapperParams())
	require.NotNil(t, mapper)

	// The resampled line is a chord approximation of the bends, so it reads
	// slightly short of the true perimeter. Within a percent is plenty.
	expected := 2*straight + 2*math.Pi*radius
	assert.InEpsilon(t, expected, mapper.LengthM(), 0.02)
}

func TestDistanceMapper_MapsAPointOnTheLineToItsArcLength(t *testing.T) {
	t.Parallel()
	const straight, radius = 600.0, 120.0
	line := ovalLine(testCentre, straight, radius, 2000)
	mapper := service.NewDistanceMapper(line, service.DefaultDistanceMapperParams())
	require.NotNil(t, mapper)

	sessionID := uuid.New()
	// Drive the line itself, sampling every 20th point.
	var samples []model.TelemetrySample
	for i := 0; i < len(line); i += 20 {
		samples = append(samples, sampleAtPoint(sessionID, 1, line[i]))
	}

	placed := mapper.MapSession(samples)
	require.Equal(t, len(samples), placed, "every on-line sample should be placed")

	// Distance must rise monotonically and finish near the line's length.
	prev := -1.0
	for i, s := range samples {
		require.NotNil(t, s.DistanceM, "sample %d", i)
		assert.GreaterOrEqual(t, *s.DistanceM, prev, "sample %d went backwards", i)
		prev = *s.DistanceM
	}
	assert.InDelta(t, mapper.LengthM(), prev, mapper.LengthM()*0.05,
		"a full lap should end near the line's length")
}

func TestDistanceMapper_RejectsSamplesFarFromTheLine(t *testing.T) {
	t.Parallel()
	line := ovalLine(testCentre, 600, 120, 500)
	mapper := service.NewDistanceMapper(line, service.DefaultDistanceMapperParams())
	require.NotNil(t, mapper)

	// A point roughly 2 km north of the track — the paddock, or a phone left
	// in the car park. There is no honest arc length for it.
	far := model.GeoPoint{Lat: testCentre.Lat + 0.018, Lng: testCentre.Lng}
	samples := []model.TelemetrySample{sampleAtPoint(uuid.New(), 1, far)}

	assert.Equal(t, 0, mapper.MapSession(samples))
	assert.Nil(t, samples[0].DistanceM, "an off-track sample has no distance, not a wrong one")
}

func TestDistanceMapper_MonotonicityGuardAbsorbsGPSScatter(t *testing.T) {
	t.Parallel()
	line := ovalLine(testCentre, 600, 120, 2000)
	mapper := service.NewDistanceMapper(line, service.DefaultDistanceMapperParams())
	require.NotNil(t, mapper)

	sessionID := uuid.New()
	// Walk forward along the line, but let one sample land slightly behind
	// its predecessor — the shape GPS scatter takes at low speed.
	samples := []model.TelemetrySample{
		sampleAtPoint(sessionID, 1, line[100]),
		sampleAtPoint(sessionID, 1, line[110]),
		sampleAtPoint(sessionID, 1, line[108]), // scatter: a small step back
		sampleAtPoint(sessionID, 1, line[120]),
	}
	mapper.MapSession(samples)

	for i := 1; i < len(samples); i++ {
		require.NotNil(t, samples[i].DistanceM)
		assert.GreaterOrEqual(t, *samples[i].DistanceM, *samples[i-1].DistanceM,
			"distance must never decrease within a lap (sample %d)", i)
	}
}

func TestDistanceMapper_RestartsAtEachLapBoundary(t *testing.T) {
	t.Parallel()
	line := ovalLine(testCentre, 600, 120, 2000)
	mapper := service.NewDistanceMapper(line, service.DefaultDistanceMapperParams())
	require.NotNil(t, mapper)

	sessionID := uuid.New()
	// End of lap 1, then the start of lap 2. Without a per-lap reset the
	// second lap's opening samples would fight the monotonicity guard for the
	// whole first corner.
	samples := []model.TelemetrySample{
		sampleAtPoint(sessionID, 1, line[1900]),
		sampleAtPoint(sessionID, 2, line[10]),
		sampleAtPoint(sessionID, 2, line[40]),
	}
	mapper.MapSession(samples)

	require.NotNil(t, samples[1].DistanceM)
	assert.Less(t, *samples[1].DistanceM, *samples[0].DistanceM,
		"a new lap starts back at the beginning of the line")
	assert.Less(t, *samples[1].DistanceM, 100.0)
}

func TestParseDrivingLine(t *testing.T) {
	t.Parallel()

	t.Run("wrapped points object", func(t *testing.T) {
		raw := json.RawMessage(`{"points":[{"lat":36.5,"lng":-121.7},{"lat":36.6,"lng":-121.8}]}`)
		points := service.ParseDrivingLine(&raw)
		require.Len(t, points, 2)
		assert.InDelta(t, 36.5, points[0].Lat, 1e-9)
		assert.InDelta(t, -121.8, points[1].Lng, 1e-9)
	})

	t.Run("bare coordinate pairs", func(t *testing.T) {
		raw := json.RawMessage(`[[36.5,-121.7],[36.6,-121.8]]`)
		points := service.ParseDrivingLine(&raw)
		require.Len(t, points, 2)
		assert.InDelta(t, 36.6, points[1].Lat, 1e-9)
	})

	t.Run("absent and malformed", func(t *testing.T) {
		assert.Nil(t, service.ParseDrivingLine(nil))
		empty := json.RawMessage(``)
		assert.Nil(t, service.ParseDrivingLine(&empty))
		junk := json.RawMessage(`"not a line"`)
		assert.Nil(t, service.ParseDrivingLine(&junk))
	})
}
