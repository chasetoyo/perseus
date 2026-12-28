package vbo

import (
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"perseus/internal/importer/racerender"
	"perseus/internal/model"
)

// A 200 m radius circle at 45 N, 100 W, driven clockwise from its north point.
const (
	centreLat, centreLng = 45.0, -100.0
	radiusM              = 200.0
	lapS                 = 40.0
)

func position(t float64) (lat, lng float64) {
	a := 2 * math.Pi * t / lapS
	return centreLat + radiusM*math.Cos(a)/metresPerDeg,
		centreLng + radiusM*math.Sin(a)/(metresPerDeg*math.Cos(centreLat*math.Pi/180))
}

type options struct {
	created    string
	start      time.Time
	latFirst   bool // start line written latitude first
	noGate     bool
	speed      float64
	header     []string
	columns    string // extra columns
	extra      string // their values
	repeatRows bool
}

// build writes 100 seconds from 10 s before the line: an out-lap, two complete
// laps and the start of a third.
func build(o options) string {
	if o.speed == 0 {
		o.speed = 2 * math.Pi * radiusM / lapS * 3.6
	}
	if o.start.IsZero() {
		o.start = time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	}
	var sb strings.Builder
	sb.WriteString(o.created + "\r\n\r\n")
	if o.header != nil {
		sb.WriteString("[header]\r\n" + strings.Join(o.header, "\r\n") + "\r\n\r\n")
	}
	if !o.noGate {
		lat, lng := position(0)
		a, b := -lng*60, lat*60
		if o.latFirst {
			a, b = b, a
		}
		fmt.Fprintf(&sb, "[laptiming]\r\nStart %+.6f %+.6f %+.6f %+.6f \xac Start / Finish\r\n", a, b, a, b)
		lat, lng = position(lapS / 2)
		a, b = -lng*60, lat*60
		if o.latFirst {
			a, b = b, a
		}
		fmt.Fprintf(&sb, "Split %+.6f %+.6f %+.6f %+.6f \xac One\r\n\r\n", a, b, a, b)
	}
	sb.WriteString("[column names]\r\nsats time lat long velocity heading height" + o.columns + "\r\n\r\n[data]\r\n")
	for i := 0; i < 1000; i++ {
		t := float64(i) / 10
		lat, lng := position(t - 10)
		row := fmt.Sprintf("010 %s %+.8f %+.8f %07.3f 000.00 +00100.00%s\r\n",
			o.start.Add(time.Duration(i)*100*time.Millisecond).Format("150405.000"),
			lat*60, -lng*60, o.speed, o.extra)
		sb.WriteString(row)
		if o.repeatRows {
			sb.WriteString(row)
		}
	}
	return sb.String()
}

func parse(t *testing.T, content, name string) *racerender.Recording {
	t.Helper()
	rec, err := Parse(strings.NewReader(content), racerender.Options{
		FileName: name, Now: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	return rec
}

func TestPositionsLapsAndTimes(t *testing.T) {
	for _, latFirst := range []bool{false, true} {
		rec := parse(t, build(options{created: "File created on 01/06/2026 @ 10:00:00", latFirst: latFirst}), "a.vbo")

		first := rec.Samples[0]
		wantLat, wantLng := position(-10)
		if math.Abs(first.Lat-wantLat) > 1e-6 || math.Abs(first.Lng-wantLng) > 1e-6 {
			t.Errorf("first position = %f, %f, want %f, %f", first.Lat, first.Lng, wantLat, wantLng)
		}
		if math.Abs(first.SpeedMPH-70.25) > 0.1 {
			t.Errorf("speed = %f mph", first.SpeedMPH)
		}
		gateLat, gateLng := position(0)
		if f := rec.Meta.Finish; f == nil || metresBetween(f.Lat, f.Lng, gateLat, gateLng) > 1 {
			t.Errorf("latFirst=%v: finish = %+v", latFirst, f)
		}
		splitLat, splitLng := position(lapS / 2)
		if s := rec.Meta.Splits; len(s) != 1 || metresBetween(s[0].Lat, s[0].Lng, splitLat, splitLng) > 1 {
			t.Errorf("latFirst=%v: splits = %+v", latFirst, s)
		}
		laps := lapTimes(rec)
		if len(laps) != 2 || math.Abs(laps[0]-lapS) > 0.11 || math.Abs(laps[1]-lapS) > 0.11 {
			t.Errorf("latFirst=%v: laps = %v, want two of %v s", latFirst, laps, lapS)
		}
		if want := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC); !rec.StartedAt.Equal(want) {
			t.Errorf("started %v, want %v", rec.StartedAt, want)
		}
	}
}

func TestConstantHeadingIsWorkedOutFromThePath(t *testing.T) {
	rec := parse(t, build(options{}), "a.vbo")
	// At the top of a clockwise circle the car is heading east.
	if h := rec.Samples[100].Heading; math.Abs(h-90) > 2 {
		t.Errorf("heading at the line = %f, want about 90", h)
	}
}

func TestMetresPerSecondUnderAKilometresHeader(t *testing.T) {
	rec := parse(t, build(options{speed: 2 * math.Pi * radiusM / lapS}), "a.vbo")
	if rec.SpeedUnit != "m/s" || math.Abs(rec.Samples[0].SpeedMPH-70.25) > 0.1 {
		t.Errorf("unit %s, speed %f mph", rec.SpeedUnit, rec.Samples[0].SpeedMPH)
	}
}

func TestRepeatedRowsAreDroppedQuietly(t *testing.T) {
	rec := parse(t, build(options{repeatRows: true}), "a.vbo")
	if len(rec.Samples) != 1000 || rec.SkippedRows != 0 {
		t.Errorf("%d samples, %d skipped", len(rec.Samples), rec.SkippedRows)
	}
}

func TestEngineChannelsTakeTheirLongNames(t *testing.T) {
	rec := parse(t, build(options{
		header:  []string{"satellites", "time", "latitude", "longitude", "velocity kmh", "heading", "height", "engine speed", "trip distance"},
		columns: " engine trip", extra: " 6500 12",
	}), "a.vbo")
	if len(rec.OBDColumns) != 1 || rec.Samples[0].OBD["engine speed"] != 6500 || !rec.Samples[0].OBDUpdate {
		t.Errorf("columns %v, first %v", rec.OBDColumns, rec.Samples[0].OBD)
	}
}

func TestDates(t *testing.T) {
	at := func(d, h int) time.Time { return time.Date(2026, 6, d, h, 0, 0, 0, time.UTC) }
	cases := []struct {
		name, created, file string
		clock, want         time.Time
	}{
		{"UTC already tomorrow", "File created on 01/06/2026 @ 17:00:00", "a.vbo", at(1, 0), at(2, 0)},
		{"UTC still yesterday", "File created on 02/06/2026 @ 08:00:00", "a.vbo", at(1, 22), at(1, 22)},
		{"rows in local time", "File created at 2026-06-01 10:00:00 -0600", "a.vbo", at(1, 10), at(1, 16)},
		{"name beats an export date", "File created at 2026-09-22 21:59:21 -0600", "recording-2026-06-01-10-00-00.vbo", at(1, 10), at(1, 16)},
	}
	for _, c := range cases {
		rec := parse(t, build(options{created: c.created, start: c.clock}), c.file)
		if !rec.StartedAt.Equal(c.want) {
			t.Errorf("%s: started %v, want %v", c.name, rec.StartedAt, c.want)
		}
	}

	rec := parse(t, build(options{}), "a.vbo")
	if rec.TimeSource != "upload" || len(rec.Warnings) == 0 {
		t.Errorf("undated file: source %s, warnings %v", rec.TimeSource, rec.Warnings)
	}
}

func TestARunPastMidnightStaysInOrder(t *testing.T) {
	rec := parse(t, build(options{
		created: "File created on 01/06/2026 @ 23:59:00",
		start:   time.Date(2026, 6, 1, 23, 59, 0, 0, time.UTC),
	}), "a.vbo")
	if d := rec.EndedAt.Sub(rec.StartedAt); len(rec.Samples) != 1000 || d < 99*time.Second || d > 101*time.Second {
		t.Errorf("%d samples over %v", len(rec.Samples), d)
	}
}

func TestNoStartLineStillReads(t *testing.T) {
	rec := parse(t, build(options{noGate: true, created: "File created on 01/06/2026"}), "a.vbo")
	if rec.Samples[999].LapNumber != 0 || len(rec.Warnings) != 1 {
		t.Errorf("last lap %d, warnings %v", rec.Samples[999].LapNumber, rec.Warnings)
	}
}

func TestUnreadableFilesAreBadRequests(t *testing.T) {
	for _, content := range []string{
		"", "File created on 01/06/2026\n",
		"[column names]\nsats time\n[data]\n1 2\n",
		"[column names]\ntime lat long velocity\n[data]\nx y z w\n",
	} {
		if _, err := Parse(strings.NewReader(content), racerender.Options{}); !errors.Is(err, model.ErrBadRequest) {
			t.Errorf("%q: err = %v, want ErrBadRequest", content, err)
		}
	}
}

func TestRowLimit(t *testing.T) {
	_, err := Parse(strings.NewReader(build(options{})), racerender.Options{MaxRows: 10})
	if !errors.Is(err, model.ErrBadRequest) {
		t.Errorf("err = %v, want ErrBadRequest", err)
	}
}

func TestSniff(t *testing.T) {
	for head, want := range map[string]bool{
		"File created on 01/06/2026 @ 10:00": true,
		"\xef\xbb\xbf\r\n[HEADER]\r\n":       true,
		"# RaceRender Data: TrackAddict":     false,
		`"Time","Latitude"`:                  false,
		"":                                   false,
	} {
		if got := Sniff([]byte(head)); got != want {
			t.Errorf("Sniff(%q) = %v", head, got)
		}
	}
}
