package service_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"perseus/internal/repository"
	"perseus/internal/service"
)

func (f *jobsFixture) pending(t *testing.T) int {
	t.Helper()
	var n int
	require.NoError(t, f.db.Get(&n, `
		SELECT COUNT(*) FROM analysis_jobs WHERE user_id = $1 AND status = 'pending'`, f.userID))
	return n
}

func TestRunFor_TakesEverythingDueThenStops(t *testing.T) {
	f := newJobsFixture(t)
	ctx := context.Background()
	a := f.session(t, time.Date(2026, 8, 3, 14, 0, 0, 0, time.UTC), 88_000, 88_400)
	b := f.session(t, time.Date(2026, 8, 4, 14, 0, 0, 0, time.UTC), 90_000, 90_400)
	require.NoError(t, f.runner.EnqueueSummary(ctx, f.userID, a.ID))
	require.NoError(t, f.runner.EnqueueSummary(ctx, f.userID, b.ID))

	res, err := f.runner.RunFor(ctx, time.Minute)

	require.NoError(t, err)
	assert.GreaterOrEqual(t, res.Processed, 3, "two summaries and the re-score they queue")
	assert.False(t, res.More, "nothing was left")
	assert.Zero(t, f.pending(t))
}

func TestRunFor_OutOfBudgetSaysThereIsMore(t *testing.T) {
	f := newJobsFixture(t)
	ctx := context.Background()
	a := f.session(t, time.Date(2026, 8, 3, 14, 0, 0, 0, time.UTC), 88_000, 88_400)
	require.NoError(t, f.runner.EnqueueSummary(ctx, f.userID, a.ID))

	res, err := f.runner.RunFor(ctx, 0)

	require.NoError(t, err)
	assert.True(t, res.More, "the caller rings the doorbell again for the rest")
	assert.Zero(t, res.Processed)
	assert.NotZero(t, f.pending(t), "the job is still there to be taken")
}

func TestEnqueueRingsTheDoorbell(t *testing.T) {
	f := newJobsFixture(t)
	ctx := context.Background()
	a := f.session(t, time.Date(2026, 8, 3, 14, 0, 0, 0, time.UTC), 88_000)

	require.NoError(t, f.runner.EnqueueSummary(ctx, f.userID, a.ID))
	require.NoError(t, f.runner.EnqueueRescore(ctx, f.userID, f.configID, nil))
	f.runner.Wake()

	assert.Equal(t, []time.Duration{0, 0, 0}, f.bell.delays)
}

func TestEnqueueSurvivesAFailedDoorbell(t *testing.T) {
	f := newJobsFixture(t)
	f.bell.fail = true
	a := f.session(t, time.Date(2026, 8, 3, 14, 0, 0, 0, time.UTC), 88_000)

	err := f.runner.EnqueueSummary(context.Background(), f.userID, a.ID)

	require.NoError(t, err, "the job is saved; the sweeper finds it")
	assert.NotZero(t, f.pending(t))
}

func TestAFailedJobRingsTheDoorbellForItsRetry(t *testing.T) {
	f := newJobsFixture(t)
	ctx := context.Background()
	log := zap.NewNop()
	runner := service.NewAnalysisJobRunner(service.AnalysisJobRunnerDeps{
		Jobs:       repository.NewJobRepository(f.db, log),
		Rollups:    repository.NewRollupRepository(f.db, log),
		Stats:      repository.NewDriverStatsRepository(f.db),
		Sessions:   f.telemetry,
		Computer:   failingComputer{},
		Progress:   service.NewProgressService(f.progress, nil, log),
		Dispatcher: f.bell,
		Config:     service.JobRunnerConfig{Backoff: 45 * time.Second},
		Log:        log,
	})
	a := f.session(t, time.Date(2026, 8, 3, 14, 0, 0, 0, time.UTC), 88_000)
	require.NoError(t, runner.EnqueueSummary(ctx, f.userID, a.ID))
	f.bell.delays = nil

	res, err := runner.RunFor(ctx, time.Minute)

	require.NoError(t, err)
	assert.Equal(t, 1, res.Processed)
	assert.Equal(t, []time.Duration{45 * time.Second}, f.bell.delays,
		"nothing else would call back when the backoff ends")
}
