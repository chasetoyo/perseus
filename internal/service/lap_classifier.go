package service

import (
	"fmt"
	"math"
	"sort"

	"github.com/google/uuid"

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
	// holes wide enough to hide a corner. Just under 1, because a phone that
	// reports exactly once a second leaves 36 samples in a 36.8-second lap.
	MinCoverageHz float64

	// TrafficIQRMultiple is how far above the third quartile a lap time must
	// sit to be called traffic. The classic 1.5×IQR outlier fence.
	TrafficIQRMultiple float64

	// MinTrafficSlowFraction is how far above the median a lap must be before
	// the outlier fence may call it traffic. A very steady driver's quartiles
	// are tenths apart, which would make an ordinary lap an outlier.
	MinTrafficSlowFraction float64

	// MinLapsForOutlierRules is the fewest laps needed before spread-based
	// rules mean anything. Below it only StoppedLapRatio applies: with three
	// laps the quartiles are the laps.
	MinLapsForOutlierRules int

	// StoppedLapRatio is how many times the median a lap in a session too short
	// for the outlier fence must take before it is called traffic. No flying
	// lap is that slow, so it needs no spread to judge by.
	StoppedLapRatio float64

	// ── Segment-aware refinement ──────────────────────────────────────────

	// IncidentSigmaMultiple is how many robust standard deviations slow a
	// single segment must be to be an incident candidate.
	IncidentSigmaMultiple float64

	// IncidentSpeedCollapseRatio is the fraction of a segment's typical
	// minimum speed below which the car is taken to have stopped driving
	// through it — spun, gone off, or come to a halt. Slowness alone is
	// traffic; slowness with a speed collapse is an incident.
	IncidentSpeedCollapseRatio float64

	// TrafficSegmentSigmaMultiple is how many robust standard deviations slow
	// a segment must be to count as abnormal for the traffic rule. Looser
	// than the incident threshold: being held up costs a chunk of a corner,
	// not a catastrophe.
	TrafficSegmentSigmaMultiple float64

	// MaxAbnormalSegmentsForTraffic is how many segments may be abnormal
	// before a slow lap is attributed to the driver rather than to traffic.
	// This is the whole point of the segment-aware rule: a lap that is slow in
	// one or two places was held up, a lap that is slow everywhere was driven
	// badly, and only the first should be excluded from the driver's record.
	MaxAbnormalSegmentsForTraffic int

	// MinLapsPerSegmentForRefinement is the fewest laps a segment needs to be
	// timed on before its spread can judge any lap.
	MinLapsPerSegmentForRefinement int

	// CooldownSlowFraction: a closed lap that ends a stint and is this much
	// slower than the median clean lap is a cool-down or pit-in lap.
	CooldownSlowFraction float64

	// MinDistanceFraction is the share of the session's typical lap distance
	// a lap must cover to count. A pit-lane cut-through crosses the line in a
	// fraction of the distance and is quicker than every real lap, so no
	// timing rule catches it.
	MinDistanceFraction float64
}

// DefaultLapClassifierParams is the Phase 1 parameter set.
func DefaultLapClassifierParams() LapClassifierParams {
	return LapClassifierParams{
		StationaryStartMPH:     5.0,
		MinSamplesPerLap:       10,
		MaxAccuracyM:           25.0,
		MinCoverageHz:          0.9,
		TrafficIQRMultiple:     1.5,
		MinTrafficSlowFraction: 0.02,
		MinLapsForOutlierRules: 5,
		StoppedLapRatio:        1.5,

		IncidentSigmaMultiple:          3.0,
		IncidentSpeedCollapseRatio:     0.6,
		TrafficSegmentSigmaMultiple:    2.0,
		MaxAbnormalSegmentsForTraffic:  2,
		MinLapsPerSegmentForRefinement: 5,
		CooldownSlowFraction:           0.07,
		MinDistanceFraction:            0.7,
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
// samplesByLap must be keyed by lap number. layoutM is the layout's length, or
// 0 when unknown; only a lone last lap is judged by it.
//
// Whether the session has any telemetry at all changes what an empty lap
// means. With no samples anywhere, the telemetry rules are skipped entirely
// and laps are judged on timing alone — a session recorded without sample
// upload is not evidence about the driving. But once other laps do have
// samples, a lap with none has a real coverage hole and is invalid.
func ClassifyLaps(laps []model.Lap, samplesByLap map[int][]model.TelemetrySample, layoutM float64, p LapClassifierParams) []model.Lap {
	out := make([]model.Lap, len(laps))
	copy(out, laps)

	hasTelemetry := false
	for _, s := range samplesByLap {
		if len(s) > 0 {
			hasTelemetry = true
			break
		}
	}

	refDistance := referenceLapDistance(out, samplesByLap, hasTelemetry, p)
	last := lastLapNumber(out)
	lastRef := refDistance
	if hasTelemetry && lastRef == 0 {
		lastRef = leftoverReference(out, samplesByLap, last, layoutM)
	}

	// The traffic fence is built from laps that are otherwise clean, so that
	// out-laps and in-laps — reliably the slowest of a session — cannot drag
	// the quartiles up and hide a genuinely slow lap among them.
	fence, hasFence := trafficFence(out, samplesByLap, hasTelemetry, refDistance, p)

	for i := range out {
		ref := refDistance
		if out[i].LapNumber == last {
			ref = lastRef
		}
		quality, code, reason := classifyLap(out[i], samplesByLap[out[i].LapNumber], hasTelemetry, ref, fence, hasFence, p)
		out[i].Quality = quality
		out[i].QualityReason = &reason
		out[i].QualityReasonCode = nil
		if code != "" {
			out[i].QualityReasonCode = &code
		}
	}
	markCooldownLaps(out, p)
	return out
}

// markCooldownLaps relabels a slow lap that ends a stint as an in-lap. A
// cool-down lap still crosses the line, so the fence and segment refinement
// leave it clean (or revert it to clean as "slow everywhere"); the stint
// boundary is what identifies it.
func markCooldownLaps(laps []model.Lap, p LapClassifierParams) {
	byNumber := make(map[int]int, len(laps))
	for i, l := range laps {
		byNumber[l.LapNumber] = i
	}
	last := lastLapNumber(laps)
	// Candidates are judged against the qualities as classified, not as relabelled.
	qualities := make([]string, len(laps))
	for i, l := range laps {
		qualities[i] = l.Quality
	}
	for i, l := range laps {
		if (qualities[i] != model.LapQualityClean && qualities[i] != model.LapQualityTraffic) || l.DurationMS == nil {
			continue
		}
		if j, ok := byNumber[l.LapNumber+1]; ok && qualities[j] != model.LapQualityIn && qualities[j] != model.LapQualityOut {
			// An unusable last lap is the recorder running on past the line.
			if laps[j].LapNumber != last || qualities[j] != model.LapQualityInvalid {
				continue
			}
		}
		var ref []float64
		for k, o := range laps {
			if k != i && qualities[k] == model.LapQualityClean && o.DurationMS != nil {
				ref = append(ref, float64(*o.DurationMS))
			}
		}
		if len(ref) < 2 {
			continue
		}
		median := medianOf(ref)
		if float64(*l.DurationMS) > median*(1+p.CooldownSlowFraction) {
			reason := fmt.Sprintf("cool-down or pit-in lap, %.1fs slower than median", (float64(*l.DurationMS)-median)/1000.0)
			laps[i].Quality = model.LapQualityIn
			laps[i].QualityReason = &reason
		}
	}
}

func classifyLap(
	lap model.Lap,
	samples []model.TelemetrySample,
	hasTelemetry bool,
	refDistance float64,
	fence float64,
	hasFence bool,
	p LapClassifierParams,
) (quality, code, reason string) {
	// Order matters: each rule below describes a lap that is unusable for a
	// different reason, and the earlier reasons are the more fundamental ones.

	if lap.LapNumber <= 0 {
		return model.LapQualityOut, "", "lap 0 is the out-lap"
	}
	if lap.EndedAt == nil || lap.DurationMS == nil || *lap.DurationMS <= 0 {
		return model.LapQualityIn, "", "never closed by a finish-line crossing"
	}
	if startsFromRest(samples, p) {
		return model.LapQualityOut, "", fmt.Sprintf("started below %.0f mph", p.StationaryStartMPH)
	}

	if hasTelemetry {
		if len(samples) < p.MinSamplesPerLap {
			return model.LapQualityInvalid, model.LapReasonTooFewSamples, fmt.Sprintf("only %d samples", len(samples))
		}
		if acc := percentile(accuracies(samples), 0.75); acc > p.MaxAccuracyM {
			return model.LapQualityInvalid, model.LapReasonPoorGPSAccuracy, fmt.Sprintf("p75 GPS accuracy %.0f m", acc)
		}
		if hz := float64(len(samples)) / (float64(*lap.DurationMS) / 1000.0); hz < p.MinCoverageHz {
			return model.LapQualityInvalid, model.LapReasonLowSampleRate, fmt.Sprintf("%.1f Hz coverage", hz)
		}
		if refDistance > 0 {
			if d := totalDistanceM(samples); d < refDistance*p.MinDistanceFraction {
				return model.LapQualityInvalid, model.LapReasonShortDistance, fmt.Sprintf("covered %.0f m of a %.0f m lap", d, refDistance)
			}
		}
	}

	if hasFence && float64(*lap.DurationMS) > fence {
		return model.LapQualityTraffic, "", fmt.Sprintf("%.1fs over the outlier fence",
			(float64(*lap.DurationMS)-fence)/1000.0)
	}

	return model.LapQualityClean, "", "representative flying lap"
}

// trafficFence is the upper outlier bound on lap duration, in milliseconds,
// built from laps that pass every non-spread rule. Reports false when there
// are fewer than three such laps: with two, nothing says which one is wrong.
func trafficFence(laps []model.Lap, samplesByLap map[int][]model.TelemetrySample, hasTelemetry bool, refDistance float64, p LapClassifierParams) (float64, bool) {
	var durations []float64
	for _, l := range laps {
		q, _, _ := classifyLap(l, samplesByLap[l.LapNumber], hasTelemetry, refDistance, 0, false, p)
		if q == model.LapQualityClean {
			durations = append(durations, float64(*l.DurationMS))
		}
	}
	if len(durations) < 3 {
		return 0, false
	}
	if len(durations) < p.MinLapsForOutlierRules {
		return medianOf(durations) * p.StoppedLapRatio, true
	}

	sort.Float64s(durations)
	q1 := percentileSorted(durations, 0.25)
	q3 := percentileSorted(durations, 0.75)
	fence := q3 + p.TrafficIQRMultiple*(q3-q1)
	return math.Max(fence, medianOf(durations)*(1+p.MinTrafficSlowFraction)), true
}

// referenceLapDistance is the median ground distance of the laps that pass
// every other rule, or 0 when fewer than three of them moved at all. The
// median, not the layout's length, because it needs no racing line and a short
// lap among the candidates cannot move it.
func referenceLapDistance(laps []model.Lap, samplesByLap map[int][]model.TelemetrySample, hasTelemetry bool, p LapClassifierParams) float64 {
	if !hasTelemetry {
		return 0
	}
	var distances []float64
	for _, l := range laps {
		samples := samplesByLap[l.LapNumber]
		if q, _, _ := classifyLap(l, samples, hasTelemetry, 0, 0, false, p); q != model.LapQualityClean {
			continue
		}
		if d := totalDistanceM(samples); d > 0 {
			distances = append(distances, d)
		}
	}
	if len(distances) < 3 {
		return 0
	}
	return medianOf(distances)
}

// leftoverReference is what the session's last lap is measured against when
// there are too few laps for referenceLapDistance. A recording that runs on past
// the line leaves a last lap of a few seconds, quicker than any real one. It is
// compared with the longest earlier lap, or with the layout when there is none.
// Only the last lap: between two others nothing says which is the short one.
func leftoverReference(laps []model.Lap, samplesByLap map[int][]model.TelemetrySample, last int, layoutM float64) float64 {
	longest := 0.0
	for _, l := range laps {
		if l.LapNumber > 0 && l.LapNumber != last {
			longest = math.Max(longest, totalDistanceM(samplesByLap[l.LapNumber]))
		}
	}
	if longest > 0 {
		return longest
	}
	return layoutM
}

func lastLapNumber(laps []model.Lap) int {
	last := 0
	for _, l := range laps {
		last = max(last, l.LapNumber)
	}
	return last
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

// RefineLapQualities re-judges traffic and incident now that segment times
// exist, which is the sharpening ClassifyLaps was always waiting for.
//
// On lap totals alone the classifier cannot tell being held up from driving
// badly: both produce a slow lap. Segment times can. A lap slow in one or two
// places and normal everywhere else was traffic; a lap slow everywhere was the
// driver, and excluding it would quietly delete their worst laps from their own
// consistency score. A single segment far slower than usual *with the car's
// speed collapsing inside it* was neither — that is a spin or an off, and it
// gets the label the plan reserved for it.
//
// Two rules change, both narrowly:
//
//   - incident becomes assignable at all. It was never assigned before, and
//     such laps landed as traffic — the right exclusion under the wrong name.
//   - traffic reverts to clean when too many segments are abnormal.
//
// Nothing else is revisited. out, in and invalid describe the lap's structure
// and telemetry rather than its pace, and segment times say nothing about any
// of them.
//
// Laps whose segments are missing or too few to compare keep the verdict
// ClassifyLaps gave them: an unsegmentable config must not silently reclassify
// a session it cannot see into.
func RefineLapQualities(laps []model.Lap, segments []model.LapSegment, p LapClassifierParams) []model.Lap {
	out := make([]model.Lap, len(laps))
	copy(out, laps)
	if len(segments) == 0 {
		return out
	}

	stats := segmentStats(out, segments, p)
	if len(stats) == 0 {
		return out
	}

	byLap := map[uuid.UUID][]model.LapSegment{}
	for _, s := range segments {
		byLap[s.LapID] = append(byLap[s.LapID], s)
	}

	for i := range out {
		lap := &out[i]
		if lap.Quality != model.LapQualityClean && lap.Quality != model.LapQualityTraffic {
			continue
		}
		lapSegments := byLap[lap.ID]
		if len(lapSegments) == 0 {
			continue
		}

		abnormal, incident := 0, -1
		for _, seg := range lapSegments {
			st, ok := stats[seg.SegmentIndex]
			if !ok {
				continue
			}
			deviation := (float64(seg.DurationMS) - st.medianMS) / st.sigmaMS
			if deviation < p.TrafficSegmentSigmaMultiple {
				continue
			}
			abnormal++
			if incident < 0 && deviation >= p.IncidentSigmaMultiple && collapsed(seg, st, p) {
				incident = seg.SegmentIndex
			}
		}

		switch {
		case incident >= 0:
			setQuality(lap, model.LapQualityIncident,
				fmt.Sprintf("segment %d slow with a speed collapse", incident))
		case lap.Quality == model.LapQualityTraffic && abnormal > p.MaxAbnormalSegmentsForTraffic:
			// Slow in too many places to blame anyone else. Costing the driver
			// this lap would be deleting their genuinely poor laps from their
			// own consistency score, which is the opposite of measuring it.
			setQuality(lap, model.LapQualityClean,
				fmt.Sprintf("slow across %d segments, not traffic", abnormal))
		case lap.Quality == model.LapQualityTraffic:
			setQuality(lap, model.LapQualityTraffic,
				fmt.Sprintf("slow in %d of %d segments", abnormal, len(lapSegments)))
		}
	}
	return out
}

// segmentStat is one segment's typical time and spread across the session.
type segmentStat struct {
	medianMS     float64
	sigmaMS      float64
	medianMinMPH float64
	hasSpeed     bool
}

// segmentStats builds the per-segment baseline every refinement rule compares
// against.
//
// Built from laps ClassifyLaps already called clean, so that out-laps and
// in-laps — reliably the slowest of a session — cannot inflate the baseline and
// hide a genuinely abnormal segment inside it. Sigma is a scaled median
// absolute deviation rather than a standard deviation, because the incidents
// this is meant to find are exactly the outliers a standard deviation would
// absorb into itself.
//
// Segments with no measurable spread are omitted: with every lap identical,
// any deviation is infinitely many sigma and every lap would be an incident.
func segmentStats(laps []model.Lap, segments []model.LapSegment, p LapClassifierParams) map[int]segmentStat {
	clean := map[uuid.UUID]struct{}{}
	for _, l := range laps {
		if l.Quality == model.LapQualityClean {
			clean[l.ID] = struct{}{}
		}
	}

	durations := map[int][]float64{}
	minSpeeds := map[int][]float64{}
	for _, s := range segments {
		if _, ok := clean[s.LapID]; !ok {
			continue
		}
		durations[s.SegmentIndex] = append(durations[s.SegmentIndex], float64(s.DurationMS))
		if s.MinSpeedMPH != nil {
			minSpeeds[s.SegmentIndex] = append(minSpeeds[s.SegmentIndex], *s.MinSpeedMPH)
		}
	}

	out := map[int]segmentStat{}
	for index, values := range durations {
		if len(values) < p.MinLapsPerSegmentForRefinement {
			continue
		}
		m := medianOf(values)
		deviations := make([]float64, len(values))
		for i, v := range values {
			deviations[i] = math.Abs(v - m)
		}
		sigma := 1.4826 * medianOf(deviations)
		if sigma <= 0 {
			continue
		}

		stat := segmentStat{medianMS: m, sigmaMS: sigma}
		if speeds := minSpeeds[index]; len(speeds) >= p.MinLapsPerSegmentForRefinement {
			stat.medianMinMPH = medianOf(speeds)
			stat.hasSpeed = stat.medianMinMPH > 0
		}
		out[index] = stat
	}
	return out
}

// collapsed reports whether the car's speed fell far below its usual minimum
// through this segment — the difference between queueing behind a slower car
// and having stopped driving through the corner at all.
//
// Without a speed baseline the answer is no. Calling every very slow segment an
// incident would relabel a lap spent behind a much slower car as a spin, and
// the two want different things said to the driver.
func collapsed(seg model.LapSegment, st segmentStat, p LapClassifierParams) bool {
	if !st.hasSpeed || seg.MinSpeedMPH == nil {
		return false
	}
	return *seg.MinSpeedMPH < st.medianMinMPH*p.IncidentSpeedCollapseRatio
}

func setQuality(lap *model.Lap, quality, reason string) {
	lap.Quality = quality
	lap.QualityReason = &reason
}

// GroupSamplesByLap buckets samples by lap number, preserving order.
//
// A lap's samples are normally one contiguous run, and its bucket is then a
// view of samples rather than a copy: a whole session is tens of megabytes.
// Callers must treat the buckets as read-only. A lap whose samples reappear
// after another lap's is joined into a copy.
func GroupSamplesByLap(samples []model.TelemetrySample) map[int][]model.TelemetrySample {
	out := make(map[int][]model.TelemetrySample)
	for i := 0; i < len(samples); {
		if samples[i].LapNumber == nil {
			i++
			continue
		}
		n := *samples[i].LapNumber
		j := i + 1
		for j < len(samples) && samples[j].LapNumber != nil && *samples[j].LapNumber == n {
			j++
		}
		// Capacity capped at the run, so an append copies rather than
		// overwriting the next lap's samples.
		run := samples[i:j:j]
		if prev, ok := out[n]; ok {
			out[n] = append(prev, run...)
		} else {
			out[n] = run
		}
		i = j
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
