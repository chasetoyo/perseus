package scoring

import (
	"math"

	"perseus/internal/model"
)

// ConfidenceInputs are the three things that decide how much the scores should
// be trusted.
type ConfidenceInputs struct {
	// CleanLaps is how many laps survived classification.
	CleanLaps int
	// GPSAccuracyP75M is the 75th-percentile reported accuracy. p75 rather
	// than the mean so a handful of bad fixes under a bridge do not condemn an
	// otherwise well-located session.
	GPSAccuracyP75M float64
	// SampleRateHz is the effective rate: samples divided by session duration,
	// not the rate the device claims.
	SampleRateHz float64
}

// Confidence is how much the sub-scores should be trusted, 0–1.
//
// A geometric mean, so any one bad input drags the whole figure down — which is
// correct. Twenty laps of 3 Hz GPS at 40 m accuracy should not read as
// trustworthy just because the lap count is high; the position data underneath
// cannot support any of it. An arithmetic mean would let two good inputs hide
// one fatal one.
func Confidence(in ConfidenceInputs, p Params) float64 {
	cLaps := clamp(float64(in.CleanLaps-p.ConfidenceLapFloor)/p.ConfidenceLapRange, 0, 1)
	cGPS := clamp((p.ConfidenceGPSCeilM-in.GPSAccuracyP75M)/p.ConfidenceGPSRangeM, 0, 1)
	cRate := clamp((in.SampleRateHz-p.ConfidenceRateFloorHz)/p.ConfidenceRateRangeHz, 0, 1)

	return math.Cbrt(cLaps * cGPS * cRate)
}

// Weighted pairs a possibly-null sub-score with its weight in the overall.
type Weighted struct {
	Score  *float64
	Weight float64
}

// Overall is the weighted mean of the non-null sub-scores, with the weights of
// the null ones redistributed across the survivors.
//
// Renormalising rather than substituting is what makes a first-ever visit to a
// track work: Pace is null, the other three carry their weights renormalised,
// and the app shows three scores instead of four rather than a wrong fourth.
//
// The confidence gate is separate from and stricter than the null policy. Every
// sub-score can be present and the overall still withheld, because the overall
// is the number a driver reads as a verdict on their session and a verdict
// needs inputs that can carry it.
func Overall(parts []Weighted, confidence float64, p Params) (*float64, string) {
	if confidence < p.MinConfidence {
		return nil, model.ReasonLowConfidence
	}

	var weighted, totalWeight float64
	for _, part := range parts {
		if part.Score == nil || part.Weight <= 0 {
			continue
		}
		weighted += *part.Score * part.Weight
		totalWeight += part.Weight
	}
	if totalWeight == 0 {
		return nil, model.ReasonNoSubscores
	}

	overall := weighted / totalWeight
	return &overall, ""
}
