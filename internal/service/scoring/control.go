package scoring

import (
	"math"

	"perseus/internal/model"
)

// GripEnvelope is the shape of the friction circle the driver actually used:
// how hard the car was loaded in each direction, and how close that set of
// limits comes to a circle.
//
// It is returned rather than kept private because the g-g diagram endpoint
// draws exactly this. The picture and the Control score are then the same
// measurement, which is what makes the score explicable instead of mysterious —
// a driver can see the empty diagonal that cost them the points.
type GripEnvelope struct {
	// SectorG is the per-sector limit, indexed by sector. Sector 0 is centred
	// on pure positive longitudinal acceleration and they run
	// counter-clockwise through pure lateral.
	SectorG []float64
	// SectorCounts is how many samples fell in each sector.
	SectorCounts []int
	// PeakG is the overall p95 acceleration magnitude — the radius the circle
	// should be drawn against.
	PeakG float64
	// Roundness is p20 over p90 of the sector limits: 1.0 is a fully
	// exploited friction circle, low values an X-shaped plot where the driver
	// brakes hard and corners hard but never both at once.
	Roundness float64
	// OK is false when there was not enough loaded data to describe an
	// envelope at all.
	OK bool
	// Reason explains a false OK, as one of the model.Reason* constants.
	Reason string
}

// SectorAngleRad is the centre angle of one sector, measured from positive
// longitudinal acceleration toward positive lateral.
func (e GripEnvelope) SectorAngleRad(k int) float64 {
	if len(e.SectorG) == 0 {
		return 0
	}
	return (float64(k) + 0.5) * 2 * math.Pi / float64(len(e.SectorG))
}

// ComputeGripEnvelope bins acceleration by direction and measures the limit
// reached in each.
//
// Samples must already be in the vehicle frame — accel_x longitudinal, accel_y
// lateral. On a phone mounted at an angle the two are mixed and the g-g plot is
// a rotated blob that scores as though the driver never combined braking with
// turning, which is why frame alignment runs first in the pipeline and why the
// g-g endpoint reports whether it succeeded.
//
// Sectors below MinSectorSamples are recorded as a zero limit rather than
// skipped. "The driver never loaded the car this way" is the finding, not
// missing data, and skipping such sectors would let an X-shaped plot score as a
// round one built from four directions.
func ComputeGripEnvelope(samples []model.TelemetrySample, p Params) GripEnvelope {
	sectors := p.GripSectors
	if sectors < 4 {
		sectors = 4
	}

	binned := make([][]float64, sectors)
	var magnitudes []float64

	for _, s := range samples {
		if s.SpeedMPH < p.ControlMinSpeedMPH {
			continue
		}
		mag := math.Hypot(s.AccelX, s.AccelY)
		if mag <= 0 {
			continue
		}
		magnitudes = append(magnitudes, mag)

		angle := math.Atan2(s.AccelY, s.AccelX)
		if angle < 0 {
			angle += 2 * math.Pi
		}
		k := int(angle / (2 * math.Pi) * float64(sectors))
		if k >= sectors {
			k = sectors - 1
		}
		binned[k] = append(binned[k], mag)
	}

	if len(magnitudes) < p.MinSamplesForControl {
		return GripEnvelope{OK: false, Reason: model.ReasonInsufficientSamples}
	}

	limits := make([]float64, sectors)
	counts := make([]int, sectors)
	for k := range binned {
		counts[k] = len(binned[k])
		if len(binned[k]) >= p.MinSectorSamples {
			limits[k] = percentile(binned[k], p.GripEnvelopePercentile)
		}
	}

	high := percentile(limits, p.RoundnessHighPercentile)
	if high <= 0 {
		return GripEnvelope{
			SectorG: limits, SectorCounts: counts,
			OK: false, Reason: model.ReasonNoGripEnvelope,
		}
	}
	low := percentile(limits, p.RoundnessLowPercentile)

	return GripEnvelope{
		SectorG:      limits,
		SectorCounts: counts,
		PeakG:        percentile(magnitudes, p.GripEnvelopePercentile),
		Roundness:    clamp(low/high, 0, 1),
		OK:           true,
	}
}

// Smoothness scores how abruptly load is applied, in G per second normalised by
// the car's own peak grip.
//
// Both normalisations matter. Dividing by elapsed time is what fixes the v1.5
// bug where a 20 Hz device scored worse than a 10 Hz one for identical driving:
// a finer sampling grid yields more, smaller steps, and summing raw deltas
// counted them. Dividing by peak grip is what makes the result vehicle-
// independent — a car with more grip has earned the right to more jerk.
//
// Pairs spanning more than MaxSampleGapS, or a lap boundary, are skipped: a
// difference across a dropped-sample gap is not a rate of change.
//
// Reports false when no usable pair survives.
func Smoothness(samples []model.TelemetrySample, peakG float64, p Params) (float64, bool) {
	if peakG <= 0 {
		return 0, false
	}

	var jerks []float64
	for i := 1; i < len(samples); i++ {
		prev, cur := samples[i-1], samples[i]
		if !sameLap(prev, cur) {
			continue
		}
		dt := cur.ElapsedS - prev.ElapsedS
		if dt <= 0 || dt > p.MaxSampleGapS {
			continue
		}
		// The magnitude of the change in the acceleration vector, not the
		// change in its magnitude: turning the wheel at constant total load
		// is still a rate of change the car and the tyres have to absorb.
		jerks = append(jerks, math.Hypot(cur.AccelX-prev.AccelX, cur.AccelY-prev.AccelY)/dt)
	}
	if len(jerks) == 0 {
		return 0, false
	}

	normalised := percentile(jerks, p.JerkPercentile) / peakG
	return clamp(10*(1-(normalised-p.SmoothnessFloorJN)/p.SmoothnessRangeJN), 0, 10), true
}

// ControlResult is the Control score with the two halves it is made of.
//
// The halves are returned, not just the total, so that the app can show "grip
// used" and "smoothness" without re-deriving them from the score with its own
// copy of the weights. Grip and Smoothness are nil exactly when Score is.
type ControlResult struct {
	Score      *float64
	Grip       *float64
	Smoothness *float64
	Reason     string
	Envelope   GripEnvelope
}

// ScoreControl scores how much of the available grip the driver used, and how
// smoothly they used it, and reports both components.
//
// Both components are dimensionless, which is the point: neither moves when the
// driver switches phones, cars, or tracks. Grip utilisation asks whether the
// friction circle is being filled or only its axes — the classic "you are not
// braking and turning at the same time" finding. Smoothness asks how abruptly
// load is applied.
//
// This is the only sub-score a free drive can earn, and the reason a free-drive
// summary is worth computing at all.
func ScoreControl(samples []model.TelemetrySample, p Params) ControlResult {
	envelope := ComputeGripEnvelope(samples, p)
	if !envelope.OK {
		return ControlResult{Reason: envelope.Reason, Envelope: envelope}
	}

	smooth, ok := Smoothness(samples, envelope.PeakG, p)
	if !ok {
		return ControlResult{Reason: model.ReasonInsufficientSamples, Envelope: envelope}
	}

	grip := clamp(10*envelope.Roundness, 0, 10)
	score := clamp(p.ControlGripWeight*grip+p.ControlSmoothWeight*smooth, 0, 10)
	return ControlResult{
		Score:      &score,
		Grip:       &grip,
		Smoothness: &smooth,
		Envelope:   envelope,
	}
}

// Control is ScoreControl without the components, for callers that only need
// the total and the envelope.
func Control(samples []model.TelemetrySample, p Params) (*float64, string, GripEnvelope) {
	r := ScoreControl(samples, p)
	return r.Score, r.Reason, r.Envelope
}

func sameLap(a, b model.TelemetrySample) bool {
	if a.LapNumber == nil || b.LapNumber == nil {
		return a.LapNumber == b.LapNumber
	}
	return *a.LapNumber == *b.LapNumber
}
