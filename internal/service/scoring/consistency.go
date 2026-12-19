package scoring

import (
	"math"

	"perseus/internal/model"
)

// Consistency scores how repeatable the driver's clean laps were.
//
// Two changes from v1.5 matter, and they compound. The input set is clean laps
// only, so one out-lap or one cool-down no longer destroys the result — the old
// score mostly measured whether the driver remembered to stop the timer. And
// the spread statistic is a relative median absolute deviation rather than a
// coefficient of variation, so a single outlier that survives classification
// moves the number far less than it moved the old one.
//
// The halving curve reflects how lap-time spread actually distributes to a
// driver: 0.0% scores 10.0, 0.6% scores 7.1, 1.2% scores 5.0, 2.4% scores 2.5.
// The gap between 0.6% and 1.2% is something a driver can feel; the gap between
// 4% and 6% is not, and a linear ramp would spend most of its range there.
//
// From MinLapsForDetrend laps the spread is measured around the driver's
// Theil–Sen trend, so steadily improving (or fading) is not punished as
// inconsistency — Improvement reports the trend. The result is the smaller of
// the raw and detrended spreads.
//
// Returns nil below MinLapsForConsistency clean laps. The session-level number
// is the headline; the useful output is per-segment consistency, which names
// the corner the driver cannot repeat.
func Consistency(laps []LapTime, p Params) (*float64, string) {
	if len(laps) < p.MinLapsForConsistency {
		return nil, model.ReasonInsufficientLaps
	}

	numbers := make([]float64, len(laps))
	values := make([]float64, len(laps))
	for i, l := range laps {
		numbers[i] = float64(l.LapNumber)
		values[i] = float64(l.DurationMS)
	}

	spread, ok := relativeMAD(values)
	if !ok {
		return nil, model.ReasonInsufficientLaps
	}
	if len(laps) >= p.MinLapsForDetrend {
		// Never worse than raw: detrending may only remove the penalty for a
		// trend, not add one.
		if detrended, ok := detrendedMAD(numbers, values); ok {
			spread = math.Min(spread, detrended)
		}
	}

	score := clamp(10*math.Pow(0.5, spread/p.ConsistencyHalvingRMAD), 0, 10)
	return &score, ""
}
