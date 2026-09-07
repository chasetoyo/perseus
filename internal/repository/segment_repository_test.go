package repository_test

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"perseus/internal/model"
	"perseus/internal/repository"
)

// The segment statements are hand-written SQL that the service tests exercise
// only through a fake, which cannot catch a wrong column name, a broken join,
// or a unique constraint that does not do what the replace assumes. These run
// the real statements. Skipped without TEST_DATABASE_URL, like the rest.

func segmentFor(sessionID, lapID uuid.UUID, index, durationMS int) model.LapSegment {
	entrySpeed, minSpeed := 95.0, 42.5
	return model.LapSegment{
		ID:            uuid.New(),
		LapID:         lapID,
		SessionID:     sessionID,
		SegmentIndex:  index,
		EntryOffsetMS: index * durationMS,
		DurationMS:    durationMS,
		EntrySpeedMPH: &entrySpeed,
		MinSpeedMPH:   &minSpeed,
	}
}

func TestReplaceAndListSegments(t *testing.T) {
	db := testDB(t)
	telemetry := repository.NewTelemetryRepository(db, zap.NewNop())
	repo := repository.NewSegmentRepository(db, zap.NewNop())
	ctx := context.Background()

	sessionID, laps, _ := newSessionWithLapsAndSamples(t, db, telemetry)
	require.Len(t, laps, 2)

	segments := []model.LapSegment{
		segmentFor(sessionID, laps[0].ID, 0, 30_000),
		segmentFor(sessionID, laps[0].ID, 1, 31_000),
		segmentFor(sessionID, laps[1].ID, 0, 29_500),
		segmentFor(sessionID, laps[1].ID, 1, 30_800),
	}
	require.NoError(t, repo.ReplaceSegmentsForSession(ctx, sessionID, segments))

	stored, err := repo.ListSegmentsBySessionID(ctx, sessionID)
	require.NoError(t, err)
	require.Len(t, stored, 4)

	// Ordered by lap then segment, so the result reads as a matrix directly.
	assert.Equal(t, []int{1, 1, 2, 2}, []int{
		stored[0].LapNumber, stored[1].LapNumber, stored[2].LapNumber, stored[3].LapNumber,
	}, "lap_number is joined in and orders the result")
	assert.Equal(t, []int{0, 1, 0, 1}, []int{
		stored[0].SegmentIndex, stored[1].SegmentIndex, stored[2].SegmentIndex, stored[3].SegmentIndex,
	})

	assert.Equal(t, 30_000, stored[0].DurationMS)
	require.NotNil(t, stored[0].EntrySpeedMPH)
	assert.InDelta(t, 95.0, *stored[0].EntrySpeedMPH, 0.001)
	assert.Nil(t, stored[0].MaxLatG, "an unwritten metric stays null rather than zero")
}

func TestReplaceSegmentsIsIdempotentAndClears(t *testing.T) {
	db := testDB(t)
	telemetry := repository.NewTelemetryRepository(db, zap.NewNop())
	repo := repository.NewSegmentRepository(db, zap.NewNop())
	ctx := context.Background()

	sessionID, laps, _ := newSessionWithLapsAndSamples(t, db, telemetry)

	// Repeating the same write must not trip the (lap_id, segment_index)
	// unique constraint — recompute is the ordinary path, not an edge case.
	first := []model.LapSegment{
		segmentFor(sessionID, laps[0].ID, 0, 30_000),
		segmentFor(sessionID, laps[0].ID, 1, 31_000),
		segmentFor(sessionID, laps[0].ID, 2, 32_000),
	}
	require.NoError(t, repo.ReplaceSegmentsForSession(ctx, sessionID, first))
	require.NoError(t, repo.ReplaceSegmentsForSession(ctx, sessionID, first))

	stored, err := repo.ListSegmentsBySessionID(ctx, sessionID)
	require.NoError(t, err)
	assert.Len(t, stored, 3, "a repeat write replaces rather than duplicates")

	// A coarser segmentation must leave no tail of the finer one behind.
	coarser := []model.LapSegment{segmentFor(sessionID, laps[0].ID, 0, 93_000)}
	require.NoError(t, repo.ReplaceSegmentsForSession(ctx, sessionID, coarser))

	stored, err = repo.ListSegmentsBySessionID(ctx, sessionID)
	require.NoError(t, err)
	require.Len(t, stored, 1, "the old segments 1 and 2 are gone")
	assert.Equal(t, 93_000, stored[0].DurationMS)

	// An empty write clears the session entirely — the path a session whose
	// config lost its geometry takes on recompute.
	require.NoError(t, repo.ReplaceSegmentsForSession(ctx, sessionID, nil))
	stored, err = repo.ListSegmentsBySessionID(ctx, sessionID)
	require.NoError(t, err)
	assert.Empty(t, stored)
}

func TestSegmentsCascadeOnLapDelete(t *testing.T) {
	db := testDB(t)
	telemetry := repository.NewTelemetryRepository(db, zap.NewNop())
	repo := repository.NewSegmentRepository(db, zap.NewNop())
	ctx := context.Background()

	sessionID, laps, _ := newSessionWithLapsAndSamples(t, db, telemetry)
	require.NoError(t, repo.ReplaceSegmentsForSession(ctx, sessionID, []model.LapSegment{
		segmentFor(sessionID, laps[0].ID, 0, 30_000),
		segmentFor(sessionID, laps[1].ID, 0, 30_000),
	}))

	// Deleting the session must take its segments with it rather than leaving
	// orphans pointing at a lap that no longer exists.
	require.NoError(t, telemetry.DeleteSession(ctx, sessionID))
	_, err := db.Exec(`DELETE FROM sessions WHERE id = $1`, sessionID)
	require.NoError(t, err)

	stored, err := repo.ListSegmentsBySessionID(ctx, sessionID)
	require.NoError(t, err)
	assert.Empty(t, stored)
}

func TestSummaryRoundTripsSegmentColumns(t *testing.T) {
	db := testDB(t)
	repo := repository.NewTelemetryRepository(db, zap.NewNop())
	ctx := context.Background()

	sessionID, _, _ := newSessionWithLapsAndSamples(t, db, repo)

	theoretical, cleanLaps, segmentCount := 90_700, 7, 3
	source := model.SegmentSourceSplitLines
	require.NoError(t, repo.UpsertSummary(ctx, &model.SessionSummary{
		ID:                uuid.New(),
		SessionID:         sessionID,
		ScoreVersion:      model.ScoreVersionV15,
		TheoreticalBestMS: &theoretical,
		CleanLapCount:     &cleanLaps,
		SegmentCount:      &segmentCount,
		SegmentSource:     &source,
	}))

	got, err := repo.GetSummaryBySessionID(ctx, sessionID)
	require.NoError(t, err)
	require.NotNil(t, got.TheoreticalBestMS)
	assert.Equal(t, 90_700, *got.TheoreticalBestMS)
	require.NotNil(t, got.CleanLapCount)
	assert.Equal(t, 7, *got.CleanLapCount)
	require.NotNil(t, got.SegmentCount)
	assert.Equal(t, 3, *got.SegmentCount)
	require.NotNil(t, got.SegmentSource)
	assert.Equal(t, model.SegmentSourceSplitLines, *got.SegmentSource)

	// The upsert path must carry the new columns too, not just the insert.
	updated := 88_100
	require.NoError(t, repo.UpsertSummary(ctx, &model.SessionSummary{
		ID:                uuid.New(),
		SessionID:         sessionID,
		ScoreVersion:      model.ScoreVersionV15,
		TheoreticalBestMS: &updated,
	}))

	got, err = repo.GetSummaryBySessionID(ctx, sessionID)
	require.NoError(t, err)
	assert.Equal(t, 88_100, *got.TheoreticalBestMS)
	assert.Nil(t, got.SegmentCount, "a null on update overwrites the stored value")
}
