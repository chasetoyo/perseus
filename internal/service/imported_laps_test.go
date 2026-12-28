package service_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"perseus/internal/model"
	"perseus/internal/service"
)

const importedLapS = 60.0

// importedSession is a car lapping an oval in exactly importedLapS, recorded
// every intervalS. The file numbers the laps and times each from its own first
// sample to its last. keep drops samples, given the seconds since the first
// crossing of the start line; frozen repeats the last position instead.
func importedSession(t *testing.T, intervalS float64, keep, frozen func(s float64) bool) *fakeSummaryRepo {
	t.Helper()
	line := ovalLine(testCentre, 400, 80, 6000)
	line = append(line, line[0])
	at := func(s float64) model.GeoPoint {
		f := s / importedLapS
		f -= float64(int(f))
		return line[int(f*6000)]
	}

	upload := "racerender:test"
	repo := newFakeSummaryRepo()
	id := uuid.New()
	begin := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	repo.session = &model.Session{ID: id, UserID: uuid.New(), UploadID: &upload, SessionType: model.SessionTypeCircuit, StartedAt: begin}
	repo.drivingLine = rawJSON(t, map[string]any{"points": line})
	// Across the straight at the line's first point.
	repo.startLine = rawJSON(t, []float64{line[0].Lat - 0.0002, line[0].Lng, line[0].Lat + 0.0002, line[0].Lng})

	bounds := map[int]*model.Lap{}
	position := at(0)
	for i := 0; ; i++ {
		s := 0.03 + float64(i)*intervalS // the car is never sampled on the line
		if s > 6.5*importedLapS {
			break
		}
		if keep != nil && !keep(s) {
			continue
		}
		if frozen == nil || !frozen(s) {
			position = at(s)
		}
		n := int(s/importedLapS) + 1
		sample := sampleAtPoint(id, n, position)
		sample.ElapsedS = s
		sample.RecordedAt = begin.Add(time.Duration(s * float64(time.Second)))
		repo.samples = append(repo.samples, sample)

		l, ok := bounds[n]
		if !ok {
			l = &model.Lap{ID: uuid.New(), SessionID: id, LapNumber: n, StartedAt: sample.RecordedAt}
			bounds[n] = l
		}
		end := sample.RecordedAt
		ms := int(end.Sub(l.StartedAt).Milliseconds())
		l.EndedAt, l.DurationMS = &end, &ms
	}
	for n := 1; n <= len(bounds); n++ {
		repo.laps = append(repo.laps, *bounds[n])
	}
	return repo
}

func computeImported(t *testing.T, repo *fakeSummaryRepo) *model.SessionSummary {
	t.Helper()
	require.NoError(t, service.NewSummaryComputer(repo, repo, repo, nil, nil).Compute(context.Background(), repo.session.ID))
	return repo.summaries[repo.session.ID]
}

func TestImportedLapsAreTimedFromLineToLine(t *testing.T) {
	t.Parallel()
	for name, interval := range map[string]float64{"25 Hz": 0.04, "10 Hz": 0.13, "1 Hz": 0.97} {
		t.Run(name, func(t *testing.T) {
			repo := importedSession(t, interval, nil, nil)
			computeImported(t, repo)
			require.Len(t, repo.timedLaps, 7)
			for _, l := range repo.timedLaps[1:6] { // the first starts, and the last ends, mid-lap
				assert.InDelta(t, importedLapS*1000, *l.DurationMS, 25, "lap %d", l.LapNumber)
			}
			for i, l := range repo.timedLaps[1:] {
				assert.Equal(t, *repo.timedLaps[i].EndedAt, l.StartedAt, "lap %d starts when the one before ends", l.LapNumber)
			}
		})
	}
}

func TestImportedLapWithNoGPSAtTheStartLineIsNotClean(t *testing.T) {
	t.Parallel()
	around := func(before, after float64) func(float64) bool { // the crossing from lap 3 to lap 4
		return func(s float64) bool { return s > 3*importedLapS-before && s < 3*importedLapS+after }
	}
	missing := func(in func(float64) bool) func(float64) bool { return func(s float64) bool { return !in(s) } }

	for name, repo := range map[string]*fakeSummaryRepo{
		"samples missing":   importedSession(t, 0.1, missing(around(2, 3)), nil),
		"position repeated": importedSession(t, 0.1, nil, around(2, 3)),
	} {
		t.Run(name, func(t *testing.T) {
			summary := computeImported(t, repo)
			for _, l := range repo.classifiedLaps {
				switch l.LapNumber {
				case 3, 4:
					assert.Equal(t, model.LapQualityInvalid, l.Quality, "lap %d", l.LapNumber)
					assert.Contains(t, *l.QualityReason, "start line")
					assert.Equal(t, model.LapReasonGPSLostAtLine, *l.QualityReasonCode)
				case 1, 2, 5, 6:
					assert.Equal(t, model.LapQualityClean, l.Quality, "lap %d", l.LapNumber)
				}
			}
			assert.InDelta(t, importedLapS*1000, *summary.BestLapMS, 100)
		})
	}

	t.Run("short gap", func(t *testing.T) {
		repo := importedSession(t, 0.1, missing(around(1, 1)), nil)
		computeImported(t, repo)
		for _, l := range repo.classifiedLaps[1:6] {
			assert.Equal(t, model.LapQualityClean, l.Quality, "lap %d", l.LapNumber)
			assert.InDelta(t, importedLapS*1000, *l.DurationMS, 25, "lap %d", l.LapNumber)
		}
	})
}

// The app's own timing is better than anything the samples can give.
func TestRecordedLapsKeepTheirTimes(t *testing.T) {
	t.Parallel()
	repo := importedSession(t, 0.1, nil, nil)
	upload := "rec-1797711567839051-ac89e0"
	repo.session.UploadID = &upload
	computeImported(t, repo)
	assert.Nil(t, repo.timedLaps)
}

// A lap's first sample comes just after the line, so the first sector starts
// before it.
func TestFirstSectorStartsAtTheLine(t *testing.T) {
	t.Parallel()
	begin := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	samples := lapSamples(1, 91, 1, 10, 60)
	for i := range samples {
		samples[i].Lat = 36 + float64(i)*10/111_320.0
		samples[i].RecordedAt = begin.Add(time.Duration(i) * time.Second)
	}
	lap := cleanLap(1, 91_000)
	lap.StartedAt = begin.Add(-600 * time.Millisecond)
	plan := &service.SegmentPlan{Boundaries: []float64{0, 300, 900}, LengthM: 900}

	got := service.ComputeLapSegments(uuid.New(), lap, samples, plan, service.DefaultSegmentComputerParams())
	require.Len(t, got, 2)
	assert.Equal(t, 30_600, got[0].DurationMS)
	assert.Equal(t, 60_400, got[1].DurationMS)
}
