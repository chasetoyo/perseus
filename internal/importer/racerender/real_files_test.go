package racerender

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestRealFiles parses real exports named in RACERENDER_SAMPLES, a
// colon-separated list of paths, and reports what came out. It is skipped
// unless the variable is set, so CI never depends on files outside the repo.
//
//	RACERENDER_SAMPLES="/path/a.csv:/path/b.csv" go test ./internal/importer/racerender -run RealFiles -v
func TestRealFiles(t *testing.T) {
	list := os.Getenv("RACERENDER_SAMPLES")
	if list == "" {
		t.Skip("RACERENDER_SAMPLES not set")
	}
	for _, path := range strings.Split(list, ":") {
		t.Run(filepath.Base(path), func(t *testing.T) {
			f, err := os.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			rec, err := Parse(f, Options{FileName: filepath.Base(path)})
			if err != nil {
				t.Fatalf("Parse: %v", err)
			}
			laps := map[int]bool{}
			for _, s := range rec.Samples {
				laps[s.LapNumber] = true
			}
			t.Logf("samples=%d skipped=%d laps=%d unit=%s time=%s start=%s dur=%v obd=%d splits=%d finish=%+v warnings=%v",
				len(rec.Samples), rec.SkippedRows, len(laps), rec.SpeedUnit, rec.TimeSource,
				rec.StartedAt.Format("2006-01-02 15:04:05"), rec.EndedAt.Sub(rec.StartedAt),
				len(rec.OBDColumns), len(rec.Meta.Splits), rec.Meta.Finish, rec.Warnings)
		})
	}
}
