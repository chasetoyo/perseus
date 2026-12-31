package service

import (
	"encoding/json"
	"math"
	"sort"

	"github.com/google/uuid"

	"perseus/internal/model"
)

// SegmentComputerParams bounds segmentation and segment timing.
type SegmentComputerParams struct {
	// MinSegmentLengthM is the shortest a segment may be. Boundaries closer
	// together than this are merged, which handles two split lines placed
	// almost on top of each other and corner apexes detected twice in one
	// long bend. Below roughly this distance a segment time is mostly GPS
	// projection noise.
	MinSegmentLengthM float64

	// MinCornersForDerivedSegments is the fewest detected corners that can
	// support a derived segmentation. With one corner there is no midpoint to
	// place a boundary at, and the "segmentation" is just the lap.
	MinCornersForDerivedSegments int

	// MaxSegments caps how many segments a lap is divided into. A config with
	// a corner every 50 m would otherwise produce a ranking too fine to act
	// on and a matrix too large to render.
	MaxSegments int

	// MinSamplesPerLap is the fewest distance-mapped samples a lap needs
	// before its segment times are worth computing at all.
	MinSamplesPerLap int

	// LapDurationToleranceS is how far the last sample's elapsed time may sit
	// from the lap's recorded duration before that duration is distrusted as
	// the lap's end anchor. See ComputeLapSegments for why the anchor matters.
	LapDurationToleranceS float64

	// LapEndToleranceM is how far short of the final boundary a lap may fall and
	// still count as having finished, once the car has been carried on from its
	// last sample to the end of the lap's recorded time. It covers GPS error and
	// a car that sped up in between.
	LapEndToleranceM float64

	// MaxPositionGapS is the longest the car's position may go unseen before a
	// boundary passed in that time is left untimed. The crossing is placed as if
	// the car held one speed across the gap: over 2.5 s of hard braking that is
	// wrong by about 0.15 s, over 20 s by several seconds. A 1 Hz receiver that
	// misses one fix leaves 2 s.
	MaxPositionGapS float64

	// MaxCarSpeedMPS is faster than any car, so a position that moves farther
	// than this allows was wrong before the move. Receivers often report the old
	// position once more when they come back from a dropout.
	MaxCarSpeedMPS float64

	// StoppedMPH is the speed below which a repeated position means the car is
	// standing still rather than that the GPS is lost.
	StoppedMPH float64

	// MinCleanLapsForOpportunities is the fewest clean laps needed before a
	// time-loss ranking means anything. With one lap the best is the median
	// and every gap is zero; with two, the "median" is an average of the only
	// two laps driven.
	MinCleanLapsForOpportunities int
}

// DefaultSegmentComputerParams is the Phase 2 parameter set.
//
// Like every other constant in the analysis layer these are defensible
// starting points rather than measured ones, and they live here so that
// recalibration is a value change.
func DefaultSegmentComputerParams() SegmentComputerParams {
	return SegmentComputerParams{
		MinSegmentLengthM:            50.0,
		MinCornersForDerivedSegments: 2,
		MaxSegments:                  32,
		MinSamplesPerLap:             10,
		LapDurationToleranceS:        2.0,
		LapEndToleranceM:             30.0,
		MaxPositionGapS:              2.5,
		MaxCarSpeedMPS:               100.0,
		StoppedMPH:                   5.0,
		MinCleanLapsForOpportunities: 3,
	}
}

// SegmentPlan is where one lap is divided, expressed as arc lengths along the
// config's racing line.
//
// Boundaries is ascending, starts at 0 and ends at the line length, so segment
// k spans Boundaries[k] to Boundaries[k+1] and there are len(Boundaries)-1 of
// them.
type SegmentPlan struct {
	Boundaries []float64
	Source     string
	LengthM    float64
}

// Count is the number of segments the plan divides a lap into.
func (p *SegmentPlan) Count() int {
	if p == nil || len(p.Boundaries) < 2 {
		return 0
	}
	return len(p.Boundaries) - 1
}

// DeriveSegmentPlan decides where to split the lap.
//
// Authored split lines win when the config has them: they are where the track
// or the driver decided the sectors are, and a driver reading "Sector 2" wants
// the sector they know. Failing that, boundaries are placed at the midpoints
// between detected corners, which puts exactly one corner in each segment —
// the useful property, since corner entry and exit are what a segment time is
// actually measuring and splitting mid-corner would smear one mistake across
// two segments.
//
// Returns nil when the config offers neither, which is the signal to skip
// segmentation entirely rather than invent boundaries. Most of the 701 seeded
// configs are in exactly that position, and lap-level analysis still works for
// them; a fabricated segmentation would not.
func DeriveSegmentPlan(geom model.ConfigGeometry, mapper *DistanceMapper, p SegmentComputerParams) *SegmentPlan {
	if mapper == nil {
		return nil
	}
	length := mapper.LengthM()
	if length <= 0 {
		return nil
	}

	if interior := splitLineDistances(geom.SplitLines, mapper); len(interior) > 0 {
		if b := assembleBoundaries(interior, length, p); b != nil {
			return &SegmentPlan{Boundaries: b, Source: model.SegmentSourceSplitLines, LengthM: length}
		}
	}

	if interior := cornerMidpointDistances(geom.Corners, mapper, p); len(interior) > 0 {
		if b := assembleBoundaries(interior, length, p); b != nil {
			return &SegmentPlan{Boundaries: b, Source: model.SegmentSourceCorners, LengthM: length}
		}
	}

	return nil
}

// splitLineDistances projects each split line's midpoint onto the racing line.
// The midpoint stands in for the line because a split line spans the track and
// the racing line crosses it at one point; for any sane split that point is
// within a car's width of the midpoint.
func splitLineDistances(raw *json.RawMessage, mapper *DistanceMapper) []float64 {
	var out []float64
	for _, mid := range ParseSplitLineMidpoints(raw) {
		if d, ok := mapper.DistanceAt(mid); ok {
			out = append(out, d)
		}
	}
	return out
}

// cornerMidpointDistances places a boundary halfway between each pair of
// consecutive corners, so every segment contains one corner.
func cornerMidpointDistances(raw *json.RawMessage, mapper *DistanceMapper, p SegmentComputerParams) []float64 {
	var corners []float64
	for _, c := range ParseCorners(raw) {
		if d, ok := mapper.DistanceAt(c); ok {
			corners = append(corners, d)
		}
	}
	if len(corners) < p.MinCornersForDerivedSegments {
		return nil
	}
	sort.Float64s(corners)

	out := make([]float64, 0, len(corners)-1)
	for i := 1; i < len(corners); i++ {
		out = append(out, (corners[i-1]+corners[i])/2)
	}
	return out
}

// assembleBoundaries sorts, de-duplicates and caps a set of interior
// boundaries, then brackets them with the lap's start and end.
//
// Boundaries closer than MinSegmentLengthM — to each other or to the start and
// finish line — are dropped rather than merged to a mean, because the usual
// cause is one real boundary detected twice and the first of the pair is as
// good an estimate as any average of them.
func assembleBoundaries(interior []float64, length float64, p SegmentComputerParams) []float64 {
	sort.Float64s(interior)

	boundaries := []float64{0}
	for _, d := range interior {
		if d-boundaries[len(boundaries)-1] < p.MinSegmentLengthM {
			continue
		}
		if length-d < p.MinSegmentLengthM {
			continue
		}
		boundaries = append(boundaries, d)
		if len(boundaries) >= p.MaxSegments {
			break
		}
	}
	if len(boundaries) < 2 {
		return nil
	}
	return append(boundaries, length)
}

// ParseSplitLineMidpoints decodes a config's split_lines JSONB into one point
// per line.
//
// The stored shape is a flat [lat1, lng1, lat2, lng2] per line, per the track
// geo-data contract, wrapped in an array of lines. A {"lines": [...]} object
// is also accepted for symmetry with the driving line's wrapper.
func ParseSplitLineMidpoints(raw *json.RawMessage) []model.GeoPoint {
	if raw == nil || len(*raw) == 0 {
		return nil
	}

	var lines [][]float64
	if err := json.Unmarshal(*raw, &lines); err != nil {
		var wrapper struct {
			Lines [][]float64 `json:"lines"`
		}
		if err := json.Unmarshal(*raw, &wrapper); err != nil {
			return nil
		}
		lines = wrapper.Lines
	}

	out := make([]model.GeoPoint, 0, len(lines))
	for _, l := range lines {
		if len(l) < 4 {
			continue
		}
		out = append(out, model.GeoPoint{Lat: (l[0] + l[2]) / 2, Lng: (l[1] + l[3]) / 2})
	}
	return out
}

// ParseCorners decodes a config's corners JSONB.
//
// Corners are stored as a [[lat, lng], ...] point array, the same shape
// ParseDrivingLine already accepts, so the parsing is shared rather than
// duplicated.
func ParseCorners(raw *json.RawMessage) []model.GeoPoint { return ParseDrivingLine(raw) }

// ComputeSessionSegments times every lap through every segment.
//
// Laps are timed independently, so one lap with unusable telemetry costs only
// its own rows. samplesByLap must be keyed by lap number, each slice ordered by
// elapsed time — which is what GroupSamplesByLap produces.
func ComputeSessionSegments(sessionID uuid.UUID, laps []model.Lap, samplesByLap map[int][]model.TelemetrySample, plan *SegmentPlan, p SegmentComputerParams) []model.LapSegment {
	if plan.Count() == 0 {
		return nil
	}

	var out []model.LapSegment
	for _, lap := range laps {
		out = append(out, ComputeLapSegments(sessionID, lap, samplesByLap[lap.LapNumber], plan, p)...)
	}
	return out
}

// ComputeLapSegments times one lap through every segment it completed.
//
// Times come from boundary crossings interpolated between the two samples that
// straddle each boundary, not from the samples themselves. At 10 Hz a sample
// lands up to 100 ms from the boundary, and quantising every segment time to
// that grid would put more noise into the ranking than the differences the
// ranking exists to find.
//
// The lap's end is anchored to its recorded duration rather than to the last
// sample. Segment times must sum to the lap time for theoretical best to be
// comparable to the actual best lap, and the last sample falls up to one
// sample interval short of the finish line. When no trustworthy duration is
// recorded — or it disagrees with the samples by more than
// LapDurationToleranceS, which means one of the two is wrong — the last
// sample is used and the sum is short by that interval instead.
//
// Segments after the last boundary the lap reached are omitted, not
// zero-filled: a lap abandoned at half distance has no time through the
// segments it never entered. The segments either side of a boundary passed while
// the car's position was lost are omitted too, so a lap can lack a segment in
// the middle. A guessed crossing makes one of the two too short, and the
// theoretical best takes the shortest time in each segment.
func ComputeLapSegments(sessionID uuid.UUID, lap model.Lap, samples []model.TelemetrySample, plan *SegmentPlan, p SegmentComputerParams) []model.LapSegment {
	if plan.Count() == 0 {
		return nil
	}

	mapped, lost := mappedSamples(samples, p)
	if len(mapped) < p.MinSamplesPerLap {
		return nil
	}

	crossings := findCrossings(mapped, lost, plan.Boundaries)

	// The lap started at the line, a little before its first sample. A larger
	// difference means StartedAt was read from another clock.
	if sinceStart := mapped[0].RecordedAt.Sub(lap.StartedAt).Seconds(); sinceStart > 0 && sinceStart <= p.LapDurationToleranceS {
		crossings[0].elapsedS -= sinceStart
	}

	// Anchor the final boundary to the recorded lap duration.
	//
	// Both conditions matter. Reaching the end says the lap really finished,
	// so the anchor is not inventing a final segment for a lap abandoned
	// mid-track. The last sample can be well short of the line on a finished
	// lap: a phone reports once a second, and a car at 100 mph covers 45 m in
	// that. So what counts is whether the car could have covered the rest in
	// the time the lap still had to run. An abandoned lap has none left.
	// Agreement with the samples says the recorded duration describes the same
	// lap the samples do — when it does not, one of the two is wrong and the
	// samples are the ones that can be checked.
	last := len(crossings) - 1
	lastSample := mapped[len(mapped)-1]
	if lap.DurationMS != nil && *lap.DurationMS > 0 {
		endS := crossings[0].elapsedS + float64(*lap.DurationMS)/1000
		coastedM := lastSample.SpeedMPH * mphToMPS * math.Max(0, endS-lastSample.ElapsedS)
		reachedEnd := *lastSample.DistanceM+coastedM >= plan.Boundaries[last]-p.LapEndToleranceM
		timeAgrees := math.Abs(endS-lastSample.ElapsedS) <= p.LapDurationToleranceS
		if reachedEnd && timeAgrees {
			crossings[last] = crossing{elapsedS: endS, speedMPH: lastSample.SpeedMPH, ok: true}
		}
	}

	lapStartS := crossings[0].elapsedS
	out := make([]model.LapSegment, 0, plan.Count())
	for k := 0; k < plan.Count(); k++ {
		entry, exit := crossings[k], crossings[k+1]
		if !entry.ok || !exit.ok {
			continue
		}
		durationMS := int(math.Round((exit.elapsedS - entry.elapsedS) * 1000))
		if durationMS <= 0 {
			break
		}

		seg := model.LapSegment{
			ID:            uuid.New(),
			LapID:         lap.ID,
			SessionID:     sessionID,
			SegmentIndex:  k,
			EntryOffsetMS: int(math.Round((entry.elapsedS - lapStartS) * 1000)),
			DurationMS:    durationMS,
			LapNumber:     lap.LapNumber,
		}
		entrySpeed, exitSpeed := entry.speedMPH, exit.speedMPH
		seg.EntrySpeedMPH, seg.ExitSpeedMPH = &entrySpeed, &exitSpeed
		applyInteriorMetrics(&seg, mapped, plan.Boundaries[k], plan.Boundaries[k+1])

		out = append(out, seg)
	}
	return out
}

// mappedSamples keeps the samples placed on the racing line and reports, for
// each, whether the car's position was lost on the way to it from the one before.
// The gap is measured over every sample, so a car that is off the line but still
// tracked is not mistaken for a dropout.
func mappedSamples(samples []model.TelemetrySample, p SegmentComputerParams) (mapped []model.TelemetrySample, lost []bool) {
	mapped = make([]model.TelemetrySample, 0, len(samples))
	lost = make([]bool, 0, len(samples))

	since, gap := positionLostSince(samples, p), false
	for i, s := range samples {
		gap = gap || since[i] >= 0
		if s.DistanceM != nil {
			mapped, lost = append(mapped, s), append(lost, gap)
			gap = false
		}
	}
	return mapped, lost
}

// positionLostSince gives, for each sample that ends a GPS dropout, the index of
// the last sample before it that showed where the car was, and -1 for the rest.
//
// A dropout shows up as missing samples, as one position repeated while the car
// moves, or as a jump no car could make.
func positionLostSince(samples []model.TelemetrySample, p SegmentComputerParams) []int {
	since := make([]int, len(samples))
	fix := 0
	for i, s := range samples {
		since[i] = -1
		last := samples[fix]
		if s.Lat != last.Lat || s.Lng != last.Lng || s.SpeedMPH < p.StoppedMPH {
			dt := s.ElapsedS - last.ElapsedS
			moved := HaversineM(model.GeoPoint{Lat: last.Lat, Lng: last.Lng}, model.GeoPoint{Lat: s.Lat, Lng: s.Lng})
			if dt > p.MaxPositionGapS || moved > p.LapEndToleranceM+p.MaxCarSpeedMPS*dt {
				since[i] = fix
			}
			fix = i
		}
	}
	return since
}

// applyInteriorMetrics fills the behaviour columns from the samples inside a
// segment. They stay null when the segment holds none: a segment can be timed
// from its two boundary crossings while containing no sample between them.
//
// max_brake_g reads the negative longitudinal axis, which is only longitudinal
// once frame alignment has run. On an unaligned session it is a mix of braking
// and cornering and will read high; that is the same prerequisite Control and
// corner metrics carry, and the reason alignment runs first in the pipeline.
func applyInteriorMetrics(seg *model.LapSegment, samples []model.TelemetrySample, entryM, exitM float64) {
	var minSpeed, maxLatG, maxBrakeG float64
	minSpeed = math.MaxFloat64
	found := false

	for _, s := range samples {
		d := *s.DistanceM
		if d < entryM || d >= exitM {
			continue
		}
		found = true
		if s.SpeedMPH < minSpeed {
			minSpeed = s.SpeedMPH
		}
		if lat := math.Abs(s.AccelY); lat > maxLatG {
			maxLatG = lat
		}
		if brake := -s.AccelX; brake > maxBrakeG {
			maxBrakeG = brake
		}
	}
	if !found {
		return
	}

	seg.MinSpeedMPH = &minSpeed
	seg.MaxLatG = &maxLatG
	seg.MaxBrakeG = &maxBrakeG
}

// crossing is the interpolated state of the car as it passes a boundary.
type crossing struct {
	elapsedS float64
	speedMPH float64
	ok       bool
}

// findCrossings interpolates the moment the car passed each boundary.
//
// One forward walk serves every boundary because both the boundaries and, by
// the distance mapper's monotonicity guard, the sample distances are ascending.
// A boundary at or before the lap's first sample resolves to that sample rather
// than being reported as missed — a lap whose recording began a metre past the
// start line has still started. A boundary passed while the position was lost is
// reported as missed.
func findCrossings(samples []model.TelemetrySample, lost []bool, boundaries []float64) []crossing {
	out := make([]crossing, len(boundaries))

	idx := 1
	for k, b := range boundaries {
		if b <= *samples[0].DistanceM {
			out[k] = crossing{elapsedS: samples[0].ElapsedS, speedMPH: samples[0].SpeedMPH, ok: true}
			continue
		}
		for idx < len(samples) && *samples[idx].DistanceM < b {
			idx++
		}
		if idx >= len(samples) {
			// The lap never reached this boundary; nor will it reach any
			// later one, since boundaries ascend.
			break
		}
		if lost[idx] {
			continue
		}

		prev, cur := samples[idx-1], samples[idx]
		dPrev, dCur := *prev.DistanceM, *cur.DistanceM

		f := 0.0
		if span := dCur - dPrev; span > 0 {
			f = (b - dPrev) / span
		}
		out[k] = crossing{
			elapsedS: prev.ElapsedS + f*(cur.ElapsedS-prev.ElapsedS),
			speedMPH: prev.SpeedMPH + f*(cur.SpeedMPH-prev.SpeedMPH),
			ok:       true,
		}
	}
	return out
}

// RankOpportunities ranks segments by how much time the driver is leaving in
// each, largest gap first.
//
// The comparison is the driver's median against the driver's own best in the
// same segment, which is what makes the number actionable: it is time they have
// already proved they can find, not time an anonymous faster driver found. Only
// clean laps count — a segment "best" set on a lap that cut a corner, and a
// median dragged out by a lap spent behind a slower car, both describe
// something other than driving.
//
// Returns nil below MinCleanLapsForOpportunities, rather than a ranking built
// on too little to distinguish a mistake from the driver's ordinary lap.
func RankOpportunities(segments []model.LapSegment, laps []model.Lap, p SegmentComputerParams) []model.SegmentOpportunity {
	clean := cleanLapIDs(laps)
	if len(clean) < p.MinCleanLapsForOpportunities {
		return nil
	}

	byIndex := map[int][]model.LapSegment{}
	for _, s := range segments {
		if _, ok := clean[s.LapID]; ok {
			byIndex[s.SegmentIndex] = append(byIndex[s.SegmentIndex], s)
		}
	}

	out := make([]model.SegmentOpportunity, 0, len(byIndex))
	for index, group := range byIndex {
		if len(group) < p.MinCleanLapsForOpportunities {
			continue
		}

		durations := make([]float64, 0, len(group))
		best := group[0]
		for _, s := range group {
			durations = append(durations, float64(s.DurationMS))
			if s.DurationMS < best.DurationMS {
				best = s
			}
		}
		medianMS := int(math.Round(medianOf(durations)))

		out = append(out, model.SegmentOpportunity{
			SegmentIndex:  index,
			BestMS:        best.DurationMS,
			BestLapID:     best.LapID,
			BestLapNumber: best.LapNumber,
			MedianMS:      medianMS,
			LossMS:        medianMS - best.DurationMS,
			LapCount:      len(group),
		})
	}

	// Descending by time available, with segment index breaking ties so the
	// ordering is stable across recomputes of the same session.
	sort.Slice(out, func(i, j int) bool {
		if out[i].LossMS != out[j].LossMS {
			return out[i].LossMS > out[j].LossMS
		}
		return out[i].SegmentIndex < out[j].SegmentIndex
	})
	return out
}

// TheoreticalBestMS sums the driver's best clean-lap time in every segment:
// the lap they demonstrably had in them today, assembled from parts they
// actually drove.
//
// Requires a best for every segment in the plan. A sum over a subset is not a
// lap time, and presenting one next to a real best lap would flatter the driver
// by exactly the segments that were missing. Returns nil rather than that.
func TheoreticalBestMS(segments []model.LapSegment, laps []model.Lap, plan *SegmentPlan, p SegmentComputerParams) *int {
	count := plan.Count()
	if count == 0 {
		return nil
	}
	clean := cleanLapIDs(laps)
	if len(clean) == 0 {
		return nil
	}

	best := make(map[int]int, count)
	for _, s := range segments {
		if _, ok := clean[s.LapID]; !ok {
			continue
		}
		if cur, seen := best[s.SegmentIndex]; !seen || s.DurationMS < cur {
			best[s.SegmentIndex] = s.DurationMS
		}
	}
	if len(best) != count {
		return nil
	}

	total := 0
	for k := 0; k < count; k++ {
		total += best[k]
	}
	return &total
}

func cleanLapIDs(laps []model.Lap) map[uuid.UUID]struct{} {
	out := make(map[uuid.UUID]struct{})
	for _, l := range laps {
		if l.IsClean() {
			out[l.ID] = struct{}{}
		}
	}
	return out
}
