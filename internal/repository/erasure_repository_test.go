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

// newOwnTrack gives a driver a track of their own with one layout.
func newOwnTrack(t *testing.T, db *sqlx.DB, userID uuid.UUID) (trackID, configID uuid.UUID) {
	t.Helper()
	trackID = uuid.New()
	_, err := db.Exec(`INSERT INTO tracks (id, name, user_id, official) VALUES ($1, $2, $3, false)`,
		trackID, "Own "+trackID.String(), userID)
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = db.Exec(`DELETE FROM tracks WHERE id = $1`, trackID) })
	return trackID, newLayout(t, db, trackID, userID)
}

func newLayout(t *testing.T, db *sqlx.DB, trackID, userID uuid.UUID) uuid.UUID {
	t.Helper()
	id := uuid.New()
	_, err := db.Exec(`INSERT INTO track_configs (id, track_id, name, official, created_by) VALUES ($1, $2, $4, false, $3)`,
		id, trackID, userID, "Layout "+id.String())
	require.NoError(t, err)
	return id
}

func rows(t *testing.T, db *sqlx.DB, table, column string, id uuid.UUID) (n int) {
	t.Helper()
	require.NoError(t, db.Get(&n, `SELECT count(*) FROM `+table+` WHERE `+column+` = $1`, id))
	return n
}

// age moves a deletion into the past.
func age(t *testing.T, db *sqlx.DB, table string, id uuid.UUID, days int) {
	t.Helper()
	_, err := db.Exec(`UPDATE `+table+` SET deleted = true, deleted_at = now() - make_interval(days => $2) WHERE id = $1`, id, days)
	require.NoError(t, err)
}

func TestErase_SessionsAndTracks(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	repo := repository.NewErasureRepository(db)
	telemetry := repository.NewTelemetryRepository(db, zap.NewNop())
	userID := newUser(t, db)
	before := time.Now().Add(-28 * 24 * time.Hour)

	usedTrack, usedConfig := newOwnTrack(t, db, userID)
	unusedTrack, unusedConfig := newOwnTrack(t, db, userID)
	catalogConfig := newTrackConfig(t, db)
	var catalogTrack uuid.UUID
	require.NoError(t, db.Get(&catalogTrack, `UPDATE tracks SET official = true
		WHERE id = (SELECT track_id FROM track_configs WHERE id = $1) RETURNING id`, catalogConfig))

	kept := sessionAt(t, db, telemetry, userID, usedConfig, day(2026, 8, 3), 91_000)
	recent := sessionAt(t, db, telemetry, userID, usedConfig, day(2026, 8, 4), 92_000)
	old := sessionAt(t, db, telemetry, userID, unusedConfig, day(2026, 8, 5), 93_000)
	age(t, db, "sessions", recent.ID, 27)
	age(t, db, "sessions", old.ID, 29)
	for _, id := range []uuid.UUID{usedTrack, unusedTrack, catalogTrack} {
		age(t, db, "tracks", id, 29)
	}

	due, err := repo.DeletedSessions(ctx, before, 1000)
	require.NoError(t, err)
	assert.Contains(t, due, old.ID)
	assert.NotContains(t, due, recent.ID)
	assert.NotContains(t, due, kept.ID)
	for _, id := range []uuid.UUID{old.ID, recent.ID, kept.ID} {
		require.NoError(t, repo.EraseSession(ctx, id, before))
	}
	assert.Equal(t, 0, rows(t, db, "sessions", "id", old.ID))
	assert.Equal(t, 0, rows(t, db, "laps", "session_id", old.ID))
	assert.Equal(t, 1, rows(t, db, "sessions", "id", recent.ID), "still in its waiting period")
	assert.Equal(t, 1, rows(t, db, "sessions", "id", kept.ID), "never deleted")

	_, err = repo.EraseTracksAndVehicles(ctx, before)
	require.NoError(t, err)
	assert.Equal(t, 0, rows(t, db, "tracks", "id", unusedTrack))
	assert.Equal(t, 1, rows(t, db, "tracks", "id", usedTrack), "a session the driver kept needs it")
	assert.Equal(t, 1, rows(t, db, "tracks", "id", catalogTrack), "the catalog is never erased")
}

func TestErase_User(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	repo := repository.NewErasureRepository(db)
	telemetry := repository.NewTelemetryRepository(db, zap.NewNop())
	users := repository.NewUserRepository(db, zap.NewNop())
	userID, otherID := newUser(t, db), newUser(t, db)
	before := time.Now().Add(-28 * 24 * time.Hour)

	trackID, configID := newOwnTrack(t, db, userID)
	otherTrack, otherConfig := newOwnTrack(t, db, otherID)
	onAnother := newLayout(t, db, otherTrack, userID)
	sess := sessionAt(t, db, telemetry, userID, configID, day(2026, 8, 3), 91_000)
	otherSess := sessionAt(t, db, telemetry, otherID, otherConfig, day(2026, 8, 3), 91_000)
	_, err := db.Exec(`INSERT INTO profiles (user_id, username) VALUES ($1, $2)`, userID, "u"+userID.String())
	require.NoError(t, err)

	listed := func() bool {
		due, err := repo.DeletedUsers(ctx, before, 1000)
		require.NoError(t, err)
		for _, u := range due {
			if u.ID == userID {
				return true
			}
		}
		return false
	}

	require.NoError(t, users.SoftDelete(ctx, userID))
	assert.False(t, listed(), "still in its waiting period")
	require.NoError(t, repo.EraseUser(ctx, userID, before))
	assert.Equal(t, 1, rows(t, db, "users", "id", userID))

	age(t, db, "users", userID, 29)
	assert.False(t, listed(), "its sessions go first")
	age(t, db, "sessions", sess.ID, 29)
	require.NoError(t, repo.EraseSession(ctx, sess.ID, before))
	assert.True(t, listed())

	require.NoError(t, repo.EraseUser(ctx, userID, before))
	assert.Equal(t, 0, rows(t, db, "users", "id", userID))
	assert.Equal(t, 0, rows(t, db, "profiles", "user_id", userID))
	assert.Equal(t, 0, rows(t, db, "tracks", "id", trackID))
	assert.Equal(t, 0, rows(t, db, "track_configs", "id", onAnother), "nor a layout left without an owner")
	assert.Equal(t, 1, rows(t, db, "track_configs", "id", otherConfig))
	assert.Equal(t, 1, rows(t, db, "sessions", "id", otherSess.ID), "another driver's data is left alone")
}

func TestErase_ProblemReports(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	userID := newUser(t, db)
	reports := repository.NewProblemReportRepository(db)
	require.NoError(t, reports.Create(ctx, userID, model.ProblemReportInput{ID: uuid.New(), Message: "No GPS", Log: "line"}))

	repo := repository.NewErasureRepository(db)
	_, err := repo.EraseProblemReports(ctx, time.Now().Add(-90*24*time.Hour))
	require.NoError(t, err)
	assert.Equal(t, 1, rows(t, db, "problem_reports", "user_id", userID))

	_, err = db.Exec(`UPDATE problem_reports SET created_at = now() - interval '91 days' WHERE user_id = $1`, userID)
	require.NoError(t, err)
	_, err = repo.EraseProblemReports(ctx, time.Now().Add(-90*24*time.Hour))
	require.NoError(t, err)
	assert.Equal(t, 0, rows(t, db, "problem_reports", "user_id", userID))
}
