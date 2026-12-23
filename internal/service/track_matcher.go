package service

import (
	"encoding/json"
	"math"
	"sort"

	"perseus/internal/model"
	"perseus/internal/repository"
)

// Matching a recording to a track layout, and building a layout from one.
//
// Both work from the same few facts about a recording: where its start/finish
// line is, what path a typical full lap takes, and how long that lap is. A
// recorded file carries no track identity, so a layout is recognised by
// agreement between several weak signals rather than any one strong one:
//
//   - the recording's finish point lies on the layout's start line,
//   - the laps cross the layout's split lines,
//   - a lap is about as long as the layout says it is, and
//   - the laps go round the way the layout does.
//
// The length check is what separates sibling layouts, which at a circuit
// usually share a start line and most of their splits (High Plains' Full, West
// and North all start at the same gate). The direction is what separates a layout
// from the same one driven backwards, which agrees on everything else.
//
// Everything here is pure; the caller loads candidates and persists results.

const (
	// MaxStartDistanceM is how far a recording's finish point may sit from a
	// layout's start line and still count as the same line. Phone GPS plus a
	// logger that lets the driver tap "set finish" from a moving car drifts
	// tens of metres; two distinct gates at one circuit are usually hundreds
	// apart.
	MaxStartDistanceM = 75.0

	// MaxLengthErrorFrac is how far a measured lap may differ from a layout's
	// recorded length. Seeded lengths are rounded and measured along the
	// centre line while a car drives a racing line, so a few percent is
	// ordinary; a different layout differs by far more.
	MaxLengthErrorFrac = 0.10

	// lapLengthBand keeps laps within this fraction of the median length when
	// choosing which laps represent the circuit, which drops out-laps, in-laps
	// and laps cut short by the recording ending.
	lapLengthBand = 0.15

	// timingLineHalfWidthM is half the width of a timing line drawn across the
	// track. Seeded start lines are about 20m long.
	timingLineHalfWidthM = 12.0

	// boundsPaddingDeg pads a new track's bounds so the viewport query that
	// finds tracks by point also finds one when the car is parked beside the
	// pit wall: about 220m.
	boundsPaddingDeg = 0.002

	// minLapPoints is the fewest GPS fixes a lap needs to count as a lap.
	minLapPoints = 20
)

// TimingPoint is a point the logger marked as the start/finish line or a
// split, with the heading it was set at, or a negative heading if unknown.
type TimingPoint struct {
	Point   model.GeoPoint
	Heading float64
}

// RecordedCircuit is what a recording says about where it was driven.
type RecordedCircuit struct {
	Finish  *TimingPoint
	Splits  []TimingPoint
	Samples []model.IngestSampleInput
}

// Circuit is the matched representation of a recording: its representative
// lap and the figures derived from it.
type Circuit struct {
	// Laps are the complete laps, outlier lengths removed.
	Laps []model.LapPath
	// Lap is the lap closest to the median length, used for geometry.
	Lap []model.GeoPoint
	// LapLengthM is the median smoothed lap length.
	LapLengthM float64
	// Reference is the finish point, or the start of the representative lap
	// when the file names none.
	Reference model.GeoPoint
	Bounds    model.TrackBounds
}

// LayoutMatch is the outcome of scoring one candidate layout.
type LayoutMatch struct {
	Candidate     repository.ConfigCandidate
	StartDistM    float64
	LengthErrFrac float64 // negative when the layout has no recorded length
	SplitCoverage float64 // share of the layout's split lines the lap crosses; 1 with none
	Backwards     bool    // the lap meets the layout's corners in reverse order
	Score         float64 // lower is better
	Accepted      bool
}

// AnalyseCircuit reduces a recording to the lap and reference point matching
// needs. It returns nil when the recording holds no usable lap.
func AnalyseCircuit(rec RecordedCircuit) *Circuit {
	paths := lapPaths(rec.Samples)
	laps := completeLaps(paths)
	if len(laps) == 0 {
		return nil
	}

	lengths := make([]float64, len(laps))
	for i, l := range laps {
		lengths[i] = PathLengthM(SmoothPath(l.Points))
	}
	median := medianOf(lengths)

	best := 0
	for i := range laps {
		if math.Abs(lengths[i]-median) < math.Abs(lengths[best]-median) {
			best = i
		}
	}
	c := &Circuit{
		Laps:       laps,
		Lap:        laps[best].Points,
		LapLengthM: median,
		Bounds:     boundsOf(rec.Samples),
	}
	if rec.Finish != nil {
		c.Reference = rec.Finish.Point
	} else {
		c.Reference = c.Lap[0]
	}
	return c
}

// lapPaths groups GPS fixes by lap, in recorded order. Only rows flagged as a
// new GPS update are used: the rows between repeat the last fix, and including
// them would stall the path and distort every length measured along it.
func lapPaths(samples []model.IngestSampleInput) []model.LapPath {
	byLap := map[int]*model.LapPath{}
	var order []int
	anyUpdate := false
	for _, s := range samples {
		if s.GPSUpdate {
			anyUpdate = true
			break
		}
	}
	for _, s := range samples {
		if anyUpdate && !s.GPSUpdate {
			continue
		}
		lp, ok := byLap[s.LapNumber]
		if !ok {
			lp = &model.LapPath{LapNumber: s.LapNumber}
			byLap[s.LapNumber] = lp
			order = append(order, s.LapNumber)
		}
		p := model.GeoPoint{Lat: s.Lat, Lng: s.Lng}
		if n := len(lp.Points); n > 0 && lp.Points[n-1] == p {
			continue
		}
		lp.Points = append(lp.Points, p)
	}
	sort.Ints(order)
	out := make([]model.LapPath, 0, len(order))
	for _, n := range order {
		out = append(out, *byLap[n])
	}
	return out
}

// completeLaps keeps the laps whose length is within lapLengthBand of the
// median, which is what an out-lap, an in-lap and a lap cut off by the end of
// the recording are not.
func completeLaps(paths []model.LapPath) []model.LapPath {
	var usable []model.LapPath
	var lengths []float64
	for _, p := range paths {
		if len(p.Points) < minLapPoints {
			continue
		}
		usable = append(usable, p)
		lengths = append(lengths, PathLengthM(SmoothPath(p.Points)))
	}
	if len(usable) == 0 {
		return nil
	}
	median := medianOf(lengths)
	var out []model.LapPath
	for i, p := range usable {
		if median > 0 && math.Abs(lengths[i]-median)/median <= lapLengthBand {
			out = append(out, p)
		}
	}
	return out
}

func boundsOf(samples []model.IngestSampleInput) model.TrackBounds {
	b := model.TrackBounds{North: -90, South: 90, East: -180, West: 180}
	for _, s := range samples {
		b.North = math.Max(b.North, s.Lat)
		b.South = math.Min(b.South, s.Lat)
		b.East = math.Max(b.East, s.Lng)
		b.West = math.Min(b.West, s.Lng)
	}
	return b
}

// MatchLayouts scores every candidate and returns them best first. The first
// is the match only if it is Accepted.
func MatchLayouts(c *Circuit, candidates []repository.ConfigCandidate) []LayoutMatch {
	matches := make([]LayoutMatch, 0, len(candidates))
	for _, cand := range candidates {
		matches = append(matches, scoreLayout(c, cand))
	}
	sort.SliceStable(matches, func(i, j int) bool {
		if matches[i].Accepted != matches[j].Accepted {
			return matches[i].Accepted
		}
		return matches[i].Score < matches[j].Score
	})
	return matches
}

func scoreLayout(c *Circuit, cand repository.ConfigCandidate) LayoutMatch {
	m := LayoutMatch{Candidate: cand, StartDistM: math.Inf(1), LengthErrFrac: -1, SplitCoverage: 1}

	if start, ok := lineOf(cand.StartLine); ok {
		m.StartDistM = distanceToSegmentM(c.Reference, start)
	} else if fin, ok := lineOf(cand.FinishLine); ok {
		m.StartDistM = distanceToSegmentM(c.Reference, fin)
	}

	if cand.LengthM != nil && *cand.LengthM > 0 {
		m.LengthErrFrac = math.Abs(c.LapLengthM-float64(*cand.LengthM)) / float64(*cand.LengthM)
	}

	if splits := linesOf(cand.SplitLines); len(splits) > 0 {
		crossed := 0
		for _, s := range splits {
			if pathCrossesSegment(c.Lap, s) {
				crossed++
			}
		}
		m.SplitCoverage = float64(crossed) / float64(len(splits))
	}

	m.Backwards = clearlyBackwards(c.Lap, ParseCorners(cand.Corners))

	// With no recorded length there is no evidence either way, so the layout
	// carries a flat penalty: a layout whose length agrees outranks one that
	// merely has not been measured.
	lengthTerm := 0.25
	if m.LengthErrFrac >= 0 {
		lengthTerm = m.LengthErrFrac / MaxLengthErrorFrac
	}
	m.Score = m.StartDistM/MaxStartDistanceM + lengthTerm + (1 - m.SplitCoverage)

	m.Accepted = m.StartDistM <= MaxStartDistanceM &&
		(m.LengthErrFrac < 0 || m.LengthErrFrac <= MaxLengthErrorFrac) &&
		m.SplitCoverage >= 0.5 &&
		!m.Backwards
	return m
}

// clearlyBackwards reports whether a lap meets a layout's corners in reverse.
// Unlike runsAgainstCorners, which must pick a direction, it stays false when
// the order is muddled: where the track doubles back on itself a corner can be
// nearest the wrong stretch of the lap, and that must not cost a layout its
// match. A clean reverse lap falls one turn short of one turn per corner.
func clearlyBackwards(lap, corners []model.GeoPoint) bool {
	n := len(corners)
	if n < 3 {
		return false
	}
	return n-turnsThroughCorners(lap, corners) <= max(1, n/4)
}

// NearestTrack picks, among layouts that were not accepted, the track the
// recording was most plausibly driven at: the one whose nearest layout start
// line is closest. The boolean is false when there are no candidates at all.
func NearestTrack(matches []LayoutMatch) (LayoutMatch, bool) {
	if len(matches) == 0 {
		return LayoutMatch{}, false
	}
	best := matches[0]
	for _, m := range matches[1:] {
		if m.StartDistM < best.StartDistM {
			best = m
		}
	}
	return best, true
}

// NewLayout is a layout built from a recording.
type NewLayout struct {
	Bounds      model.TrackBounds
	Center      model.TrackCenter
	LengthM     float64
	Start       [4]float64
	Splits      [][4]float64
	DrivingLine []model.GeoPoint
	Corners     []model.GeoPoint
	// LapsUsed is how many laps the driving line was derived from; 1 means it
	// is a single lap, not a median.
	LapsUsed int
}

// BuildLayout makes a layout from a recording: timing lines drawn across the
// track at the logger's marked points, and a driving line and length from the
// laps. It returns nil when the recording has no usable lap.
func BuildLayout(rec RecordedCircuit, c *Circuit) *NewLayout {
	if c == nil {
		return nil
	}
	l := &NewLayout{Bounds: padBounds(c.Bounds, boundsPaddingDeg), LapsUsed: 1}
	l.Center = model.TrackCenter{
		Lat: (l.Bounds.North + l.Bounds.South) / 2,
		Lng: (l.Bounds.East + l.Bounds.West) / 2,
	}

	l.Start = timingLine(c.Lap, c.Reference, headingOf(rec.Finish))
	for _, sp := range rec.Splits {
		l.Splits = append(l.Splits, timingLine(c.Lap, sp.Point, sp.Heading))
	}

	if g := DeriveGeometry(c.Laps); g != nil {
		l.DrivingLine, l.Corners, l.LengthM, l.LapsUsed = g.DrivingLine, g.Corners, g.LengthM, g.LapsUsed
		return l
	}
	// Too few laps for a trustworthy median (see MinLapsForGeometry). The
	// representative lap still draws the track and measures it, and LapsUsed
	// tells the caller how little it rests on.
	line := ResampleByDistance(SmoothPath(c.Lap), DrivingLineResolution)
	l.DrivingLine = line
	l.Corners = DetectCorners(line)
	l.LengthM = ClosedPathLengthM(line)
	return l
}

func headingOf(p *TimingPoint) float64 {
	if p == nil {
		return -1
	}
	return p.Heading
}

func padBounds(b model.TrackBounds, pad float64) model.TrackBounds {
	return model.TrackBounds{
		North: math.Min(b.North+pad, 90),
		South: math.Max(b.South-pad, -90),
		East:  math.Min(b.East+pad, 180),
		West:  math.Max(b.West-pad, -180),
	}
}

// timingLine draws a segment across the track through p, perpendicular to the
// direction of travel. heading is used when the logger recorded one; otherwise
// the direction is read from the lap where it passes p, since a timing point
// in a file is only a point.
func timingLine(lap []model.GeoPoint, p model.GeoPoint, heading float64) [4]float64 {
	if heading < 0 {
		heading = travelHeading(lap, p)
	}
	perp := (heading + 90) * math.Pi / 180
	pl := newPlane(p)
	dx, dy := math.Sin(perp)*timingLineHalfWidthM, math.Cos(perp)*timingLineHalfWidthM
	a := pl.point(dx, dy)
	b := pl.point(-dx, -dy)
	return [4]float64{a.Lat, a.Lng, b.Lat, b.Lng}
}

// travelHeading is the compass bearing of the lap where it passes nearest p,
// measured over a stretch of at least ~10m each side so GPS scatter on a slow
// point does not turn it.
func travelHeading(lap []model.GeoPoint, p model.GeoPoint) float64 {
	if len(lap) < 2 {
		return 0
	}
	nearest := 0
	best := math.Inf(1)
	for i, q := range lap {
		if d := HaversineM(p, q); d < best {
			best, nearest = d, i
		}
	}
	back, fwd := nearest, nearest
	for back > 0 && HaversineM(lap[back], lap[nearest]) < 10 {
		back--
	}
	for fwd < len(lap)-1 && HaversineM(lap[fwd], lap[nearest]) < 10 {
		fwd++
	}
	return bearingDeg(lap[back], lap[fwd])
}

func bearingDeg(a, b model.GeoPoint) float64 {
	pl := newPlane(a)
	x, y := pl.xy(b)
	deg := math.Atan2(x, y) * 180 / math.Pi
	if deg < 0 {
		deg += 360
	}
	return deg
}

// ToConfigInput renders the layout as a create-layout request.
func (l *NewLayout) ToConfigInput(name string) (model.CreateTrackConfigInput, error) {
	start, err := rawJSON(l.Start[:])
	if err != nil {
		return model.CreateTrackConfigInput{}, err
	}
	in := model.CreateTrackConfigInput{
		Name:       name,
		StartLine:  start,
		FinishLine: start,
	}
	if len(l.Splits) > 0 {
		if in.SplitLines, err = rawJSON(l.Splits); err != nil {
			return in, err
		}
	}
	if len(l.DrivingLine) > 0 {
		// {"points": [...]} is the shape the client parses; see SaveDerived.
		if in.SampleDrivingLine, err = rawJSON(map[string]any{"points": l.DrivingLine}); err != nil {
			return in, err
		}
	}
	if len(l.Corners) > 0 {
		corners := make([][2]float64, len(l.Corners))
		for i, c := range l.Corners {
			corners[i] = [2]float64{c.Lat, c.Lng}
		}
		if in.Corners, err = rawJSON(corners); err != nil {
			return in, err
		}
	}
	if l.LengthM > 0 {
		length := float32(l.LengthM)
		in.LengthM = &length
	}
	return in, nil
}

func rawJSON(v any) (*json.RawMessage, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	raw := json.RawMessage(b)
	return &raw, nil
}

// ── planar geometry ──────────────────────────────────────────────────────────

// plane is a local flat projection about an origin, accurate to well under a
// metre across a circuit.
type plane struct {
	origin model.GeoPoint
	kx, ky float64 // metres per degree
}

func newPlane(origin model.GeoPoint) plane {
	ky := earthRadiusM * math.Pi / 180
	return plane{origin: origin, kx: ky * math.Cos(origin.Lat*math.Pi/180), ky: ky}
}

func (pl plane) xy(p model.GeoPoint) (x, y float64) {
	return (p.Lng - pl.origin.Lng) * pl.kx, (p.Lat - pl.origin.Lat) * pl.ky
}

func (pl plane) point(x, y float64) model.GeoPoint {
	return model.GeoPoint{Lat: pl.origin.Lat + y/pl.ky, Lng: pl.origin.Lng + x/pl.kx}
}

// lineOf reads a stored timing line, the flat [lat1,lng1,lat2,lng2] form.
func lineOf(raw *json.RawMessage) ([4]float64, bool) {
	if raw == nil || len(*raw) == 0 {
		return [4]float64{}, false
	}
	var v []float64
	if err := json.Unmarshal(*raw, &v); err != nil || len(v) != 4 {
		return [4]float64{}, false
	}
	return [4]float64{v[0], v[1], v[2], v[3]}, true
}

// linesOf reads a stored list of timing lines.
func linesOf(raw *json.RawMessage) [][4]float64 {
	if raw == nil || len(*raw) == 0 {
		return nil
	}
	var v [][]float64
	if err := json.Unmarshal(*raw, &v); err != nil {
		return nil
	}
	out := make([][4]float64, 0, len(v))
	for _, l := range v {
		if len(l) == 4 {
			out = append(out, [4]float64{l[0], l[1], l[2], l[3]})
		}
	}
	return out
}

// distanceToSegmentM is the distance from p to the nearest point on the segment.
func distanceToSegmentM(p model.GeoPoint, seg [4]float64) float64 {
	pl := newPlane(p)
	ax, ay := pl.xy(model.GeoPoint{Lat: seg[0], Lng: seg[1]})
	bx, by := pl.xy(model.GeoPoint{Lat: seg[2], Lng: seg[3]})
	dx, dy := bx-ax, by-ay
	length2 := dx*dx + dy*dy
	if length2 == 0 {
		return math.Hypot(ax, ay)
	}
	t := math.Max(0, math.Min(1, -(ax*dx+ay*dy)/length2))
	return math.Hypot(ax+t*dx, ay+t*dy)
}

// pathCrossesSegment reports whether any step of the path crosses the segment.
func pathCrossesSegment(path []model.GeoPoint, seg [4]float64) bool {
	if len(path) < 2 {
		return false
	}
	pl := newPlane(model.GeoPoint{Lat: seg[0], Lng: seg[1]})
	ax, ay := pl.xy(model.GeoPoint{Lat: seg[0], Lng: seg[1]})
	bx, by := pl.xy(model.GeoPoint{Lat: seg[2], Lng: seg[3]})
	px, py := pl.xy(path[0])
	for _, q := range path[1:] {
		qx, qy := pl.xy(q)
		if segmentsIntersect(px, py, qx, qy, ax, ay, bx, by) {
			return true
		}
		px, py = qx, qy
	}
	return false
}

func segmentsIntersect(p1x, p1y, p2x, p2y, q1x, q1y, q2x, q2y float64) bool {
	d1 := cross(q2x-q1x, q2y-q1y, p1x-q1x, p1y-q1y)
	d2 := cross(q2x-q1x, q2y-q1y, p2x-q1x, p2y-q1y)
	d3 := cross(p2x-p1x, p2y-p1y, q1x-p1x, q1y-p1y)
	d4 := cross(p2x-p1x, p2y-p1y, q2x-p1x, q2y-p1y)
	return (d1 > 0) != (d2 > 0) && (d3 > 0) != (d4 > 0)
}

func cross(ax, ay, bx, by float64) float64 { return ax*by - ay*bx }
