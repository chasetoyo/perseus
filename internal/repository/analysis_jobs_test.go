package repository_test

import (
	"context"
	"errors"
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
