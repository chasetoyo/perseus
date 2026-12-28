package service_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"perseus/internal/model"
	"perseus/internal/repository"
	"perseus/internal/service"
)

// The saved totals follow the jobs that already run when sessions change.
func TestDriverStats_FollowSessionsThroughTheJobs(t *testing.T) {
	f := newJobsFixture(t)
	ctx := context.Background()
	stats := service.NewDriverStatsService(repository.NewDriverStatsRepository(f.db))

	got, err := stats.GetStats(ctx, f.userID)
	require.NoError(t, err)
	assert.Zero(t, got.SessionCount, "the first read saves a row for a new driver")

	first := f.session(t, time.Date(2026, 8, 3, 14, 0, 0, 0, time.UTC), 88_000, 88_400)
	second := f.session(t, time.Date(2026, 8, 4, 14, 0, 0, 0, time.UTC), 90_000, 90_400, 90_800)
	require.NoError(t, f.runner.EnqueueSummary(ctx, f.userID, first.ID))
	require.NoError(t, f.runner.EnqueueSummary(ctx, f.userID, second.ID))
	got, err = stats.GetStats(ctx, f.userID)
	require.NoError(t, err)
	assert.True(t, got.Updating, "work is queued")

	f.drain(t)
	got, err = stats.GetStats(ctx, f.userID)
	require.NoError(t, err)
	assert.Equal(t, 2, got.SessionCount)
	assert.Equal(t, 5, got.LapCount)
	assert.Equal(t, 1, got.TrackCount)
	assert.False(t, got.Updating)

	require.NoError(t, f.svc.DeleteSession(ctx, second.ID, f.userID))
	got, err = stats.GetStats(ctx, f.userID)
	require.NoError(t, err)
	assert.True(t, got.Updating, "the delete queued a re-score")
	f.drain(t)
	got, err = stats.GetStats(ctx, f.userID)
	require.NoError(t, err)
	assert.Equal(t, 1, got.SessionCount)
	assert.Equal(t, 2, got.LapCount)
}

func TestDriverStats_CountASessionWithNoLayout(t *testing.T) {
	f := newJobsFixture(t)
	ctx := context.Background()
	stats := service.NewDriverStatsService(repository.NewDriverStatsRepository(f.db))
	_, err := stats.GetStats(ctx, f.userID)
	require.NoError(t, err)
	drive, err := f.telemetry.CreateSession(ctx, f.userID, nil, nil,
		model.SessionTypeFreeDrive, model.SessionStatusClosed, time.Date(2026, 8, 3, 14, 0, 0, 0, time.UTC))
	require.NoError(t, err)

	require.NoError(t, f.runner.EnqueueSummary(ctx, f.userID, drive.ID))
	f.drain(t)

	got, err := stats.GetStats(ctx, f.userID)
	require.NoError(t, err)
	assert.Equal(t, 1, got.SessionCount)
	assert.Zero(t, got.TrackCount)
}
