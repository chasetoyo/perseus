package service

import (
	"math"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"perseus/internal/model"
)

// offset is a point east and north of p, in meters.
func offset(p model.GeoPoint, east, north float64) model.GeoPoint {
	return model.GeoPoint{
		Lat: p.Lat + north/metersPerDeg,
		Lng: p.Lng + east/(metersPerDeg*math.Cos(p.Lat*math.Pi/180)),
	}
}

func TestHiddenAreas_CoverTheSpotAndNotTheDrive(t *testing.T) {
	for _, home := range []model.GeoPoint{
		{Lat: 36.5841, Lng: -121.7534}, {Lat: -33.87, Lng: 151.21}, {Lat: 64.147, Lng: -21.94},
		{Lat: 0.0011, Lng: 0.0013}, {Lat: 51.4779, Lng: 179.9995},
	} {
		hidden := newHiddenAreas([]model.GeoPoint{home})
		for deg := 0; deg < 360; deg += 15 {
			sin, cos := math.Sincos(float64(deg) * math.Pi / 180)
			near, far := offset(home, 450*sin, 450*cos), offset(home, 1200*sin, 1200*cos)
			assert.True(t, hidden.hides(near.Lat, near.Lng), "450 m from %v at %d", home, deg)
			assert.False(t, hidden.hides(far.Lat, far.Lng), "1200 m from %v at %d", home, deg)
		}
	}
}

// Drives parked a few meters apart must hide the same area. If each hid a
// circle around itself, enough of them would average out to the front door.
// A spot on the line between two grid points can go either way, so this one
// is not.
func TestHiddenAreas_DoNotPointAtTheSpot(t *testing.T) {
	home := model.GeoPoint{Lat: 36.5848, Lng: -121.7549}
	first := newHiddenAreas([]model.GeoPoint{home})
	assert.Equal(t, first, newHiddenAreas([]model.GeoPoint{offset(home, 9, -7)}))
	assert.NotEqual(t, home, first[0])
}

func TestHiddenAreas_LeaveOutPositionsWithNoFix(t *testing.T) {
	assert.True(t, newHiddenAreas(nil).hides(0, 0))
	assert.False(t, newHiddenAreas(nil).hides(36.5, -121.7))
}

func TestHiddenAreas_CopyRatherThanEdit(t *testing.T) {
	home := model.GeoPoint{Lat: 36.5841, Lng: -121.7534}
	away := offset(home, 0, 2000)
	rpm := 4000.0
	columns := &model.SampleColumnsResponse{
		ElapsedS: []float64{0, 60}, LapNumber: make([]*int, 2), GPSUpdate: []bool{true, true},
		AccuracyM: []float64{1, 2}, Lat: []float64{home.Lat, away.Lat}, Lng: []float64{home.Lng, away.Lng},
		AltitudeM: []float64{1, 2}, SpeedMPH: []float64{1, 2}, Heading: []float64{1, 2},
		AccelX: []float64{1, 2}, AccelY: []float64{1, 2}, AccelZ: []float64{1, 2},
		OBD: map[string][]*float64{"Engine RPM": {nil, &rpm}},
	}
	trace := &model.TraceResponse{Points: []model.TracePoint{{Lat: home.Lat, Lng: home.Lng}, {Lat: away.Lat, Lng: away.Lng}}}
	hidden := newHiddenAreas([]model.GeoPoint{home})

	out := hidden.columns(columns)
	require.Equal(t, []float64{60}, out.ElapsedS)
	assert.Equal(t, []float64{2}, out.SpeedMPH)
	assert.Equal(t, []*float64{&rpm}, out.OBD["Engine RPM"])
	assert.Len(t, columns.Lat, 2)

	require.Len(t, hidden.trace(trace).Points, 1)
	assert.Len(t, trace.Points, 2, "the cached trace is the driver's own")
}
