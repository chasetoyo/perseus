package service

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"perseus/internal/model"
)

// isImported reports whether a session came from a telemetry file, whose laps
// are only numbered. The app times its own laps as it records them.
func isImported(sess *model.Session) bool {
	return sess != nil && sess.UploadID != nil && strings.HasPrefix(*sess.UploadID, importUploadPrefix)
}

// timeImportedLaps times each lap of an imported file from one crossing of the
// start line to the next.
//
// Timed from its own first sample to its last, a lap loses the time either side
// of the line that falls between two samples: a tenth of a second at 10 Hz, and
// several seconds when the GPS drops out there, which can make it the best lap.
//
// unseen holds the laps that begin or end while the car's position was lost.
// Their times are a guess. The first lap still starts at its first sample and
// the last one still ends at its last, since nothing beyond them was recorded.
func timeImportedLaps(laps []model.Lap, samples []model.TelemetrySample, startLine [4]float64, hasLine bool, p SegmentComputerParams) (timed []model.Lap, unseen map[int]bool) {
	byLap := GroupSamplesByLap(samples)
	numbers := make([]int, 0, len(byLap))
	for n := range byLap {
		numbers = append(numbers, n)
	}
	sort.Ints(numbers)

	starts, ends := map[int]time.Time{}, map[int]time.Time{}
	for i, n := range numbers {
		run := byLap[n]
		if i == 0 {
			starts[n] = run[0].RecordedAt
		}
		ends[n] = run[len(run)-1].RecordedAt
		if i+1 < len(numbers) {
			next := numbers[i+1]
			at := lapChange(run[len(run)-1], byLap[next][0], startLine, hasLine)
			ends[n], starts[next] = at, at
		}
	}

	timed = append([]model.Lap(nil), laps...)
	for i := range timed {
		l := &timed[i]
		start, ok := starts[l.LapNumber]
		if !ok {
			continue
		}
		l.StartedAt = start
		if l.EndedAt == nil {
			continue // a last lap of one sample, which has no time
		}
		if end := ends[l.LapNumber]; end.After(start) {
			ms := int(math.Round(end.Sub(start).Seconds() * 1000))
			l.EndedAt, l.DurationMS = &end, &ms
		}
	}

	unseen = map[int]bool{}
	for i, from := range positionLostSince(samples, p) {
		if from < 0 || samples[from].LapNumber == nil || samples[i].LapNumber == nil {
			continue
		}
		if a, b := *samples[from].LapNumber, *samples[i].LapNumber; a != b {
			for n := a; n <= b; n++ {
				unseen[n] = true
			}
		}
	}
	return timed, unseen
}

// lapChange is when the car crossed the start line between the last sample of
// one lap and the first of the next. When the line is unknown, or the file
// changes laps somewhere else, the new lap starts at its first sample.
func lapChange(last, first model.TelemetrySample, line [4]float64, hasLine bool) time.Time {
	a, b := model.GeoPoint{Lat: last.Lat, Lng: last.Lng}, model.GeoPoint{Lat: first.Lat, Lng: first.Lng}
	if !hasLine || !pathCrossesSegment([]model.GeoPoint{a, b}, line) {
		return first.RecordedAt
	}
	pl := newPlane(model.GeoPoint{Lat: line[0], Lng: line[1]})
	lx, ly := pl.xy(model.GeoPoint{Lat: line[2], Lng: line[3]})
	ax, ay := pl.xy(a)
	bx, by := pl.xy(b)
	before, after := math.Abs(cross(lx, ly, ax, ay)), math.Abs(cross(lx, ly, bx, by))
	gap := first.RecordedAt.Sub(last.RecordedAt)
	return last.RecordedAt.Add(time.Duration(float64(gap) * before / (before + after)))
}

// rejectUnseenLaps marks the laps whose start or finish the GPS missed. Without
// this, one timed too short would become the best lap.
func rejectUnseenLaps(laps []model.Lap, unseen map[int]bool, p SegmentComputerParams) {
	for i := range laps {
		if unseen[laps[i].LapNumber] && (laps[i].Quality == model.LapQualityClean || laps[i].Quality == model.LapQualityTraffic) {
			setQuality(&laps[i], model.LapQualityInvalid,
				fmt.Sprintf("GPS lost for over %.1f s at the start line", p.MaxPositionGapS))
			code := model.LapReasonGPSLostAtLine
			laps[i].QualityReasonCode = &code
		}
	}
}
