package service

import (
	"encoding/json"
	"math"

	"perseus/internal/model"
)

// curveStepsPerSpan is how many chords stand in for one curve span. Spans are
// at most a few hundred metres, so the chords stay well inside GPS noise.
const curveStepsPerSpan = 32

// curveNode is one point of a closed driving line with its Bezier handles:
// the span to the following node is shaped by this node's Next and that node's
// Prev.
type curveNode struct {
	model.GeoPoint
	Prev *model.GeoPoint `json:"prev"`
	Next *model.GeoPoint `json:"next"`
}

// LapLine is the config's driving line as one lap: from the start line, in the
// direction of travel.
//
// Curated lines are stored as a closed curve ({"closed": true}) whose points
// are sparse, begin anywhere on the circuit and may run against the lap, so
// they are flattened, turned round and rotated here, and the first point is
// repeated at the end. Any other line was recorded from laps, is already in
// that order, and is returned as stored.
func LapLine(geom model.ConfigGeometry) []model.GeoPoint {
	loop := parseClosedCurve(geom.DrivingLine)
	if loop == nil {
		return ParseDrivingLine(geom.DrivingLine)
	}
	if runsAgainstCorners(loop, ParseCorners(geom.Corners)) {
		for i, j := 0, len(loop)-1; i < j; i, j = i+1, j-1 {
			loop[i], loop[j] = loop[j], loop[i]
		}
	}
	return startLoopAt(loop, geom.StartLine)
}

// parseClosedCurve flattens a closed driving line into a polyline, without
// repeating the first point. Returns nil when the line is not a closed curve.
func parseClosedCurve(raw *json.RawMessage) []model.GeoPoint {
	if raw == nil {
		return nil
	}
	var curve struct {
		Closed bool        `json:"closed"`
		Points []curveNode `json:"points"`
	}
	if err := json.Unmarshal(*raw, &curve); err != nil || !curve.Closed || len(curve.Points) < 3 {
		return nil
	}

	out := make([]model.GeoPoint, 0, len(curve.Points)*curveStepsPerSpan)
	for i, from := range curve.Points {
		to := curve.Points[(i+1)%len(curve.Points)]
		if from.Next == nil || to.Prev == nil {
			out = append(out, from.GeoPoint) // no handles: a straight span
			continue
		}
		for k := 0; k < curveStepsPerSpan; k++ {
			t := float64(k) / curveStepsPerSpan
			out = append(out, bezierAt(from.GeoPoint, *from.Next, *to.Prev, to.GeoPoint, t))
		}
	}
	return out
}

func bezierAt(p0, p1, p2, p3 model.GeoPoint, t float64) model.GeoPoint {
	u := 1 - t
	a, b, c, d := u*u*u, 3*u*u*t, 3*u*t*t, t*t*t
	return model.GeoPoint{
		Lat: a*p0.Lat + b*p1.Lat + c*p2.Lat + d*p3.Lat,
		Lng: a*p0.Lng + b*p1.Lng + c*p2.Lng + d*p3.Lng,
	}
}

// runsAgainstCorners reports whether a loop's points run opposite to the lap.
// Corners are stored in lap order, so visiting them in turn goes round the loop
// about once along the lap and about n-1 times against it. Fewer than three
// corners cannot tell the two apart, and the stored order is kept.
func runsAgainstCorners(loop, corners []model.GeoPoint) bool {
	return len(corners) >= 3 && 2*turnsThroughCorners(loop, corners) > len(corners)
}

// turnsThroughCorners is how many times round the loop it takes to visit the
// corners in their stored order and return to the first.
func turnsThroughCorners(loop, corners []model.GeoPoint) int {
	at := make([]int, len(corners))
	for i, c := range corners {
		at[i], _ = nearestIndex(loop, c)
	}
	travelled := 0
	for i := range at {
		travelled += (at[(i+1)%len(at)] - at[i] + len(loop)) % len(loop)
	}
	return travelled / len(loop)
}

// startLoopAt rotates a loop to begin and end where it crosses the start line,
// closing it. With no start line it is closed where it stands.
func startLoopAt(loop []model.GeoPoint, startLine *json.RawMessage) []model.GeoPoint {
	n := len(loop)
	seam, start := 0, loop[0]
	if mid, ok := startLineMidpoint(startLine); ok {
		best := math.MaxFloat64
		for i := range loop {
			p := closestOnSpan(loop[i], loop[(i+1)%n], mid)
			if d := HaversineM(p, mid); d < best {
				best, seam, start = d, i+1, p
			}
		}
	}

	out := make([]model.GeoPoint, 0, n+2)
	out = append(out, start)
	for i := 0; i < n; i++ {
		out = append(out, loop[(seam+i)%n])
	}
	return append(out, start)
}

// startLineMidpoint decodes a flat [lat1, lng1, lat2, lng2] timing line.
func startLineMidpoint(raw *json.RawMessage) (model.GeoPoint, bool) {
	if raw == nil {
		return model.GeoPoint{}, false
	}
	var l []float64
	if err := json.Unmarshal(*raw, &l); err != nil || len(l) < 4 {
		return model.GeoPoint{}, false
	}
	return model.GeoPoint{Lat: (l[0] + l[2]) / 2, Lng: (l[1] + l[3]) / 2}, true
}

// closestOnSpan is the point of the segment a-b nearest p, on a flat local
// projection.
func closestOnSpan(a, b, p model.GeoPoint) model.GeoPoint {
	kx := math.Cos(p.Lat * math.Pi / 180)
	dx, dy := (b.Lng-a.Lng)*kx, b.Lat-a.Lat
	lenSq := dx*dx + dy*dy
	if lenSq == 0 {
		return a
	}
	t := ((p.Lng-a.Lng)*kx*dx + (p.Lat-a.Lat)*dy) / lenSq
	t = math.Max(0, math.Min(1, t))
	return model.GeoPoint{Lat: a.Lat + t*(b.Lat-a.Lat), Lng: a.Lng + t*(b.Lng-a.Lng)}
}
