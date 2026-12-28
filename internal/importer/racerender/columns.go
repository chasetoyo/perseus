package racerender

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"

	"perseus/internal/model"
)

var obdMarker = regexp.MustCompile(`(?i)\*obd`)

type obdColumn struct {
	idx  int
	name string
}

// columns maps a file's header row to sample fields. -1 means absent.
type columns struct {
	time, utc, lap                       int
	gpsUpdate, gpsDelay, accuracy        int
	lat, lng, altM, altFt                int
	speed                                int
	speedDiv                             float64 // converts the column's unit to mph
	speedUnit                            string
	heading, accX, accY, accZ, obdUpdate int
	obd                                  []obdColumn
	hasLap                               bool
}

func (c *columns) speedUnitName() string {
	if c.speed < 0 {
		return ""
	}
	return c.speedUnit
}

// resolveColumns finds each field by name. Names are compared lower-cased with
// the "*OBD" marker and surrounding whitespace removed, so "Latitude",
// "latitude" and " Latitude *OBD"-style variants all land in the same place.
func resolveColumns(header []string) (*columns, error) {
	c := &columns{
		time: -1, utc: -1, lap: -1, gpsUpdate: -1, gpsDelay: -1, accuracy: -1,
		lat: -1, lng: -1, altM: -1, altFt: -1, speed: -1, speedDiv: 1,
		heading: -1, accX: -1, accY: -1, accZ: -1, obdUpdate: -1,
	}

	for i, raw := range header {
		name := strings.TrimSpace(raw)
		isOBD := strings.Contains(strings.ToLower(name), "*obd")
		key := normalize(name)

		if isOBD {
			// Extra channels are dropped, not refused: they are decoration, and
			// a file with hundreds of them would otherwise build a map that
			// large for every row.
			if len(c.obd) >= MaxOBDColumns {
				continue
			}
			if label := obdLabel(name); label != "" {
				c.obd = append(c.obd, obdColumn{idx: i, name: label})
			}
			continue
		}

		switch {
		case key == "time" || key == "time (s)" || key == "elapsed time" || key == "elapsed" || key == "timestamp (s)":
			set(&c.time, i)
		case key == "utc time" || key == "utc" || key == "utc (s)" || key == "unix time":
			set(&c.utc, i)
		case key == "lap" || key == "lap number" || key == "lap #":
			set(&c.lap, i)
		case key == "gps_update" || key == "gps update":
			set(&c.gpsUpdate, i)
		case key == "gps_delay" || key == "gps delay":
			set(&c.gpsDelay, i)
		case strings.HasPrefix(key, "accuracy"):
			set(&c.accuracy, i)
		case key == "latitude" || key == "lat":
			set(&c.lat, i)
		case key == "longitude" || key == "lng" || key == "lon" || key == "long":
			set(&c.lng, i)
		case key == "altitude (m)" || key == "altitude":
			set(&c.altM, i)
		case key == "altitude (ft)":
			set(&c.altFt, i)
		case strings.HasPrefix(key, "speed"):
			if div, unit, ok := speedUnit(key); ok && c.speed < 0 {
				c.speed, c.speedDiv, c.speedUnit = i, div, unit
			}
		case key == "heading" || key == "course" || key == "bearing":
			set(&c.heading, i)
		case key == "accel x" || key == "x" || key == "x (g)" || key == "accel x (g)" || key == "accelx":
			set(&c.accX, i)
		case key == "accel y" || key == "y" || key == "y (g)" || key == "accel y (g)" || key == "accely":
			set(&c.accY, i)
		case key == "accel z" || key == "z" || key == "z (g)" || key == "accel z (g)" || key == "accelz":
			set(&c.accZ, i)
		case key == "obd_update" || key == "obd update":
			set(&c.obdUpdate, i)
		}
	}

	var missing []string
	if c.time < 0 {
		missing = append(missing, "Time")
	}
	if c.lat < 0 {
		missing = append(missing, "Latitude")
	}
	if c.lng < 0 {
		missing = append(missing, "Longitude")
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("missing required columns %s: %w", strings.Join(missing, ", "), model.ErrBadRequest)
	}
	if c.speed < 0 {
		c.speedUnit = ""
	}
	c.hasLap = c.lap >= 0
	return c, nil
}

func set(dst *int, i int) {
	if *dst < 0 {
		*dst = i
	}
}

func normalize(s string) string {
	return strings.Join(strings.Fields(strings.ToLower(s)), " ")
}

// speedUnit reads the unit out of a name such as "speed (km/h)". A speed column
// with no unit is taken as mph, which is what RaceRender's own format defines.
func speedUnit(key string) (div float64, unit string, ok bool) {
	open := strings.IndexByte(key, '(')
	if open < 0 {
		return 1, "mph", true
	}
	u := strings.Trim(key[open:], "() ")
	switch u {
	case "mph", "mi/h":
		return 1, "mph", true
	case "km/h", "kmh", "kph", "kmph":
		return kmhPerMPH, "km/h", true
	case "m/s", "mps":
		return mpsPerMPH, "m/s", true
	case "kts", "kt", "knots", "kn":
		return ktsPerMPH, "knots", true
	}
	return 0, "", false
}

// obdLabel turns "Engine Speed (RPM) *OBD" into "Engine Speed (RPM)". The units
// stay in the label because the app labels graphs with the key as given.
func obdLabel(name string) string {
	// Not an index into ToLower's result: lower-casing can change the length of
	// the bytes before it, which cuts in the wrong place or past the end.
	at := obdMarker.FindStringIndex(name)
	if at == nil {
		return ""
	}
	return model.CleanText(name[:at[0]], 64)
}

// sample decodes one row. ok is false when the row has no usable time or
// position. utc is the raw UTC cell, or 0.
func (c *columns) sample(f []string) (s model.IngestSampleInput, utc float64, ok bool) {
	elapsed, ok := parseSeconds(at(f, c.time))
	if !ok || elapsed < 0 {
		return s, 0, false
	}
	lat, ok1 := parseNum(at(f, c.lat))
	lng, ok2 := parseNum(at(f, c.lng))
	if !ok1 || !ok2 || (lat == 0 && lng == 0) || math.Abs(lat) > 90 || math.Abs(lng) > 180 {
		return s, 0, false
	}

	s.ElapsedS = elapsed
	s.Lat, s.Lng = lat, lng
	if v, ok := parseNum(at(f, c.lap)); ok && v >= 0 {
		s.LapNumber = int(v)
	}
	if c.gpsUpdate >= 0 {
		s.GPSUpdate = at(f, c.gpsUpdate) == "1"
	} else {
		s.GPSUpdate = true
	}
	s.GPSDelayS, _ = parseNum(at(f, c.gpsDelay))
	s.AccuracyM, _ = parseNum(at(f, c.accuracy))
	switch {
	case c.altM >= 0:
		s.AltitudeM, _ = parseNum(at(f, c.altM))
	case c.altFt >= 0:
		ft, _ := parseNum(at(f, c.altFt))
		s.AltitudeM = ft * mPerFoot
	}
	if c.speed >= 0 {
		v, _ := parseNum(at(f, c.speed))
		s.SpeedMPH = v / c.speedDiv
	}
	s.Heading, _ = parseNum(at(f, c.heading))
	s.AccelX, _ = parseNum(at(f, c.accX))
	s.AccelY, _ = parseNum(at(f, c.accY))
	s.AccelZ, _ = parseNum(at(f, c.accZ))
	s.OBDUpdate = c.obdUpdate >= 0 && at(f, c.obdUpdate) == "1"

	// Engine channels are stored only on the rows where the logger says they
	// changed (OBD_Update), as the live recorder does. The rows between repeat
	// the last value, and keeping them would multiply the stored size of a
	// session roughly ninefold for no information.
	if len(c.obd) > 0 && (c.obdUpdate < 0 || s.OBDUpdate) {
		for _, o := range c.obd {
			if v, ok := parseNum(at(f, o.idx)); ok {
				if s.OBD == nil {
					s.OBD = make(map[string]float64, len(c.obd))
				}
				s.OBD[o.name] = v
			}
		}
	}
	utc, _ = parseNum(at(f, c.utc))
	return s, utc, true
}

func at(f []string, i int) string {
	if i < 0 || i >= len(f) {
		return ""
	}
	return f[i]
}

// parseNum parses a finite float. Empty, NaN and infinite cells report !ok so
// a hostile "NaN" cannot reach a range check that NaN would slip through.
func parseNum(s string) (float64, bool) {
	if s == "" {
		return 0, false
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, false
	}
	return v, true
}

// parseSeconds accepts plain seconds or [hh:]mm:ss(.fff).
func parseSeconds(s string) (float64, bool) {
	if v, ok := parseNum(s); ok {
		return v, true
	}
	if !strings.Contains(s, ":") {
		return 0, false
	}
	total := 0.0
	for _, part := range strings.Split(s, ":") {
		v, ok := parseNum(part)
		if !ok {
			return 0, false
		}
		total = total*60 + v
	}
	return total, true
}
