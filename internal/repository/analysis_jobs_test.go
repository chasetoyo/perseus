package repository_test

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"perseus/internal/model"
	"perseus/internal/repository"
)

// Jobs, rollups and the change feed are all hand-written SQL whose behaviour
// lives in constraints and locking — partial unique indexes, SKIP LOCKED, a
// row version checked on completion — so they are tested against a migrated
// database. Skipped without TEST_DATABASE_URL, like the rest.
//
// Claim takes any user's job, so these tests and the service package's job
// tests take each other's work if they run against one database at the same
// moment. Run them one package at a time: make test-db.

// sessionAt creates a closed session at a layout that started at the given
// moment, with one closed clean lap of the given length.
func sessionAt(t *testing.T, db *sqlx.DB, repo repository.TelemetryRepository, userID, configID uuid.UUID, started time.Time, durationMS int) *model.Session {
	t.Helper()
	ctx := context.Background()
	sess, err := repo.CreateSession(ctx, userID, &configID, nil,
		model.SessionTypeCircuit, model.SessionStatusClosed, started)
	require.NoError(t, err)
	lap, err := repo.CreateLap(ctx, sess.ID, 1, started)
	require.NoError(t, err)
	require.NoError(t, repo.CloseLap(ctx, lap.ID, started.Add(time.Duration(durationMS)*time.Millisecond)))
	_, err = db.Exec(`UPDATE laps SET quality = 'clean' WHERE id = $1`, lap.ID)
	require.NoError(t, err)
	return sess
}

// ownJobs returns the pending jobs for one user, so a test is not confused by
// jobs other tests left in the shared database.
func ownJobs(t *testing.T, db *sqlx.DB, userID uuid.UUID) []struct {
	Kind    string     `db:"kind"`
	FromDay *time.Time `db:"from_day"`
	Status  string     `db:"status"`
} {
	t.Helper()
	var out []struct {
		Kind    string     `db:"kind"`
		FromDay *time.Time `db:"from_day"`
		Status  string     `db:"status"`
	}
	require.NoError(t, db.Select(&out,
		`SELECT kind, from_day, status FROM analysis_jobs WHERE user_id = $1 ORDER BY id`, userID))
	return out
}

func claimOwn(t *testing.T, jobs repository.JobRepository, userID uuid.UUID) []model.AnalysisJob {
	t.Helper()
	claimed, err := jobs.Claim(context.Background(), 100, time.Minute)
	require.NoError(t, err)
	var own []model.AnalysisJob
	for _, j := range claimed {
		if j.UserID == userID {
			own = append(own, j)
		}
	}
	return own
}

func day(y int, m time.Month, d int) time.Time { return time.Date(y, m, d, 14, 0, 0, 0, time.UTC) }

// Two requests for the same layout are one job, covering the earlier day; a
// request for the whole history covers everything.
func TestEnqueueRescore_MergesKeepingTheEarlierDay(t *testing.T) {
	db := testDB(t)
	jobs := repository.NewJobRepository(db, zap.NewNop())
	ctx := context.Background()
	userID := newUser(t, db)
	configID := newTrackConfig(t, db)

	later, earlier := day(2026, 8, 20), day(2026, 8, 3)
	require.NoError(t, jobs.EnqueueRescore(ctx, userID, configID, &later))
	require.NoError(t, jobs.EnqueueRescore(ctx, userID, configID, &earlier))

	got := ownJobs(t, db, userID)
	require.Len(t, got, 1)
	require.NotNil(t, got[0].FromDay)
	assert.Equal(t, "2026-08-03", got[0].FromDay.Format("2006-01-02"))

	require.NoError(t, jobs.EnqueueRescore(ctx, userID, configID, nil))
	got = ownJobs(t, db, userID)
	require.Len(t, got, 1)
	assert.Nil(t, got[0].FromDay, "the whole history wins over any one day")
}

// A claimed job is leased: a second claim does not take it while it runs.
func TestClaim_ALeasedJobIsNotClaimedTwice(t *testing.T) {
	db := testDB(t)
	jobs := repository.NewJobRepository(db, zap.NewNop())
	ctx := context.Background()
	userID := newUser(t, db)
	configID := newTrackConfig(t, db)

	require.NoError(t, jobs.EnqueueRescore(ctx, userID, configID, nil))
	first := claimOwn(t, jobs, userID)
	require.Len(t, first, 1)
	assert.Equal(t, 1, first[0].Attempts)

	assert.Empty(t, claimOwn(t, jobs, userID), "still leased to the first claimer")
	done, err := jobs.Complete(ctx, first[0])
	require.NoError(t, err)
	assert.True(t, done)
	assert.Empty(t, ownJobs(t, db, userID))
}

// Work requested while a job runs is not lost: completion sees the row moved
// and releases it to run again instead of deleting it.
func TestComplete_ReRequestedWhileRunningRunsAgain(t *testing.T) {
	db := testDB(t)
	jobs := repository.NewJobRepository(db, zap.NewNop())
	ctx := context.Background()
	userID := newUser(t, db)
	configID := newTrackConfig(t, db)

	require.NoError(t, jobs.EnqueueRescore(ctx, userID, configID, nil))
	claimed := claimOwn(t, jobs, userID)
	require.Len(t, claimed, 1)

	require.NoError(t, jobs.EnqueueRescore(ctx, userID, configID, nil))

	done, err := jobs.Complete(ctx, claimed[0])
	require.NoError(t, err)
	assert.False(t, done)
	again := claimOwn(t, jobs, userID)
	require.Len(t, again, 1, "the merged request runs once more")
	assert.Equal(t, claimed[0].ID, again[0].ID)
}

// A job that keeps failing stops: it is marked failed after its last attempt,
// and a fresh request for the same work starts a new job.
func TestFail_GivesUpAfterTheLastAttempt(t *testing.T) {
	db := testDB(t)
	jobs := repository.NewJobRepository(db, zap.NewNop())
	ctx := context.Background()
	userID := newUser(t, db)
	configID := newTrackConfig(t, db)

	require.NoError(t, jobs.EnqueueRescore(ctx, userID, configID, nil))
	claimed := claimOwn(t, jobs, userID)
	require.Len(t, claimed, 1)

	gaveUp, err := jobs.Fail(ctx, claimed[0], errors.New("boom"), 1, time.Second)
	require.NoError(t, err)
	assert.True(t, gaveUp)

	require.NoError(t, jobs.EnqueueRescore(ctx, userID, configID, nil))
	got := ownJobs(t, db, userID)
	require.Len(t, got, 2)
	assert.Equal(t, "failed", got[0].Status)
	assert.Equal(t, "pending", got[1].Status)
}

// Deleting a session enqueues the re-score in its own transaction, from the
// session's day: earlier days are unaffected by it.
func TestDeleteSession_EnqueuesARescoreFromItsDay(t *testing.T) {
	db := testDB(t)
	telemetry := repository.NewTelemetryRepository(db, zap.NewNop())
	ctx := context.Background()
	userID := newUser(t, db)
	configID := newTrackConfig(t, db)

	sess := sessionAt(t, db, telemetry, userID, configID, day(2026, 9, 12), 90_000)
	require.NoError(t, telemetry.DeleteSession(ctx, sess.ID))

	got := ownJobs(t, db, userID)
	require.Len(t, got, 1)
	assert.Equal(t, "rescore_config", got[0].Kind)
	require.NotNil(t, got[0].FromDay)
	assert.Equal(t, "2026-09-12", got[0].FromDay.Format("2006-01-02"))
}

// Rollups hold each day's quickest clean lap; bests are the minimum over them.
func TestRebuildDaysAndBests(t *testing.T) {
	db := testDB(t)
	telemetry := repository.NewTelemetryRepository(db, zap.NewNop())
	rollups := repository.NewRollupRepository(db, zap.NewNop())
	progress := repository.NewProgressRepository(db, zap.NewNop())
	ctx := context.Background()
	userID := newUser(t, db)
	configID := newTrackConfig(t, db)

	sessionAt(t, db, telemetry, userID, configID, day(2026, 8, 3), 91_000)
	sessionAt(t, db, telemetry, userID, configID, day(2026, 8, 3).Add(time.Hour), 89_500)
	fastest := sessionAt(t, db, telemetry, userID, configID, day(2026, 8, 17), 88_200)

	require.NoError(t, rollups.RebuildDays(ctx, userID, configID, nil))
	var rows []struct {
		Day      time.Time `db:"day"`
		Best     int       `db:"best_lap_ms"`
		Sessions int       `db:"session_count"`
	}
	require.NoError(t, db.Select(&rows, `
		SELECT day, best_lap_ms, session_count FROM daily_lap_rollups
		WHERE user_id = $1 ORDER BY day`, userID))
	require.Len(t, rows, 2)
	assert.Equal(t, 89_500, rows[0].Best)
	assert.Equal(t, 2, rows[0].Sessions)
	assert.Equal(t, 88_200, rows[1].Best)

	require.NoError(t, rollups.RebuildPersonalBests(ctx, userID, configID))
	best, err := progress.GetPersonalBest(ctx, userID, configID, nil)
	require.NoError(t, err)
	assert.Equal(t, fastest.ID, best.SessionID)
	assert.Equal(t, 88_200, best.DurationMS)
}

// Pace's benchmark is the best from sessions that started earlier — on earlier
// days from the rollups, on the same day from the laps — never a later one.
func TestListConfigBestsBefore_OnlyEarlierSessions(t *testing.T) {
	db := testDB(t)
	telemetry := repository.NewTelemetryRepository(db, zap.NewNop())
	rollups := repository.NewRollupRepository(db, zap.NewNop())
	progress := repository.NewProgressRepository(db, zap.NewNop())
	ctx := context.Background()
	userID := newUser(t, db)
	configID := newTrackConfig(t, db)

	sessionAt(t, db, telemetry, userID, configID, day(2026, 8, 3), 91_000)
	morning := sessionAt(t, db, telemetry, userID, configID, day(2026, 8, 17), 90_400)
	current := sessionAt(t, db, telemetry, userID, configID, day(2026, 8, 17).Add(2*time.Hour), 89_000)
	sessionAt(t, db, telemetry, userID, configID, day(2026, 9, 5), 85_000) // later and quicker
	require.NoError(t, rollups.RebuildDays(ctx, userID, configID, nil))

	bests, err := progress.ListConfigBestsBefore(ctx, userID, configID, current.ID, current.StartedAt)
	require.NoError(t, err)
	require.Len(t, bests, 1)
	assert.Equal(t, 90_400, bests[0].DurationMS, "the same morning beats the earlier day")
	assert.Equal(t, morning.ID, bests[0].SessionID)

	first, err := progress.ListConfigBestsBefore(ctx, userID, configID, uuid.New(), day(2026, 8, 3).Add(-time.Hour))
	require.NoError(t, err)
	assert.Empty(t, first, "nothing came before the first visit")
}

// A page boundary inside a run of identical timestamps — a bulk re-score stamps
// many rows with the same now() — neither repeats nor skips a row.
func TestListSessionChanges_KeysetSurvivesIdenticalTimestamps(t *testing.T) {
	db := testDB(t)
	telemetry := repository.NewTelemetryRepository(db, zap.NewNop())
	ctx := context.Background()
	userID := newUser(t, db)
	configID := newTrackConfig(t, db)

	want := map[uuid.UUID]bool{}
	for i := 0; i < 5; i++ {
		s := sessionAt(t, db, telemetry, userID, configID, day(2026, 8, 3+i), 91_000)
		want[s.ID] = true
	}
	_, err := db.Exec(`UPDATE sessions SET updated_at = '2026-10-01T00:00:00Z' WHERE user_id = $1`, userID)
	require.NoError(t, err)

	seen := map[uuid.UUID]int{}
	afterUpdated, afterID := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC), uuid.Nil
	for {
		page, err := telemetry.ListSessionChanges(ctx, userID, afterUpdated, afterID, 2)
		require.NoError(t, err)
		if len(page) == 0 {
			break
		}
		for _, row := range page {
			seen[row.ID]++
		}
		last := page[len(page)-1]
		afterUpdated, afterID = last.UpdatedAt, last.ID
	}
	assert.Len(t, seen, 5)
	for id, n := range seen {
		assert.True(t, want[id])
		assert.Equal(t, 1, n, "no row repeated")
	}
}

// The feed lists live sessions changed after a time, and deletions as ids from a
// table of their own, which a purge empties once they are past retention.
func TestSessionChanges_LiveRowsAndDeletionIDs(t *testing.T) {
	db := testDB(t)
	telemetry := repository.NewTelemetryRepository(db, zap.NewNop())
	ctx := context.Background()
	userID := newUser(t, db)
	configID := newTrackConfig(t, db)

	a := sessionAt(t, db, telemetry, userID, configID, day(2026, 8, 3), 91_000)
	b := sessionAt(t, db, telemetry, userID, configID, day(2026, 8, 4), 90_000)
	require.NoError(t, telemetry.DeleteSession(ctx, a.ID))

	epoch := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	changed, err := telemetry.ListSessionChanges(ctx, userID, epoch, uuid.Nil, 10)
	require.NoError(t, err)
	require.Len(t, changed, 1)
	assert.Equal(t, b.ID, changed[0].ID, "a deleted session is never sent again, only its id")

	deleted, err := telemetry.ListSessionDeletions(ctx, userID, epoch, 10)
	require.NoError(t, err)
	assert.Equal(t, []uuid.UUID{a.ID}, deleted)

	// Another user sees neither.
	other := newUser(t, db)
	none, err := telemetry.ListSessionDeletions(ctx, other, epoch, 10)
	require.NoError(t, err)
	assert.Empty(t, none)

	future := time.Now().Add(time.Hour)
	later, err := telemetry.ListSessionChanges(ctx, userID, future, uuid.Nil, 10)
	require.NoError(t, err)
	assert.Empty(t, later, "nothing changed after the given time")
}

func TestPurgeSessionDeletions_DropsRecordsPastRetention(t *testing.T) {
	db := testDB(t)
	telemetry := repository.NewTelemetryRepository(db, zap.NewNop())
	ctx := context.Background()
	userID := newUser(t, db)
	configID := newTrackConfig(t, db)

	old := sessionAt(t, db, telemetry, userID, configID, day(2026, 8, 3), 91_000)
	recent := sessionAt(t, db, telemetry, userID, configID, day(2026, 8, 4), 90_000)
	require.NoError(t, telemetry.DeleteSession(ctx, old.ID))
	require.NoError(t, telemetry.DeleteSession(ctx, recent.ID))
	_, err := db.Exec(`UPDATE session_deletions SET deleted_at = now() - interval '31 days' WHERE session_id = $1`, old.ID)
	require.NoError(t, err)

	n, err := telemetry.PurgeSessionDeletions(ctx, time.Now().Add(-model.SessionDeletionRetention))
	require.NoError(t, err)
	assert.EqualValues(t, 1, n)

	left, err := telemetry.ListSessionDeletions(ctx, userID, time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC), 10)
	require.NoError(t, err)
	assert.Equal(t, []uuid.UUID{recent.ID}, left)
}

// claimOwnFor is claimOwn with a lease of the caller's choosing, for tests that
// need a lease to run out.
func claimOwnFor(t *testing.T, jobs repository.JobRepository, userID uuid.UUID, lease time.Duration) []model.AnalysisJob {
	t.Helper()
	claimed, err := jobs.Claim(context.Background(), 100, lease)
	require.NoError(t, err)
	var own []model.AnalysisJob
	for _, j := range claimed {
		if j.UserID == userID {
			own = append(own, j)
		}
	}
	return own
}

func jobRow(t *testing.T, db *sqlx.DB, id int64) (status string, attempts int, locked bool, found bool) {
	t.Helper()
	var row struct {
		Status   string     `db:"status"`
		Attempts int        `db:"attempts"`
		Locked   *time.Time `db:"locked_until"`
	}
	err := db.Get(&row, `SELECT status, attempts, locked_until FROM analysis_jobs WHERE id = $1`, id)
	if err != nil {
		return "", 0, false, false
	}
	return row.Status, row.Attempts, row.Locked != nil, true
}

// With several instances, a runner that outlives its lease while another claims
// the job must not be able to finish it out from under the new owner.
func TestComplete_AStaleHolderCannotCompleteAReclaimedJob(t *testing.T) {
	db := testDB(t)
	jobs := repository.NewJobRepository(db, zap.NewNop())
	ctx := context.Background()
	userID := newUser(t, db)
	configID := newTrackConfig(t, db)

	require.NoError(t, jobs.EnqueueRescore(ctx, userID, configID, nil))
	stale := claimOwnFor(t, jobs, userID, 100*time.Millisecond)
	require.Len(t, stale, 1)
	time.Sleep(250 * time.Millisecond) // the lease runs out

	owner := claimOwnFor(t, jobs, userID, time.Minute)
	require.Len(t, owner, 1, "an expired lease is claimable by another instance")
	require.Equal(t, stale[0].ID, owner[0].ID)

	done, err := jobs.Complete(ctx, stale[0])
	assert.ErrorIs(t, err, model.ErrLeaseLost)
	assert.False(t, done)
	_, _, locked, found := jobRow(t, db, owner[0].ID)
	assert.True(t, found, "the new owner's job must survive the stale completion")
	assert.True(t, locked, "and stay leased to the new owner")

	done, err = jobs.Complete(ctx, owner[0])
	require.NoError(t, err)
	assert.True(t, done, "the real owner still completes normally")
}

func TestFail_AStaleHolderCannotFailAReclaimedJob(t *testing.T) {
	db := testDB(t)
	jobs := repository.NewJobRepository(db, zap.NewNop())
	ctx := context.Background()
	userID := newUser(t, db)
	configID := newTrackConfig(t, db)

	require.NoError(t, jobs.EnqueueRescore(ctx, userID, configID, nil))
	stale := claimOwnFor(t, jobs, userID, 100*time.Millisecond)
	require.Len(t, stale, 1)
	time.Sleep(250 * time.Millisecond)
	owner := claimOwnFor(t, jobs, userID, time.Minute)
	require.Len(t, owner, 1)

	// maxAttempts 1 would mark the job failed for good if the stale holder's
	// report were accepted.
	gaveUp, err := jobs.Fail(ctx, stale[0], errors.New("too slow"), 1, time.Second)
	assert.ErrorIs(t, err, model.ErrLeaseLost)
	assert.False(t, gaveUp)

	status, attempts, locked, found := jobRow(t, db, owner[0].ID)
	require.True(t, found)
	assert.Equal(t, "pending", status, "the new owner's job must not be failed by the old one")
	assert.Equal(t, 2, attempts)
	assert.True(t, locked, "still leased to the new owner")
}

// The fence compares the lease itself, so a job released and claimed again
// (which restarts the attempt count) cannot be mistaken for the stale claim.
func TestComplete_AStaleHolderIsFencedEvenAfterAReleaseResetsAttempts(t *testing.T) {
	db := testDB(t)
	jobs := repository.NewJobRepository(db, zap.NewNop())
	ctx := context.Background()
	userID := newUser(t, db)
	configID := newTrackConfig(t, db)

	require.NoError(t, jobs.EnqueueRescore(ctx, userID, configID, nil))
	stale := claimOwnFor(t, jobs, userID, 100*time.Millisecond)
	require.Len(t, stale, 1)
	time.Sleep(250 * time.Millisecond)

	second := claimOwnFor(t, jobs, userID, time.Minute)
	require.Len(t, second, 1)
	require.NoError(t, jobs.EnqueueRescore(ctx, userID, configID, nil)) // re-requested mid-run
	done, err := jobs.Complete(ctx, second[0])                          // releases, attempts back to 0
	require.NoError(t, err)
	require.False(t, done)
	third := claimOwnFor(t, jobs, userID, time.Minute)
	require.Len(t, third, 1)
	require.Equal(t, stale[0].Attempts, third[0].Attempts, "attempt counts collide, as they would under an attempts-based fence")

	_, err = jobs.Complete(ctx, stale[0])
	assert.ErrorIs(t, err, model.ErrLeaseLost)
	_, _, _, found := jobRow(t, db, third[0].ID)
	assert.True(t, found)
}

// Many instances polling at once: every job is taken by exactly one of them and
// completed exactly once, with no job skipped or double-run. This is the
// property SKIP LOCKED and the lease exist to give, so it is checked with real
// concurrent connections rather than reasoned about.
func TestClaim_ManyInstancesNeverShareAJob(t *testing.T) {
	db := testDB(t)
	jobs := repository.NewJobRepository(db, zap.NewNop())
	ctx := context.Background()
	userID := newUser(t, db)

	const total = 30
	want := map[int64]bool{}
	for i := 0; i < total; i++ {
		require.NoError(t, jobs.EnqueueRescore(ctx, userID, newTrackConfig(t, db), nil))
	}

	var (
		mu       sync.Mutex
		claimed  = map[int64]int{}
		finished = map[int64]int{}
		wg       sync.WaitGroup
	)
	for instance := 0; instance < 8; instance++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for idle := 0; idle < 3; {
				got, err := jobs.Claim(ctx, 3, time.Minute)
				if err != nil {
					t.Error(err)
					return
				}
				var own []model.AnalysisJob
				for _, j := range got {
					if j.UserID == userID {
						own = append(own, j)
					} else {
						// Another test's job, taken by accident: hand it back.
						_, _ = jobs.Fail(ctx, j, errors.New("not mine"), 99, 0)
					}
				}
				if len(own) == 0 {
					idle++
					time.Sleep(5 * time.Millisecond)
					continue
				}
				idle = 0
				for _, j := range own {
					mu.Lock()
					claimed[j.ID]++
					mu.Unlock()
					done, err := jobs.Complete(ctx, j)
					if err != nil {
						t.Error(err)
						return
					}
					if done {
						mu.Lock()
						finished[j.ID]++
						mu.Unlock()
					}
				}
			}
		}()
	}
	wg.Wait()

	assert.Len(t, claimed, total, "every job was taken")
	for id, n := range claimed {
		want[id] = true
		assert.Equal(t, 1, n, "job %d was claimed by more than one instance", id)
		assert.Equal(t, 1, finished[id], "job %d was not completed exactly once", id)
	}
	assert.Empty(t, ownJobs(t, db, userID), "nothing left behind")
}

// Two requests carrying one chunk arrive together — a client retry overlapping
// its original. Exactly one lands it, the samples exist once, and the other
// reports a replay rather than failing.
func TestIngestBackfillChunk_ConcurrentReplaysLandExactlyOnce(t *testing.T) {
	db := testDB(t)
	repo := repository.NewTelemetryRepository(db, zap.NewNop())
	ctx := context.Background()
	userID := newUser(t, db)
	uploadID := "recording-" + uuid.NewString()
	base := time.Now().UTC().Truncate(time.Second)
	sess, err := repo.CreateBackfillSession(ctx, userID, nil, nil, model.SessionTypeCircuit, base, &uploadID)
	require.NoError(t, err)

	const racers = 8
	var (
		landedCount atomic.Int32
		wg          sync.WaitGroup
		start       = make(chan struct{})
	)
	for i := 0; i < racers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			landed, err := repo.IngestBackfillChunk(ctx, sess.ID, 0, map[int]time.Time{1: base, 2: base}, append(
				ingestRows(sess.ID, 1, 50, base), ingestRows(sess.ID, 2, 50, base.Add(time.Minute))...))
			if err != nil {
				t.Error(err)
				return
			}
			if landed {
				landedCount.Add(1)
			}
		}()
	}
	close(start)
	wg.Wait()

	assert.Equal(t, int32(1), landedCount.Load(), "exactly one racer lands the chunk")
	assert.Equal(t, 100, countSamples(t, db, sess.ID), "and its samples exist once")
	var lapRows int
	require.NoError(t, db.Get(&lapRows, `SELECT COUNT(*) FROM laps WHERE session_id = $1`, sess.ID))
	assert.Equal(t, 2, lapRows)
}

// Different chunks of one session landing together share lap rows. They must
// neither deadlock nor create a lap twice.
func TestIngestBackfillChunk_ConcurrentChunksShareLapsWithoutDeadlock(t *testing.T) {
	db := testDB(t)
	repo := repository.NewTelemetryRepository(db, zap.NewNop())
	ctx := context.Background()
	userID := newUser(t, db)
	uploadID := "recording-" + uuid.NewString()
	base := time.Now().UTC().Truncate(time.Second)
	sess, err := repo.CreateBackfillSession(ctx, userID, nil, nil, model.SessionTypeCircuit, base, &uploadID)
	require.NoError(t, err)

	const chunks = 8
	var wg sync.WaitGroup
	for c := 0; c < chunks; c++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			// Every chunk touches every lap, declared in the same map.
			laps := map[int]time.Time{1: base, 2: base, 3: base, 4: base}
			var rows []model.TelemetrySample
			for lap := 1; lap <= 4; lap++ {
				rows = append(rows, ingestRows(sess.ID, lap, 5, base.Add(time.Duration(c)*time.Minute))...)
			}
			if _, err := repo.IngestBackfillChunk(ctx, sess.ID, c, laps, rows); err != nil {
				t.Errorf("chunk %d: %v", c, err)
			}
		}()
	}
	wg.Wait()

	assert.Equal(t, chunks*4*5, countSamples(t, db, sess.ID))
	var lapRows int
	require.NoError(t, db.Get(&lapRows, `SELECT COUNT(*) FROM laps WHERE session_id = $1`, sess.ID))
	assert.Equal(t, 4, lapRows, "each lap exists once however many chunks touched it")
}

// The first-seen race, with real connections: many requests for one new upload
// id. The unique index admits one; the rest are told they conflicted.
func TestCreateBackfillSession_ConcurrentFirstUploadsConflictCleanly(t *testing.T) {
	db := testDB(t)
	repo := repository.NewTelemetryRepository(db, zap.NewNop())
	ctx := context.Background()
	userID := newUser(t, db)
	uploadID := "recording-" + uuid.NewString()

	const racers = 8
	var (
		created, conflicted atomic.Int32
		wg                  sync.WaitGroup
		start               = make(chan struct{})
	)
	for i := 0; i < racers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, err := repo.CreateBackfillSession(ctx, userID, nil, nil, model.SessionTypeCircuit, time.Now().UTC(), &uploadID)
			switch {
			case err == nil:
				created.Add(1)
			case errors.Is(err, model.ErrConflict):
				conflicted.Add(1)
			default:
				t.Errorf("unexpected error: %v", err)
			}
		}()
	}
	close(start)
	wg.Wait()

	assert.Equal(t, int32(1), created.Load())
	assert.Equal(t, int32(racers-1), conflicted.Load(), "every loser sees a conflict, never a raw database error")
	found, err := repo.FindSessionByUploadID(ctx, userID, uploadID)
	require.NoError(t, err, "and the winner is findable, so a loser can adopt it")
	assert.NotNil(t, found)
}
