// Package racerender reads RaceRender-format telemetry CSVs, the format
// TrackAddict, RaceBox, Harry's LapTimer and a long tail of other loggers
// export.
//
// The format is loose by design: only a time column is required, column names
// and units vary by app and by locale, and comment lines starting with # carry
// the track's timing points. The parser is therefore driven by the header row —
// columns are found by name, units are read from the name, and anything it
// does not recognise is ignored rather than refused. A file is rejected only
// when it cannot be turned into a path (no time, latitude or longitude).
//
// Rows are never trusted. One with an unparseable or impossible position is
// dropped and counted, so a single corrupt line from a logger that lost its fix
// cannot fail a 30,000-row import.
package racerender

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"

	"perseus/internal/model"
)

const (
	// DefaultMaxRows bounds memory: about 8 hours at 10 Hz, at roughly 200
	// bytes a sample once decoded.
	DefaultMaxRows = 300_000

	maxLineBytes = 1 << 20

	// MaxOBDColumns is how many engine channels are kept per sample. Real
	// loggers export a dozen or so; the model allows 256 but a map that size
	// on every row of a 300,000-row file is gigabytes.
	MaxOBDColumns = 64

	// MaxOBDValues bounds the engine readings held from one file. Each costs
	// about 50 bytes once decoded, so without this a 40 MB file of short cells
	// takes a gigabyte. It is three hours of ten channels at 18 Hz.
	MaxOBDValues = 2_000_000

	// MaxLaps bounds the laps in one file: eight hours of 15 s laps.
	MaxLaps = 2000

	// MaxSplits is how many split points are read from the header. Circuits
	// have a handful; the cap bounds work and storage for a hostile file.
	MaxSplits = 32

	// maxCommentLines bounds the header. Comment lines carry no samples, so
	// they would otherwise be free to repeat without limit.
	maxCommentLines = 1000

	kmhPerMPH = 1.609344
	mpsPerMPH = 0.44704
	ktsPerMPH = 0.868976
	mPerFoot  = 0.3048
)

// Options tune a parse.
type Options struct {
	// MaxRows caps the data rows read; zero means DefaultMaxRows.
	MaxRows int
	// FileName is mined for a start time (Log-20251102-144232 ...) when the
	// file has no usable UTC column.
	FileName string
	// Now stands in for the upload time as a last resort for the start time.
	// Zero means time.Now.
	Now time.Time
}

// Point is a timing point from the file's comment header.
type Point struct {
	Lat, Lng float64
	// Heading is the direction of travel through the point in degrees, or -1
	// when the app did not record one (TrackAddict writes "@ -1.00 deg").
	Heading float64
}

// Metadata is what the comment header says about the recording.
type Metadata struct {
	Software string
	Vehicle  string
	// Finish is the "End Point": the start/finish line of a circuit.
	Finish *Point
	// Start is a separate "Start Point", present on point-to-point recordings.
	Start  *Point
	Splits []Point
}

// Recording is a parsed file, ready to be matched to a track and uploaded.
type Recording struct {
	Meta    Metadata
	Samples []model.IngestSampleInput

	StartedAt time.Time
	EndedAt   time.Time
	// TimeSource says where StartedAt came from: "utc", "filename" or "upload".
	// Only "utc" is trustworthy; the others are best guesses and are reported
	// as warnings.
	TimeSource string

	SpeedUnit  string
	OBDColumns []string
	// SkippedRows counts data rows dropped as unusable.
	SkippedRows int
	// SHA256 identifies the file's bytes, and is what makes a re-import of the
	// same file recognisable.
	SHA256   string
	Warnings []string
}

var (
	pointRe  = regexp.MustCompile(`^#\s*(End Point|Finish Point|Start Point|Split Point\s*\d*)\s*:\s*(-?\d+(?:\.\d+)?)\s*,\s*(-?\d+(?:\.\d+)?)(?:\s*@\s*(-?\d+(?:\.\d+)?))?`)
	fileTime = regexp.MustCompile(`(\d{8})-(\d{6})`)
)

// Parse reads a RaceRender CSV from r.
func Parse(r io.Reader, opts Options) (*Recording, error) {
	maxRows := opts.MaxRows
	if maxRows <= 0 {
		maxRows = DefaultMaxRows
	}

	hash := sha256.New()
	sc := bufio.NewScanner(io.TeeReader(r, hash))
	sc.Buffer(make([]byte, 0, 64<<10), maxLineBytes)

	rec := &Recording{}
	var (
		cols      *columns
		fields    []string
		rawUTC    []float64
		elapsed   []float64
		lineNo    int
		obdValues int
		laps      = map[int]struct{}{}
		// comments counts # lines, which carry no samples and so are not
		// bounded by the row limit.
		comments int
	)

	for sc.Scan() {
		lineNo++
		line := sc.Text()
		if lineNo == 1 {
			line = strings.TrimPrefix(line, "\ufeff")
		}
		line = strings.TrimRight(line, "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		if line[0] == '#' {
			if comments++; comments > maxCommentLines {
				return nil, fmt.Errorf("more than %d comment lines: %w", maxCommentLines, model.ErrBadRequest)
			}
			rec.Meta.readComment(line)
			continue
		}

		fields = splitCSV(line, fields[:0])
		if cols == nil {
			c, err := resolveColumns(fields)
			if err != nil {
				return nil, err
			}
			cols = c
			rec.SpeedUnit = cols.speedUnitName()
			for _, o := range cols.obd {
				rec.OBDColumns = append(rec.OBDColumns, o.name)
			}
			if !cols.hasLap {
				rec.warn("the file has no Lap column, so every sample is on lap 0")
			}
			continue
		}

		if len(rec.Samples)+rec.SkippedRows >= maxRows {
			return nil, fmt.Errorf("file has more than %d data rows: %w", maxRows, model.ErrBadRequest)
		}
		s, utc, ok := cols.sample(fields)
		if !ok || s.Validate() != nil {
			rec.SkippedRows++
			continue
		}
		if err := CheckOBD(&obdValues, s); err != nil {
			return nil, err
		}
		laps[s.LapNumber] = struct{}{}
		if err := CheckLaps(len(laps)); err != nil {
			return nil, err
		}
		rec.Samples = append(rec.Samples, s)
		rawUTC = append(rawUTC, utc)
		elapsed = append(elapsed, s.ElapsedS)
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("read csv: %w: %w", err, model.ErrBadRequest)
	}
	if cols == nil {
		return nil, fmt.Errorf("no header row found: this does not look like a RaceRender CSV: %w", model.ErrBadRequest)
	}
	if len(rec.Samples) == 0 {
		return nil, fmt.Errorf("no usable rows (%d skipped): %w", rec.SkippedRows, model.ErrBadRequest)
	}
	if rec.SkippedRows > 0 {
		rec.warn(fmt.Sprintf("%d rows had no valid position or time and were skipped", rec.SkippedRows))
	}

	rec.SHA256 = hex.EncodeToString(hash.Sum(nil))
	rec.assignTimes(rawUTC, elapsed, opts)
	return rec, nil
}

// CheckOBD adds a sample's engine readings to a file's running total and refuses
// the file once it holds more than any real recording does.
func CheckOBD(total *int, s model.IngestSampleInput) error {
	if *total += len(s.OBD); *total > MaxOBDValues {
		return fmt.Errorf("file has more than %d engine readings: %w", MaxOBDValues, model.ErrBadRequest)
	}
	return nil
}

// CheckLaps refuses a lap count no real recording has. Each lap is a database
// row, so one lap per sample would be an expensive file to store.
func CheckLaps(laps int) error {
	if laps > MaxLaps {
		return fmt.Errorf("file has more than %d laps: %w", MaxLaps, model.ErrBadRequest)
	}
	return nil
}

func (r *Recording) warn(msg string) { r.Warnings = append(r.Warnings, msg) }

// assignTimes gives every sample a wall-clock RecordedAt.
//
// The file's UTC column is used once, to anchor the clock, and every sample is
// then placed at anchor + elapsed. Per-row UTC cells are not used directly: a
// logger that writes 0 or repeats a stale value on a row would otherwise put
// one sample years from the rest, and ordering by recorded_at is what the
// analysis relies on.
func (r *Recording) assignTimes(rawUTC, elapsed []float64, opts Options) {
	var base time.Time
	for i, u := range rawUTC {
		if sec, ok := epochSeconds(u); ok {
			base = fromEpoch(sec - elapsed[i])
			r.TimeSource = "utc"
			break
		}
	}

	last := elapsed[len(elapsed)-1]
	if base.IsZero() {
		if t, ok := timeFromFileName(opts.FileName); ok {
			base = t
			r.TimeSource = "filename"
			r.warn("the file has no usable UTC time, so the start time was taken from its file name")
		} else {
			now := opts.Now
			if now.IsZero() {
				now = time.Now()
			}
			base = now.Add(-time.Duration(last * float64(time.Second)))
			r.TimeSource = "upload"
			r.warn("the file has no usable UTC time, so the session was dated as if it ended at upload")
		}
	}

	for i := range r.Samples {
		r.Samples[i].RecordedAt = base.Add(time.Duration(elapsed[i] * float64(time.Second)))
	}
	r.StartedAt = r.Samples[0].RecordedAt
	r.EndedAt = r.Samples[len(r.Samples)-1].RecordedAt
	for _, s := range r.Samples {
		if s.RecordedAt.Before(r.StartedAt) {
			r.StartedAt = s.RecordedAt
		}
		if s.RecordedAt.After(r.EndedAt) {
			r.EndedAt = s.RecordedAt
		}
	}
}

// epochSeconds accepts Unix seconds or milliseconds from 2001 to 2100 and
// rejects anything else, including the 0 loggers write before they have a fix.
func epochSeconds(v float64) (float64, bool) {
	if v >= 1e12 {
		v /= 1000
	}
	if v < 1e9 || v > 4.2e9 {
		return 0, false
	}
	return v, true
}

func fromEpoch(sec float64) time.Time {
	whole := math.Floor(sec)
	return time.Unix(int64(whole), int64((sec-whole)*1e9)).UTC()
}

func timeFromFileName(name string) (time.Time, bool) {
	m := fileTime.FindStringSubmatch(name)
	if m == nil {
		return time.Time{}, false
	}
	t, err := time.Parse("20060102150405", m[1]+m[2])
	if err != nil || t.Year() < 2001 {
		return time.Time{}, false
	}
	return t, true
}

func (m *Metadata) readComment(line string) {
	if rest, ok := strings.CutPrefix(line, "# RaceRender Data:"); ok {
		m.Software = strings.TrimSpace(rest)
		return
	}
	if rest, ok := strings.CutPrefix(line, "# Vehicle:"); ok {
		m.Vehicle = strings.TrimSpace(rest)
		return
	}
	g := pointRe.FindStringSubmatch(line)
	if g == nil {
		return
	}
	lat, err1 := strconv.ParseFloat(g[2], 64)
	lng, err2 := strconv.ParseFloat(g[3], 64)
	if err1 != nil || err2 != nil || lat < -90 || lat > 90 || lng < -180 || lng > 180 {
		return
	}
	p := Point{Lat: lat, Lng: lng, Heading: -1}
	if g[4] != "" {
		if h, err := strconv.ParseFloat(g[4], 64); err == nil && h >= 0 && h <= 360 {
			p.Heading = h
		}
	}
	switch {
	case strings.HasPrefix(g[1], "Split"):
		if len(m.Splits) < MaxSplits {
			m.Splits = append(m.Splits, p)
		}
	case g[1] == "Start Point":
		m.Start = &p
	default:
		m.Finish = &p
	}
}

// splitCSV splits one line on commas, honouring double quotes. dst is reused so
// a 30,000-row file does not allocate a slice per row; fields are substrings
// of line except where an escaped quote forces a copy.
func splitCSV(line string, dst []string) []string {
	i := 0
	for {
		if i < len(line) && line[i] == '"' {
			j := i + 1
			var sb *strings.Builder
			start := j
			for j < len(line) {
				if line[j] == '"' {
					if j+1 < len(line) && line[j+1] == '"' {
						if sb == nil {
							sb = &strings.Builder{}
						}
						sb.WriteString(line[start : j+1])
						j += 2
						start = j
						continue
					}
					break
				}
				j++
			}
			field := line[start:min(j, len(line))]
			if sb != nil {
				sb.WriteString(field)
				field = sb.String()
			}
			dst = append(dst, field)
			j++ // closing quote
			for j < len(line) && line[j] != ',' {
				j++
			}
			if j >= len(line) {
				return dst
			}
			i = j + 1
			continue
		}
		j := strings.IndexByte(line[i:], ',')
		if j < 0 {
			return append(dst, strings.TrimSpace(line[i:]))
		}
		dst = append(dst, strings.TrimSpace(line[i:i+j]))
		i += j + 1
	}
}
