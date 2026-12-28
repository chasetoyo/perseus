// Package vbo reads Racelogic VBO files, the format VBOX loggers write and
// RaceBox, Porsche Track Precision and many others can export.
//
// A VBO file is a set of [sections]: [column names] says what each field of
// [data] is, and [laptiming] holds the start line and splits. Writers stray from
// the format in ways that would silently ruin a session, so each known one is
// handled here:
//
//   - Positions are minutes of arc with longitude positive WEST.
//   - The start line's latitude and longitude come in either order.
//   - Some files hold m/s under a km/h header, or a heading that never changes.
//   - The creation date may be the export date, or a day off from UTC.
//   - Laps are not numbered, so they are cut where the path passes the start
//     line.
package vbo

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"

	"perseus/internal/importer/racerender"
	"perseus/internal/model"
)

const (
	maxLineBytes = 1 << 20

	// maxHeaderLines bounds everything that is not a data row, which the row
	// limit does not cover.
	maxHeaderLines = 5000

	// maxChannels is how many engine channels are kept per sample. VBO files
	// have no flag for a fresh reading, so each is stored on every row.
	maxChannels = 16

	kmhPerMPH = 1.609344
	kmhPerKt  = 1.852
	kmhPerMPS = 3.6

	secondsPerDay = 86_400
)

var (
	// channelRe picks the columns worth charting. The rest of a VBO row is
	// logger housekeeping: satellites, video indices, gyro rates.
	channelRe = regexp.MustCompile(`(?i)engine.?speed|\brpm\b|throttle|brak(e|ing).?(pressure|position)|steering.?(wheel.?)?angle|^(current )?gear$|(coolant|oil).?temp`)

	isoDateRe = regexp.MustCompile(`\b(20\d\d)-(\d\d)-(\d\d)`)
	dmyDateRe = regexp.MustCompile(`\b(\d\d)/(\d\d)/(\d{4})\b`)
	clockRe   = regexp.MustCompile(`\b(\d\d):(\d\d)(?::(\d\d))?`)
	offsetRe  = regexp.MustCompile(`\d ([+-])(\d\d)(\d\d)$`)
)

// Sniff reports whether a file that begins with head is a VBO file. It goes by
// content because a file shared from a cloud drive can arrive under any name.
func Sniff(head []byte) bool {
	h := bytes.ToLower(bytes.TrimLeft(head, "\xef\xbb\xbf \t\r\n"))
	return bytes.HasPrefix(h, []byte("file created")) ||
		bytes.HasPrefix(h, []byte("[header]")) ||
		bytes.HasPrefix(h, []byte("[column names]"))
}

// file is a VBO file as it is read, before the fixes that need all of it.
type file struct {
	created string
	header  []string // [header]: the channels' long names
	columns []string // [column names]: one per field of a data row
	timing  []string

	cols    *columns
	samples []model.IngestSampleInput
	skipped int

	obdValues int
	lines     int

	t0, last float64 // seconds since midnight of the first day
	day      float64
}

// Parse reads a VBO file from r into the same Recording a RaceRender CSV gives.
func Parse(r io.Reader, opts racerender.Options) (*racerender.Recording, error) {
	maxRows := opts.MaxRows
	if maxRows <= 0 {
		maxRows = racerender.DefaultMaxRows
	}

	hash := sha256.New()
	sc := bufio.NewScanner(io.TeeReader(r, hash))
	sc.Buffer(make([]byte, 0, 64<<10), maxLineBytes)

	f := &file{}
	section := ""
	for sc.Scan() {
		line := strings.TrimSpace(strings.TrimPrefix(sc.Text(), "\ufeff"))
		if line == "" {
			continue
		}
		if line[0] == '[' && line[len(line)-1] == ']' {
			section = strings.ToLower(line[1 : len(line)-1])
			if section == "data" && f.cols == nil {
				cols, err := resolveColumns(f.header, f.columns)
				if err != nil {
					return nil, err
				}
				f.cols = cols
			}
			continue
		}
		if section == "data" {
			if len(f.samples)+f.skipped >= maxRows {
				return nil, fmt.Errorf("file has more than %d data rows: %w", maxRows, model.ErrBadRequest)
			}
			if err := f.addRow(line); err != nil {
				return nil, err
			}
			continue
		}
		if f.lines++; f.lines > maxHeaderLines {
			return nil, fmt.Errorf("more than %d lines before the data: %w", maxHeaderLines, model.ErrBadRequest)
		}
		switch section {
		case "":
			if strings.HasPrefix(strings.ToLower(line), "file created") {
				f.created = line
			}
		case "header":
			f.header = append(f.header, line)
		case "column names":
			f.columns = append(f.columns, line)
		case "laptiming":
			f.timing = append(f.timing, line)
		}
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("read vbo: %w: %w", err, model.ErrBadRequest)
	}
	if f.cols == nil {
		return nil, fmt.Errorf("no [data] section found: this does not look like a VBO file: %w", model.ErrBadRequest)
	}
	if len(f.samples) == 0 {
		return nil, fmt.Errorf("no usable rows (%d skipped): %w", f.skipped, model.ErrBadRequest)
	}

	rec := &racerender.Recording{
		Meta:        racerender.Metadata{Software: "VBO"},
		Samples:     f.samples,
		SkippedRows: f.skipped,
		SpeedUnit:   f.cols.speedUnit,
		SHA256:      hex.EncodeToString(hash.Sum(nil)),
	}
	for _, ch := range f.cols.channels {
		rec.OBDColumns = append(rec.OBDColumns, ch.name)
	}
	if f.skipped > 0 {
		rec.Warnings = append(rec.Warnings,
			fmt.Sprintf("%d rows had no valid position or time and were skipped", f.skipped))
	}
	if fixSpeedUnit(rec.Samples) {
		rec.SpeedUnit = "m/s"
	}
	fixHeading(rec.Samples)
	if err := f.cutLaps(rec); err != nil {
		return nil, err
	}
	f.assignTimes(rec, opts)
	return rec, nil
}

type channel struct {
	idx  int
	name string
}

// columns maps a data row's fields. -1 means absent.
type columns struct {
	time, lat, lng, speed       int
	heading, height, ax, ay, az int
	accuracy                    int
	speedUnit                   string
	toKMH                       float64
	channels                    []channel
}

func resolveColumns(header, names []string) (*columns, error) {
	// One line of names separated by spaces, or a name to a line.
	if len(names) <= 3 {
		names = strings.Fields(strings.Join(names, " "))
	}
	c := &columns{
		time: -1, lat: -1, lng: -1, speed: -1, heading: -1, height: -1,
		ax: -1, ay: -1, az: -1, accuracy: -1, speedUnit: "km/h", toKMH: 1,
	}
	set := func(dst *int, i int) {
		if *dst < 0 {
			*dst = i
		}
	}
	for i, raw := range names {
		name := strings.TrimSpace(raw)
		switch strings.ToLower(name) {
		case "time":
			set(&c.time, i)
		case "lat", "latitude":
			set(&c.lat, i)
		case "long", "lng", "longitude":
			set(&c.lng, i)
		case "velocity":
			set(&c.speed, i)
		case "heading":
			set(&c.heading, i)
		case "height":
			set(&c.height, i)
		case "longacc", "indicated_longitudinal_acceleration":
			set(&c.ax, i)
		case "latacc", "indicated_lateral_acceleration":
			set(&c.ay, i)
		case "vertacc":
			set(&c.az, i)
		case "accuracy":
			set(&c.accuracy, i)
		default:
			// [header] spells out what [column names] abbreviates: "engine
			// speed" for "engine". It only lines up when it has as many entries.
			if len(header) == len(names) {
				name = header[i]
			}
			name = model.CleanText(name, 64)
			if len(c.channels) < maxChannels && channelRe.MatchString(name) {
				c.channels = append(c.channels, channel{idx: i, name: name})
			}
		}
	}

	var missing []string
	for _, f := range []struct {
		name string
		idx  int
	}{{"time", c.time}, {"lat", c.lat}, {"long", c.lng}, {"velocity", c.speed}} {
		if f.idx < 0 {
			missing = append(missing, f.name)
		}
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("missing required columns %s: %w", strings.Join(missing, ", "), model.ErrBadRequest)
	}

	for _, h := range header {
		unit, ok := strings.CutPrefix(strings.ToLower(h), "velocity ")
		if !ok {
			continue
		}
		switch strings.Trim(unit, "() ") {
		case "mph":
			c.speedUnit, c.toKMH = "mph", kmhPerMPH
		case "knots", "kts", "kt":
			c.speedUnit, c.toKMH = "knots", kmhPerKt
		case "m/s", "mps":
			c.speedUnit, c.toKMH = "m/s", kmhPerMPS
		}
		break
	}
	return c, nil
}

func (f *file) addRow(line string) error {
	fields := strings.Fields(line)
	c := f.cols
	clock, ok1 := num(fields, c.time)
	lat, ok2 := num(fields, c.lat)
	lng, ok3 := num(fields, c.lng)
	speed, ok4 := num(fields, c.speed)
	if !ok1 || !ok2 || !ok3 || !ok4 || clock < 0 || (lat == 0 && lng == 0) {
		f.skipped++
		return nil
	}

	t := secondsOfDay(clock) + f.day
	if len(f.samples) > 0 {
		if t < f.last-secondsPerDay/2 { // the session ran past midnight
			f.day += secondsPerDay
			t += secondsPerDay
		}
		if t <= f.last+1e-6 {
			return nil // the same fix written again, usually once per CAN frame
		}
	} else {
		f.t0 = t
	}

	s := model.IngestSampleInput{
		ElapsedS:  t - f.t0,
		GPSUpdate: true,
		Lat:       lat / 60,
		Lng:       -lng / 60,
		SpeedMPH:  speed * c.toKMH / kmhPerMPH,
	}
	s.Heading, _ = num(fields, c.heading)
	s.AltitudeM, _ = num(fields, c.height)
	s.AccuracyM, _ = num(fields, c.accuracy)
	s.AccelX, _ = num(fields, c.ax)
	s.AccelY, _ = num(fields, c.ay)
	s.AccelZ, _ = num(fields, c.az)
	for _, ch := range c.channels {
		if v, ok := num(fields, ch.idx); ok {
			if s.OBD == nil {
				s.OBD = make(map[string]float64, len(c.channels))
			}
			s.OBD[ch.name] = v
			s.OBDUpdate = true
		}
	}
	if s.Validate() != nil {
		f.skipped++
		return nil
	}
	if err := racerender.CheckOBD(&f.obdValues, s); err != nil {
		return err
	}
	f.last = t
	f.samples = append(f.samples, s)
	return nil
}

func num(fields []string, i int) (float64, bool) {
	if i < 0 || i >= len(fields) {
		return 0, false
	}
	v, err := strconv.ParseFloat(fields[i], 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, false
	}
	return v, true
}

// secondsOfDay reads the hhmmss.sss a VBO clock is written as.
func secondsOfDay(v float64) float64 {
	h, m := math.Floor(v/10_000), math.Mod(math.Floor(v/100), 100)
	return h*3600 + m*60 + math.Mod(v, 100)
}

// assignTimes places every sample on the calendar. The rows carry only a time
// of day, so the date comes from the file's name, which survives an export, or
// from its creation line.
func (f *file) assignTimes(rec *racerender.Recording, opts racerender.Options) {
	base, source := f.date(opts.FileName)
	if base.IsZero() {
		now := opts.Now
		if now.IsZero() {
			now = time.Now()
		}
		last := rec.Samples[len(rec.Samples)-1].ElapsedS
		base, source = now.Add(-seconds(last+f.t0)), "upload"
		rec.Warnings = append(rec.Warnings,
			"the file has no date, so the session was dated as if it ended at upload")
	}
	rec.TimeSource = source
	base = base.Add(seconds(f.t0))
	for i := range rec.Samples {
		rec.Samples[i].RecordedAt = base.Add(seconds(rec.Samples[i].ElapsedS))
	}
	rec.StartedAt = rec.Samples[0].RecordedAt
	rec.EndedAt = rec.Samples[len(rec.Samples)-1].RecordedAt
}

// date is the instant the file's clock reads zero, or the zero time.
func (f *file) date(fileName string) (time.Time, string) {
	// "... 21:59:21 -0600" says the rows are in that local time, not UTC.
	var offset time.Duration
	if m := offsetRe.FindStringSubmatch(f.created); m != nil {
		offset = time.Duration(atoi(m[2]))*time.Hour + time.Duration(atoi(m[3]))*time.Minute
		if m[1] == "-" {
			offset = -offset
		}
		if day, ok := isoDate(fileName); ok {
			return day.Add(-offset), "filename"
		}
		if day, ok := isoDate(f.created); ok {
			return day.Add(-offset), "utc"
		}
		return time.Time{}, ""
	}

	if day, ok := isoDate(fileName); ok {
		return day, "filename"
	}
	day, ok := isoDate(f.created)
	if m := dmyDateRe.FindStringSubmatch(f.created); !ok && m != nil {
		day, ok = validDate(m[3], m[2], m[1])
	}
	if !ok {
		return time.Time{}, ""
	}
	// The rows are in UTC and the creation line is in local time, so near
	// midnight they fall on different days. More than half a day apart means
	// the UTC date is the neighbouring one.
	if m := clockRe.FindStringSubmatch(f.created); m != nil {
		local := float64(atoi(m[1])*3600 + atoi(m[2])*60 + atoi(m[3]))
		switch ahead := f.t0 - local; {
		case ahead > secondsPerDay/2:
			day = day.AddDate(0, 0, -1)
		case ahead < -secondsPerDay/2:
			day = day.AddDate(0, 0, 1)
		}
	}
	return day, "utc"
}

func isoDate(s string) (time.Time, bool) {
	m := isoDateRe.FindStringSubmatch(s)
	if m == nil {
		return time.Time{}, false
	}
	return validDate(m[1], m[2], m[3])
}

func validDate(y, m, d string) (time.Time, bool) {
	t, err := time.Parse("2006-01-02", y+"-"+m+"-"+d)
	return t, err == nil && t.Year() > 2000 && t.Year() < 2100
}

func atoi(s string) int {
	n, _ := strconv.Atoi(s)
	return n
}

func seconds(s float64) time.Duration { return time.Duration(s * float64(time.Second)) }
