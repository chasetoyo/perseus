package repository

import (
	"strings"
	"testing"

	"github.com/google/uuid"

	"perseus/internal/model"
)

func TestBuildSampleInsertNumbersPlaceholdersAcrossRows(t *testing.T) {
	samples := make([]model.TelemetrySample, 3)
	for i := range samples {
		samples[i] = model.TelemetrySample{ID: uuid.New(), Lat: float64(i)}
	}

	query, args := buildSampleInsert(samples)

	if want := 3 * sampleInsertColumns; len(args) != want {
		t.Fatalf("args = %d, want %d", len(args), want)
	}
	if got := strings.Count(query, "("); got != 3+1 { // three rows plus the column list
		t.Errorf("row groups = %d", got-1)
	}
	if !strings.Contains(query, "($1,$2,") || !strings.Contains(query, "$38),($39") || !strings.Contains(query, "($20,") {
		t.Errorf("placeholders not numbered continuously across rows:\n%s", query)
	}
	// Row 2's latitude is the 9th column of its group: index 19+8.
	if args[sampleInsertColumns+8] != float64(1) {
		t.Errorf("args are not laid out row by row: %v", args[sampleInsertColumns+8])
	}
}

func TestSampleBatchStaysUnderPostgresParameterLimit(t *testing.T) {
	if sampleInsertBatch*sampleInsertColumns > 65535 {
		t.Errorf("a full batch binds %d parameters; Postgres allows 65535", sampleInsertBatch*sampleInsertColumns)
	}
}
