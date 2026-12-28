package repository_test

import (
	"context"
	"encoding/json"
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

func ingestRows(sessionID uuid.UUID, lapNumber, n int, base time.Time) []model.TelemetrySample {
	rows := make([]model.TelemetrySample, n)
	for i := range rows {
		ln := lapNumber
		rows[i] = model.TelemetrySample{
			ID: uuid.New(), SessionID: sessionID, LapNumber: &ln,
			ElapsedS: float64(i), RecordedAt: base.Add(time.Duration(i) * time.Second),
		}
	}
	return rows
}

func countSamples(t *testing.T, db *sqlx.DB, sessionID uuid.UUID) int {
	t.Helper()
	var n int
	require.NoError(t, db.Get(&n, `SELECT COUNT(*) FROM telemetry_samples WHERE session_id = $1`, sessionID))
	return n
}

func TestIngestBackfillChunkIsOnceOnly(t *testing.T) {
	db := testDB(t)
	repo := repository.NewTelemetryRepository(db, zap.NewNop())
	ctx := context.Background()
	userID := newUser(t, db)
	uploadID := "recording-" + uuid.NewString()
	base := time.Now().UTC().Truncate(time.Second)

	sess, err := repo.CreateBackfillSession(ctx, userID, nil, nil, model.SessionTypeCircuit, base, &uploadID)
	require.NoError(t, err)
	laps := map[int]time.Time{1: base}

	landed, err := repo.IngestBackfillChunk(ctx, sess.ID, 0, laps, ingestRows(sess.ID, 1, 3, base))
	require.NoError(t, err)
	assert.True(t, landed, "the first attempt lands the chunk")
	assert.Equal(t, 3, countSamples(t, db, sess.ID))

	// The retry a client makes when it cannot tell whether the request landed.
	landed, err = repo.IngestBackfillChunk(ctx, sess.ID, 0, laps, ingestRows(sess.ID, 1, 3, base))
	require.NoError(t, err)
	assert.False(t, landed, "a replayed chunk must not land again")
	assert.Equal(t, 3, countSamples(t, db, sess.ID), "and must not duplicate samples")

	// A different chunk of the same upload is unrelated, and reuses the lap row
	// the first chunk created rather than tripping the unique constraint.
	landed, err = repo.IngestBackfillChunk(ctx, sess.ID, 1, laps, ingestRows(sess.ID, 1, 2, base.Add(time.Minute)))
	require.NoError(t, err)
	assert.True(t, landed)
	assert.Equal(t, 5, countSamples(t, db, sess.ID))

	var lapRows int
	require.NoError(t, db.Get(&lapRows, `SELECT COUNT(*) FROM laps WHERE session_id = $1`, sess.ID))
	assert.Equal(t, 1, lapRows)
}

// The regression test for the lost-drive bug. A chunk whose insert fails must
// leave no claim behind, or the retry is told the chunk is already done.
func TestIngestBackfillChunkRollsBackTheClaimOnFailure(t *testing.T) {
	db := testDB(t)
	repo := repository.NewTelemetryRepository(db, zap.NewNop())
	ctx := context.Background()
	userID := newUser(t, db)
	uploadID := "recording-" + uuid.NewString()
	base := time.Now().UTC().Truncate(time.Second)

	sess, err := repo.CreateBackfillSession(ctx, userID, nil, nil, model.SessionTypeCircuit, base, &uploadID)
	require.NoError(t, err)

	// A sample naming a lap the chunk did not declare fails after the claim and
	// the lap upsert have both executed.
	bad := ingestRows(sess.ID, 2, 2, base)
	_, err = repo.IngestBackfillChunk(ctx, sess.ID, 0, map[int]time.Time{1: base}, bad)
	require.Error(t, err)

	var claims, lapRows int
	require.NoError(t, db.Get(&claims, `SELECT COUNT(*) FROM backfill_chunks WHERE session_id = $1`, sess.ID))
	require.NoError(t, db.Get(&lapRows, `SELECT COUNT(*) FROM laps WHERE session_id = $1`, sess.ID))
	assert.Zero(t, claims, "a failed chunk must not stay claimed")
	assert.Zero(t, lapRows, "nor leave lap rows behind")
	assert.Zero(t, countSamples(t, db, sess.ID))

	// So the retry lands.
	landed, err := repo.IngestBackfillChunk(ctx, sess.ID, 0, map[int]time.Time{1: base}, ingestRows(sess.ID, 1, 2, base))
	require.NoError(t, err)
	assert.True(t, landed)
	assert.Equal(t, 2, countSamples(t, db, sess.ID))
}

func TestCreateBackfillSessionReportsUploadIDConflict(t *testing.T) {
	db := testDB(t)
	repo := repository.NewTelemetryRepository(db, zap.NewNop())
	ctx := context.Background()
	userID := newUser(t, db)
	uploadID := "recording-" + uuid.NewString()

	_, err := repo.CreateBackfillSession(ctx, userID, nil, nil, model.SessionTypeCircuit, time.Now().UTC(), &uploadID)
	require.NoError(t, err)
	_, err = repo.CreateBackfillSession(ctx, userID, nil, nil, model.SessionTypeCircuit, time.Now().UTC(), &uploadID)
	assert.ErrorIs(t, err, model.ErrConflict)
}

func TestLapBoundsBySessionID(t *testing.T) {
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

// newTrackWithConfig inserts a track and one configuration to hang sessions
// off, since sessions.track_config_id is a foreign key.
func newTrackWithConfig(t *testing.T, db *sqlx.DB) (trackID, configID uuid.UUID) {
	t.Helper()
	trackID, configID = uuid.New(), uuid.New()

	_, err := db.Exec(`INSERT INTO tracks (id, name) VALUES ($1, $2)`, trackID, "test-"+trackID.String())
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO track_configs (id, track_id, name) VALUES ($1, $2, $3)`,
		configID, trackID, "full course")
	require.NoError(t, err)

	t.Cleanup(func() { _, _ = db.Exec(`DELETE FROM tracks WHERE id = $1`, trackID) })
	return trackID, configID
}

// ── Phase 1 analysis writes ───────────────────────────────────────────────────

// newSessionWithLapsAndSamples builds a session with two laps and a few
// samples on each, so the bulk-update statements have real rows to hit.
func newSessionWithLapsAndSamples(t *testing.T, db *sqlx.DB, repo repository.TelemetryRepository) (uuid.UUID, []model.Lap, []model.TelemetrySample) {
	t.Helper()
	ctx := context.Background()
	userID := newUser(t, db)

	sess, err := repo.CreateSession(ctx, userID, nil, nil, model.SessionTypeCircuit, model.SessionStatusActive, time.Now().UTC())
	require.NoError(t, err)

	var laps []model.Lap
	var samples []model.TelemetrySample
	for lapNumber := 1; lapNumber <= 2; lapNumber++ {
		lap, err := repo.CreateLap(ctx, sess.ID, lapNumber, time.Now().UTC())
		require.NoError(t, err)
		laps = append(laps, *lap)

		for i := 0; i < 3; i++ {
			ln := lapNumber
			samples = append(samples, model.TelemetrySample{
				ID:         uuid.New(),
				SessionID:  sess.ID,
				LapID:      &lap.ID,
				LapNumber:  &ln,
				ElapsedS:   float64(lapNumber*10 + i),
				Lat:        36.58,
				Lng:        -121.75,
				SpeedMPH:   80,
				RecordedAt: time.Now().UTC(),
			})
		}
	}
	require.NoError(t, repo.BulkInsertSamples(ctx, samples))
	return sess.ID, laps, samples
}

func TestUpdateLapQualities(t *testing.T) {
	db := testDB(t)
	repo := repository.NewTelemetryRepository(db, zap.NewNop())
	ctx := context.Background()

	sessionID, laps, _ := newSessionWithLapsAndSamples(t, db, repo)

	// Fresh laps default to unclassified with no reason.
	stored, err := repo.ListLapsBySessionID(ctx, sessionID)
	require.NoError(t, err)
	require.Len(t, stored, 2)
	assert.Equal(t, model.LapQualityUnclassified, stored[0].Quality)
	assert.Nil(t, stored[0].QualityReason)

	reason := "lap 0 is the out-lap"
	laps[0].Quality, laps[0].QualityReason = model.LapQualityOut, &reason
	laps[1].Quality, laps[1].QualityReason = model.LapQualityClean, nil
	code := model.LapReasonShortDistance
	laps[0].QualityReasonCode = &code
	require.NoError(t, repo.UpdateLapQualities(ctx, laps))

	stored, err = repo.ListLapsBySessionID(ctx, sessionID)
	require.NoError(t, err)
	require.Len(t, stored, 2)

	assert.Equal(t, model.LapQualityOut, stored[0].Quality)
	require.NotNil(t, stored[0].QualityReason)
	assert.Equal(t, reason, *stored[0].QualityReason)
	require.NotNil(t, stored[0].QualityReasonCode)
	assert.Equal(t, code, *stored[0].QualityReasonCode)
	assert.Nil(t, stored[1].QualityReasonCode)

	assert.Equal(t, model.LapQualityClean, stored[1].Quality)
	assert.Nil(t, stored[1].QualityReason, "a nil reason must round-trip as NULL")
	assert.True(t, stored[1].IsClean())
}

func TestUpdateLapQualities_RejectsUnknownQuality(t *testing.T) {
	db := testDB(t)
	repo := repository.NewTelemetryRepository(db, zap.NewNop())
	ctx := context.Background()

	_, laps, _ := newSessionWithLapsAndSamples(t, db, repo)
	laps[0].Quality = "excellent"

	// The CHECK constraint is the backstop for a typo in the service layer.
	assert.Error(t, repo.UpdateLapQualities(ctx, laps))
}

func TestUpdateLapQualities_EmptyIsANoOp(t *testing.T) {
	db := testDB(t)
	repo := repository.NewTelemetryRepository(db, zap.NewNop())
	assert.NoError(t, repo.UpdateLapQualities(context.Background(), nil))
}

func TestUpdateSampleDistances(t *testing.T) {
	db := testDB(t)
	repo := repository.NewTelemetryRepository(db, zap.NewNop())
	ctx := context.Background()

	sessionID, _, samples := newSessionWithLapsAndSamples(t, db, repo)

	// Place every sample but the last, which stands in for one the mapper
	// could not project onto the line.
	for i := range samples[:len(samples)-1] {
		d := float64(i) * 100.5
		samples[i].DistanceM = &d
	}
	require.NoError(t, repo.UpdateSampleDistances(ctx, samples))

	stored, err := repo.GetAllSamplesForSession(ctx, sessionID)
	require.NoError(t, err)
	require.Len(t, stored, len(samples))

	byID := make(map[uuid.UUID]*float64, len(stored))
	for _, s := range stored {
		byID[s.ID] = s.DistanceM
	}
	for i, s := range samples[:len(samples)-1] {
		require.NotNil(t, byID[s.ID], "sample %d", i)
		assert.InDelta(t, float64(i)*100.5, *byID[s.ID], 1e-9)
	}
	assert.Nil(t, byID[samples[len(samples)-1].ID],
		"a sample the mapper could not place stays NULL rather than being zeroed")
}

func TestRescaleSessionAccel_AppliesOnce(t *testing.T) {
	db := testDB(t)
	repo := repository.NewTelemetryRepository(db, zap.NewNop())
	ctx := context.Background()
	sessionID, _, _ := newSessionWithLapsAndSamples(t, db, repo)
	otherID, _, _ := newSessionWithLapsAndSamples(t, db, repo)
	_, err := db.ExecContext(ctx, `UPDATE telemetry_samples SET accel_x = 0.1, accel_y = -0.2, accel_z = 0.3
		WHERE session_id IN ($1, $2)`, sessionID, otherID)
	require.NoError(t, err)

	// The second call stands in for a retried job.
	require.NoError(t, repo.RescaleSessionAccel(ctx, sessionID, 10))
	require.NoError(t, repo.RescaleSessionAccel(ctx, sessionID, 10))

	for id, factor := range map[uuid.UUID]float64{sessionID: 10, otherID: 1} {
		stored, err := repo.GetAllSamplesForSession(ctx, id)
		require.NoError(t, err)
		require.NotEmpty(t, stored)
		for _, s := range stored {
			assert.InDelta(t, 0.1*factor, s.AccelX, 1e-9)
			assert.InDelta(t, -0.2*factor, s.AccelY, 1e-9)
			assert.InDelta(t, 0.3*factor, s.AccelZ, 1e-9)
		}
	}
}

func TestUpdateSampleDistances_NothingToWrite(t *testing.T) {
	db := testDB(t)
	repo := repository.NewTelemetryRepository(db, zap.NewNop())
	ctx := context.Background()

	_, _, samples := newSessionWithLapsAndSamples(t, db, repo)
	// No sample carries a distance: a config with no driving line.
	assert.NoError(t, repo.UpdateSampleDistances(ctx, samples))
	assert.NoError(t, repo.UpdateSampleDistances(ctx, nil))
}

func TestUpdateSessionFrameAlignment(t *testing.T) {
	db := testDB(t)
	repo := repository.NewTelemetryRepository(db, zap.NewNop())
	ctx := context.Background()

	sessionID, _, _ := newSessionWithLapsAndSamples(t, db, repo)

	rotation, confidence := 0.7853981633974483, 0.82
	require.NoError(t, repo.UpdateSessionFrameAlignment(ctx, sessionID, &rotation, &confidence))

	sess, err := repo.GetSessionByID(ctx, sessionID)
	require.NoError(t, err)
	require.NotNil(t, sess.AccelRotationRad)
	assert.InDelta(t, rotation, *sess.AccelRotationRad, 1e-12)
	require.NotNil(t, sess.AccelRotationConfidence)
	assert.InDelta(t, confidence, *sess.AccelRotationConfidence, 1e-12)

	// A later recompute that cannot fit the frame must clear the old value
	// rather than leave a stale rotation standing.
	require.NoError(t, repo.UpdateSessionFrameAlignment(ctx, sessionID, nil, nil))
	sess, err = repo.GetSessionByID(ctx, sessionID)
	require.NoError(t, err)
	assert.Nil(t, sess.AccelRotationRad)
	assert.Nil(t, sess.AccelRotationConfidence)
}

func TestGetConfigGeometryForSession(t *testing.T) {
	db := testDB(t)
	repo := repository.NewTelemetryRepository(db, zap.NewNop())
	ctx := context.Background()

	// A session with no track config at all.
	sessionID, _, _ := newSessionWithLapsAndSamples(t, db, repo)
	geom, err := repo.GetConfigGeometryForSession(ctx, sessionID)
	require.NoError(t, err, "no config is ordinary, not an error")
	assert.Nil(t, geom)

	// A config carrying a driving line but no splits or corners — the common
	// case, and the one where each field must be independently nil.
	userID := newUser(t, db)
	trackID, configID := newTrackWithConfig(t, db)
	_, err = db.Exec(
		`UPDATE track_configs SET sample_driving_line = $2::jsonb WHERE id = $1`,
		configID, `{"points":[{"lat":36.58,"lng":-121.75},{"lat":36.59,"lng":-121.76}]}`)
	require.NoError(t, err)

	sess, err := repo.CreateSession(ctx, userID, &configID, nil, model.SessionTypeCircuit, model.SessionStatusActive, time.Now().UTC())
	require.NoError(t, err)

	geom, err = repo.GetConfigGeometryForSession(ctx, sess.ID)
	require.NoError(t, err)
	require.NotNil(t, geom)
	require.NotNil(t, geom.DrivingLine)
	assert.Contains(t, string(*geom.DrivingLine), "36.58")
	assert.Nil(t, geom.SplitLines)
	assert.Nil(t, geom.Corners)

	// Splits, corners and the start line come back on the same read.
	_, err = db.Exec(
		`UPDATE track_configs SET split_lines = $2::jsonb, corners = $3::jsonb, start_line = $4::jsonb WHERE id = $1`,
		configID,
		`[[36.585,-121.755,36.586,-121.756]]`,
		`[[36.588,-121.758]]`,
		`[36.581,-121.751,36.582,-121.752]`)
	require.NoError(t, err)

	geom, err = repo.GetConfigGeometryForSession(ctx, sess.ID)
	require.NoError(t, err)
	require.NotNil(t, geom.SplitLines)
	require.NotNil(t, geom.Corners)
	assert.Contains(t, string(*geom.SplitLines), "36.585")
	assert.Contains(t, string(*geom.Corners), "36.588")
	require.NotNil(t, geom.StartLine)
	assert.Contains(t, string(*geom.StartLine), "36.581")

	_ = trackID
}

func TestSetLapTimings(t *testing.T) {
	db := testDB(t)
	repo := repository.NewTelemetryRepository(db, zap.NewNop())
	ctx := context.Background()

	userID := newUser(t, db)
	uploadID := "recording-" + uuid.NewString()
	base := time.Now().UTC().Truncate(time.Second)

	sess, err := repo.CreateBackfillSession(ctx, userID, nil, nil, model.SessionTypeCircuit, base, &uploadID)
	require.NoError(t, err)

	closed, err := repo.CreateLap(ctx, sess.ID, 1, base)
	require.NoError(t, err)
	open, err := repo.CreateLap(ctx, sess.ID, 2, base.Add(90*time.Second))
	require.NoError(t, err)

	// A duration that is deliberately not the difference of the timestamps: the
	// device's own interval is the authority, and deriving it here would quietly
	// discard the precision this method exists to preserve.
	ended := base.Add(90 * time.Second)
	durationMS := 90_120
	// The in-lap has nil for both, written in the same statement.
	require.NoError(t, repo.SetLapTimings(ctx, []model.Lap{
		{ID: closed.ID, StartedAt: base, EndedAt: &ended, DurationMS: &durationMS},
		{ID: open.ID, StartedAt: base.Add(90 * time.Second)},
	}))

	laps, err := repo.ListLapsBySessionID(ctx, sess.ID)
	require.NoError(t, err)
	require.Len(t, laps, 2)

	byNumber := map[int]model.Lap{}
	for _, l := range laps {
		byNumber[l.LapNumber] = l
	}

	one := byNumber[1]
	require.NotNil(t, one.EndedAt)
	require.NotNil(t, one.DurationMS)
	assert.Equal(t, durationMS, *one.DurationMS, "the device's duration is stored verbatim")
	assert.True(t, one.StartedAt.Equal(base))

	two := byNumber[2]
	assert.Nil(t, two.EndedAt, "an unclosed lap keeps a null end")
	assert.Nil(t, two.DurationMS, "an unclosed lap has no duration")

	// Replaying the final chunk must not reopen a closed lap or close an open
	// one, so re-applying the same timing lands on the same row twice.
	require.NoError(t, repo.SetLapTimings(ctx, []model.Lap{{ID: open.ID, StartedAt: base.Add(90 * time.Second)}}))
	again, err := repo.GetLapByID(ctx, open.ID)
	require.NoError(t, err)
	assert.Nil(t, again.EndedAt)
}

func TestGetSamplesForLapAndMotionSamples(t *testing.T) {
	db := testDB(t)
	repo := repository.NewTelemetryRepository(db, zap.NewNop())
	ctx := context.Background()
	userID := newUser(t, db)
	uploadID := "recording-" + uuid.NewString()
	base := time.Now().UTC().Truncate(time.Second)

	sess, err := repo.CreateBackfillSession(ctx, userID, nil, nil, model.SessionTypeCircuit, base, &uploadID)
	require.NoError(t, err)
	lap1, err := repo.CreateLap(ctx, sess.ID, 1, base)
	require.NoError(t, err)
	lap2, err := repo.CreateLap(ctx, sess.ID, 2, base.Add(time.Minute))
	require.NoError(t, err)

	one, two := 1, 2
	obd := json.RawMessage(`{"rpm":3000}`)
	sample := func(lapID *uuid.UUID, n *int, elapsed float64) model.TelemetrySample {
		return model.TelemetrySample{ID: uuid.New(), SessionID: sess.ID, LapID: lapID, LapNumber: n,
			ElapsedS: elapsed, OBD: &obd, RecordedAt: base.Add(time.Duration(elapsed) * time.Second)}
	}
	require.NoError(t, repo.BulkInsertSamples(ctx, []model.TelemetrySample{
		sample(&lap1.ID, &one, 2), sample(&lap1.ID, &one, 1), sample(&lap2.ID, &two, 70),
	}))

	got, err := repo.GetSamplesForLap(ctx, lap1.ID)
	require.NoError(t, err)
	require.Len(t, got, 2)
	assert.Equal(t, 1.0, got[0].ElapsedS, "ordered by elapsed_s")
	assert.NotNil(t, got[0].OBD)

	motion, err := repo.GetMotionSamples(ctx, sess.ID, &two)
	require.NoError(t, err)
	require.Len(t, motion, 1)
	assert.Nil(t, motion[0].OBD, "obd is not read")

	all, err := repo.GetMotionSamples(ctx, sess.ID, nil)
	require.NoError(t, err)
	assert.Len(t, all, 3)
}

func TestListSamples_TotalOnlyWhereKnownCheaply(t *testing.T) {
	db := testDB(t)
	repo := repository.NewTelemetryRepository(db, zap.NewNop())
	ctx := context.Background()
	userID := newUser(t, db)
	uploadID := "recording-" + uuid.NewString()
	base := time.Now().UTC().Truncate(time.Second)

	sess, err := repo.CreateBackfillSession(ctx, userID, nil, nil, model.SessionTypeCircuit, base, &uploadID)
	require.NoError(t, err)
	lap, err := repo.CreateLap(ctx, sess.ID, 1, base)
	require.NoError(t, err)
	n := 1
	var rows []model.TelemetrySample
	for i := 0; i < 3; i++ {
		rows = append(rows, model.TelemetrySample{ID: uuid.New(), SessionID: sess.ID, LapID: &lap.ID,
			LapNumber: &n, ElapsedS: float64(i), RecordedAt: base.Add(time.Duration(i) * time.Second)})
	}
	require.NoError(t, repo.BulkInsertSamples(ctx, rows))

	tests := []struct {
		name          string
		limit, offset int
		want          *int
	}{
		{"first full page counts", 2, 0, ptr(3)},
		{"short last page knows the total", 2, 2, ptr(3)},
		{"middle page omits it", 1, 1, nil},
		{"past the end omits it", 2, 10, nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, total, err := repo.ListSamples(ctx, sess.ID, model.TelemetryQueryParams{Limit: tc.limit, Offset: tc.offset})
			require.NoError(t, err)
			assert.Equal(t, tc.want, total)
		})
	}

	_, total, err := repo.ListSamples(ctx, uuid.New(), model.TelemetryQueryParams{Limit: 2})
	require.NoError(t, err)
	assert.Equal(t, ptr(0), total, "an empty first page is a total of zero")
}

func ptr(v int) *int { return &v }

func TestUpsertSummary_MaxLatLongG(t *testing.T) {
	db := testDB(t)
	repo := repository.NewTelemetryRepository(db, zap.NewNop())
	ctx := context.Background()
	sess := sessionAt(t, db, repo, newUser(t, db), newTrackConfig(t, db), day(2026, 8, 1), 90_000)

	// The second pass takes the update path, and distinct values catch a swap.
	for _, want := range []struct{ lat, long float64 }{{1.3, 1.1}, {1.4, 0.9}} {
		require.NoError(t, repo.UpsertSummary(ctx, &model.SessionSummary{
			ID: uuid.New(), SessionID: sess.ID, MaxLatG: &want.lat, MaxLongG: &want.long,
		}))
		got, err := repo.GetSummaryBySessionID(ctx, sess.ID)
		require.NoError(t, err)
		require.NotNil(t, got.MaxLatG)
		require.NotNil(t, got.MaxLongG)
		assert.Equal(t, want.lat, *got.MaxLatG)
		assert.Equal(t, want.long, *got.MaxLongG)
	}
}

func TestUpsertSummary_PeakG(t *testing.T) {
	db := testDB(t)
	repo := repository.NewTelemetryRepository(db, zap.NewNop())
	ctx := context.Background()
	sess := sessionAt(t, db, repo, newUser(t, db), newTrackConfig(t, db), day(2026, 8, 1), 90_000)

	// Insert, update, then a recompute that found no envelope.
	first, second := 1.11, 1.25
	for i, want := range []*float64{&first, &second, nil} {
		computedAt := day(2026, 8, 2+i)
		require.NoError(t, repo.UpsertSummary(ctx, &model.SessionSummary{
			ID: uuid.New(), SessionID: sess.ID, PeakG: want, ComputedAt: &computedAt,
		}))
		got, err := repo.GetSummaryBySessionID(ctx, sess.ID)
		require.NoError(t, err)
		assert.Equal(t, want, got.PeakG)
		require.NotNil(t, got.ComputedAt)
		assert.True(t, computedAt.Equal(*got.ComputedAt), "a recompute must move computed_at")
	}
}

func TestListSummaryBriefs_OverallReason(t *testing.T) {
	db := testDB(t)
	repo := repository.NewTelemetryRepository(db, zap.NewNop())
	ctx := context.Background()
	userID := newUser(t, db)
	configID := newTrackConfig(t, db)

	scored := sessionAt(t, db, repo, userID, configID, day(2026, 8, 1), 90_000)
	withheld := sessionAt(t, db, repo, userID, configID, day(2026, 8, 2), 90_000)
	overall := 7.5
	// A reason for another score must not leak into the overall's.
	require.NoError(t, repo.UpsertSummary(ctx, &model.SessionSummary{
		ID: uuid.New(), SessionID: scored.ID, ScoreOverall: &overall,
		ScoreReasons: model.ScoreReasons{"score_pace": model.ReasonNoReference},
	}))
	require.NoError(t, repo.UpsertSummary(ctx, &model.SessionSummary{
		ID: uuid.New(), SessionID: withheld.ID,
		ScoreReasons: model.ScoreReasons{"score_overall": model.ReasonLowConfidence},
	}))

	briefs, err := repo.ListSummaryBriefs(ctx, []uuid.UUID{scored.ID, withheld.ID})
	require.NoError(t, err)
	require.Len(t, briefs, 2)
	for _, b := range briefs {
		if b.SessionID == scored.ID {
			assert.Nil(t, b.ScoreOverallReason)
			continue
		}
		require.NotNil(t, b.ScoreOverallReason)
		assert.Equal(t, model.ReasonLowConfidence, *b.ScoreOverallReason)
	}
}
