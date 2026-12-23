package scoring

import (
	"math"

	"perseus/internal/model"
)

// LapTime pairs a lap's position in the session with its duration. Position is
// the lap number rather than an index into the clean-lap slice, so that a lap
// excluded as traffic leaves the gap it actually occupied instead of pulling
// the laps on either side of it together.
type LapTime struct {
	LapNumber  int
	DurationMS int
}

// Improvement scores whether the driver got faster across the session.
//
// This is the one score a slow beginner can max out, which is why it is in the
// model at all: every other sub-score rewards a driver for already being good,
// and a first-time track-day driver who takes two seconds off their lap over an
// afternoon has done the thing the app exists to help them do.
//
// The fit is a Theil–Sen slope rather than least squares. A single traffic lap
// that slipped through classification can flip the sign of a least-squares fit,
// and telling a driver who got faster that they got slower is worse than
// telling them nothing.
//
// Only the part of the trend that stands out from the driver's lap-to-lap
// variation counts. The middle slope on its own scored the same laps in random
// order below 2 or above 8 more often than not.
//
// A flat session scores 5.0 and a steady 2% faster from first lap to last scores about
// 8.8. Returns nil below MinLapsForImprovement clean laps, where a "trend" is
// two laps and a mood.
func Improvement(laps []LapTime, p Params) (*float64, string) {
	if len(laps) < p.MinLapsForImprovement {
		return nil, model.ReasonInsufficientLaps
	}

	x := make([]float64, len(laps))
	y := make([]float64, len(laps))
	for i, l := range laps {
		x[i] = float64(l.LapNumber)
		y[i] = float64(l.DurationMS)
	}

	slope, ok := cautiousSlope(x, y, p.ImprovementMarginSD)
	if !ok {
		return nil, model.ReasonInsufficientLaps
	}
	m := median(y)
	if m <= 0 {
		return nil, model.ReasonInsufficientLaps
	}

	// Total gain across the session, as a percentage of a typical lap. The
	// span of lap numbers rather than the count, so a session with an excluded
	// lap in the middle is credited with the improvement it actually made over
	// the ground it actually covered.
	gainPct := -slope * span(x) / m * 100

	score := clamp(5+5*math.Tanh(gainPct/p.ImprovementTanhScalePct), 0, 10)
	return &score, ""
}
