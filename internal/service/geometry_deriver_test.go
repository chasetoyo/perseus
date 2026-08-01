package service

import (
	"math"
	"testing"

	"perseus/internal/model"
)

// Synthetic circuits, built in metres around an origin and converted to
// degrees, so an expected length or radius is known exactly rather than
// eyeballed.

const originLat = 39.235
const originLng = -77.972

func atMetres(x, y float64) model.GeoPoint {
	cosLat := math.Cos(originLat * math.Pi / 180)
	return model.GeoPoint{
		Lat: originLat + y/earthRadiusM*180/math.Pi,
		Lng: originLng + x/(earthRadiusM*cosLat)*180/math.Pi,
	}
}

// circleLap is a closed circle of the given radius, sampled n times.
func circleLap(radiusM float64, n int) []model.GeoPoint {
	points := make([]model.GeoPoint, 0, n)
	for i := 0; i < n; i++ {
		theta := 2 * math.Pi * float64(i) / float64(n)
		points = append(points, atMetres(radiusM*math.Cos(theta), radiusM*math.Sin(theta)))
	}
	return append(points, points[0])
}

// ovalLap is a stadium: two straights of straightM joined by two semicircles
// of radiusM. Two corners, and nothing else that should register as one.
func ovalLap(straightM, radiusM float64, perSide int) []model.GeoPoint {
	points := make([]model.GeoPoint, 0, perSide*4)
	for i := 0; i < perSide; i++ { // bottom straight, left to right
		points = append(points, atMetres(-straightM/2+straightM*float64(i)/float64(perSide), -radiusM))
	}
	for i := 0; i < perSide; i++ { // right semicircle
		theta := -math.Pi/2 + math.Pi*float64(i)/float64(perSide)
		points = append(points, atMetres(straightM/2+radiusM*math.Cos(theta), radiusM*math.Sin(theta)))
	}
	for i := 0; i < perSide; i++ { // top straight, right to left
		points = append(points, atMetres(straightM/2-straightM*float64(i)/float64(perSide), radiusM))
	}
	for i := 0; i < perSide; i++ { // left semicircle
		theta := math.Pi/2 + math.Pi*float64(i)/float64(perSide)
		points = append(points, atMetres(-straightM/2+radiusM*math.Cos(theta), radiusM*math.Sin(theta)))
	}
	return append(points, points[0])
}

func lapsOf(points []model.GeoPoint, count int) []model.LapPath {
	laps := make([]model.LapPath, 0, count)
	for i := 0; i < count; i++ {
		laps = append(laps, model.LapPath{SessionID: "s", LapNumber: i + 1, Points: points})
	}
	return laps
}

func TestPathLengthMatchesACircle(t *testing.T) {
	// 200 chords around a 100m circle: the polygon is inscribed, so it is
	// fractionally short of 2*pi*r. Anything worse than 0.1% here and the
	// derived lengths would inherit the very error this replaces.
	got := PathLengthM(circleLap(100, 200))
	want := 2 * math.Pi * 100
	if math.Abs(got-want)/want > 0.001 {
		t.Fatalf("circumference = %.1fm, want within 0.1%% of %.1fm", got, want)
	}
}

func TestResampleSpacesPointsEvenlyByDistance(t *testing.T) {
	// A lap sampled densely in one corner and sparsely elsewhere still has to
	// come back evenly spaced, or index i means a different place on every
	// lap and the median line is meaningless.
	dense := make([]model.GeoPoint, 0, 300)
	for i := 0; i < 100; i++ { // 100 samples across the first quarter
		theta := 2 * math.Pi * float64(i) / 400
		dense = append(dense, atMetres(100*math.Cos(theta), 100*math.Sin(theta)))
	}
	for i := 100; i < 400; i += 10 { // every tenth for the rest
		theta := 2 * math.Pi * float64(i) / 400
		dense = append(dense, atMetres(100*math.Cos(theta), 100*math.Sin(theta)))
	}

	out := ResampleByDistance(dense, 100)
	if len(out) != 100 {
		t.Fatalf("got %d points, want 100", len(out))
	}

	total := PathLengthM(dense)
	expected := total / 100
	for i := 1; i < len(out); i++ {
		gap := HaversineM(out[i-1], out[i])
		if math.Abs(gap-expected) > expected*0.2 {
			t.Fatalf("gap %d = %.1fm, want within 20%% of %.1fm", i, gap, expected)
		}
	}
}

func TestMedianLineIgnoresOneWildLap(t *testing.T) {
	// The reason for a median rather than a mean: one lap with a big off
	// must not drag the racing line off the circuit.
	clean := ResampleByDistance(circleLap(100, 200), 100)
	wild := make([]model.GeoPoint, len(clean))
	for i, p := range clean {
		wild[i] = atMetres(0, 0) // every point collapsed to the origin
		_ = p
	}

	line := MedianLine([][]model.GeoPoint{clean, clean, clean, clean, wild})
	for i, p := range line {
		if HaversineM(p, clean[i]) > 1 {
			t.Fatalf("point %d moved %.1fm off the clean line", i, HaversineM(p, clean[i]))
		}
	}
}

func TestDetectCornersFindsBothEndsOfAnOval(t *testing.T) {
	// A stadium has exactly two corners. More than that means the detector is
	// reporting noise or splitting one corner; fewer means it is smoothing
	// them away.
	line := ResampleByDistance(ovalLap(400, 80, 60), DrivingLineResolution)
	corners := DetectCorners(line)
	if len(corners) != 2 {
		t.Fatalf("got %d corners on an oval, want 2", len(corners))
	}

	// And they should sit at the ends, near x = +/- straight/2.
	for _, c := range corners {
		d := math.Min(
			HaversineM(c, atMetres(200, 0)),
			HaversineM(c, atMetres(-200, 0)),
		)
		if d > 100 {
			t.Fatalf("corner is %.0fm from either apex", d)
		}
	}
}

func TestDetectCornersFindsNothingOnAGentleCircle(t *testing.T) {
	// A 400m-radius circle is flatter than CornerMaxRadiusM, so nothing on it
	// is an apex — a banked oval must not come back as 40 corners.
	if got := DetectCorners(ResampleByDistance(circleLap(400, 400), DrivingLineResolution)); len(got) != 0 {
		t.Fatalf("got %d corners on a 400m-radius circle, want 0", len(got))
	}
}

func TestDeriveGeometryRecoversLengthAndCorners(t *testing.T) {
	oval := ovalLap(400, 80, 60)
	got := DeriveGeometry(lapsOf(oval, 8))
	if got == nil {
		t.Fatal("got nil for eight clean laps")
	}

	want := 2*400 + 2*math.Pi*80
	if math.Abs(got.LengthM-want)/want > 0.01 {
		t.Errorf("length = %.0fm, want within 1%% of %.0fm", got.LengthM, want)
	}
	if len(got.Corners) != 2 {
		t.Errorf("corners = %d, want 2", len(got.Corners))
	}
	if got.LapsUsed != 8 {
		t.Errorf("laps used = %d, want 8", got.LapsUsed)
	}
	if len(got.DrivingLine) != DrivingLineResolution {
		t.Errorf("line = %d points, want %d", len(got.DrivingLine), DrivingLineResolution)
	}
}

func TestDeriveGeometryRefusesThinAndDisagreeingSets(t *testing.T) {
	oval := ovalLap(400, 80, 60)

	if got := DeriveGeometry(lapsOf(oval, MinLapsForGeometry-1)); got != nil {
		t.Errorf("derived geometry from %d laps, want nil", MinLapsForGeometry-1)
	}

	// Half the laps are a different circuit. The set does not describe one
	// layout, and a median across it describes neither.
	mixed := append(lapsOf(oval, 4), lapsOf(ovalLap(900, 80, 60), 4)...)
	if got := DeriveGeometry(mixed); got != nil {
		t.Errorf("derived geometry from two different layouts, want nil")
	}

	if got := DeriveGeometry(nil); got != nil {
		t.Errorf("derived geometry from no laps, want nil")
	}
}

func TestDeriveGeometrySkipsDegenerateLaps(t *testing.T) {
	// A lap that never moved contributes no distance and must not be counted
	// as evidence, nor divide by zero on the way past.
	stuck := make([]model.GeoPoint, 50)
	for i := range stuck {
		stuck[i] = atMetres(0, 0)
	}

	laps := append(lapsOf(ovalLap(400, 80, 60), 6), model.LapPath{SessionID: "s", LapNumber: 99, Points: stuck})
	got := DeriveGeometry(laps)
	if got == nil {
		t.Fatal("got nil, want the six good laps to carry it")
	}
	if got.LapsUsed != 6 {
		t.Errorf("laps used = %d, want 6 (the stuck lap dropped)", got.LapsUsed)
	}
}

func TestSpreadIsReported(t *testing.T) {
	// The caller needs to know how much the laps agreed, not just that they
	// passed the gate.
	got := DeriveGeometry(lapsOf(ovalLap(400, 80, 60), 6))
	if got == nil {
		t.Fatal("got nil")
	}
	if got.SpreadPct > 1e-9 {
		t.Errorf("spread = %.2f%% on identical laps, want 0", got.SpreadPct)
	}
}

func TestDeriveGeometrySurvivesGpsNoise(t *testing.T) {
	// The case that actually happens. Every lap is the same oval seen through
	// a few metres of GPS scatter, which is what a phone reports on a clear
	// day. The median line has to come back on the circuit and the two
	// corners still have to be two corners — noise must not be promoted into
	// apexes, and the real apexes must not be smoothed away.
	base := ovalLap(400, 80, 60)
	seed := uint64(42)
	jitter := func() float64 {
		// A cheap deterministic LCG: reproducible, so a failure here is a
		// real regression rather than an unlucky run.
		seed = seed*6364136223846793005 + 1442695040888963407
		return (float64(seed>>33)/float64(1<<31) - 1) * 3 // +/-3m
	}

	laps := make([]model.LapPath, 0, 10)
	for l := 0; l < 10; l++ {
		noisy := make([]model.GeoPoint, len(base))
		for i, p := range base {
			cosLat := math.Cos(p.Lat * math.Pi / 180)
			noisy[i] = model.GeoPoint{
				Lat: p.Lat + jitter()/earthRadiusM*180/math.Pi,
				Lng: p.Lng + jitter()/(earthRadiusM*cosLat)*180/math.Pi,
			}
		}
		laps = append(laps, model.LapPath{SessionID: "s", LapNumber: l + 1, Points: noisy})
	}

	got := DeriveGeometry(laps)
	if got == nil {
		t.Fatal("got nil for ten noisy but consistent laps")
	}
	if len(got.Corners) != 2 {
		t.Errorf("corners = %d under +/-3m of noise, want 2", len(got.Corners))
	}

	// The regression this test exists for. Summing the raw laps gives 1403m
	// against a true 1302m, because independent per-sample scatter adds
	// length to every 3m segment. Measuring along the median line instead
	// suppresses it.
	want := 2*400 + 2*math.Pi*80
	if math.Abs(got.LengthM-want)/want > 0.01 {
		t.Errorf("length under noise = %.0fm, want within 1%% of %.0fm", got.LengthM, want)
	}

	// The line should sit on the circuit, not wander off it.
	clean := ResampleByDistance(base, DrivingLineResolution)
	worst := 0.0
	for i, p := range got.DrivingLine {
		if d := HaversineM(p, clean[i]); d > worst {
			worst = d
		}
	}
	if worst > 5 {
		t.Errorf("median line strays %.1fm from the true circuit, want under 5m", worst)
	}
}
