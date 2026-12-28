package service_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"perseus/internal/repository"
	"perseus/internal/service"
)

// These tests cover the runner when more than one instance shares a database:
// a job must be cut off before its lease runs out, a runner that overstays must
// not disturb its successor, and a cancelled request must not strand a job.
// Skipped without TEST_DATABASE_URL, like the other job tests.

// runnerWith builds a second runner over the fixture's database, as another
// Cloud Run instance would be.
func (f *jobsFixture) runnerWith(computer service.SummaryComputer, cfg service.JobRunnerConfig) service.AnalysisJobRunner {
	log := zap.NewNop()
	return service.NewAnalysisJobRunner(service.AnalysisJobRunnerDeps{
		Jobs:       repository.NewJobRepository(f.db, log),
		Rollups:    repository.NewRollupRepository(f.db, log),
		Stats:      repository.NewDriverStatsRepository(f.db),
		Sessions:   f.telemetry,
		Computer:   computer,
		Progress:   service.NewProgressService(f.progress, nil, log),
		Dispatcher: f.bell,
		Config:     cfg,
		Log:        log,
	})
}

type jobRow struct {
	Status    string     `db:"status"`
	Attempts  int        `db:"attempts"`
	Locked    *time.Time `db:"locked_until"`
	RunAfter  time.Time  `db:"run_after"`
	LastError *string    `db:"last_error"`
}

func (f *jobsFixture) summaryJob(t *testing.T, sessionID uuid.UUID) (jobRow, bool) {
	t.Helper()
	var row jobRow
	err := f.db.Get(&row, `
		SELECT status, attempts, locked_until, run_after, last_error
		FROM analysis_jobs WHERE session_id = $1 AND kind = 'summarize_session'`, sessionID)
	return row, err == nil
}

func (f *jobsFixture) summaryStatus(t *testing.T, sessionID uuid.UUID) string {
	t.Helper()
	var s string
	require.NoError(t, f.db.Get(&s, `SELECT summary_status FROM sessions WHERE id = $1`, sessionID))
	return s
}

// awaitStart waits for a gated run to begin, failing the test rather than
// hanging it. Claim takes any user's job, so a package running against the same
// database at the same moment can take the job first; the message says so.
func awaitStart(t *testing.T, g *gatedComputer) {
	t.Helper()
	select {
	case <-g.started:
	case <-time.After(10 * time.Second):
		t.Fatal("the job was never claimed by this runner. If another test package is running against " +
			"the same database, its claims take this job: run the database tests with -p 1 (make test-db)")
	}
}

// gatedComputer holds every Compute until released, so a test decides exactly
// when a run finishes relative to its lease.
type gatedComputer struct {
	started chan struct{}
	release chan error
}

func newGatedComputer() *gatedComputer {
	return &gatedComputer{started: make(chan struct{}, 4), release: make(chan error, 4)}
}

func (g *gatedComputer) Compute(_ context.Context, _ uuid.UUID) error {
	g.started <- struct{}{}
	return <-g.release // deliberately ignores the context: an overstaying runner
}

// waitingComputer blocks until its context ends and reports when.
type waitingComputer struct {
	began   time.Time
	elapsed time.Duration
	err     error
}

func (w *waitingComputer) Compute(ctx context.Context, _ uuid.UUID) error {
	w.began = time.Now()
	<-ctx.Done()
	w.elapsed = time.Since(w.began)
	w.err = ctx.Err()
	return ctx.Err()
}

// A job is cut off before its lease expires. Were the two the same length, an
// instance running slow would hit its deadline at the very moment another
// instance became entitled to claim the job, and both would be working on it.
func TestRunner_JobTimeoutEndsBeforeTheLease(t *testing.T) {
	f := newJobsFixture(t)
	ctx := context.Background()
	lease := time.Second
	computer := &waitingComputer{}
	runner := f.runnerWith(computer, service.JobRunnerConfig{Lease: lease})
	sess := f.session(t, time.Date(2026, 8, 3, 14, 0, 0, 0, time.UTC), 88_000)
	require.NoError(t, runner.EnqueueSummary(ctx, f.userID, sess.ID))

	_, err := runner.RunOnce(ctx)
	require.NoError(t, err)

	require.ErrorIs(t, computer.err, context.DeadlineExceeded)
	assert.Less(t, computer.elapsed, lease*95/100,
		"the job must be cancelled with a real margin before its lease runs out, not at the same instant")
	assert.Greater(t, computer.elapsed, lease/2, "but not so early that it wastes the lease")

	row, ok := f.summaryJob(t, sess.ID)
	require.True(t, ok)
	assert.Equal(t, "pending", row.Status, "a timed-out job is retried")
	assert.Nil(t, row.Locked, "and released at once rather than waiting out the lease")
}

// Two instances: the first overstays its lease, a second claims the job and is
// mid-run when the first finally reports back. The first's failure must not
// fail the job or touch the session's status — it is the second's job now.
func TestRunner_AStaleRunnerCannotFailItsSuccessorsJob(t *testing.T) {
	f := newJobsFixture(t)
	ctx := context.Background()
	cfg := service.JobRunnerConfig{Lease: 400 * time.Millisecond, MaxAttempts: 1}
	slow, successor := newGatedComputer(), newGatedComputer()
	first := f.runnerWith(slow, cfg)
	second := f.runnerWith(successor, cfg)
	sess := f.session(t, time.Date(2026, 8, 3, 14, 0, 0, 0, time.UTC), 88_000)
	require.NoError(t, first.EnqueueSummary(ctx, f.userID, sess.ID))

	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); _, _ = first.RunOnce(ctx) }()
	awaitStart(t, slow)
	time.Sleep(600 * time.Millisecond) // the first runner's lease runs out
	go func() { defer wg.Done(); _, _ = second.RunOnce(ctx) }()
	awaitStart(t, successor)

	// The stale runner now reports failure. MaxAttempts is 1, so if it were
	// believed the job would be failed for good.
	slow.release <- errors.New("gave up too late")
	time.Sleep(300 * time.Millisecond)

	row, ok := f.summaryJob(t, sess.ID)
	require.True(t, ok, "the successor's job must still exist")
	assert.Equal(t, "pending", row.Status, "the stale runner must not be able to fail it")
	assert.NotNil(t, row.Locked, "it is still leased to the successor")
	assert.Equal(t, "processing", f.summaryStatus(t, sess.ID), "and the session stays as the successor left it")

	successor.release <- nil
	wg.Wait()
	_, ok = f.summaryJob(t, sess.ID)
	assert.False(t, ok, "the successor completes the job")
	assert.Equal(t, "ready", f.summaryStatus(t, sess.ID))
}

// The same overstay, ending in success: the stale runner finishing must not
// delete the job its successor is still running.
func TestRunner_AStaleRunnerCannotCompleteItsSuccessorsJob(t *testing.T) {
	f := newJobsFixture(t)
	ctx := context.Background()
	cfg := service.JobRunnerConfig{Lease: 400 * time.Millisecond}
	slow, successor := newGatedComputer(), newGatedComputer()
	first := f.runnerWith(slow, cfg)
	second := f.runnerWith(successor, cfg)
	sess := f.session(t, time.Date(2026, 8, 3, 14, 0, 0, 0, time.UTC), 88_000)
	require.NoError(t, first.EnqueueSummary(ctx, f.userID, sess.ID))

	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); _, _ = first.RunOnce(ctx) }()
	awaitStart(t, slow)
	time.Sleep(600 * time.Millisecond)
	go func() { defer wg.Done(); _, _ = second.RunOnce(ctx) }()
	awaitStart(t, successor)

	slow.release <- nil
	time.Sleep(300 * time.Millisecond)
	_, ok := f.summaryJob(t, sess.ID)
	assert.True(t, ok, "the successor is still running, so its job must still exist")

	successor.release <- nil
	wg.Wait()
}

// A request cut short — Cloud Run's hard stop, or the caller giving up — must
// still record the failure. Otherwise the job sits leased until the lease runs
// out, and the retry waits for the sweeper.
func TestRunner_ACancelledRunStillReleasesItsJob(t *testing.T) {
	f := newJobsFixture(t)
	runCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	computer := &waitingComputer{}
	runner := f.runnerWith(computer, service.JobRunnerConfig{Lease: time.Minute, Backoff: 20 * time.Second})
	sess := f.session(t, time.Date(2026, 8, 3, 14, 0, 0, 0, time.UTC), 88_000)
	require.NoError(t, runner.EnqueueSummary(context.Background(), f.userID, sess.ID))

	time.AfterFunc(200*time.Millisecond, cancel)
	_, _ = runner.RunOnce(runCtx)

	row, ok := f.summaryJob(t, sess.ID)
	require.True(t, ok)
	assert.Equal(t, "pending", row.Status)
	assert.Nil(t, row.Locked, "the failure must be recorded even though the request was cancelled")
	assert.Equal(t, 1, row.Attempts)
	assert.True(t, row.RunAfter.After(time.Now()), "and the retry scheduled after its backoff")
	assert.NotEqual(t, "processing", f.summaryStatus(t, sess.ID))
}

// One process works two jobs at once: a second wake does not wait behind a
// long compute, and Claim keeps the two runs on different jobs.
func TestRunner_RunsTwoJobsConcurrently(t *testing.T) {
	f := newJobsFixture(t)
	ctx := context.Background()
	computer := newGatedComputer()
	runner := f.runnerWith(computer, service.JobRunnerConfig{})
	a := f.session(t, time.Date(2026, 8, 3, 14, 0, 0, 0, time.UTC), 88_000)
	b := f.session(t, time.Date(2026, 8, 4, 14, 0, 0, 0, time.UTC), 89_000)
	require.NoError(t, runner.EnqueueSummary(ctx, f.userID, a.ID))
	require.NoError(t, runner.EnqueueSummary(ctx, f.userID, b.ID))

	var wg sync.WaitGroup
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = runner.RunOnce(ctx)
		}()
	}
	awaitStart(t, computer)
	awaitStart(t, computer) // both are inside Compute before either finishes
	computer.release <- nil
	computer.release <- nil
	wg.Wait()

	assert.Equal(t, "ready", f.summaryStatus(t, a.ID))
	assert.Equal(t, "ready", f.summaryStatus(t, b.ID))
}
