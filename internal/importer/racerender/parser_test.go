package racerender

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"perseus/internal/model"
)

const trackAddict = `# RaceRender Data: TrackAddict 4.8.2 on iOS 18.6.2 [iPhone17,1] (Mode: 0)
# Vehicle: 2023 Subaru
# End Point: 34.874795, -118.258741  @ -1.00 deg
# Split Point 1: 34.876899, -118.260164  @ 90.50 deg
# Split Point 2: 34.876333, -118.259203  @ -1.00 deg
"Time","UTC Time","Lap","Sector","GPS_Update","GPS_Delay","Latitude","Longitude","Altitude (m)","Altitude (ft)","Speed (MPH)","Heading","Accuracy (m)","Accel X","Accel Y","Accel Z","OBD_Update","Engine Speed (RPM) *OBD","Vehicle Speed (mph) *OBD"
0.000,1762123352.000,0,0,1,0.000,34.8744737,-118.2588434,743.1,2438,0.0,287.3,14.3,0.27,-0.09,-0.05,1,702.500,0.000
0.100,1762123352.100,0,0,0,0.000,34.8744737,-118.2588434,743.1,2438,10.0,287.3,14.3,0.27,-0.09,-0.05,0,702.500,0.000
0.200,1762123352.200,1,0,1,0.000,34.8744800,-118.2588500,743.1,2438,20.0,287.3,14.3,0.27,-0.09,-0.05,1,900.000,12.000
# Session End
`

func parse(t *testing.T, csv string, opts Options) *Recording {
	t.Helper()
	rec, err := Parse(strings.NewReader(csv), opts)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	return rec
}

func TestParsesTrackAddictFile(t *testing.T) {
	rec := parse(t, trackAddict, Options{})

	if len(rec.Samples) != 3 || rec.SkippedRows != 0 {
		t.Fatalf("samples=%d skipped=%d, want 3 and 0", len(rec.Samples), rec.SkippedRows)
	}
	if rec.Meta.Vehicle != "2023 Subaru" || !strings.HasPrefix(rec.Meta.Software, "TrackAddict 4.8.2") {
		t.Errorf("metadata = %+v", rec.Meta)
	}
	if rec.Meta.Finish == nil || rec.Meta.Finish.Lat != 34.874795 || rec.Meta.Finish.Heading != -1 {
		t.Errorf("finish = %+v, want 34.874795 with no heading", rec.Meta.Finish)
	}
	if len(rec.Meta.Splits) != 2 || rec.Meta.Splits[0].Heading != 90.5 || rec.Meta.Splits[1].Heading != -1 {
		t.Errorf("splits = %+v", rec.Meta.Splits)
	}
	if rec.TimeSource != "utc" || rec.StartedAt.Unix() != 1762123352 {
		t.Errorf("time = %s %v", rec.TimeSource, rec.StartedAt)
	}
	if got := rec.EndedAt.Sub(rec.StartedAt); got != 200*time.Millisecond {
		t.Errorf("duration = %v, want 200ms", got)
	}
	if rec.Samples[2].LapNumber != 1 || !rec.Samples[0].GPSUpdate || rec.Samples[1].GPSUpdate {
		t.Errorf("lap/gps flags wrong: %+v", rec.Samples)
	}
	if rec.SpeedUnit != "mph" || rec.Samples[2].SpeedMPH != 20 {
		t.Errorf("speed = %v %s", rec.Samples[2].SpeedMPH, rec.SpeedUnit)
	}
}

func TestOBDChannelsKeepOnlyUpdatedRows(t *testing.T) {
	rec := parse(t, trackAddict, Options{})

	if rec.Samples[1].OBD != nil {
		t.Errorf("row with OBD_Update=0 carries %v; repeats should not be stored", rec.Samples[1].OBD)
	}
	if got := rec.Samples[2].OBD["Engine Speed (RPM)"]; got != 900 {
		t.Errorf("engine rpm = %v, want 900 (keyed without the *OBD marker)", got)
	}
	if _, ok := rec.Samples[2].OBD["Vehicle Speed (mph)"]; !ok {
		t.Error("an OBD vehicle speed must stay an OBD channel, not replace GPS speed")
	}
}

func TestConvertsKilometresPerHour(t *testing.T) {
	csv := "# RaceRender Data\n" +
		`"Time","Lap","Latitude","Longitude","Speed (Km/h)"` + "\n" +
		"0.0,0,35.0,139.0,160.9344\n"
	rec := parse(t, csv, Options{})

	if rec.SpeedUnit != "km/h" {
		t.Errorf("unit = %q", rec.SpeedUnit)
	}
	if got := rec.Samples[0].SpeedMPH; got < 99.99 || got > 100.01 {
		t.Errorf("160.9344 km/h = %v mph, want 100", got)
	}
}

func TestMinimalFileNeedsOnlyTimeAndPosition(t *testing.T) {
	csv := "Time,Latitude,Longitude\n0,35.0,139.0\n1.5,35.0001,139.0001\n"
	rec := parse(t, csv, Options{Now: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)})

	if len(rec.Samples) != 2 {
		t.Fatalf("samples = %d", len(rec.Samples))
	}
	if rec.TimeSource != "upload" || !rec.EndedAt.Equal(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC).Add(0)) {
		t.Errorf("time source %q, end %v: with no UTC the session should end at upload time", rec.TimeSource, rec.EndedAt)
	}
	if len(rec.Warnings) < 2 {
		t.Errorf("warnings = %v, want one for the missing Lap column and one for dating", rec.Warnings)
	}
}

func TestStartTimeFallsBackToFileName(t *testing.T) {
	csv := "Time,Latitude,Longitude\n0,35.0,139.0\n1,35.0,139.0\n"
	rec := parse(t, csv, Options{FileName: "Log-20251102-144232 Streets of Willow.csv"})

	want := time.Date(2025, 11, 2, 14, 42, 32, 0, time.UTC)
	if rec.TimeSource != "filename" || !rec.StartedAt.Equal(want) {
		t.Errorf("start = %v (%s), want %v from the file name", rec.StartedAt, rec.TimeSource, want)
	}
}

func TestPlaceholderFileNameDateIsNotUsed(t *testing.T) {
	// Demo exports are named Log-00000000-000000; that is not 0000-00-00.
	csv := "Time,Latitude,Longitude\n0,35.0,139.0\n"
	rec := parse(t, csv, Options{FileName: "Log-00000000-000000_Demo.csv", Now: time.Unix(1_800_000_000, 0)})
	if rec.TimeSource != "upload" {
		t.Errorf("time source = %q, want upload", rec.TimeSource)
	}
}

func TestBadRowsAreSkippedNotFatal(t *testing.T) {
	csv := "Time,UTC Time,Latitude,Longitude\n" +
		"0,1762123352,35.0,139.0\n" +
		"1,1762123353,0,0\n" + // no fix
		"2,1762123354,NaN,139.0\n" +
		"3,1762123355,95.0,139.0\n" + // impossible
		"x,1762123356,35.0,139.0\n" + // no time
		"4,1762123357,35.0002,139.0002\n"
	rec := parse(t, csv, Options{})

	if len(rec.Samples) != 2 || rec.SkippedRows != 4 {
		t.Errorf("samples=%d skipped=%d, want 2 and 4", len(rec.Samples), rec.SkippedRows)
	}
}

func TestOneStaleUTCCellDoesNotMoveASample(t *testing.T) {
	csv := "Time,UTC Time,Latitude,Longitude\n" +
		"0,1762123352,35.0,139.0\n" +
		"1,0,35.0,139.0\n" +
		"2,1762123354,35.0,139.0\n"
	rec := parse(t, csv, Options{})

	if got := rec.Samples[1].RecordedAt.Unix(); got != 1762123353 {
		t.Errorf("sample with a bad UTC cell recorded at %d, want 1762123353", got)
	}
}

func TestHandlesBOMCRLFAndQuotedCommas(t *testing.T) {
	csv := "\ufeff# Vehicle: x\r\n\"Time\",\"Latitude\",\"Longitude\",\"Note, with comma\"\r\n0,35.0,139.0,\"a, \"\"b\"\"\"\r\n"
	rec := parse(t, csv, Options{})
	if len(rec.Samples) != 1 {
		t.Fatalf("samples = %d", len(rec.Samples))
	}
}

func TestRejectsFilesThatAreNotTelemetry(t *testing.T) {
	cases := map[string]string{
		"empty":         "",
		"no position":   "Time,Speed (MPH)\n0,10\n",
		"header only":   "Time,Latitude,Longitude\n",
		"all rows bad":  "Time,Latitude,Longitude\n0,0,0\n",
		"only comments": "# RaceRender Data\n# Session End\n",
	}
	for name, csv := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := Parse(strings.NewReader(csv), Options{})
			if !errors.Is(err, model.ErrBadRequest) {
				t.Errorf("err = %v, want ErrBadRequest", err)
			}
		})
	}
}

func TestRowLimit(t *testing.T) {
	csv := "Time,Latitude,Longitude\n0,35,139\n1,35,139\n2,35,139\n"
	if _, err := Parse(strings.NewReader(csv), Options{MaxRows: 2}); !errors.Is(err, model.ErrBadRequest) {
		t.Errorf("err = %v, want ErrBadRequest for a file past the row limit", err)
	}
}

func TestHashIdentifiesTheBytes(t *testing.T) {
	a := parse(t, trackAddict, Options{})
	b := parse(t, trackAddict, Options{})
	c := parse(t, trackAddict+"\n", Options{})
	if a.SHA256 != b.SHA256 || a.SHA256 == c.SHA256 || len(a.SHA256) != 64 {
		t.Errorf("hashes: %s %s %s", a.SHA256, b.SHA256, c.SHA256)
	}
}

func BenchmarkParse(b *testing.B) {
	var sb strings.Builder
	sb.WriteString(strings.SplitN(trackAddict, "\n", 8)[0] + "\n")
	sb.WriteString(`"Time","UTC Time","Lap","GPS_Update","Latitude","Longitude","Speed (MPH)","OBD_Update","Engine Speed (RPM) *OBD"` + "\n")
	for i := 0; i < 30_000; i++ {
		sb.WriteString("12.345,1762123352.000,3,1,34.8744737,-118.2588434,87.5,1,5400.000\n")
	}
	data := sb.String()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := Parse(strings.NewReader(data), Options{}); err != nil {
			b.Fatal(err)
		}
	}
}

func TestHostileHeadersAreBounded(t *testing.T) {
	t.Run("obd columns", func(t *testing.T) {
		var h strings.Builder
		h.WriteString("Time,Latitude,Longitude,OBD_Update")
		for i := 0; i < 500; i++ {
			fmt.Fprintf(&h, ",Chan%d *OBD", i)
		}
		row := "0,35,139,1" + strings.Repeat(",1", 500)
		rec := parse(t, h.String()+"\n"+row+"\n", Options{})
		if len(rec.OBDColumns) != MaxOBDColumns || len(rec.Samples[0].OBD) != MaxOBDColumns {
			t.Errorf("kept %d channels, want %d", len(rec.Samples[0].OBD), MaxOBDColumns)
		}
	})
	t.Run("split points", func(t *testing.T) {
		var b strings.Builder
		for i := 1; i <= 200; i++ {
			fmt.Fprintf(&b, "# Split Point %d: 35.0, 139.0 @ -1.00 deg\n", i)
		}
		rec := parse(t, b.String()+"Time,Latitude,Longitude\n0,35,139\n", Options{})
		if len(rec.Meta.Splits) != MaxSplits {
			t.Errorf("splits = %d, want %d", len(rec.Meta.Splits), MaxSplits)
		}
	})
	t.Run("comment lines", func(t *testing.T) {
		csv := strings.Repeat("# note\n", maxCommentLines+1) + "Time,Latitude,Longitude\n0,35,139\n"
		if _, err := Parse(strings.NewReader(csv), Options{}); !errors.Is(err, model.ErrBadRequest) {
			t.Errorf("err = %v, want ErrBadRequest", err)
		}
	})
}

func TestTooManyEngineReadingsIsRefused(t *testing.T) {
	total := MaxOBDValues
	if err := CheckOBD(&total, model.IngestSampleInput{OBD: map[string]float64{"Load": 1}}); !errors.Is(err, model.ErrBadRequest) {
		t.Errorf("err = %v, want ErrBadRequest", err)
	}
}

func TestALapPerRowIsRefused(t *testing.T) {
	var sb strings.Builder
	sb.WriteString("Time,Latitude,Longitude,Lap\n")
	for i := 0; i <= MaxLaps; i++ {
		fmt.Fprintf(&sb, "%d,39.1,-77.9,%d\n", i, i)
	}
	if _, err := Parse(strings.NewReader(sb.String()), Options{}); !errors.Is(err, model.ErrBadRequest) {
		t.Errorf("err = %v, want ErrBadRequest", err)
	}
}

func TestChannelNamesAreSafeToStore(t *testing.T) {
	const hostile = "'); DROP TABLE sessions;--"
	rec, err := Parse(strings.NewReader("Time,Latitude,Longitude,\"Lo\x00ad\xff *OBD\",\""+hostile+" *OBD\"\n1,39.1,-77.9,5,6\n"), Options{})
	if err != nil {
		t.Fatal(err)
	}
	// Text that looks like SQL is kept: it is only ever a bound value.
	if got := rec.Samples[0].OBD; got["Load"] != 5 || got[hostile] != 6 {
		t.Errorf("channels = %v", got)
	}
}
