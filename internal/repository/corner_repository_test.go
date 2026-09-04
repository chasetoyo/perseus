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

// The corner statements are hand-written SQL that the service tests exercise
// only through a fake, which cannot catch a wrong column name, a broken join,
// or a unique constraint that does not do what the replace assumes. These run
// the real statements. Skipped without TEST_DATABASE_URL, like the rest.

func cornerFor(sessionID, lapID uuid.UUID, index int, minSpeed float64) model.LapCorner {
	apex, entry, exit := float64(index)*300+120, 95.0, 78.0
	brake, maxBrake, maxLat := 85.0, 0.9, 1.1
	accelMS := 1400
	return model.LapCorner{
		ID:              uuid.New(),
		LapID:           lapID,
		SessionID:       sessionID,
		CornerIndex:     index,
		ApexDistanceM:   &apex,
		MinSpeedMPH:     &minSpeed,
		EntrySpeedMPH:   &entry,
		ExitSpeedMPH:    &exit,
		BrakePointM:     &brake,
		MaxBrakeG:       &maxBrake,
		MaxLatG:         &maxLat,
		ExitAccelTimeMS: &accelMS,
	}
}

func TestReplaceAndListCorners(t *testing.T) {
	db := testDB(t)
	telemetry := repository.NewTelemetryRepository(db, zap.NewNop())
	repo := repository.NewCornerRepository(db, zap.NewNop())
	ctx := context.Background()

	sessionID, laps, _ := newSessionWithLapsAndSamples(t, db, telemetry)
	require.Len(t, laps, 2)

	corners := []model.LapCorner{
		cornerFor(sessionID, laps[0].ID, 0, 44.0),
		cornerFor(sessionID, laps[0].ID, 1, 61.0),
		cornerFor(sessionID, laps[1].ID, 0, 46.5),
		cornerFor(sessionID, laps[1].ID, 1, 60.0),
	}
	require.NoError(t, repo.ReplaceCornersForSession(ctx, sessionID, corners))

	stored, err := repo.ListCornersBySessionID(ctx, sessionID)
	require.NoError(t, err)
	require.Len(t, stored, 4)

	// Ordered by lap then corner, so the result reads as a matrix directly.
	assert.Equal(t, []int{1, 1, 2, 2}, []int{
		stored[0].LapNumber, stored[1].LapNumber, stored[2].LapNumber, stored[3].LapNumber,
	}, "lap_number is joined in and orders the result")
	assert.Equal(t, []int{0, 1, 0, 1}, []int{
		stored[0].CornerIndex, stored[1].CornerIndex, stored[2].CornerIndex, stored[3].CornerIndex,
	})

	require.NotNil(t, stored[0].MinSpeedMPH)
	assert.InDelta(t, 44.0, *stored[0].MinSpeedMPH, 0.001)
	require.NotNil(t, stored[0].BrakePointM)
	assert.InDelta(t, 85.0, *stored[0].BrakePointM, 0.001)
	require.NotNil(t, stored[0].ExitAccelTimeMS)
	assert.Equal(t, 1400, *stored[0].ExitAccelTimeMS)
}

func TestReplaceCornersIsIdempotentAndClears(t *testing.T) {
	db := testDB(t)
	telemetry := repository.NewTelemetryRepository(db, zap.NewNop())
	repo := repository.NewCornerRepository(db, zap.NewNop())
	ctx := context.Background()

	sessionID, laps, _ := newSessionWithLapsAndSamples(t, db, telemetry)

	// Repeating the write must not trip the (lap_id, corner_index) unique
	// constraint — recompute is the ordinary path, not an edge case.
	first := []model.LapCorner{
		cornerFor(sessionID, laps[0].ID, 0, 44.0),
		cornerFor(sessionID, laps[0].ID, 1, 61.0),
		cornerFor(sessionID, laps[0].ID, 2, 55.0),
	}
	require.NoError(t, repo.ReplaceCornersForSession(ctx, sessionID, first))
	require.NoError(t, repo.ReplaceCornersForSession(ctx, sessionID, first))

	// Recomputing against a config whose corners were re-authored shorter must
	// not leave the tail of the previous list behind as rows belonging to no
	// current plan.
	shorter := []model.LapCorner{cornerFor(sessionID, laps[0].ID, 0, 47.0)}
	require.NoError(t, repo.ReplaceCornersForSession(ctx, sessionID, shorter))

	stored, err := repo.ListCornersBySessionID(ctx, sessionID)
	require.NoError(t, err)
	require.Len(t, stored, 1)
	require.NotNil(t, stored[0].MinSpeedMPH)
	assert.InDelta(t, 47.0, *stored[0].MinSpeedMPH, 0.001)

	// And an empty write clears the lot, which is what a session whose config
	// lost its geometry must end up with.
	require.NoError(t, repo.ReplaceCornersForSession(ctx, sessionID, nil))
	stored, err = repo.ListCornersBySessionID(ctx, sessionID)
	require.NoError(t, err)
	assert.Empty(t, stored)
}
