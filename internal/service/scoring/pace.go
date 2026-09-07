package scoring

import (
	"math"

	"perseus/internal/model"
)

// Reference is the lap time Pace is measured against, and where it came from.
type Reference struct {
	DurationMS int
	// Source is one of the model.PaceReference* constants.
	Source string
}

// PowerToWeight is a vehicle's horsepower per pound, the one figure that makes
// two lap times in different cars roughly comparable.
//
// Reports false when either input is missing or non-positive. A guessed
// power-to-weight is worse than no scaling: it silently moves the benchmark
// that every other number on the summary is measured against.
func PowerToWeight(horsepower, weightLbs *int) (float64, bool) {
	if horsepower == nil || weightLbs == nil {
		return 0, false
	}
	if *horsepower <= 0 || *weightLbs <= 0 {
		return 0, false
	}
	return float64(*horsepower) / float64(*weightLbs), true
}

// ScaleReference adjusts a lap time set in one vehicle to what it would
// plausibly be in another, from the power-to-weight ratio of the two.
//
// A faster reference car means the driver should expect to be slower in this
// one, so the reference time is scaled up. The exponent is well below 1
// because a lap is mostly corners and corners are grip-limited, not
// power-limited — doubling power does not halve lap time, or anywhere near it.
//
// This is explicitly an estimate, which is why the summary records
// PaceReferencePersonalBestScaled as the source: the app can present a Pace
// score derived this way with the caveat it deserves.
func ScaleReference(referenceMS int, referencePTW, currentPTW float64, p Params) (int, bool) {
	if referenceMS <= 0 || referencePTW <= 0 || currentPTW <= 0 {
		return 0, false
	}
	scaled := float64(referenceMS) * math.Pow(referencePTW/currentPTW, p.PaceScalingExponent)
	if scaled <= 0 || math.IsInf(scaled, 0) || math.IsNaN(scaled) {
		return 0, false
	}
	return int(math.Round(scaled)), true
}

// Pace scores the session's best clean lap against a reference lap time.
//
// The reference is the driver's own — their best at this configuration, in this
// car or scaled from another. That is the entire design: there is no universal
// reference speed, and the fixed 85 mph constant this replaces was measuring
// track length rather than driving, so a flawless kart session scored near zero
// and a mediocre Road America session scored ten.
//
// Matching the benchmark is 5.0. The tanh shape means a wildly wrong benchmark
// saturates smoothly toward 0 or 10 instead of clipping at them, so the score
// keeps its ordering even where the reference is bad.
//
// Returns nil with model.ReasonNoReference when no rung of the ladder hit,
// which is the honest state of a driver's first-ever visit to a track.
func Pace(bestCleanMS int, ref *Reference, p Params) (*float64, string) {
	if bestCleanMS <= 0 {
		return nil, model.ReasonInsufficientLaps
	}
	if ref == nil || ref.DurationMS <= 0 {
		return nil, model.ReasonNoReference
	}

	// Ratio above 1 means faster than the benchmark.
	ratio := float64(ref.DurationMS) / float64(bestCleanMS)
	score := clamp(5+5*math.Tanh((ratio-1)/p.PaceTanhScale), 0, 10)
	return &score, ""
}
