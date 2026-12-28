package vbo

import (
	"math"
	"strings"

	"perseus/internal/importer/racerender"
	"perseus/internal/model"
)

const (
	// gateRadiusM is how close to the start line's middle a pass must come.
	gateRadiusM = 25.0
	// minLapS drops a second pass moments after the first, from GPS noise or a
	// car stopped at the line. Real laps go down to about 16 s.
	minLapS = 5.0
	// minGateMPH ignores a car being pushed or parked beside the line.
	minGateMPH = 15.5

	metresPerDeg = 111_320.0
)

func metresBetween(aLat, aLng, bLat, bLng float64) float64 {
	return math.Hypot((aLat-bLat)*metresPerDeg,
		(aLng-bLng)*metresPerDeg*math.Cos(aLat*math.Pi/180))
}

// fixSpeedUnit converts speeds to mph that the file mislabelled as km/h but
// logged in m/s, and reports whether it did. The GPS path gives it away: the
// car covers over twice the ground its stated speed allows.
func fixSpeedUnit(samples []model.IngestSampleInput) bool {
	const stride = 10
	var moved, stated float64
	for i := 0; i+stride < len(samples); i += stride {
		a, b := samples[i], samples[i+stride]
		if dt := b.ElapsedS - a.ElapsedS; dt < 3 {
			moved += metresBetween(a.Lat, a.Lng, b.Lat, b.Lng)
			stated += a.SpeedMPH * kmhPerMPH / kmhPerMPS * dt
		}
	}
	if stated == 0 || moved/stated <= 2.3 {
		return false
	}
	for i := range samples {
		samples[i].SpeedMPH *= kmhPerMPS
	}
	return true
}

// fixHeading works the heading out from the path when the file's never changes.
func fixHeading(samples []model.IngestSampleInput) {
	for _, s := range samples {
		if s.Heading != samples[0].Heading {
			return
		}
	}
	heading := 0.0
	for i := range samples {
		if i+1 < len(samples) {
			a, b := samples[i], samples[i+1]
			// Below this the direction is GPS noise.
			if metresBetween(a.Lat, a.Lng, b.Lat, b.Lng) > 0.3 {
				east := (b.Lng - a.Lng) * math.Cos(a.Lat*math.Pi/180)
				heading = math.Mod(math.Atan2(east, b.Lat-a.Lat)*180/math.Pi+360, 360)
			}
		}
		samples[i].Heading = heading
	}
}

// cutLaps reads the timing lines and numbers each sample's lap: 0 up to the
// first pass of the start line, and one more at each pass after it.
func (f *file) cutLaps(rec *racerender.Recording) error {
	swapped, started := false, false
	for _, line := range f.timing {
		fields := strings.Fields(line)
		if len(fields) < 5 {
			continue
		}
		kind := strings.ToLower(fields[0])
		if kind != "start" && kind != "split" {
			continue
		}
		var v [4]float64
		ok := true
		for i := range v {
			n, valid := num(fields, i+1)
			v[i], ok = n, ok && valid
		}
		if !ok {
			continue
		}
		// Each end is a pair of minutes. Racelogic writes longitude first and
		// others latitude first, so the start line's order is whichever puts it
		// on the track. The splits then follow it.
		a, b := (v[0]+v[2])/120, (v[1]+v[3])/120
		if kind == "start" {
			// Only the first counts, usable or not: finding its order reads the
			// whole path, which a file of many start lines must not repeat.
			if started {
				continue
			}
			started = true
			swapped = nearest(rec.Samples, b, -a) < nearest(rec.Samples, a, -b)
		}
		p := racerender.Point{Lat: a, Lng: -b, Heading: -1}
		if swapped {
			p.Lat, p.Lng = b, -a
		}
		if math.Abs(p.Lat) > 90 || math.Abs(p.Lng) > 180 {
			continue
		}
		if kind == "start" {
			rec.Meta.Finish = &p
		} else if rec.Meta.Finish != nil && len(rec.Meta.Splits) < racerender.MaxSplits {
			rec.Meta.Splits = append(rec.Meta.Splits, p)
		}
	}
	if rec.Meta.Finish == nil {
		rec.Warnings = append(rec.Warnings, "the file has no start line, so every sample is on lap 0")
		return nil
	}

	passes := gatePasses(rec.Samples, *rec.Meta.Finish)
	if len(passes) == 0 {
		rec.Warnings = append(rec.Warnings, "the recording never crosses its start line, so every sample is on lap 0")
	}
	lap := 0
	for i := range rec.Samples {
		for lap < len(passes) && rec.Samples[i].ElapsedS >= passes[lap] {
			lap++
		}
		rec.Samples[i].LapNumber = lap
	}
	return racerender.CheckLaps(lap + 1)
}

func nearest(samples []model.IngestSampleInput, lat, lng float64) float64 {
	best := math.Inf(1)
	for i := 0; i < len(samples); i += 5 {
		best = math.Min(best, metresBetween(samples[i].Lat, samples[i].Lng, lat, lng))
	}
	return best
}

// gatePasses returns when the car passed the gate, in elapsed seconds, each
// placed between the two samples either side of it.
func gatePasses(samples []model.IngestSampleInput, gate racerender.Point) []float64 {
	type pass struct{ at, heading float64 }
	var passes []pass
	var sin, cos float64
	east := math.Cos(gate.Lat * math.Pi / 180)

	for i := 0; i < len(samples); {
		best, k := gateRadiusM, -1
		for ; i < len(samples); i++ {
			d := metresBetween(samples[i].Lat, samples[i].Lng, gate.Lat, gate.Lng)
			if d > gateRadiusM {
				break
			}
			if k < 0 || d < best {
				best, k = d, i
			}
		}
		if k < 0 {
			i++
			continue
		}
		if samples[k].SpeedMPH < minGateMPH {
			continue
		}
		p, q := samples[max(k-1, 0)], samples[min(k+1, len(samples)-1)]
		vx, vy := (q.Lng-p.Lng)*east, q.Lat-p.Lat
		length := vx*vx + vy*vy
		if length == 0 {
			continue
		}
		f := ((gate.Lng-p.Lng)*east*vx + (gate.Lat-p.Lat)*vy) / length
		f = math.Min(1, math.Max(0, f))
		heading := math.Atan2(vx, vy)
		passes = append(passes, pass{p.ElapsedS + f*(q.ElapsedS-p.ElapsedS), heading})
		w := 1 / ((best + 2) * (best + 2))
		sin, cos = sin+w*math.Sin(heading), cos+w*math.Cos(heading)
	}

	// The closest passes decide which way a lap runs, so that a parallel
	// straight driven the other way is not taken for the start line.
	travel := math.Atan2(sin, cos)
	var out []float64
	for _, p := range passes {
		if math.Cos(p.heading-travel) > 0.5 && (len(out) == 0 || p.at-out[len(out)-1] >= minLapS) {
			out = append(out, p.at)
		}
	}
	return out
}
