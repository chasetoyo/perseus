package service

import (
	"encoding/json"
	"math"
	"testing"

	"perseus/internal/model"
	"perseus/internal/repository"
)

// A stadium circuit 800m of straight and 150m radius, driven east along the
// bottom straight: 2·800 + 2π·150 ≈ 2543m a lap.
const (
	ovalStraightM = 800
	ovalRadiusM   = 150
)

var ovalLengthM = 2*ovalStraightM + 2*math.Pi*ovalRadiusM

// samplesFor lays laps of a path down as GPS samples: an out-lap of half a
// lap (lap 0), full laps 1..full, and an in-lap cut off a quarter of the way.
func samplesFor(path []model.GeoPoint, full int) []model.IngestSampleInput {
	var out []model.IngestSampleInput
	add := func(lap int, pts []model.GeoPoint) {
		for _, p := range pts {
			out = append(out, model.IngestSampleInput{LapNumber: lap, GPSUpdate: true, Lat: p.Lat, Lng: p.Lng})
		}
	}
	add(0, path[len(path)/2:])
	for lap := 1; lap <= full; lap++ {
		add(lap, path)
	}
	add(full+1, path[:len(path)/4])
	return out
}

func lineJSON(a, b model.GeoPoint) *json.RawMessage {
	raw := json.RawMessage(mustJSON([]float64{a.Lat, a.Lng, b.Lat, b.Lng}))
	return &raw
}

func linesJSON(pairs ...[2]model.GeoPoint) *json.RawMessage {
	var all [][]float64
	for _, p := range pairs {
		all = append(all, []float64{p[0].Lat, p[0].Lng, p[1].Lat, p[1].Lng})
	}
	raw := json.RawMessage(mustJSON(all))
	return &raw
}

func mustJSON(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}

// gateAt is a north-south timing line across the bottom straight at x metres.
func gateAt(x float64) (model.GeoPoint, model.GeoPoint) {
	return atMetres(x, -ovalRadiusM-10), atMetres(x, -ovalRadiusM+10)
}

func candidate(name string, length *float32, start *json.RawMessage, splits *json.RawMessage) repository.ConfigCandidate {
	return repository.ConfigCandidate{
		TrackConfig: model.TrackConfig{Name: name, LengthM: length, StartLine: start, SplitLines: splits},
		TrackName:   "Oval Raceway",
	}
}

func f32(v float64) *float32 { x := float32(v); return &x }

func ovalCircuit(t *testing.T) (RecordedCircuit, *Circuit) {
	t.Helper()
	path := ovalLap(ovalStraightM, ovalRadiusM, 400)
	finishPt := atMetres(0, -ovalRadiusM)
	rec := RecordedCircuit{
		Finish:  &TimingPoint{Point: finishPt, Heading: -1},
		Samples: samplesFor(path, 6),
	}
	c := AnalyseCircuit(rec)
	if c == nil {
		t.Fatal("AnalyseCircuit returned nil for a recording with six full laps")
	}
	return rec, c
}

func TestAnalyseDropsOutLapAndCutOffLap(t *testing.T) {
	_, c := ovalCircuit(t)

	if len(c.Laps) != 6 {
		t.Errorf("laps = %d, want the 6 full ones (out-lap and cut-off lap dropped)", len(c.Laps))
	}
	if math.Abs(c.LapLengthM-ovalLengthM)/ovalLengthM > 0.03 {
		t.Errorf("lap length = %.0f, want about %.0f", c.LapLengthM, ovalLengthM)
	}
}

func TestMatchPicksTheSiblingWhoseLengthAgrees(t *testing.T) {
	_, c := ovalCircuit(t)
	a, b := gateAt(0)

	matches := MatchLayouts(c, []repository.ConfigCandidate{
		candidate("Short", f32(1500), lineJSON(a, b), nil),
		candidate("Full", f32(ovalLengthM), lineJSON(a, b), nil),
	})

	if !matches[0].Accepted || matches[0].Candidate.Name != "Full" {
		t.Fatalf("best = %s accepted=%v, want Full accepted", matches[0].Candidate.Name, matches[0].Accepted)
	}
	if matches[1].Accepted {
		t.Errorf("Short (1500m) accepted for a %.0fm lap", c.LapLengthM)
	}
}

func TestMatchRejectsALayoutWhoseStartLineIsElsewhere(t *testing.T) {
	_, c := ovalCircuit(t)
	a, b := gateAt(300) // 300m up the straight from the recorded finish

	matches := MatchLayouts(c, []repository.ConfigCandidate{
		candidate("Other gate", f32(ovalLengthM), lineJSON(a, b), nil),
	})

	if matches[0].Accepted {
		t.Errorf("accepted a layout whose start line is %.0fm from the finish", matches[0].StartDistM)
	}
}

func TestMatchToleratesAFinishPointSetByHand(t *testing.T) {
	rec, _ := ovalCircuit(t)
	rec.Finish = &TimingPoint{Point: atMetres(35, -ovalRadiusM+8), Heading: -1} // ~36m off the gate
	c := AnalyseCircuit(rec)
	a, b := gateAt(0)

	matches := MatchLayouts(c, []repository.ConfigCandidate{candidate("Full", f32(ovalLengthM), lineJSON(a, b), nil)})
	if !matches[0].Accepted {
		t.Errorf("a finish point %.0fm from the gate should still match", matches[0].StartDistM)
	}
}

func TestMatchUsesSplitLinesWhenLengthIsUnknown(t *testing.T) {
	_, c := ovalCircuit(t)
	a, b := gateAt(0)
	onPath1, onPath2 := gateAt(-200)
	offPath1, offPath2 := atMetres(-200, 400), atMetres(-200, 420)

	good := candidate("Splits on path", nil, lineJSON(a, b), linesJSON([2]model.GeoPoint{onPath1, onPath2}))
	bad := candidate("Splits off path", nil, lineJSON(a, b), linesJSON([2]model.GeoPoint{offPath1, offPath2}))

	matches := MatchLayouts(c, []repository.ConfigCandidate{bad, good})
	if matches[0].Candidate.Name != "Splits on path" || !matches[0].Accepted {
		t.Errorf("best = %s accepted=%v", matches[0].Candidate.Name, matches[0].Accepted)
	}
	if matches[1].Accepted {
		t.Error("a layout whose split line the laps never cross was accepted")
	}
}

func TestMatchTellsTheTwoDirectionsOfALayoutApart(t *testing.T) {
	_, c := ovalCircuit(t)
	a, b := gateAt(0)
	// The oval is driven east along the bottom straight, so its turns come in
	// this order.
	const turnX = ovalStraightM / 2
	turns := []model.GeoPoint{
		atMetres(turnX, -ovalRadiusM), atMetres(turnX, ovalRadiusM),
		atMetres(-turnX, ovalRadiusM), atMetres(-turnX, -ovalRadiusM),
	}
	withTurns := func(name string, order ...int) repository.ConfigCandidate {
		pts := make([][2]float64, len(order))
		for i, k := range order {
			pts[i] = [2]float64{turns[k].Lat, turns[k].Lng}
		}
		raw := json.RawMessage(mustJSON(pts))
		cand := candidate(name, f32(ovalLengthM), lineJSON(a, b), nil)
		cand.Corners = &raw
		return cand
	}
	reversed, driven := withTurns("Reversed", 3, 2, 1, 0), withTurns("Driven", 0, 1, 2, 3)

	matches := MatchLayouts(c, []repository.ConfigCandidate{reversed, driven})
	if !matches[0].Accepted || matches[0].Candidate.Name != "Driven" {
		t.Errorf("best = %s accepted=%v, want Driven accepted", matches[0].Candidate.Name, matches[0].Accepted)
	}
	if matches[1].Accepted {
		t.Error("the layout driven the other way was accepted")
	}

	// Two corners read the same both ways, so they rule nothing out.
	if m := MatchLayouts(c, []repository.ConfigCandidate{withTurns("Two corners", 1, 0)}); !m[0].Accepted {
		t.Error("a layout whose direction is unknown was rejected")
	}
}

func TestNearestTrackFallsBackToClosestStartLine(t *testing.T) {
	_, c := ovalCircuit(t)
	near1, near2 := gateAt(120)
	far1, far2 := gateAt(700)

	matches := MatchLayouts(c, []repository.ConfigCandidate{
		candidate("Far", f32(ovalLengthM), lineJSON(far1, far2), nil),
		candidate("Near", f32(ovalLengthM), lineJSON(near1, near2), nil),
	})
	got, ok := NearestTrack(matches)
	if !ok || got.Candidate.Name != "Near" {
		t.Errorf("nearest = %v %v, want Near", got.Candidate.Name, ok)
	}
	if _, ok := NearestTrack(nil); ok {
		t.Error("NearestTrack reported a track with no candidates")
	}
}

func TestBuildLayoutDrawsTimingLinesAcrossTheTrack(t *testing.T) {
	rec, c := ovalCircuit(t)
	rec.Splits = []TimingPoint{{Point: atMetres(-300, -ovalRadiusM), Heading: -1}}

	l := BuildLayout(rec, c)
	if l == nil {
		t.Fatal("BuildLayout returned nil")
	}

	// Travelling east, a timing line runs north-south: the same longitude at
	// both ends, about 2×12m long, centred on the finish point.
	start := l.Start
	if math.Abs(start[1]-start[3]) > 1e-6 {
		t.Errorf("start line is not perpendicular to eastward travel: lng %v vs %v", start[1], start[3])
	}
	length := HaversineM(model.GeoPoint{Lat: start[0], Lng: start[1]}, model.GeoPoint{Lat: start[2], Lng: start[3]})
	if math.Abs(length-2*timingLineHalfWidthM) > 1 {
		t.Errorf("start line is %.1fm long, want %.1fm", length, 2*timingLineHalfWidthM)
	}
	if d := distanceToSegmentM(c.Reference, start); d > 0.5 {
		t.Errorf("finish point is %.2fm from its own line", d)
	}
	if len(l.Splits) != 1 {
		t.Fatalf("splits = %d, want 1", len(l.Splits))
	}

	if math.Abs(l.LengthM-ovalLengthM)/ovalLengthM > 0.02 {
		t.Errorf("length = %.0f, want about %.0f", l.LengthM, ovalLengthM)
	}
	if l.LapsUsed < MinLapsForGeometry || len(l.DrivingLine) != DrivingLineResolution {
		t.Errorf("laps used %d, driving line %d points", l.LapsUsed, len(l.DrivingLine))
	}
	if l.Bounds.North <= l.Bounds.South || l.Bounds.East <= l.Bounds.West {
		t.Errorf("bounds are not a box: %+v", l.Bounds)
	}
}

func TestBuildLayoutFromAFewLapsStillDrawsATrack(t *testing.T) {
	path := ovalLap(ovalStraightM, ovalRadiusM, 400)
	rec := RecordedCircuit{
		Finish:  &TimingPoint{Point: atMetres(0, -ovalRadiusM), Heading: 90},
		Samples: samplesFor(path, 3), // below MinLapsForGeometry
	}
	l := BuildLayout(rec, AnalyseCircuit(rec))
	if l == nil || len(l.DrivingLine) == 0 {
		t.Fatal("expected a driving line from a single representative lap")
	}
	if l.LapsUsed != 1 {
		t.Errorf("LapsUsed = %d, want 1 so the caller can say how thin this is", l.LapsUsed)
	}
}

func TestToConfigInputUsesTheStoredShapes(t *testing.T) {
	rec, c := ovalCircuit(t)
	in, err := BuildLayout(rec, c).ToConfigInput("Imported")
	if err != nil {
		t.Fatal(err)
	}

	if _, ok := lineOf(in.StartLine); !ok {
		t.Error("start_line is not the flat [lat,lng,lat,lng] form")
	}
	if _, ok := lineOf(in.FinishLine); !ok {
		t.Error("finish_line is not the flat [lat,lng,lat,lng] form")
	}
	var line struct {
		Points []model.GeoPoint `json:"points"`
	}
	if err := json.Unmarshal(*in.SampleDrivingLine, &line); err != nil || len(line.Points) == 0 {
		t.Errorf("sample_driving_line is not {\"points\": [...]}: %v", err)
	}
	if in.LengthM == nil || *in.LengthM <= 0 {
		t.Error("length_m not set")
	}
}

func TestAnalyseReturnsNilWithoutALap(t *testing.T) {
	few := []model.IngestSampleInput{{GPSUpdate: true, Lat: 1, Lng: 1}, {GPSUpdate: true, Lat: 1.0001, Lng: 1}}
	if AnalyseCircuit(RecordedCircuit{Samples: few}) != nil {
		t.Error("two fixes are not a lap")
	}
}
