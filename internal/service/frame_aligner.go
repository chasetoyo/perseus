package service

import (
	"math"

	"perseus/internal/model"
)

// Physical constants for converting recorded channels into comparable units.
const (
	// mphToMPS converts miles per hour to metres per second.
	mphToMPS = 0.44704
	// gravityMPS2 is standard gravity, used to express GPS-derived
	// acceleration in G so it is directly comparable to the accelerometer.
	gravityMPS2 = 9.80665
)

// FrameAlignmentParams bounds what counts as a usable fit.
//
// Like ScoringParams, these are reasoned starting points rather than measured
// ones, gathered here so tightening them is a value change.
type FrameAlignmentParams struct {
	// MinSamples is the fewest usable consecutive pairs needed to fit.
	MinSamples int
	// MaxSampleGapS is the widest interval across which differentiating
	// speed still describes a rate of change.
	MaxSampleGapS float64
	// MinAccelSpreadG is the minimum standard deviation of GPS-derived
	// acceleration required to fit. A session spent at constant speed
	// carries no signal about which way the device is pointing, and fitting
	// to its noise would produce a confident-looking arbitrary angle.
	MinAccelSpreadG float64
	// MinConfidence is the correlation below which the fit is rejected and
	// the frame left untouched. A wrong rotation is worse than none: it
	// produces plausible numbers that are silently wrong.
	MinConfidence float64
}

// DefaultFrameAlignmentParams is the Phase 1 parameter set.
func DefaultFrameAlignmentParams() FrameAlignmentParams {
	return FrameAlignmentParams{
		MinSamples:      50,
		MaxSampleGapS:   0.5,
		MinAccelSpreadG: 0.05,
		MinConfidence:   0.30,
	}
}

// FrameAlignment is the rotation taking a device's accelerometer frame to the
// vehicle's, with the evidence for it.
type FrameAlignment struct {
	// ThetaRad is the rotation in radians. Applying it makes X longitudinal
	// (positive forward) and Y lateral.
	ThetaRad float64
	// Confidence is the Pearson correlation between the rotated longitudinal
	// axis and GPS-derived acceleration, in 0–1.
	Confidence float64
	// SampleCount is how many consecutive pairs backed the fit.
	SampleCount int
	// OK reports whether the fit cleared MinConfidence and should be applied.
	OK bool
	// Reason explains a rejected fit.
	Reason string
}

// Reasons a frame alignment could not be established.
const (
	FrameReasonInsufficientSamples = "insufficient_samples"
	FrameReasonNoSpeedVariation    = "no_speed_variation"
	FrameReasonLowCorrelation      = "low_correlation"
)

// AlignFrame derives the rotation that makes accel_x longitudinal.
//
// A phone mounted at any angle mixes the longitudinal and lateral axes, and
// every grip-based measurement downstream — the g-g envelope, brake points,
// the Control score — reads a rotated blob as though the driver never combined
// braking with turning. So the axes have to be recovered before any of it.
//
// GPS supplies the reference: differentiating speed gives longitudinal
// acceleration directly, in a frame that cannot be mounted wrong. The rotation
// wanted is the θ maximising the correlation between
//
//	a_long(θ) = ax·cos θ + ay·sin θ
//
// and that reference. Because the numerator of the correlation is linear in
// (cos θ, sin θ), the maximum has a closed form — θ = atan2(Σ ay·g, Σ ax·g) —
// so no search is needed. Confidence is then the actual correlation achieved at
// that θ, which is the honest measure of whether the device moved mid-session,
// was mounted loosely, or simply never saw enough acceleration to tell.
//
// Known bias: the estimate assumes lateral and longitudinal acceleration are
// uncorrelated across the session. Where they are not — a driver who trail
// brakes into every corner in the same direction, or an oval — the fit absorbs
// part of that correlation and the angle is off by atan2(Σ a_lat·a_long,
// Σ a_long²). A road course run in both directions largely cancels it; an oval
// does not. This is why the rotation is stored rather than folded into the
// samples: a later, better estimator can revisit it.
func AlignFrame(samples []model.TelemetrySample, p FrameAlignmentParams) FrameAlignment {
	ax, ay, ref := frameFitInputs(samples, p)
	if len(ref) < p.MinSamples {
		return FrameAlignment{Reason: FrameReasonInsufficientSamples, SampleCount: len(ref)}
	}
	if stdDev(ref) < p.MinAccelSpreadG {
		return FrameAlignment{Reason: FrameReasonNoSpeedVariation, SampleCount: len(ref)}
	}

	// Centre each channel: correlation is about covariance, and a constant
	// offset — most importantly whatever component of gravity leaks into the
	// horizontal axes on a tilted mount — carries no directional information.
	axC, ayC, refC := centre(ax), centre(ay), centre(ref)

	var sumXG, sumYG float64
	for i := range refC {
		sumXG += axC[i] * refC[i]
		sumYG += ayC[i] * refC[i]
	}
	if sumXG == 0 && sumYG == 0 {
		return FrameAlignment{Reason: FrameReasonLowCorrelation, SampleCount: len(ref)}
	}
	theta := math.Atan2(sumYG, sumXG)

	// Score the fit by the correlation actually achieved at theta.
	cos, sin := math.Cos(theta), math.Sin(theta)
	longitudinal := make([]float64, len(refC))
	for i := range refC {
		longitudinal[i] = axC[i]*cos + ayC[i]*sin
	}
	confidence := math.Abs(pearson(longitudinal, refC))

	a := FrameAlignment{ThetaRad: theta, Confidence: confidence, SampleCount: len(ref)}
	if confidence < p.MinConfidence {
		a.Reason = FrameReasonLowCorrelation
		return a
	}
	a.OK = true
	return a
}

// AccelScale is the factor that puts samples' acceleration in G: 1 when it
// already is, or gravityMPS2 for files whose exporter divided by gravity twice.
//
// GPS speed gives the true size of the longitudinal load, so the slope of that
// against the accelerometer shows the unit. Filtering in either sensor moves
// the slope well below 1 but never near 10, so it is snapped to whichever of
// the two is closer in ratio rather than applied: the slope is not a calibration.
func AccelScale(samples []model.TelemetrySample, p FrameAlignmentParams) float64 {
	a := AlignFrame(samples, p)
	if !a.OK {
		return 1
	}
	ax, ay, ref := frameFitInputs(samples, p)
	cos, sin := math.Cos(a.ThetaRad), math.Sin(a.ThetaRad)
	long := make([]float64, len(ref))
	for i := range ref {
		long[i] = ax[i]*cos + ay[i]*sin
	}
	// Regression slope of ref on long. An OK fit has spread in both.
	slope := a.Confidence * stdDev(ref) / stdDev(long)
	if slope > math.Sqrt(gravityMPS2) {
		return gravityMPS2
	}
	return 1
}

// frameFitInputs pairs each usable consecutive sample pair's accelerometer
// reading with the GPS-derived longitudinal acceleration over that interval.
func frameFitInputs(samples []model.TelemetrySample, p FrameAlignmentParams) (ax, ay, ref []float64) {
	for i := 1; i < len(samples); i++ {
		prev, cur := samples[i-1], samples[i]
		dt := cur.ElapsedS - prev.ElapsedS
		if dt <= 0 || dt > p.MaxSampleGapS {
			continue
		}
		// GPS-derived longitudinal acceleration, expressed in G.
		g := ((cur.SpeedMPH - prev.SpeedMPH) * mphToMPS / dt) / gravityMPS2

		// The accelerometer reading is taken at the interval's end, matching
		// the backward difference used for the reference.
		ax = append(ax, cur.AccelX)
		ay = append(ay, cur.AccelY)
		ref = append(ref, g)
	}
	return ax, ay, ref
}

// Rotate returns the sample's acceleration in the vehicle frame: longitudinal
// (positive forward) and lateral. An alignment that is not OK is the identity,
// so callers can apply it unconditionally and get the raw frame back when no
// fit was possible.
func (a FrameAlignment) Rotate(s model.TelemetrySample) (longitudinal, lateral float64) {
	if !a.OK {
		return s.AccelX, s.AccelY
	}
	cos, sin := math.Cos(a.ThetaRad), math.Sin(a.ThetaRad)
	return s.AccelX*cos + s.AccelY*sin, -s.AccelX*sin + s.AccelY*cos
}

// AlignmentFromSession rebuilds the rotation the summary pipeline derived and
// stored, so a read path can put samples into the vehicle frame without
// re-fitting from scratch.
//
// This is the reason the rotation is stored on the session rather than baked
// into the samples: the raw device frame stays on disk and is recoverable, a
// better estimator can revisit it without a data migration, and every reader
// applies the same rotation the scores were computed under. A session with no
// stored fit yields an alignment that is not OK, which Rotate and Apply treat
// as the identity — the samples come back exactly as recorded.
func AlignmentFromSession(sess *model.Session) FrameAlignment {
	if sess == nil || sess.AccelRotationRad == nil {
		return FrameAlignment{OK: false, Reason: FrameReasonLowCorrelation}
	}
	a := FrameAlignment{ThetaRad: *sess.AccelRotationRad, OK: true}
	if sess.AccelRotationConfidence != nil {
		a.Confidence = *sess.AccelRotationConfidence
	}
	return a
}

// Apply rewrites a slice of samples into the vehicle frame in place. A
// no-op when the alignment was rejected.
func (a FrameAlignment) Apply(samples []model.TelemetrySample) {
	if !a.OK {
		return
	}
	for i := range samples {
		lon, lat := a.Rotate(samples[i])
		samples[i].AccelX, samples[i].AccelY = lon, lat
	}
}

// ── small statistics helpers ─────────────────────────────────────────────────

func mean(v []float64) float64 {
	if len(v) == 0 {
		return 0
	}
	sum := 0.0
	for _, x := range v {
		sum += x
	}
	return sum / float64(len(v))
}

func centre(v []float64) []float64 {
	m := mean(v)
	out := make([]float64, len(v))
	for i, x := range v {
		out[i] = x - m
	}
	return out
}

func stdDev(v []float64) float64 {
	if len(v) < 2 {
		return 0
	}
	m := mean(v)
	sum := 0.0
	for _, x := range v {
		sum += (x - m) * (x - m)
	}
	return math.Sqrt(sum / float64(len(v)))
}

// pearson is the correlation of two equal-length centred-or-not series.
func pearson(a, b []float64) float64 {
	if len(a) != len(b) || len(a) < 2 {
		return 0
	}
	ma, mb := mean(a), mean(b)
	var num, da, db float64
	for i := range a {
		x, y := a[i]-ma, b[i]-mb
		num += x * y
		da += x * x
		db += y * y
	}
	if da == 0 || db == 0 {
		return 0
	}
	return num / math.Sqrt(da*db)
}
