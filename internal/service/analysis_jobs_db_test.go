package service_test

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"perseus/internal/model"
	"perseus/internal/repository"
	"perseus/internal/service"
)

// The job runner end to end, against a migrated database: summaries scored
// from earlier sessions only, a deletion re-scoring what came after it, and
// the change feed telling other devices. Skipped without TEST_DATABASE_URL.

type jobsFixture struct {
	db        *sqlx.DB
	telemetry repository.TelemetryRepository
	progress  repository.ProgressRepository
	runner    service.AnalysisJobRunner
	bell      *spyDoorbell
	svc       service.TelemetryService
	userID    uuid.UUID
	configID  uuid.UUID
}

func newJobsFixture(t *testing.T) *jobsFixture {
	t.Helper()
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set; skipping job runner integration tests")
	}
	db, err := sqlx.Connect("pgx", dsn)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	log := zap.NewNop()
	telemetry := repository.NewTelemetryRepository(db, log)
	progressRepo := repository.NewProgressRepository(db, log)
	progress := service.NewProgressService(progressRepo, nil, log)
	computer := service.NewSummaryComputer(telemetry, nil, nil, progress, log)
	bell := &spyDoorbell{}
	runner := service.NewAnalysisJobRunner(service.AnalysisJobRunnerDeps{
		Jobs:       repository.NewJobRepository(db, log),
		Rollups:    repository.NewRollupRepository(db, log),
		Stats:      repository.NewDriverStatsRepository(db),
		Sessions:   telemetry,
		Computer:   computer,
		Progress:   progress,
		Dispatcher: bell,
		Log:        log,
	})

	f := &jobsFixture{
		db: db, telemetry: telemetry, progress: progressRepo, runner: runner, bell: bell,
		svc: service.NewTelemetryService(service.TelemetryServiceDeps{
			Repo: telemetry, Computer: computer, Queue: runner, Log: log,
		}),
		userID: uuid.New(), configID: uuid.New(),
	}
	_, err = db.Exec(`INSERT INTO users (id, firebase_auth_id) VALUES ($1, $2)`, f.userID, "jobs-"+f.userID.String())
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = db.Exec(`DELETE FROM users WHERE id = $1`, f.userID) })
	trackID := uuid.New()
	_, err = db.Exec(`INSERT INTO tracks (id, name, country) VALUES ($1, $2, 'USA')`, trackID, "Jobs Raceway "+trackID.String()[:8])
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = db.Exec(`DELETE FROM tracks WHERE id = $1`, trackID) })
	_, err = db.Exec(`INSERT INTO track_configs (id, track_id, name) VALUES ($1, $2, 'Full')`, f.configID, trackID)
	require.NoError(t, err)
	return f
}

// session records a closed session with clean laps of the given lengths.
func (f *jobsFixture) session(t *testing.T, started time.Time, laps ...int) *model.Session {
	t.Helper()
	ctx := context.Background()
	sess, err := f.telemetry.CreateSession(ctx, f.userID, &f.configID, nil,
		model.SessionTypeCircuit, model.SessionStatusClosed, started)
	require.NoError(t, err)
	at := started
	for i, ms := range laps {
		lap, err := f.telemetry.CreateLap(ctx, sess.ID, i+1, at)
		require.NoError(t, err)
		at = at.Add(time.Duration(ms) * time.Millisecond)
		require.NoError(t, f.telemetry.CloseLap(ctx, lap.ID, at))
		_, err = f.db.Exec(`UPDATE laps SET quality = 'clean' WHERE id = $1`, lap.ID)
		require.NoError(t, err)
	}
	return sess
}

// drain runs the runner until this user has no due jobs left.
func (f *jobsFixture) drain(t *testing.T) {
	t.Helper()
	for i := 0; i < 50; i++ {
		_, err := f.runner.RunOnce(context.Background())
		require.NoError(t, err)
		var left int
		require.NoError(t, f.db.Get(&left, `
			SELECT COUNT(*) FROM analysis_jobs
			WHERE user_id = $1 AND status = 'pending'`, f.userID))
		if left == 0 {
			return
		}
	}
	t.Fatal("jobs did not drain")
}

func (f *jobsFixture) summary(t *testing.T, id uuid.UUID) *model.SessionSummary {
	t.Helper()
	s, err := f.telemetry.GetSummaryBySessionID(context.Background(), id)
	require.NoError(t, err)
	return s
}

func TestJobs_DeletingAnEarlierSessionRescoresTheLaterOne(t *testing.T) {
	f := newJobsFixture(t)
	ctx := context.Background()
	d1 := time.Date(2026, 8, 3, 14, 0, 0, 0, time.UTC)
	d2 := time.Date(2026, 8, 17, 14, 0, 0, 0, time.UTC)

	early := f.session(t, d1, 88_000, 88_400, 88_900)
	later := f.session(t, d2, 90_000, 90_500, 91_000)
	require.NoError(t, f.runner.EnqueueSummary(ctx, f.userID, early.ID))
	require.NoError(t, f.runner.EnqueueSummary(ctx, f.userID, later.ID))
	f.drain(t)

	first := f.summary(t, early.ID)
	assert.Nil(t, first.ScorePace, "a first visit has nothing to be measured against")
	assert.Equal(t, model.ReasonNoReference, first.ScoreReasons["score_pace"])

	second := f.summary(t, later.ID)
	require.NotNil(t, second.PaceReferenceMS)
	assert.Equal(t, 88_000, *second.PaceReferenceMS, "measured against the earlier visit")
	require.NotNil(t, second.ScorePace)

	sess, err := f.telemetry.GetSessionByID(ctx, later.ID)
	require.NoError(t, err)
	assert.Equal(t, model.SummaryStatusReady, sess.SummaryStatus)

	// Another device's cursor, taken before the delete.
	cursor := time.Now()

	require.NoError(t, f.svc.DeleteSession(ctx, early.ID, f.userID))
	f.drain(t)

	rescored := f.summary(t, later.ID)
	assert.Nil(t, rescored.PaceReferenceMS, "the only earlier session is gone")
	assert.Nil(t, rescored.ScorePace)
	assert.Equal(t, model.ReasonNoReference, rescored.ScoreReasons["score_pace"])
	require.NotNil(t, rescored.ComputedAt)
	assert.True(t, rescored.ComputedAt.After(*second.ComputedAt), "a client can see its copy is stale")

	best, err := f.progress.GetPersonalBest(ctx, f.userID, f.configID, nil)
	require.NoError(t, err)
	assert.Equal(t, later.ID, best.SessionID)
	assert.Equal(t, 90_000, best.DurationMS)

	// The other device: its last server_time was taken before the delete. The
	// feed shows the delete as an id and the re-scored session as changed.
	feed, err := f.svc.ListSessionChanges(ctx, f.userID, &cursor, "")
	require.NoError(t, err)
	assert.False(t, feed.ResyncRequired)
	assert.Equal(t, []uuid.UUID{early.ID}, feed.DeletedIDs, "the deleted session is an id and nothing else")
	changed := map[uuid.UUID]bool{}
	for _, row := range feed.Sessions {
		changed[row.ID] = true
	}
	assert.True(t, changed[later.ID], "the re-scored session is reported as changed")
	assert.False(t, changed[early.ID], "a deleted session is never sent again")
}

// Setting a new best does not lower the Pace of the sessions before it: they
// are measured only against what came earlier still.
func TestJobs_ANewBestLeavesEarlierScoresAlone(t *testing.T) {
	f := newJobsFixture(t)
	ctx := context.Background()
	d1 := time.Date(2026, 8, 3, 14, 0, 0, 0, time.UTC)
	d2 := time.Date(2026, 8, 17, 14, 0, 0, 0, time.UTC)
	d3 := time.Date(2026, 9, 5, 14, 0, 0, 0, time.UTC)

	a := f.session(t, d1, 91_000, 91_200, 91_400)
	b := f.session(t, d2, 90_000, 90_200, 90_400)
	require.NoError(t, f.runner.EnqueueSummary(ctx, f.userID, a.ID))
	require.NoError(t, f.runner.EnqueueSummary(ctx, f.userID, b.ID))
	f.drain(t)
	before := f.summary(t, b.ID)

	c := f.session(t, d3, 85_000, 85_200, 85_400)
	require.NoError(t, f.runner.EnqueueSummary(ctx, f.userID, c.ID))
	f.drain(t)

	after := f.summary(t, b.ID)
	assert.Equal(t, before.ScorePace, after.ScorePace)
	assert.Equal(t, *before.ComputedAt, *after.ComputedAt, "unchanged, so not reported as changed")

	newest := f.summary(t, c.ID)
	require.NotNil(t, newest.PaceReferenceMS)
	assert.Equal(t, 90_000, *newest.PaceReferenceMS)
}

// spyDoorbell records how the runner asked for a run.
type spyDoorbell struct {
	delays []time.Duration
	fail   bool
}

func (d *spyDoorbell) Dispatch(_ context.Context, delay time.Duration) error {
	d.delays = append(d.delays, delay)
	if d.fail {
		return assert.AnError
	}
	return nil
}

// failingComputer fails every summary, to exercise the retry path.
type failingComputer struct{}

func (failingComputer) Compute(context.Context, uuid.UUID) error { return assert.AnError }

func TestJobs_RescoreRecomputesPreV4Summaries(t *testing.T) {
	f := newJobsFixture(t)
	ctx := context.Background()
	d1 := time.Date(2026, 8, 3, 14, 0, 0, 0, time.UTC)
	d2 := time.Date(2026, 8, 17, 14, 0, 0, 0, time.UTC)

	early := f.session(t, d1, 88_000, 88_400, 88_900)
	later := f.session(t, d2, 90_000, 90_500, 91_000)
	require.NoError(t, f.runner.EnqueueSummary(ctx, f.userID, early.ID))
	require.NoError(t, f.runner.EnqueueSummary(ctx, f.userID, later.ID))
	f.drain(t)
	require.Equal(t, model.ScoreVersionV5, f.summary(t, later.ID).ScoreVersion)

	// Age the stored row, then trigger a rescore of the layout.
	_, err := f.db.Exec(`UPDATE session_summaries SET score_version = 3 WHERE session_id = $1`, later.ID)
	require.NoError(t, err)
	require.NoError(t, f.runner.EnqueueRescore(ctx, f.userID, f.configID, nil))
	f.drain(t)

	assert.Equal(t, model.ScoreVersionV5, f.summary(t, later.ID).ScoreVersion, "recomputed, not just relabelled")
}

// A free drive may be filed under a layout. Re-scoring that layout must not
// replace "not scored" with a reason that blames the recording.
func TestJobs_RescoreLeavesFreeDrivesUnscored(t *testing.T) {
	f := newJobsFixture(t)
	ctx := context.Background()
	drive, err := f.telemetry.CreateSession(ctx, f.userID, &f.configID, nil,
		model.SessionTypeFreeDrive, model.SessionStatusClosed, time.Date(2026, 8, 3, 14, 0, 0, 0, time.UTC))
	require.NoError(t, err)
	require.NoError(t, f.runner.EnqueueSummary(ctx, f.userID, drive.ID))
	f.drain(t)
	before := f.summary(t, drive.ID)
	require.Equal(t, model.ReasonNotScoredFreeDrive, before.ScoreReasons["score_overall"])

	require.NoError(t, f.runner.EnqueueRescore(ctx, f.userID, f.configID, nil))
	f.drain(t)

	after := f.summary(t, drive.ID)
	assert.Equal(t, before.ScoreReasons, after.ScoreReasons)
	assert.Equal(t, before.ComputedAt, after.ComputedAt, "nothing changed, so no client refetches it")
}
