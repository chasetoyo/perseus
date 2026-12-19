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
	samples, _, _ := buildSession(shape, time.Now().Add(-time.Hour), 8, lapPlan{}, true, false, rng)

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

// The lap-time flags only mean anything if the laps that come out land where
// they were asked to, so assert on the generated times rather than on the pace
// arithmetic behind them.
func TestRequestedLapTimingIsHonoured(t *testing.T) {
	shape := &trackShape{
		label:   "test",
		points:  oval(model.GeoPoint{Lat: 39.235, Lng: -77.972}, 400, 80),
		lengthM: 2*400 + 2*math.Pi*80,
	}

	plan := lapPlan{
		target: 40 * time.Second,
		spread: 900 * time.Millisecond,
		min:    39 * time.Second,
		max:    42 * time.Second,
	}
	rng := rand.New(rand.NewSource(3)) //nolint:gosec
	_, _, laps := buildSession(shape, time.Now().Add(-time.Hour), 12, plan, false, false, rng)

	if len(laps) != 12 {
		t.Fatalf("got %d racing lap times, want 12", len(laps))
	}

	total := time.Duration(0)
	for i, lap := range laps {
		// The generator steps in tenths of a second, so a lap can overshoot its
		// bound by at most one step.
		if lap < plan.min-100*time.Millisecond || lap > plan.max+100*time.Millisecond {
			t.Errorf("lap %d took %s, outside the requested %s–%s", i+1, lap, plan.min, plan.max)
		}
		total += lap
	}

	// Twelve draws around a 40s mean should average close to it; a full second
	// out would mean the calibration, not the scatter, is off.
	average := total / time.Duration(len(laps))
	if delta := average - plan.target; delta < -time.Second || delta > time.Second {
		t.Errorf("laps averaged %s, want about %s", average, plan.target)
	}

	// Scatter, not twelve identical laps.
	same := true
	for _, lap := range laps[1:] {
		if lap != laps[0] {
			same = false
			break
		}
	}
	if same {
		t.Error("every lap took exactly the same time; --lap-variance did nothing")
	}
}

func TestSeededSessionLooksLikeARealOne(t *testing.T) {
	shape := &trackShape{
		label:   "test",
		points:  oval(model.GeoPoint{Lat: 39.235, Lng: -77.972}, 400, 80),
		lengthM: 2*400 + 2*math.Pi*80,
	}
	rng := rand.New(rand.NewSource(2)) //nolint:gosec
	samples, _, _ := buildSession(shape, time.Now().Add(-time.Hour), 5, lapPlan{}, true, false, rng)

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

// testOval is the circuit the lap-timing tests are driven round.
func testOval() *trackShape {
	centre := model.GeoPoint{Lat: 39.235, Lng: -77.972}
	const straight, radius = 400.0, 80.0
	return &trackShape{
		label:   "test",
		points:  oval(centre, straight, radius),
		lengthM: 2*straight + 2*math.Pi*radius,
	}
}

// Reported lap timing has to describe the samples it was sent with, or the
// server stores bounds that no telemetry supports.
func TestBuildSessionReportsTimingForEveryLap(t *testing.T) {
	rng := rand.New(rand.NewSource(7)) //nolint:gosec // deterministic on purpose
	start := time.Now().Add(-time.Hour)
	samples, timings, _ := buildSession(testOval(), start, 4, lapPlan{}, false, false, rng)

	// An out-lap and four racing laps, each closed with a positive duration.
	if len(timings) != 5 {
		t.Fatalf("got %d lap timings, want 5", len(timings))
	}
	for i, lap := range timings {
		if lap.LapNumber != i {
			t.Errorf("timing %d reports lap_number %d", i, lap.LapNumber)
		}
		if lap.EndedAt == nil || lap.DurationMS == nil {
			t.Fatalf("lap %d is unclosed, but no in-lap was asked for", lap.LapNumber)
		}
		if *lap.DurationMS <= 0 {
			t.Errorf("lap %d has duration %dms", lap.LapNumber, *lap.DurationMS)
		}
	}

	// Each lap's window must contain its own samples and nobody else's.
	for _, s := range samples {
		lap := timings[s.LapNumber]
		if s.RecordedAt.Before(lap.StartedAt) || s.RecordedAt.After(*lap.EndedAt) {
			t.Fatalf("a lap %d sample at %s falls outside [%s, %s]",
				s.LapNumber, s.RecordedAt, lap.StartedAt, *lap.EndedAt)
		}
	}
}

// The device's own duration is the point of sending laps at all: it must be
// longer than the span of the samples, which loses the final interval.
func TestBuildSessionTimingBeatsSampleDerivedBounds(t *testing.T) {
	rng := rand.New(rand.NewSource(11)) //nolint:gosec // deterministic on purpose
	samples, timings, _ := buildSession(testOval(), time.Now().Add(-time.Hour), 3, lapPlan{}, false, false, rng)

	first, last := map[int]time.Time{}, map[int]time.Time{}
	for _, s := range samples {
		if t0, seen := first[s.LapNumber]; !seen || s.RecordedAt.Before(t0) {
			first[s.LapNumber] = s.RecordedAt
		}
		if t1, seen := last[s.LapNumber]; !seen || s.RecordedAt.After(t1) {
			last[s.LapNumber] = s.RecordedAt
		}
	}

	for _, lap := range timings {
		derived := last[lap.LapNumber].Sub(first[lap.LapNumber]).Milliseconds()
		if int64(*lap.DurationMS) <= derived {
			t.Errorf("lap %d: reported %dms is not longer than the %dms its samples span",
				lap.LapNumber, *lap.DurationMS, derived)
		}
	}
}

func TestBuildSessionInLapIsStartedButNeverClosed(t *testing.T) {
	rng := rand.New(rand.NewSource(13)) //nolint:gosec // deterministic on purpose
	shape := testOval()
	samples, timings, _ := buildSession(shape, time.Now().Add(-time.Hour), 4, lapPlan{}, false, true, rng)

	// The out-lap, four racing laps, and the in-lap.
	if len(timings) != 6 {
		t.Fatalf("got %d lap timings, want 6 with an in-lap", len(timings))
	}

	in := timings[len(timings)-1]
	if in.LapNumber != 5 {
		t.Errorf("in-lap is lap %d, want 5", in.LapNumber)
	}
	if in.EndedAt != nil || in.DurationMS != nil {
		t.Error("the in-lap is closed; it never crossed the line")
	}
	if in.StartedAt.IsZero() {
		t.Error("the in-lap has no start")
	}

	// Every earlier lap still closes: an in-lap must not be contagious.
	for _, lap := range timings[:len(timings)-1] {
		if lap.EndedAt == nil {
			t.Errorf("lap %d is unclosed; only the in-lap may be", lap.LapNumber)
		}
	}

	// It has to be a real but partial stretch of driving. Too few samples and
	// the classifier throws it out as invalid before ever calling it an in-lap.
	inSamples := 0
	for _, s := range samples {
		if s.LapNumber == in.LapNumber {
			inSamples++
		}
	}
	if inSamples < 30 {
		t.Errorf("the in-lap carries %d samples, too few to analyse", inSamples)
	}

	full := 0
	for _, s := range samples {
		if s.LapNumber == 1 {
			full++
		}
	}
	if inSamples >= full {
		t.Errorf("the in-lap is %d samples against a full lap's %d; it should be partial",
			inSamples, full)
	}
}
