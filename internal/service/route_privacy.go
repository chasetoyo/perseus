package service

import (
	"math"

	"perseus/internal/model"
)

// A shared drive leaves out the road near where it started and ended, which is
// usually someone's home or work.
//
// The area hidden is not centred on the spot itself. If it were, its edge, or
// a few drives from one address, would point straight at the middle. It is
// centred on the nearest point of a fixed grid instead, so the same address
// nearly always hides the same area (one on the line between two grid points
// gets one of two), and the area gives away no more than the grid.
const (
	hiddenGridDeg = 0.004 // about 445 m north to south
	// hiddenRadiusM less the furthest a spot can be from its grid point, about
	// 315 m, still hides close to 500 m around it.
	hiddenRadiusM = 800
	metersPerDeg  = 111_195
)

// hiddenAreas is where a shared drive is not shown.
type hiddenAreas []model.GeoPoint

func newHiddenAreas(ends []model.GeoPoint) hiddenAreas {
	out := make(hiddenAreas, len(ends))
	for i, p := range ends {
		lat := math.Round(p.Lat/hiddenGridDeg) * hiddenGridDeg
		// As wide in meters as it is tall, wherever it is.
		step := hiddenGridDeg / math.Max(math.Cos(lat*math.Pi/180), 0.01)
		out[i] = model.GeoPoint{Lat: lat, Lng: math.Round(p.Lng/step) * step}
	}
	return out
}

// hides reports whether a position must be left out. One with no fix is: it
// has nowhere to be drawn.
func (h hiddenAreas) hides(lat, lng float64) bool {
	if lat == 0 && lng == 0 {
		return true
	}
	for _, p := range h {
		dy := (lat - p.Lat) * metersPerDeg
		// The short way round at the 180th meridian.
		dx := math.Remainder(lng-p.Lng, 360) * metersPerDeg * math.Cos(p.Lat*math.Pi/180)
		if math.Hypot(dx, dy) < hiddenRadiusM {
			return true
		}
	}
	return false
}

// The results these take can be the cache's own, which the driver reads too,
// so each returns a copy.

func (h hiddenAreas) trace(t *model.TraceResponse) *model.TraceResponse {
	out := *t
	out.Points = make([]model.TracePoint, 0, len(t.Points))
	for _, p := range t.Points {
		if !h.hides(p.Lat, p.Lng) {
			out.Points = append(out.Points, p)
		}
	}
	return &out
}

func (h hiddenAreas) multiTrace(t *model.MultiTraceResponse) *model.MultiTraceResponse {
	out := *t
	out.Points = make([]model.MultiTracePoint, 0, len(t.Points))
	for _, p := range t.Points {
		if !h.hides(p.Lat, p.Lng) {
			out.Points = append(out.Points, p)
		}
	}
	return &out
}

func (h hiddenAreas) columns(c *model.SampleColumnsResponse) *model.SampleColumnsResponse {
	var keep []int
	for i := range c.ElapsedS {
		if !h.hides(c.Lat[i], c.Lng[i]) {
			keep = append(keep, i)
		}
	}
	out := &model.SampleColumnsResponse{
		SessionID: c.SessionID,
		ElapsedS:  pick(c.ElapsedS, keep),
		LapNumber: pick(c.LapNumber, keep),
		GPSUpdate: pick(c.GPSUpdate, keep),
		AccuracyM: pick(c.AccuracyM, keep),
		Lat:       pick(c.Lat, keep),
		Lng:       pick(c.Lng, keep),
		AltitudeM: pick(c.AltitudeM, keep),
		SpeedMPH:  pick(c.SpeedMPH, keep),
		Heading:   pick(c.Heading, keep),
		AccelX:    pick(c.AccelX, keep),
		AccelY:    pick(c.AccelY, keep),
		AccelZ:    pick(c.AccelZ, keep),
		OBD:       make(map[string][]*float64, len(c.OBD)),
	}
	for channel, values := range c.OBD {
		out.OBD[channel] = pick(values, keep)
	}
	return out
}

func pick[T any](values []T, keep []int) []T {
	out := make([]T, len(keep))
	for i, k := range keep {
		out[i] = values[k]
	}
	return out
}
