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

const circleRadiusM = 500.0

// onCircle is a point on the test circuit, theta radians counter-clockwise
// from east, scale 1 being on the line.
func onCircle(theta, scale float64) model.GeoPoint {
	const mPerDeg = 111_195.0
	return model.GeoPoint{
		Lat: testCentre.Lat + scale*circleRadiusM*math.Sin(theta)/mPerDeg,
		Lng: testCentre.Lng + scale*circleRadiusM*math.Cos(theta)/(mPerDeg*math.Cos(testCentre.Lat*math.Pi/180)),
	}
}

// curatedCircle is a layout in the curated format: a closed curve of eight
// points with handles, driven counter-clockwise from the start line at theta 1.
// The stored points begin elsewhere, and run clockwise when reversed.
func curatedCircle(t *testing.T, reversed bool) model.ConfigGeometry {
	t.Helper()
	const n = 8
	step := 2 * math.Pi / n
	if reversed {
		step = -step
	}
	k := 4.0 / 3 * math.Tan(step/4) // handle length for a circular arc
	handle := func(theta, k float64) model.GeoPoint {
		p, ahead, centre := onCircle(theta, 1), onCircle(theta+math.Pi/2, 1), testCentre
		return model.GeoPoint{Lat: p.Lat + k*(ahead.Lat-centre.Lat), Lng: p.Lng + k*(ahead.Lng-centre.Lng)}
	}
	var points []map[string]any
	for i := range n {
		theta := 3 + float64(i)*step
		p := onCircle(theta, 1)
		points = append(points, map[string]any{
			"lat": p.Lat, "lng": p.Lng, "prev": handle(theta, -k), "next": handle(theta, k),
		})
	}

	in, out := onCircle(1, 0.98), onCircle(1, 1.02)
	var corners [][]float64
	var splits [][]float64
	for _, d := range []float64{0.5, 2, 3.5, 5} {
		c := onCircle(1+d, 1)
		corners = append(corners, []float64{c.Lat, c.Lng})
	}
	for _, d := range []float64{2, 4} {
		a, b := onCircle(1+d, 0.98), onCircle(1+d, 1.02)
		splits = append(splits, []float64{a.Lat, a.Lng, b.Lat, b.Lng})
	}
	return model.ConfigGeometry{
		DrivingLine: rawJSON(t, map[string]any{"closed": true, "inDir": 0, "points": points}),
		StartLine:   rawJSON(t, []float64{in.Lat, in.Lng, out.Lat, out.Lng}),
		Corners:     rawJSON(t, corners),
		SplitLines:  rawJSON(t, splits),
	}
}

func TestLapLine_ClosedCurve(t *testing.T) {
	for name, reversed := range map[string]bool{"along the lap": false, "against the lap": true} {
		t.Run(name, func(t *testing.T) {
			line := service.LapLine(curatedCircle(t, reversed))
			require.NotEmpty(t, line)

			assert.Equal(t, line[0], line[len(line)-1], "a lap ends where it starts")
			assert.Less(t, service.HaversineM(line[0], onCircle(1, 1)), 1.0, "starts at the start line")
			assert.InEpsilon(t, 2*math.Pi*circleRadiusM, service.PathLengthM(line), 0.005,
				"follows the curve all the way round")

			mapper := service.NewDistanceMapper(line, service.DefaultDistanceMapperParams())
			quarter, ok := mapper.DistanceAt(onCircle(1+math.Pi/2, 1))
			require.True(t, ok)
			assert.InDelta(t, math.Pi/2*circleRadiusM, quarter, 5, "distance grows in the direction of travel")
		})
	}
}

func TestLapLine_RecordedLineIsUnchanged(t *testing.T) {
	line := ovalLine(testCentre, 900, 200, 200)
	geom := model.ConfigGeometry{DrivingLine: rawJSON(t, map[string]any{"points": line})}
	assert.Equal(t, line, service.LapLine(geom))
	assert.Nil(t, service.LapLine(model.ConfigGeometry{}))
}

// Execution compares the best lap with the sum of its segments, so on a curated
// layout they have to describe the same lap. The laps here start either side of
// the line, as a 10 Hz recorder's do.
func TestCuratedLayout_SegmentsSumToLapTime(t *testing.T) {
	const lapS, hz = 100.0, 10.0
	for name, offsetM := range map[string]float64{"before the line": -4, "on the line": 0, "after the line": 4} {
		for dir, reversed := range map[string]bool{"along": false, "against": true} {
			t.Run(name+"/"+dir, func(t *testing.T) {
				geom := curatedCircle(t, reversed)
				mapper := service.NewDistanceMapper(service.LapLine(geom), service.DefaultDistanceMapperParams())
				params := service.DefaultSegmentComputerParams()
				plan := service.DeriveSegmentPlan(geom, mapper, params)
				require.Equal(t, 3, plan.Count())

				sessionID := uuid.New()
				var samples []model.TelemetrySample
				for i := 0; i < lapS*hz; i++ {
					theta := 1 + offsetM/circleRadiusM + 2*math.Pi*float64(i)/(lapS*hz)
					s := sampleAtPoint(sessionID, 1, onCircle(theta, 1.005))
					s.ElapsedS = float64(i) / hz
					samples = append(samples, s)
				}
				require.Equal(t, len(samples), mapper.MapSession(samples))

				durationMS := int(lapS * 1000)
				lap := model.Lap{ID: uuid.New(), SessionID: sessionID, LapNumber: 1, DurationMS: &durationMS}
				total := 0
				segments := service.ComputeLapSegments(sessionID, lap, samples, plan, params)
				for _, s := range segments {
					total += s.DurationMS
				}
				require.Len(t, segments, 3)
				assert.InDelta(t, durationMS, total, 5)
				assert.InDelta(t, lapS*1000/math.Pi, segments[0].DurationMS, 500)
			})
		}
	}
}
