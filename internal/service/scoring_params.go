package service

// ScoringParams holds every tunable constant used to turn raw session data
// into 0–10 sub-scores.
//
// They are gathered in one struct deliberately. None of them is a measured
// value — each is a defensible starting point that must be recalibrated
// against real session distributions, and keeping them here makes that
// recalibration a value change rather than a code change. Any change to these
// values must be accompanied by a bump to model.ScoreVersionV15's successor so
// that stored rows remain interpretable.
type ScoringParams struct {
	// MinLapsForConsistency is the fewest scorable laps that can support a
	// consistency score. Below this the score is null, not neutral.
	MinLapsForConsistency int

	// ConsistencyZeroCV is the coefficient of variation of lap durations at
	// which consistency reaches 0. CV of 0 scores 10, and the scale is
	// linear between the two.
	ConsistencyZeroCV float64

	// MinSamplesForHandling is the fewest usable sample pairs needed for a
	// handling score.
	MinSamplesForHandling int

	// MaxSampleGapS bounds the elapsed gap between two samples that may be
	// treated as consecutive when differentiating acceleration. A larger gap
	// means dropped samples or a lap boundary, where a finite difference is
	// meaningless rather than merely noisy.
	MaxSampleGapS float64

	// HandlingZeroJerkGPerS is the mean lateral jerk, in G per second, at
	// which handling reaches 0. Dividing by elapsed time is what makes this
	// invariant to device sample rate: a 20 Hz and a 10 Hz recording of the
	// same driving produce the same value.
	HandlingZeroJerkGPerS float64

	// Weights for the overall score. Weights of null sub-scores are
	// redistributed across the ones that survived, so a session missing a
	// sub-score yields a correctly-scaled overall rather than a penalty.
	//
	// The performance weight is carried even though v1.5 never produces a
	// performance score; it becomes Pace's weight when the reference ladder
	// lands, and holding the value here keeps the two generations comparable.
	WeightPerformance float64
	WeightConsistency float64
	WeightHandling    float64
}

// DefaultScoringParams is the v1.5 parameter set.
func DefaultScoringParams() ScoringParams {
	return ScoringParams{
		MinLapsForConsistency: 2,
		ConsistencyZeroCV:     0.10,
		MinSamplesForHandling: 2,
		MaxSampleGapS:         0.5,
		HandlingZeroJerkGPerS: 3.0,
		WeightPerformance:     0.35,
		WeightConsistency:     0.30,
		WeightHandling:        0.20,
	}
}
