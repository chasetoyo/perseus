package vbo

import (
	"encoding/csv"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"perseus/internal/importer/racerender"
)

// TestRealFiles checks real recordings against lap times worked out separately.
// VBO_SAMPLES is a directory holding manifest.csv, with its columns
// source_repo, file, date and lap_times_s, and the files under
// vbo/<source_repo>/. It is skipped unless the variable is set, so CI never
// depends on files outside the repo.
//
//	VBO_SAMPLES=~/Documents/perseus-vbo-samples go test ./internal/importer/vbo -run RealFiles -v
func TestRealFiles(t *testing.T) {
	root := os.Getenv("VBO_SAMPLES")
	if root == "" {
		t.Skip("VBO_SAMPLES not set")
	}
	manifest, err := os.Open(filepath.Join(root, "manifest.csv"))
	if err != nil {
		t.Fatal(err)
	}
	defer manifest.Close()
	rows, err := csv.NewReader(manifest).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	col := map[string]int{}
	for i, name := range rows[0] {
		col[name] = i
	}
	for _, row := range rows[1:] {
		name := row[col["file"]]
		src, err := os.Open(filepath.Join(root, "vbo", row[col["source_repo"]], name))
		if os.IsNotExist(err) {
			continue
		}
		t.Run(name, func(t *testing.T) {
			if err != nil {
				t.Fatal(err)
			}
			defer src.Close()
			rec, err := Parse(src, racerender.Options{FileName: name})
			if err != nil {
				t.Fatalf("Parse: %v", err)
			}
			got := lapTimes(rec)
			want := strings.Fields(row[col["lap_times_s"]])
			t.Logf("samples=%d skipped=%d laps=%d unit=%s start=%s (manifest %s) splits=%d channels=%v warnings=%v",
				len(rec.Samples), rec.SkippedRows, len(got), rec.SpeedUnit, rec.StartedAt, row[col["date"]],
				len(rec.Meta.Splits), rec.OBDColumns, rec.Warnings)
			if len(got) != len(want) {
				t.Fatalf("%d laps %v, want %d %v", len(got), got, len(want), want)
			}
			for i, w := range want {
				s, _ := strconv.ParseFloat(w, 64)
				// Read here from the samples, so a lap can be one sample off at
				// each end.
				if math.Abs(got[i]-s) > 0.21 {
					t.Errorf("lap %d = %.2f s, want %.2f", i+1, got[i], s)
				}
			}
		})
	}
}

// lapTimes is each complete lap's time, from its first sample to the next
// lap's.
func lapTimes(rec *racerender.Recording) []float64 {
	var starts []float64
	lap := 0
	for _, s := range rec.Samples {
		if s.LapNumber != lap {
			lap = s.LapNumber
			starts = append(starts, s.ElapsedS)
		}
	}
	var out []float64
	for i := 1; i < len(starts); i++ {
		out = append(out, starts[i]-starts[i-1])
	}
	return out
}
