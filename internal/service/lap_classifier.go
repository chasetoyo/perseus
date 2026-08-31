package service

import (
	"fmt"
	"math"
	"sort"

	"perseus/internal/model"
)

// LapClassifierParams bounds each classification rule.
type LapClassifierParams struct {
	// StationaryStartMPH is the speed below which a lap's opening samples
	// mean it began from rest, making it an out-lap however it is numbered.
	StationaryStartMPH float64

	// MinSamplesPerLap is the fewest samples a lap needs before its telemetry
	// is worth believing at all.
	MinSamplesPerLap int

	// MaxAccuracyM is the 75th-percentile GPS accuracy above which a lap is
	// invalid. p75 rather than the mean so a handful of bad fixes in a tunnel
	// or under a bridge do not condemn an otherwise good lap.
	MaxAccuracyM float64

	// MinCoverageHz is the lowest effective sample rate — samples per second
	// of lap duration — that still describes a lap. Below this the lap has
	// holes wide enough to hide a corner.
	MinCoverageHz float64

	// TrafficIQRMultiple is how far above the third quartile a lap time must
	// sit to be called traffic. The classic 1.5×IQR outlier fence.
	TrafficIQRMultiple float64

	// MinLapsForOutlierRules is the fewest laps needed before spread-based
	// rules mean anything. Below it, no lap is called traffic: with three
	// laps the quartiles are the laps.
	MinLapsForOutlierRules int
}

// DefaultLapClassifierParams is the Phase 1 parameter set.
func DefaultLapClassifierParams() LapClassifierParams {
	return LapClassifierParams{
		StationaryStartMPH:     5.0,
		MinSamplesPerLap:       10,
		MaxAccuracyM:           25.0,
		MinCoverageHz:          1.0,
		TrafficIQRMultiple:     1.5,
		MinLapsForOutlierRules: 5,
	}
}

// ClassifyLaps labels every lap with how representative it is, so that
// everything downstream can ignore the laps that are not.
//
// This is the crude version, deliberately. Two of the plan's rules need
// per-segment times to work properly:
//
//   - traffic is really "slow in one or two segments, normal everywhere else",
//     which separates being held up from simply driving badly. On lap totals
//     alone the best available proxy is an outlier lap time, which will also
//     catch a genuinely poor lap. Erring toward excluding it is the right
//     trade: a wrongly-excluded lap costs one data point, a wrongly-included
//     traffic lap corrupts consistency and theoretical best for the session.
//   - incident needs a segment more than 3σ slow with a speed collapse inside
//     it, and is not attempted here. Such laps land as traffic instead, which
//     excludes them from clean-lap analysis just the same.
//
// F3 replaces both with the segment-aware versions.
//
// samplesByLap must be keyed by lap number.
//
// Whether the session has any telemetry at all changes what an empty lap
// means. With no samples anywhere, the telemetry rules are skipped entirely
// and laps are judged on timing alone — a session recorded without sample
// upload is not evidence about the driving. But once other laps do have
// samples, a lap with none has a real coverage hole and is invalid.
func ClassifyLaps(laps []model.Lap, samplesByLap map[int][]model.TelemetrySample, p LapClassifierParams) []model.Lap {
	out := make([]model.Lap, len(laps))
	copy(out, laps)

	hasTelemetry := false
	for _, s := range samplesByLap {
		if len(s) > 0 {
			hasTelemetry = true
			break
		}
	}

	// The traffic fence is built from laps that are otherwise clean, so that
	// out-laps and in-laps — reliably the slowest of a session — cannot drag
	// the quartiles up and hide a genuinely slow lap among them.
	fence, hasFence := trafficFence(out, samplesByLap, hasTelemetry, p)

	for i := range out {
		quality, reason := classifyLap(out[i], samplesByLap[out[i].LapNumber], hasTelemetry, fence, hasFence, p)
		out[i].Quality = quality
		out[i].QualityReason = &reason
	}
	return out
}

func classifyLap(
	lap model.Lap,
	samples []model.TelemetrySample,
	hasTelemetry bool,
	fence float64,
	hasFence bool,
	p LapClassifierParams,
) (quality, reason string) {
	// Order matters: each rule below describes a lap that is unusable for a
	// different reason, and the earlier reasons are the more fundamental ones.

	if lap.LapNumber <= 0 {
		return model.LapQualityOut, "lap 0 is the out-lap"
	}
	if lap.EndedAt == nil || lap.DurationMS == nil || *lap.DurationMS <= 0 {
		return model.LapQualityIn, "never closed by a finish-line crossing"
	}
	if startsFromRest(samples, p) {
		return model.LapQualityOut, fmt.Sprintf("started below %.0f mph", p.StationaryStartMPH)
	}

	if hasTelemetry {
		if len(samples) < p.MinSamplesPerLap {
			return model.LapQualityInvalid, fmt.Sprintf("only %d samples", len(samples))
		}
		if acc := percentile(accuracies(samples), 0.75); acc > p.MaxAccuracyM {
			return model.LapQualityInvalid, fmt.Sprintf("p75 GPS accuracy %.0f m", acc)
		}
		if hz := float64(len(samples)) / (float64(*lap.DurationMS) / 1000.0); hz < p.MinCoverageHz {
			return model.LapQualityInvalid, fmt.Sprintf("%.1f Hz coverage", hz)
		}
	}

	if hasFence && float64(*lap.DurationMS) > fence {
		return model.LapQualityTraffic, fmt.Sprintf("%.1fs over the outlier fence",
			(float64(*lap.DurationMS)-fence)/1000.0)
	}

	return model.LapQualityClean, "representative flying lap"
}

// trafficFence is the upper outlier bound on lap duration, in milliseconds,
// built from laps that pass every non-spread rule. Reports false when there
// are too few such laps for quartiles to mean anything.
func trafficFence(laps []model.Lap, samplesByLap map[int][]model.TelemetrySample, hasTelemetry bool, p LapClassifierParams) (float64, bool) {
	var durations []float64
	for _, l := range laps {
		q, _ := classifyLap(l, samplesByLap[l.LapNumber], hasTelemetry, 0, false, p)
		if q == model.LapQualityClean {
			durations = append(durations, float64(*l.DurationMS))
		}
	}
	if len(durations) < p.MinLapsForOutlierRules {
		return 0, false
	}

	sort.Float64s(durations)
	q1 := percentileSorted(durations, 0.25)
	q3 := percentileSorted(durations, 0.75)
	return q3 + p.TrafficIQRMultiple*(q3-q1), true
}

// startsFromRest reports whether a lap's opening samples show a standing start.
// A lap can be an out-lap without being lap 0 — leaving the pits mid-session
// after a break produces exactly this shape.
func startsFromRest(samples []model.TelemetrySample, p LapClassifierParams) bool {
	if len(samples) == 0 {
		return false
	}
	// The first few samples, not just the first: one bad GPS fix at the start
	// line should not condemn a lap taken at speed.
	n := min(3, len(samples))
	for i := 0; i < n; i++ {
		if samples[i].SpeedMPH >= p.StationaryStartMPH {
			return false
		}
	}
	return true
}

// GroupSamplesByLap buckets samples by lap number, preserving order.
func GroupSamplesByLap(samples []model.TelemetrySample) map[int][]model.TelemetrySample {
	out := make(map[int][]model.TelemetrySample)
	for _, s := range samples {
		if s.LapNumber == nil {
			continue
		}
		out[*s.LapNumber] = append(out[*s.LapNumber], s)
	}
	return out
}

func accuracies(samples []model.TelemetrySample) []float64 {
	out := make([]float64, 0, len(samples))
	for _, s := range samples {
		out = append(out, s.AccuracyM)
	}
	return out
}

// percentile is the linear-interpolated percentile of an unsorted slice.
func percentile(values []float64, q float64) float64 {
	if len(values) == 0 {
		return 0
	}
	sorted := make([]float64, len(values))
	copy(sorted, values)
	sort.Float64s(sorted)
	return percentileSorted(sorted, q)
}

func percentileSorted(sorted []float64, q float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	if len(sorted) == 1 {
		return sorted[0]
	}
	pos := q * float64(len(sorted)-1)
	lo := int(math.Floor(pos))
	hi := int(math.Ceil(pos))
	if lo == hi {
		return sorted[lo]
	}
	return sorted[lo] + (sorted[hi]-sorted[lo])*(pos-float64(lo))
}
