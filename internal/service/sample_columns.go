package service

import (
	"context"
	"math"

	"github.com/google/uuid"

	"perseus/internal/model"
)

// defaultColumnsHz is a GPS logger's usual fix rate; faster rows are mostly
// the accelerometer repeating one fix.
const defaultColumnsHz = 10

// GetSampleColumns is not put in the result cache: a phone asks for it once
// per session and keeps the answer, and each one is a few megabytes.
func (s *analysisService) GetSampleColumns(ctx context.Context, sessionID uuid.UUID, hz int) (*model.SampleColumnsResponse, error) {
	sess, err := s.session(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	samples, _, err := s.alignedSamples(ctx, sess, nil, true)
	if err != nil {
		return nil, err
	}
	if hz <= 0 {
		hz = defaultColumnsHz
	}
	return sampleColumns(sessionID, samples, hz), nil
}

func sampleColumns(sessionID uuid.UUID, samples []model.TelemetrySample, hz int) *model.SampleColumnsResponse {
	readings := obdReadings(samples)
	groups := sampleGroups(samples, hz)
	n := len(groups)
	out := &model.SampleColumnsResponse{
		SessionID: sessionID,
		ElapsedS:  make([]float64, n),
		LapNumber: make([]*int, n),
		GPSUpdate: make([]bool, n),
		AccuracyM: make([]float64, n),
		Lat:       make([]float64, n),
		Lng:       make([]float64, n),
		AltitudeM: make([]float64, n),
		SpeedMPH:  make([]float64, n),
		Heading:   make([]float64, n),
		AccelX:    make([]float64, n),
		AccelY:    make([]float64, n),
		AccelZ:    make([]float64, n),
		OBD:       map[string][]*float64{},
	}
	for g, group := range groups {
		// The row a GPS fix arrived on has the position that belongs to its
		// time; the rows after it repeat that position.
		keep := group[0]
		for i := group[0]; i < group[1]; i++ {
			if samples[i].GPSUpdate {
				keep = i
				break
			}
		}
		s := &samples[keep]
		out.ElapsedS[g] = roundTo(s.ElapsedS, 3)
		out.LapNumber[g] = s.LapNumber
		out.GPSUpdate[g] = s.GPSUpdate
		out.AccuracyM[g] = roundTo(s.AccuracyM, 1)
		out.Lat[g] = roundTo(s.Lat, 7)
		out.Lng[g] = roundTo(s.Lng, 7)
		out.AltitudeM[g] = roundTo(s.AltitudeM, 1)
		out.SpeedMPH[g] = roundTo(s.SpeedMPH, 2)
		out.Heading[g] = roundTo(s.Heading, 1)
		out.AccelX[g] = roundTo(s.AccelX, 3)
		out.AccelY[g] = roundTo(s.AccelY, 3)
		out.AccelZ[g] = roundTo(s.AccelZ, 3)

		// Engine readings are sparse, so one on a dropped row moves to the row
		// that was kept rather than being lost.
		for i := group[0]; i < group[1]; i++ {
			for channel, value := range readings[i] {
				column, ok := out.OBD[channel]
				if !ok {
					column = make([]*float64, n)
					out.OBD[channel] = column
				}
				column[g] = &value
			}
		}
	}
	return out
}

// sampleGroups splits samples into [from, to) runs shorter than one period of
// hz, each of which becomes one row. A lap's first and last samples are always
// runs of their own, so thinning never moves a lap's ends.
func sampleGroups(samples []model.TelemetrySample, hz int) [][2]int {
	// Just under a full period, so jitter in a recording already at hz does
	// not merge neighbours.
	period := 0.9 / float64(hz)
	sameLap := func(a, b int) bool {
		x, y := samples[a].LapNumber, samples[b].LapNumber
		return x == y || (x != nil && y != nil && *x == *y)
	}
	edge := func(i int) bool {
		return i == 0 || i == len(samples)-1 || !sameLap(i-1, i) || !sameLap(i, i+1)
	}

	var groups [][2]int
	for from := 0; from < len(samples); {
		to := from + 1
		if !edge(from) {
			for to < len(samples) && !edge(to) && samples[to].ElapsedS-samples[from].ElapsedS < period {
				to++
			}
		}
		groups = append(groups, [2]int{from, to})
		from = to
	}
	return groups
}

func roundTo(v float64, decimals int) float64 {
	scale := math.Pow10(decimals)
	return math.Round(v*scale) / scale
}
