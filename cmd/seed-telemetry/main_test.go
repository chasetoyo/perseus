package main

import (
	"math"
	"math/rand"
	"testing"
	"time"

	"perseus/internal/model"
	"perseus/internal/service"
)

// The point of the seeder is to produce data the rest of the system can work
// with. Proving it round-trips through the real derivation job is a stronger
// check than any assertion about the generator's internals, and it fails
// loudly if either side drifts.
func TestSeededLapsDeriveBackToTheirOwnShape(t *testing.T) {
	centre := model.GeoPoint{Lat: 39.235, Lng: -77.972}
	const straight, radius = 400.0, 80.0
	shape := &trackShape{
		label:   "test",
		points:  oval(centre, straight, radius),
		lengthM: 2*straight + 2*math.Pi*radius,
	}

	rng := rand.New(rand.NewSource(1)) //nolint:gosec // deterministic on purpose
	samples := buildSession(shape, time.Now().Add(-time.Hour), 8, true, rng)

	byLap := map[int][]model.GeoPoint{}
	order := []int{}
	for _, s := range samples {
		if s.LapNumber <= 0 { // the out-lap is not a timed effort
			continue
		}
		if _, seen := byLap[s.LapNumber]; !seen {
			order = append(order, s.LapNumber)
		}
		byLap[s.LapNumber] = append(byLap[s.LapNumber], model.GeoPoint{Lat: s.Lat, Lng: s.Lng})
	}

	laps := make([]model.LapPath, 0, len(order))
	for _, n := range order {
		laps = append(laps, model.LapPath{SessionID: "seed", LapNumber: n, Points: byLap[n]})
	}

	got := service.DeriveGeometry(laps)
	if got == nil {
		t.Fatal("the derivation job rejected the seeded laps")
	}

	// Within a percent of the circuit the samples were generated from. Wider
	// than that and either the generator is drifting off its own shape or the
	// deriver has regressed.
	if err := math.Abs(got.LengthM-shape.lengthM) / shape.lengthM; err > 0.01 {
		t.Errorf("derived %.0fm from a %.0fm circuit (%.1f%% out)", got.LengthM, shape.lengthM, err*100)
	}
	if len(got.Corners) != 2 {
		t.Errorf("derived %d corners from an oval, want 2", len(got.Corners))
	}
	if got.LapsUsed != 8 {
		t.Errorf("used %d laps, want 8", got.LapsUsed)
	}
}

func TestSeededSessionLooksLikeARealOne(t *testing.T) {
	shape := &trackShape{
		label:   "test",
		points:  oval(model.GeoPoint{Lat: 39.235, Lng: -77.972}, 400, 80),
		lengthM: 2*400 + 2*math.Pi*80,
	}
	rng := rand.New(rand.NewSource(2)) //nolint:gosec
	samples := buildSession(shape, time.Now().Add(-time.Hour), 5, true, rng)

	lapStart := map[int]float64{}
	lapEnd := map[int]float64{}
	obd := 0
	for _, s := range samples {
		if _, seen := lapStart[s.LapNumber]; !seen {
			lapStart[s.LapNumber] = s.ElapsedS
		}
		lapEnd[s.LapNumber] = s.ElapsedS
		if s.OBDUpdate {
			obd++
		}
		if s.SpeedMPH <= 0 {
			t.Fatalf("lap %d has a sample at %.0f mph", s.LapNumber, s.SpeedMPH)
		}
	}

	// An out-lap and five racing laps.
	if len(lapStart) != 6 {
		t.Fatalf("got %d laps, want 6 (an out-lap plus five)", len(lapStart))
	}

	// The out-lap must be the slowest — it is what tells the app which lap not
	// to score.
	outLap := lapEnd[0] - lapStart[0]
	for lap := 1; lap <= 5; lap++ {
		racing := lapEnd[lap] - lapStart[lap]
		if racing >= outLap {
			t.Errorf("lap %d took %.1fs, not quicker than the %.1fs out-lap", lap, racing, outLap)
		}
		if racing < 10 || racing > 240 {
			t.Errorf("lap %d took %.1fs, which is not a plausible lap", lap, racing)
		}
	}

	// Sparse by design: the recorder writes an engine reading only where one
	// changed, and playback forward-fills the rest.
	if obd == 0 || obd > len(samples)/2 {
		t.Errorf("%d of %d samples carry OBD; want a sparse minority", obd, len(samples))
	}
}
