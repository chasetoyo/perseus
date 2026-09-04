package service

import (
	"math"
	"sort"

	"github.com/google/uuid"

	"perseus/internal/model"
)

// CornerComputerParams bounds corner windows and the brake- and
// throttle-detection thresholds inside them.
type CornerComputerParams struct {
	// MinCornersForMetrics is the fewest detected corners worth measuring. One
	// is enough — a single hairpin on a hill climb is still the corner that
	// decides the run — but zero is not.
	MinCornersForMetrics int

	// MinSamplesPerCorner is the fewest distance-mapped samples inside a
	// corner window before its metrics are worth computing. Below this the
	// apex is wherever GPS noise happened to land.
	MinSamplesPerCorner int

	// MaxWindowHalfM caps how far either side of an apex the window extends.
	// Without it, a lone corner at the end of a long straight would own a
	// kilometre of full-throttle running and its "entry speed" would be
	// whatever the car was doing at the previous corner's exit.
	MaxWindowHalfM float64

	// BrakingThresholdG is the longitudinal deceleration that counts as
	// braking. Low enough to catch a light brush of the pedal, high enough to
	// ignore engine braking and accelerometer noise.
	BrakingThresholdG float64

	// BrakeGapSamples is how many consecutive non-braking samples may appear
	// inside a braking phase before it is treated as ended. A trail-braking
	// driver modulates the pedal, and a single sample below the threshold is
	// not the start of the braking zone.
	BrakeGapSamples int

	// AccelThresholdG is the longitudinal acceleration that counts as being on
	// the power on corner exit.
	AccelThresholdG float64

	// MaxSampleGapS bounds the gap between two samples that may be treated as
	// consecutive when accumulating time on the power.
	MaxSampleGapS float64

	// MinCleanLapsForSummaries is the fewest clean laps needed before a
	// per-corner best and median mean anything. With two, the "median" is an
	// average of the only two laps driven.
	MinCleanLapsForSummaries int
}

// DefaultCornerComputerParams is the Phase 4 parameter set.
//
// Like every other constant in the analysis layer these are defensible starting
// points rather than measured ones, and they live here so that recalibration is
// a value change.
func DefaultCornerComputerParams() CornerComputerParams {
	return CornerComputerParams{
		MinCornersForMetrics:     1,
		MinSamplesPerCorner:      3,
		MaxWindowHalfM:           250.0,
		BrakingThresholdG:        0.15,
		BrakeGapSamples:          2,
		AccelThresholdG:          0.10,
		MaxSampleGapS:            0.5,
		MinCleanLapsForSummaries: 3,
	}
}

// CornerPlan is where each corner sits along the racing line and how much of
// the lap belongs to it.
//
// Apexes, Starts and Ends are parallel and ascending. The window around each
// apex reaches halfway to its neighbours, so every metre of track belongs to at
// most one corner and a driver reading "T3 entry speed" is reading a number
// measured before T3 rather than during T2.
type CornerPlan struct {
	Apexes  []float64
	Starts  []float64
	Ends    []float64
	LengthM float64
}

// Count is how many corners the plan describes.
func (p *CornerPlan) Count() int {
	if p == nil {
		return 0
	}
	return len(p.Apexes)
}

// DeriveCornerPlan projects the config's corners onto the racing line and
// builds a window around each.
//
// Returns nil when the config has no corners or no driving line to place them
// on. That is the common case among the seeded configs and is a reason to skip
// corner metrics, not to invent them: a fabricated apex would be presented to
// the driver in exactly the same shape as a measured one.
func DeriveCornerPlan(geom model.ConfigGeometry, mapper *DistanceMapper, p CornerComputerParams) *CornerPlan {
	if mapper == nil {
		return nil
	}
	length := mapper.LengthM()
	if length <= 0 {
		return nil
	}

	var apexes []float64
	for _, c := range ParseCorners(geom.Corners) {
		if d, ok := mapper.DistanceAt(c); ok {
			apexes = append(apexes, d)
		}
	}
	if len(apexes) < p.MinCornersForMetrics {
		return nil
	}
	sort.Float64s(apexes)

	starts := make([]float64, len(apexes))
	ends := make([]float64, len(apexes))
	for i, apex := range apexes {
		// Reach halfway to each neighbour, or to the ends of the lap for the
		// first and last corner, then clamp so a corner at the end of a long
		// straight does not annex the straight.
		start, end := 0.0, length
		if i > 0 {
			start = (apexes[i-1] + apex) / 2
		}
		if i < len(apexes)-1 {
			end = (apex + apexes[i+1]) / 2
		}
		starts[i] = math.Max(start, apex-p.MaxWindowHalfM)
		ends[i] = math.Min(end, apex+p.MaxWindowHalfM)
	}

	return &CornerPlan{Apexes: apexes, Starts: starts, Ends: ends, LengthM: length}
}

// ComputeSessionCorners measures every lap through every corner.
//
// Laps are measured independently, so one lap with unusable telemetry costs
// only its own rows. samplesByLap must be keyed by lap number with each slice
// ordered by elapsed time, which is what GroupSamplesByLap produces.
func ComputeSessionCorners(sessionID uuid.UUID, laps []model.Lap, samplesByLap map[int][]model.TelemetrySample, plan *CornerPlan, p CornerComputerParams) []model.LapCorner {
	if plan.Count() == 0 {
		return nil
	}

	var out []model.LapCorner
	for _, lap := range laps {
		out = append(out, ComputeLapCorners(sessionID, lap, samplesByLap[lap.LapNumber], plan, p)...)
	}
	return out
}

// ComputeLapCorners measures one lap through every corner it drove.
//
// The apex recorded is where the driver actually reached minimum speed, not
// where the config says the corner is. The gap between the two is itself
// coaching — a driver apexing forty metres early is turning in too soon, and
// the number says so where a lap time never could.
//
// Corners the lap never entered are omitted rather than zero-filled: a lap
// abandoned at half distance has nothing to report about the second half.
func ComputeLapCorners(sessionID uuid.UUID, lap model.Lap, samples []model.TelemetrySample, plan *CornerPlan, p CornerComputerParams) []model.LapCorner {
	if plan.Count() == 0 {
		return nil
	}

	mapped := make([]model.TelemetrySample, 0, len(samples))
	for _, s := range samples {
		if s.DistanceM != nil {
			mapped = append(mapped, s)
		}
	}
	if len(mapped) == 0 {
		return nil
	}

	out := make([]model.LapCorner, 0, plan.Count())
	for k := 0; k < plan.Count(); k++ {
		window := samplesInRange(mapped, plan.Starts[k], plan.Ends[k])
		if len(window) < p.MinSamplesPerCorner {
			continue
		}
		out = append(out, measureCorner(sessionID, lap, k, window, p))
	}
	return out
}

// samplesInRange returns the samples whose distance falls in [lo, hi). The
// distances are ascending by the mapper's monotonicity guard, so one scan
// suffices.
func samplesInRange(samples []model.TelemetrySample, lo, hi float64) []model.TelemetrySample {
	var out []model.TelemetrySample
	for _, s := range samples {
		d := *s.DistanceM
		if d < lo {
			continue
		}
		if d >= hi {
			break
		}
		out = append(out, s)
	}
	return out
}

func measureCorner(sessionID uuid.UUID, lap model.Lap, index int, window []model.TelemetrySample, p CornerComputerParams) model.LapCorner {
	apexIdx := 0
	for i, s := range window {
		if s.SpeedMPH < window[apexIdx].SpeedMPH {
			apexIdx = i
		}
	}

	apex := window[apexIdx]
	apexDistance := *apex.DistanceM
	minSpeed := apex.SpeedMPH
	entrySpeed := window[0].SpeedMPH
	exitSpeed := window[len(window)-1].SpeedMPH

	var maxLatG, maxBrakeG float64
	for _, s := range window {
		if lat := math.Abs(s.AccelY); lat > maxLatG {
			maxLatG = lat
		}
		if brake := -s.AccelX; brake > maxBrakeG {
			maxBrakeG = brake
		}
	}

	corner := model.LapCorner{
		ID:            uuid.New(),
		LapID:         lap.ID,
		SessionID:     sessionID,
		CornerIndex:   index,
		ApexDistanceM: &apexDistance,
		MinSpeedMPH:   &minSpeed,
		EntrySpeedMPH: &entrySpeed,
		ExitSpeedMPH:  &exitSpeed,
		MaxLatG:       &maxLatG,
		MaxBrakeG:     &maxBrakeG,
		LapNumber:     lap.LapNumber,
	}
	corner.BrakePointM = brakePointM(window, apexIdx, apexDistance, p)
	corner.ExitAccelTimeMS = exitAccelTimeMS(window, apexIdx, p)
	return corner
}

// brakePointM finds where sustained braking began before the apex, expressed as
// metres before it — larger means an earlier brake point, which is the
// direction a driver thinks in.
//
// The search walks backwards from the apex and tolerates BrakeGapSamples
// consecutive samples below the threshold, because a driver trail-braking
// modulates the pedal and a single light sample is not the start of the zone.
//
// Returns nil when no braking was found, which is the honest answer for a
// flat-out kink rather than a zero that would read as "braked at the apex".
//
// This reads the longitudinal axis, so it is only meaningful once frame
// alignment has run — the same prerequisite Control carries, and the reason
// alignment is the first stage of the pipeline.
func brakePointM(window []model.TelemetrySample, apexIdx int, apexDistance float64, p CornerComputerParams) *float64 {
	earliest := -1
	gap := 0
	for i := apexIdx; i >= 0; i-- {
		if -window[i].AccelX >= p.BrakingThresholdG {
			earliest = i
			gap = 0
			continue
		}
		if earliest < 0 {
			// Still looking for the first braking sample; a gap before the
			// braking zone is just the corner approach.
			continue
		}
		gap++
		if gap > p.BrakeGapSamples {
			break
		}
	}
	if earliest < 0 {
		return nil
	}

	distance := apexDistance - *window[earliest].DistanceM
	if distance < 0 {
		distance = 0
	}
	return &distance
}

// exitAccelTimeMS is time from the apex to the end of the corner spent under
// sustained positive longitudinal acceleration.
//
// A proxy for time at full throttle. The real signal is a throttle channel,
// which arrives with OBD (plan F10); until then the accelerometer is what there
// is, and the proxy is good enough to compare one lap against another at the
// same corner — which is the only comparison this number is used for.
func exitAccelTimeMS(window []model.TelemetrySample, apexIdx int, p CornerComputerParams) *int {
	total := 0.0
	for i := apexIdx + 1; i < len(window); i++ {
		dt := window[i].ElapsedS - window[i-1].ElapsedS
		if dt <= 0 || dt > p.MaxSampleGapS {
			continue
		}
		if window[i].AccelX >= p.AccelThresholdG {
			total += dt
		}
	}
	ms := int(math.Round(total * 1000))
	return &ms
}

// RankCorners summarises each corner across the session's clean laps, ordered
// by how much speed the driver is leaving in it.
//
// Apex speed rather than time, deliberately. "You are 4 mph down in T3" changes
// what the driver does on the next lap; "you are 0.2s down in T3" is a
// diagnosis with no instruction attached to it. Minimum corner speed is also
// the single most predictive input to lap time, so the ordering is not just
// legible but correct.
//
// Clean laps only, and nil below MinCleanLapsForSummaries: a "median" over two
// laps is an average of the only two laps driven.
func RankCorners(corners []model.LapCorner, laps []model.Lap, p CornerComputerParams) []model.CornerSummary {
	clean := cleanLapIDs(laps)
	if len(clean) < p.MinCleanLapsForSummaries {
		return nil
	}

	byIndex := map[int][]model.LapCorner{}
	for _, c := range corners {
		if _, ok := clean[c.LapID]; !ok {
			continue
		}
		if c.MinSpeedMPH == nil {
			continue
		}
		byIndex[c.CornerIndex] = append(byIndex[c.CornerIndex], c)
	}

	out := make([]model.CornerSummary, 0, len(byIndex))
	for index, group := range byIndex {
		if len(group) < p.MinCleanLapsForSummaries {
			continue
		}

		speeds := make([]float64, 0, len(group))
		var brakePoints []float64
		best := group[0]
		for _, c := range group {
			speeds = append(speeds, *c.MinSpeedMPH)
			if c.BrakePointM != nil {
				brakePoints = append(brakePoints, *c.BrakePointM)
			}
			if *c.MinSpeedMPH > *best.MinSpeedMPH {
				best = c
			}
		}

		summary := model.CornerSummary{
			CornerIndex:       index,
			BestMinSpeedMPH:   *best.MinSpeedMPH,
			BestLapID:         best.LapID,
			BestLapNumber:     best.LapNumber,
			MedianMinSpeedMPH: medianOf(speeds),
			LapCount:          len(group),
		}
		summary.DeficitMPH = summary.BestMinSpeedMPH - summary.MedianMinSpeedMPH
		if len(brakePoints) > 0 {
			m := medianOf(brakePoints)
			summary.MedianBrakePointM = &m
		}
		summary.BestBrakePointM = best.BrakePointM

		out = append(out, summary)
	}

	// Descending by speed available, with corner index breaking ties so the
	// ordering is stable across recomputes of the same session.
	sort.Slice(out, func(i, j int) bool {
		if out[i].DeficitMPH != out[j].DeficitMPH {
			return out[i].DeficitMPH > out[j].DeficitMPH
		}
		return out[i].CornerIndex < out[j].CornerIndex
	})
	return out
}
