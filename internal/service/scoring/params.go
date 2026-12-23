// Package scoring turns one session's laps and telemetry into 0–10 sub-scores.
//
// Three principles shape every formula here, and each falls out of a defect in
// the scorer this package replaces:
//
//  1. Score against the driver, not against a constant. There is no universal
//     reference speed. The only fair benchmarks are the driver's own history at
//     this track configuration and their own theoretical best within the
//     session — both free, both track- and vehicle-agnostic, both working from
//     the very first session.
//  2. Every metric is invariant to sample rate, track length, and vehicle. A
//     score that moves when the driver switches phones is not measuring driving.
//  3. Confidence is a first-class output. Two clean laps cannot support a 9.4.
//
// Nothing in this package ever returns a neutral placeholder. A score that
// cannot be computed is nil with a reason, because a fabricated 5.0 is
// indistinguishable from a measured one at the API boundary.
package scoring

// Params holds every tunable constant in the scoring model.
//
// They are gathered in one struct deliberately. None is a measured value —
// each is a defensible starting point that must be recalibrated against real
// session distributions — and keeping them here makes recalibration a value
// change rather than a code change. Any change to these values must be
// accompanied by a bump to the score version so stored rows stay interpretable.
type Params struct {
	// MinCleanLapsToScore is the fewest clean laps a timed session needs before
	// any of its scores is computed. When two laps disagree nothing says which
	// one is wrong, so a stopped lap could be the best evidence there is.
	MinCleanLapsToScore int

	// ── Pace ──────────────────────────────────────────────────────────────

	// PaceTanhScale is the fractional lap-time difference that maps to one
	// unit of tanh. At 0.04, matching the benchmark scores 5.0, being 4%
	// faster scores about 8.8 and 4% slower about 1.2.
	//
	// tanh rather than a clamped linear ramp so outliers saturate smoothly:
	// a wildly wrong benchmark cannot produce a hard 0 or 10, it produces
	// something near them that keeps its ordering.
	PaceTanhScale float64

	// PaceScalingExponent adjusts a reference lap set in a different vehicle
	// by the power-to-weight ratio between the two. Lap time scales with
	// roughly the cube root of the inverse ratio over the range of cars a
	// track-day driver owns — flatter than linear, because a lap is mostly
	// corners and corners are not power-limited.
	PaceScalingExponent float64

	// ── Execution ─────────────────────────────────────────────────────────

	// ExecutionHalvingPct is the percentage gap between best lap and
	// theoretical best at which the score halves: 0% → 10, 1.5% → 5, 3% → 2.5.
	// The gap grows with segment count and lap count, so this is a first guess.
	ExecutionHalvingPct float64

	// ── Consistency ───────────────────────────────────────────────────────

	// MinLapsForConsistency is the fewest clean laps that can support a
	// consistency score. Two laps have a spread but not a distribution.
	MinLapsForConsistency int

	// MinLapsForDetrend is the fewest clean laps a trend is trusted for
	// removal from Consistency; below it Theil–Sen is broken by one outlier.
	MinLapsForDetrend int

	// ConsistencyHalvingRMAD is the relative median absolute deviation at
	// which the score halves. The halving curve reflects how lap-time spread
	// actually distributes: the gap between 0.6% and 1.2% matters to a driver,
	// the gap between 4% and 6% does not.
	ConsistencyHalvingRMAD float64

	// ── Control ───────────────────────────────────────────────────────────

	// GripSectors is how many angular slices the g-g plane is binned into.
	// Sixteen gives 22.5° per sector: fine enough to see an empty diagonal
	// where braking and turning should overlap, coarse enough that each sector
	// holds a usable sample count.
	GripSectors int

	// MinSectorSamples is the fewest samples a sector needs before its
	// envelope is measured. A sector below it is treated as never loaded —
	// an envelope of zero — rather than skipped, because "the driver never
	// braked while turning right" is the finding, not missing data.
	MinSectorSamples int

	// ControlMinSpeedMPH excludes samples taken below it. A car sitting in the
	// paddock contributes thousands of near-zero readings that say nothing
	// about grip usage and drag every sector's percentile down.
	ControlMinSpeedMPH float64

	// MinSamplesForControl is the fewest usable samples the whole envelope
	// needs.
	MinSamplesForControl int

	// GripEnvelopePercentile is the per-sector magnitude taken as that
	// direction's limit. p95 rather than the maximum, because the maximum of
	// an accelerometer trace is a pothole.
	GripEnvelopePercentile float64

	// RoundnessLowPercentile and RoundnessHighPercentile are the percentiles
	// across sectors whose ratio defines roundness. p20/p90 rather than
	// min/max so one empty sector — a corner the track simply does not have —
	// does not zero the score.
	RoundnessLowPercentile  float64
	RoundnessHighPercentile float64

	// JerkPercentile is the jerk figure taken as representative. p90 rather
	// than the mean so the score reflects the abrupt inputs rather than being
	// diluted by the long smooth stretches between them.
	JerkPercentile float64

	// SmoothnessFloorJN and SmoothnessRangeJN shape normalised jerk into a
	// 0–10 score: at or below the floor scores 10, floor+range scores 0.
	// Normalised means divided by peak grip, which is what makes the figure
	// vehicle-independent — a car with more grip earns more jerk.
	SmoothnessFloorJN float64
	SmoothnessRangeJN float64

	// ControlGripWeight and ControlSmoothWeight split Control between using
	// the grip and using it smoothly. Grip carries more because an unused
	// friction circle is lap time left on the table, while roughness mostly
	// costs tyres.
	ControlGripWeight   float64
	ControlSmoothWeight float64

	// MaxSampleGapS bounds the elapsed gap between two samples that may be
	// treated as consecutive when differentiating acceleration. A larger gap
	// means dropped samples or a lap boundary, where a finite difference is
	// meaningless rather than merely noisy.
	MaxSampleGapS float64

	// ── Improvement ───────────────────────────────────────────────────────

	// MinLapsForImprovement is the fewest clean laps a trend can be fitted
	// to. Below four, a robust regression has no outliers to be robust
	// against and the "trend" is two laps and a mood.
	MinLapsForImprovement int

	// ImprovementTanhScalePct is the percentage gain across the session that
	// maps to one unit of tanh. At 2.0, a flat session scores 5.0 and getting
	// 2% faster from first lap to last scores about 8.8.
	ImprovementTanhScalePct float64

	// ImprovementMarginSD is how many standard deviations of chance a trend
	// must clear before it counts; only the part beyond that is scored. At
	// 1.0 a clear trend keeps its score and a noisy one falls back to 5.0.
	ImprovementMarginSD float64

	// ── Confidence ────────────────────────────────────────────────────────

	// ConfidenceLapFloor and ConfidenceLapRange map clean lap count to 0–1:
	// at or below the floor contributes 0, floor+range contributes 1.
	ConfidenceLapFloor int
	ConfidenceLapRange float64

	// ConfidenceGPSCeilM and ConfidenceGPSRangeM map p75 GPS accuracy to 0–1,
	// downward: at or above the ceiling contributes 0, ceiling-range
	// contributes 1.
	ConfidenceGPSCeilM  float64
	ConfidenceGPSRangeM float64

	// ConfidenceRateFloorHz and ConfidenceRateRangeHz map effective sample
	// rate to 0–1.
	ConfidenceRateFloorHz float64
	ConfidenceRateRangeHz float64

	// MinConfidence is the floor below which the overall score is withheld
	// entirely. Sub-scores are still reported — they are what they are — but
	// combining them into one headline number the driver will read as a
	// verdict requires inputs that can carry it.
	MinConfidence float64

	// ── Overall ───────────────────────────────────────────────────────────

	// Weights of the four weighted sub-scores. The weight of a null sub-score
	// is redistributed across the survivors, so a first-ever visit to a track —
	// where Pace has no reference — yields a correctly-scaled overall over
	// three scores rather than a penalty for the missing fourth. Improvement is
	// reported but deliberately unweighted: it overlaps Consistency, and a flat
	// session would otherwise be capped.
	WeightPace        float64
	WeightConsistency float64
	WeightControl     float64
	WeightExecution   float64

	// ── Deprecated v1.5 handling ──────────────────────────────────────────

	// MinSamplesForHandling and HandlingZeroJerkGPerS drive the v1.5 handling
	// score, which is still written for one release so the app can migrate to
	// Control without a flag day.
	MinSamplesForHandling int
	HandlingZeroJerkGPerS float64
}

// DefaultParams is the v2 parameter set.
func DefaultParams() Params {
	return Params{
		MinCleanLapsToScore: 3,

		PaceTanhScale:       0.04,
		PaceScalingExponent: 0.35,

		ExecutionHalvingPct:    1.5,
		MinLapsForConsistency:  3,
		MinLapsForDetrend:      5,
		ConsistencyHalvingRMAD: 0.012,

		GripSectors:             16,
		MinSectorSamples:        5,
		ControlMinSpeedMPH:      5.0,
		MinSamplesForControl:    50,
		GripEnvelopePercentile:  0.95,
		RoundnessLowPercentile:  0.20,
		RoundnessHighPercentile: 0.90,
		JerkPercentile:          0.90,
		SmoothnessFloorJN:       1.5,
		SmoothnessRangeJN:       4.5,
		ControlGripWeight:       0.60,
		ControlSmoothWeight:     0.40,
		MaxSampleGapS:           0.5,

		MinLapsForImprovement:   4,
		ImprovementTanhScalePct: 2.0,
		ImprovementMarginSD:     1.0,

		ConfidenceLapFloor:    2,
		ConfidenceLapRange:    6,
		ConfidenceGPSCeilM:    15.0,
		ConfidenceGPSRangeM:   10.0,
		ConfidenceRateFloorHz: 2.0,
		ConfidenceRateRangeHz: 8.0,
		MinConfidence:         0.30,

		WeightPace:        0.35,
		WeightConsistency: 0.25,
		WeightControl:     0.25,
		WeightExecution:   0.15,

		MinSamplesForHandling: 2,
		HandlingZeroJerkGPerS: 3.0,
	}
}
