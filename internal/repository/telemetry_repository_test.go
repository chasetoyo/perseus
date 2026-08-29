package repository_test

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
)

// The backfill repository methods are hand-written SQL, and the service tests
// exercise them through a fake that cannot catch a typo in a column name or a
// wrong ON CONFLICT target. These run the real statements.
//
// Skipped unless TEST_DATABASE_URL points at a migrated database, so the
// ordinary `go test ./...` stays hermetic:
//
//	TEST_DATABASE_URL=postgres://postgres@127.0.0.1:5432/perseus_test?sslmode=disable go test ./internal/repository/
func testDB(t *testing.T) *sqlx.DB {
	t.Helper()
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set; skipping repository integration tests")
	}
	db, err := sqlx.Connect("pgx", dsn)
	require.NoError(t, err, "connect to test database")
	t.Cleanup(func() { _ = db.Close() })
	return db
}

// newUser inserts a user to hang sessions off, since sessions.user_id is a
// foreign key.
func newUser(t *testing.T, db *sqlx.DB) uuid.UUID {
	t.Helper()
	id := uuid.New()
	_, err := db.Exec(`INSERT INTO users (id, firebase_auth_id) VALUES ($1, $2)`, id, "uid-"+id.String())
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = db.Exec(`DELETE FROM users WHERE id = $1`, id) })
	return id
}

func TestCreateAndFindBackfillSessionByUploadID(t *testing.T) {
	db := testDB(t)
	repo := repository.NewTelemetryRepository(db, zap.NewNop())
	ctx := context.Background()
	userID := newUser(t, db)
	uploadID := "recording-" + uuid.NewString()

	created, err := repo.CreateBackfillSession(ctx, userID, nil, nil, model.SessionTypeCircuit, time.Now().UTC(), &uploadID)
	require.NoError(t, err)
	require.NotNil(t, created.UploadID)
	assert.Equal(t, uploadID, *created.UploadID)
	assert.Equal(t, model.SessionStatusHistorical, created.Status)

	found, err := repo.FindSessionByUploadID(ctx, userID, uploadID)
	require.NoError(t, err)
	assert.Equal(t, created.ID, found.ID)

	_, err = repo.FindSessionByUploadID(ctx, userID, "never-uploaded")
	assert.ErrorIs(t, err, model.ErrNotFound)

	// Another user's identically-named upload is a different recording: ids
	// come from device-local rows and only have to be unique per user.
	otherUser := newUser(t, db)
	_, err = repo.FindSessionByUploadID(ctx, otherUser, uploadID)
	assert.ErrorIs(t, err, model.ErrNotFound)
}

func TestClaimBackfillChunkIsOnceOnly(t *testing.T) {
	db := testDB(t)
	repo := repository.NewTelemetryRepository(db, zap.NewNop())
	ctx := context.Background()
	userID := newUser(t, db)
	uploadID := "recording-" + uuid.NewString()

	sess, err := repo.CreateBackfillSession(ctx, userID, nil, nil, model.SessionTypeCircuit, time.Now().UTC(), &uploadID)
	require.NoError(t, err)

	claimed, err := repo.ClaimBackfillChunk(ctx, sess.ID, 0)
	require.NoError(t, err)
	assert.True(t, claimed, "the first attempt claims the chunk")

	// The retry a client makes when it cannot tell whether the request landed.
	claimed, err = repo.ClaimBackfillChunk(ctx, sess.ID, 0)
	require.NoError(t, err)
	assert.False(t, claimed, "a replayed chunk must not claim again")

	// A different chunk of the same upload is unrelated.
	claimed, err = repo.ClaimBackfillChunk(ctx, sess.ID, 1)
	require.NoError(t, err)
	assert.True(t, claimed)
}

func TestLapBoundsAndSetLapBounds(t *testing.T) {
	db := testDB(t)
	repo := repository.NewTelemetryRepository(db, zap.NewNop())
	ctx := context.Background()
	userID := newUser(t, db)
	uploadID := "recording-" + uuid.NewString()
	base := time.Now().UTC().Truncate(time.Second)

	sess, err := repo.CreateBackfillSession(ctx, userID, nil, nil, model.SessionTypeCircuit, base, &uploadID)
	require.NoError(t, err)

	lap, err := repo.CreateLap(ctx, sess.ID, 1, base.Add(time.Minute))
	require.NoError(t, err)

	// Samples inserted deliberately out of order, and with a start earlier than
	// the lap row was created with — the case that used to produce a wrong
	// duration silently.
	lapNumber := 1
	samples := []model.TelemetrySample{
		{ID: uuid.New(), SessionID: sess.ID, LapID: &lap.ID, LapNumber: &lapNumber, ElapsedS: 30, RecordedAt: base.Add(30 * time.Second)},
		{ID: uuid.New(), SessionID: sess.ID, LapID: &lap.ID, LapNumber: &lapNumber, ElapsedS: 0.001, RecordedAt: base},
		{ID: uuid.New(), SessionID: sess.ID, LapID: &lap.ID, LapNumber: &lapNumber, ElapsedS: 90, RecordedAt: base.Add(90 * time.Second)},
	}
	require.NoError(t, repo.BulkInsertSamples(ctx, samples))

	bounds, err := repo.LapBoundsBySessionID(ctx, sess.ID)
	require.NoError(t, err)
	require.Contains(t, bounds, 1)
	assert.True(t, bounds[1].StartedAt.Equal(base), "start is the earliest sample, not the first inserted")
	assert.True(t, bounds[1].EndedAt.Equal(base.Add(90*time.Second)))

	require.NoError(t, repo.SetLapBounds(ctx, lap.ID, bounds[1].StartedAt, bounds[1].EndedAt))

	laps, err := repo.ListLapsBySessionID(ctx, sess.ID)
	require.NoError(t, err)
	require.Len(t, laps, 1)
	require.NotNil(t, laps[0].EndedAt)
	require.NotNil(t, laps[0].DurationMS)
	assert.True(t, laps[0].StartedAt.Equal(base), "started_at is rewritten, not just ended_at")
	assert.Equal(t, 90_000, *laps[0].DurationMS, "duration spans the full lap")
}

// An honest zero must survive the round trip: it is what a session's very first
// sample carries, and rejecting it was the whole of follow-up #5.
func TestBulkInsertAcceptsZeroElapsed(t *testing.T) {
	db := testDB(t)
	repo := repository.NewTelemetryRepository(db, zap.NewNop())
	ctx := context.Background()
	userID := newUser(t, db)
	uploadID := "recording-" + uuid.NewString()

	sess, err := repo.CreateBackfillSession(ctx, userID, nil, nil, model.SessionTypeCircuit, time.Now().UTC(), &uploadID)
	require.NoError(t, err)

	lapNumber := 0
	require.NoError(t, repo.BulkInsertSamples(ctx, []model.TelemetrySample{
		{ID: uuid.New(), SessionID: sess.ID, LapNumber: &lapNumber, ElapsedS: 0, RecordedAt: time.Now().UTC()},
	}))

	stored, err := repo.GetAllSamplesForSession(ctx, sess.ID)
	require.NoError(t, err)
	require.Len(t, stored, 1)
	assert.Zero(t, stored[0].ElapsedS)
}
