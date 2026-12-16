package repository_test

import (
	"context"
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

// Personal bests carry more hand-written SQL than anything else in the
// analysis layer, and three pieces of it cannot be tested any other way:
// the NULLS NOT DISTINCT unique constraint that makes a vehicle-less best
// conflict with itself, the WHERE on the DO UPDATE that keeps whichever lap is
// quicker, and the single-statement recompute that re-derives a best from the
// laps that remain after a session is deleted.

// newTrackConfig inserts a track and one configuration to hang bests off.
func newTrackConfig(t *testing.T, db *sqlx.DB) uuid.UUID {
	t.Helper()
	trackID, configID := uuid.New(), uuid.New()

	_, err := db.Exec(
		`INSERT INTO tracks (id, name, country) VALUES ($1, $2, $3)`,
		trackID, "PB Test Raceway "+trackID.String()[:8], "USA")
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = db.Exec(`DELETE FROM tracks WHERE id = $1`, trackID) })

	_, err = db.Exec(
		`INSERT INTO track_configs (id, track_id, name) VALUES ($1, $2, $3)`,
		configID, trackID, "Full Course")
	require.NoError(t, err)
	return configID
}

// closedSession creates a session at a configuration with one closed lap of the
// given duration and quality, and returns both.
func closedSession(t *testing.T, db *sqlx.DB, repo repository.TelemetryRepository, userID, configID uuid.UUID, vehicleID *uuid.UUID, durationMS int, quality string) (*model.Session, model.Lap) {
	t.Helper()
	ctx := context.Background()

	started := time.Now().UTC()
	sess, err := repo.CreateSession(ctx, userID, &configID, vehicleID,
		model.SessionTypeCircuit, model.SessionStatusClosed, started)
	require.NoError(t, err)

	lap, err := repo.CreateLap(ctx, sess.ID, 1, started)
	require.NoError(t, err)
	require.NoError(t, repo.CloseLap(ctx, lap.ID, started.Add(time.Duration(durationMS)*time.Millisecond)))

	_, err = db.Exec(`UPDATE laps SET quality = $2 WHERE id = $1`, lap.ID, quality)
	require.NoError(t, err)

	stored, err := repo.GetLapBySessionAndNumber(ctx, sess.ID, 1)
	require.NoError(t, err)
	return sess, *stored
}

// endOfTodayUTC is "later today" without ever being tomorrow. Benchmarks read
// the session's own UTC day from laps and earlier days from rollups, so a test
// that uses now+1h silently switches branches when it runs near midnight UTC.
func endOfTodayUTC() time.Time {
	return time.Now().UTC().Truncate(24 * time.Hour).Add(24*time.Hour - time.Nanosecond)
}

func bestFor(userID, configID uuid.UUID, vehicleID *uuid.UUID, lap model.Lap, sessionID uuid.UUID, durationMS int) model.PersonalBest {
	return model.PersonalBest{
		ID:            uuid.New(),
		UserID:        userID,
		TrackConfigID: configID,
		VehicleID:     vehicleID,
		LapID:         lap.ID,
		SessionID:     sessionID,
		DurationMS:    durationMS,
		AchievedAt:    time.Now().UTC(),
	}
}

func TestUpsertPersonalBest_KeepsTheQuickerLap(t *testing.T) {
	db := testDB(t)
	telemetry := repository.NewTelemetryRepository(db, zap.NewNop())
	repo := repository.NewProgressRepository(db, zap.NewNop())
	ctx := context.Background()

	userID := newUser(t, db)
	configID := newTrackConfig(t, db)

	slowSession, slowLap := closedSession(t, db, telemetry, userID, configID, nil, 92_000, model.LapQualityClean)
	fastSession, fastLap := closedSession(t, db, telemetry, userID, configID, nil, 88_000, model.LapQualityClean)

	changed, err := repo.UpsertPersonalBest(ctx, bestFor(userID, configID, nil, slowLap, slowSession.ID, 92_000))
	require.NoError(t, err)
	assert.True(t, changed)

	// Beating it replaces it.
	changed, err = repo.UpsertPersonalBest(ctx, bestFor(userID, configID, nil, fastLap, fastSession.ID, 88_000))
	require.NoError(t, err)
	assert.True(t, changed)

	// Failing to beat it does not, and reports as much. The comparison lives
	// in the WHERE of the DO UPDATE so two summaries finishing at once cannot
	// both read the old best and both decide they beat it.
	changed, err = repo.UpsertPersonalBest(ctx, bestFor(userID, configID, nil, slowLap, slowSession.ID, 92_000))
	require.NoError(t, err)
	assert.False(t, changed)

	stored, err := repo.GetPersonalBest(ctx, userID, configID, nil)
	require.NoError(t, err)
	assert.Equal(t, 88_000, stored.DurationMS)
	assert.Equal(t, fastLap.ID, stored.LapID)
}

// Without NULLS NOT DISTINCT every vehicle-less best would insert as a new row,
// because SQL treats two NULLs as different values and the ON CONFLICT target
// would never fire.
func TestUpsertPersonalBest_VehicleLessBestConflictsWithItself(t *testing.T) {
	db := testDB(t)
	telemetry := repository.NewTelemetryRepository(db, zap.NewNop())
	repo := repository.NewProgressRepository(db, zap.NewNop())
	ctx := context.Background()

	userID := newUser(t, db)
	configID := newTrackConfig(t, db)

	first, firstLap := closedSession(t, db, telemetry, userID, configID, nil, 92_000, model.LapQualityClean)
	second, secondLap := closedSession(t, db, telemetry, userID, configID, nil, 90_000, model.LapQualityClean)

	_, err := repo.UpsertPersonalBest(ctx, bestFor(userID, configID, nil, firstLap, first.ID, 92_000))
	require.NoError(t, err)
	_, err = repo.UpsertPersonalBest(ctx, bestFor(userID, configID, nil, secondLap, second.ID, 90_000))
	require.NoError(t, err)

	var count int
	require.NoError(t, db.Get(&count,
		`SELECT COUNT(*) FROM personal_bests WHERE user_id = $1 AND track_config_id = $2`,
		userID, configID))
	assert.Equal(t, 1, count, "a driver holds at most one vehicle-less best per configuration")
}

func TestListConfigBestsExcludesTheNamedSession(t *testing.T) {
	db := testDB(t)
	telemetry := repository.NewTelemetryRepository(db, zap.NewNop())
	repo := repository.NewProgressRepository(db, zap.NewNop())
	ctx := context.Background()

	userID := newUser(t, db)
	configID := newTrackConfig(t, db)

	earlier, _ := closedSession(t, db, telemetry, userID, configID, nil, 92_000, model.LapQualityClean)
	current, _ := closedSession(t, db, telemetry, userID, configID, nil, 88_000, model.LapQualityClean)

	// Scoring the current session must not see its own laps, or it would be
	// benchmarked against itself and score exactly the midpoint forever.
	bests, err := repo.ListConfigBestsBefore(ctx, userID, configID, current.ID, current.StartedAt)
	require.NoError(t, err)
	require.Len(t, bests, 1)
	assert.Equal(t, 92_000, bests[0].DurationMS)
	assert.Equal(t, earlier.ID, bests[0].SessionID)
}

func TestListConfigBestsIgnoresLapsThatAreNotClean(t *testing.T) {
	db := testDB(t)
	telemetry := repository.NewTelemetryRepository(db, zap.NewNop())
	repo := repository.NewProgressRepository(db, zap.NewNop())
	ctx := context.Background()

	userID := newUser(t, db)
	configID := newTrackConfig(t, db)

	closedSession(t, db, telemetry, userID, configID, nil, 70_000, model.LapQualityIncident)
	closedSession(t, db, telemetry, userID, configID, nil, 90_000, model.LapQualityClean)

	bests, err := repo.ListConfigBestsBefore(ctx, userID, configID, uuid.New(), endOfTodayUTC())
	require.NoError(t, err)
	require.Len(t, bests, 1)
	assert.Equal(t, 90_000, bests[0].DurationMS,
		"a benchmark the driver could never legitimately beat is worse than none")
}

// Recompute rather than cascade: tidying up one session must not erase a
// driver's benchmark at a track where they still hold the second-quickest lap
// they ever drove there.
func TestRecomputePersonalBestsAfterDelete(t *testing.T) {
	db := testDB(t)
	telemetry := repository.NewTelemetryRepository(db, zap.NewNop())
	repo := repository.NewProgressRepository(db, zap.NewNop())
	ctx := context.Background()

	userID := newUser(t, db)
	configID := newTrackConfig(t, db)

	slowSession, slowLap := closedSession(t, db, telemetry, userID, configID, nil, 92_000, model.LapQualityClean)
	fastSession, fastLap := closedSession(t, db, telemetry, userID, configID, nil, 88_000, model.LapQualityClean)

	_, err := repo.UpsertPersonalBest(ctx, bestFor(userID, configID, nil, slowLap, slowSession.ID, 92_000))
	require.NoError(t, err)
	_, err = repo.UpsertPersonalBest(ctx, bestFor(userID, configID, nil, fastLap, fastSession.ID, 88_000))
	require.NoError(t, err)

	require.NoError(t, telemetry.DeleteSession(ctx, fastSession.ID))
	require.NoError(t, repo.RecomputePersonalBestsForSession(ctx, fastSession.ID))

	stored, err := repo.GetPersonalBest(ctx, userID, configID, nil)
	require.NoError(t, err)
	assert.Equal(t, 92_000, stored.DurationMS,
		"the driver still holds the slower lap, so it becomes the best again")
	assert.Equal(t, slowSession.ID, stored.SessionID)
}

func TestRecomputePersonalBests_NoRemainingLapsRemovesTheBest(t *testing.T) {
	db := testDB(t)
	telemetry := repository.NewTelemetryRepository(db, zap.NewNop())
	repo := repository.NewProgressRepository(db, zap.NewNop())
	ctx := context.Background()

	userID := newUser(t, db)
	configID := newTrackConfig(t, db)

	only, lap := closedSession(t, db, telemetry, userID, configID, nil, 90_000, model.LapQualityClean)
	_, err := repo.UpsertPersonalBest(ctx, bestFor(userID, configID, nil, lap, only.ID, 90_000))
	require.NoError(t, err)

	require.NoError(t, telemetry.DeleteSession(ctx, only.ID))
	require.NoError(t, repo.RecomputePersonalBestsForSession(ctx, only.ID))

	_, err = repo.GetPersonalBest(ctx, userID, configID, nil)
	assert.ErrorIs(t, err, model.ErrNotFound)
}

func TestListPersonalBestsJoinsNames(t *testing.T) {
	db := testDB(t)
	telemetry := repository.NewTelemetryRepository(db, zap.NewNop())
	repo := repository.NewProgressRepository(db, zap.NewNop())
	ctx := context.Background()

	userID := newUser(t, db)
	configID := newTrackConfig(t, db)
	sess, lap := closedSession(t, db, telemetry, userID, configID, nil, 90_000, model.LapQualityClean)

	_, err := repo.UpsertPersonalBest(ctx, bestFor(userID, configID, nil, lap, sess.ID, 90_000))
	require.NoError(t, err)

	bests, err := repo.ListPersonalBests(ctx, userID)
	require.NoError(t, err)
	require.Len(t, bests, 1)

	assert.Equal(t, "Full Course", bests[0].ConfigName)
	assert.Contains(t, bests[0].TrackName, "PB Test Raceway")
	assert.Equal(t, 1, bests[0].LapNumber)
	assert.Nil(t, bests[0].VehicleName, "a session with no vehicle joins to no name")
	assert.Equal(t, 90_000, bests[0].DurationMS)
}

func TestListProgressGroupsBySessionAndSkipsDirtyOnes(t *testing.T) {
	db := testDB(t)
	telemetry := repository.NewTelemetryRepository(db, zap.NewNop())
	repo := repository.NewProgressRepository(db, zap.NewNop())
	ctx := context.Background()

	userID := newUser(t, db)
	configID := newTrackConfig(t, db)

	closedSession(t, db, telemetry, userID, configID, nil, 93_000, model.LapQualityClean)
	closedSession(t, db, telemetry, userID, configID, nil, 90_000, model.LapQualityClean)
	// A session spent entirely in traffic is not evidence about pace, and
	// plotting it would show a regression the driver did not have.
	closedSession(t, db, telemetry, userID, configID, nil, 120_000, model.LapQualityTraffic)

	points, err := repo.ListProgress(ctx, userID, configID, nil, false)
	require.NoError(t, err)
	require.Len(t, points, 2)

	for _, p := range points {
		assert.Equal(t, 1, p.CleanLapCount)
		assert.NotEqual(t, uuid.Nil, p.LapID)
		assert.False(t, p.SessionDate.IsZero())
	}

	// Oldest first, so the client plots left to right without sorting.
	assert.True(t, points[0].SessionDate.Before(points[1].SessionDate) ||
		points[0].SessionDate.Equal(points[1].SessionDate))
}

// ── Bests never outlive their session ────────────────────────────────────────

// Deleting a session re-elects its best in the same transaction. There is no
// second step left for a caller to forget or for a failure to skip.
func TestDeleteSession_ReelectsTheBestOnItsOwn(t *testing.T) {
	db := testDB(t)
	telemetry := repository.NewTelemetryRepository(db, zap.NewNop())
	repo := repository.NewProgressRepository(db, zap.NewNop())
	ctx := context.Background()

	userID := newUser(t, db)
	configID := newTrackConfig(t, db)
	slow, slowLap := closedSession(t, db, telemetry, userID, configID, nil, 92_000, model.LapQualityClean)
	fast, fastLap := closedSession(t, db, telemetry, userID, configID, nil, 88_000, model.LapQualityClean)
	_, err := repo.UpsertPersonalBest(ctx, bestFor(userID, configID, nil, slowLap, slow.ID, 92_000))
	require.NoError(t, err)
	_, err = repo.UpsertPersonalBest(ctx, bestFor(userID, configID, nil, fastLap, fast.ID, 88_000))
	require.NoError(t, err)

	require.NoError(t, telemetry.DeleteSession(ctx, fast.ID))

	stored, err := repo.GetPersonalBest(ctx, userID, configID, nil)
	require.NoError(t, err)
	assert.Equal(t, slow.ID, stored.SessionID)
	assert.Equal(t, 92_000, stored.DurationMS)

	var left int
	require.NoError(t, db.Get(&left,
		`SELECT COUNT(*) FROM personal_bests WHERE session_id = $1`, fast.ID))
	assert.Zero(t, left, "no row may still point at the deleted session")
}

// A summary that finishes after its session was deleted must not plant a best
// for it.
func TestUpsertPersonalBest_RefusesADeletedSession(t *testing.T) {
	db := testDB(t)
	telemetry := repository.NewTelemetryRepository(db, zap.NewNop())
	repo := repository.NewProgressRepository(db, zap.NewNop())
	ctx := context.Background()

	userID := newUser(t, db)
	configID := newTrackConfig(t, db)
	sess, lap := closedSession(t, db, telemetry, userID, configID, nil, 90_000, model.LapQualityClean)
	require.NoError(t, telemetry.DeleteSession(ctx, sess.ID))

	changed, err := repo.UpsertPersonalBest(ctx, bestFor(userID, configID, nil, lap, sess.ID, 90_000))
	require.NoError(t, err)
	assert.False(t, changed)

	_, err = repo.GetPersonalBest(ctx, userID, configID, nil)
	assert.ErrorIs(t, err, model.ErrNotFound)
}

// A leftover from an older build — a best whose session is deleted — is never
// shown, whether listed or looked up for a delta.
func TestPersonalBestReads_SkipALeftoverFromADeletedSession(t *testing.T) {
	db := testDB(t)
	telemetry := repository.NewTelemetryRepository(db, zap.NewNop())
	repo := repository.NewProgressRepository(db, zap.NewNop())
	ctx := context.Background()

	userID := newUser(t, db)
	configID := newTrackConfig(t, db)
	sess, lap := closedSession(t, db, telemetry, userID, configID, nil, 90_000, model.LapQualityClean)
	_, err := repo.UpsertPersonalBest(ctx, bestFor(userID, configID, nil, lap, sess.ID, 90_000))
	require.NoError(t, err)

	// Deleted the way the old code could leave it: the session flagged, the
	// best untouched.
	_, err = db.Exec(`UPDATE sessions SET deleted = true, deleted_at = NOW() WHERE id = $1`, sess.ID)
	require.NoError(t, err)

	_, err = repo.GetPersonalBest(ctx, userID, configID, nil)
	assert.ErrorIs(t, err, model.ErrNotFound)

	bests, err := repo.ListPersonalBests(ctx, userID)
	require.NoError(t, err)
	assert.Empty(t, bests)
}

// Deleting an account deletes every session, so every best goes with them; a
// restored account starts with neither.
func TestSoftDeleteUser_ClearsPersonalBests(t *testing.T) {
	db := testDB(t)
	telemetry := repository.NewTelemetryRepository(db, zap.NewNop())
	repo := repository.NewProgressRepository(db, zap.NewNop())
	users := repository.NewUserRepository(db, zap.NewNop())
	ctx := context.Background()

	userID := newUser(t, db)
	configID := newTrackConfig(t, db)
	sess, lap := closedSession(t, db, telemetry, userID, configID, nil, 90_000, model.LapQualityClean)
	_, err := repo.UpsertPersonalBest(ctx, bestFor(userID, configID, nil, lap, sess.ID, 90_000))
	require.NoError(t, err)

	require.NoError(t, users.SoftDelete(ctx, userID))
	_, err = users.Restore(ctx, userID)
	require.NoError(t, err)

	var left int
	require.NoError(t, db.Get(&left, `SELECT COUNT(*) FROM personal_bests WHERE user_id = $1`, userID))
	assert.Zero(t, left)
	bests, err := repo.ListPersonalBests(ctx, userID)
	require.NoError(t, err)
	assert.Empty(t, bests)
}

// Progress and its improvement figure are read live, so a deleted session
// drops out of them the moment it is deleted — nothing to recompute.
func TestListProgress_DropsADeletedSession(t *testing.T) {
	db := testDB(t)
	telemetry := repository.NewTelemetryRepository(db, zap.NewNop())
	repo := repository.NewProgressRepository(db, zap.NewNop())
	ctx := context.Background()

	userID := newUser(t, db)
	configID := newTrackConfig(t, db)
	kept, _ := closedSession(t, db, telemetry, userID, configID, nil, 92_000, model.LapQualityClean)
	gone, _ := closedSession(t, db, telemetry, userID, configID, nil, 88_000, model.LapQualityClean)
	require.NoError(t, telemetry.DeleteSession(ctx, gone.ID))

	points, err := repo.ListProgress(ctx, userID, configID, nil, false)
	require.NoError(t, err)
	require.Len(t, points, 1)
	assert.Equal(t, kept.ID, points[0].SessionID)
}
