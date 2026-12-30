package repository_test

import (
	"context"
	"encoding/json"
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

// privateTrack makes a track and two layouts owned by owner, in a box far from
// any seeded circuit so only these match a location query. It registers cleanup
// that removes sessions first: they reference the layouts, so deleting the
// layouts first would fail silently and leak the rows.
func privateTrack(t *testing.T, db *sqlx.DB, owner uuid.UUID, box model.TrackBounds) (*model.Track, []*model.TrackConfig) {
	t.Helper()
	repo := repository.NewTrackRepository(db, zap.NewNop())
	ctx := context.Background()

	track, err := repo.Create(ctx, owner, model.CreateTrackInput{Name: "Import Support " + uuid.NewString()[:8], Bounds: &box})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = db.Exec("DELETE FROM tracks WHERE id = $1", track.ID) })

	var cfgs []*model.TrackConfig
	for i, name := range []string{"Full", "Short"} {
		isDefault := i == 0
		cfg, err := repo.CreateConfig(ctx, track.ID.String(), owner, model.CreateTrackConfigInput{Name: name, IsDefault: &isDefault})
		require.NoError(t, err)
		cfgs = append(cfgs, cfg)
		t.Cleanup(func() { _, _ = db.Exec("DELETE FROM track_configs WHERE id = $1", cfg.ID) })
	}
	t.Cleanup(func() {
		_, _ = db.Exec("DELETE FROM sessions WHERE track_config_id IN ($1, $2)", cfgs[0].ID, cfgs[1].ID)
	})
	return track, cfgs
}

// BulkInsertSamples sends 2,000 rows a statement. A recording that spans
// several batches must arrive whole, in the right columns, with the sparse OBD
// column null where there is no reading.
func TestBulkInsertSamplesSpansBatches(t *testing.T) {
	db := testDB(t)
	repo := repository.NewTelemetryRepository(db, zap.NewNop())
	ctx := context.Background()
	userID := newUser(t, db)
	uploadID := "batches-" + uuid.NewString()
	base := time.Now().UTC().Truncate(time.Millisecond)

	sess, err := repo.CreateBackfillSession(ctx, userID, nil, nil, model.SessionTypeCircuit, base, &uploadID)
	require.NoError(t, err)
	lap, err := repo.CreateLap(ctx, sess.ID, 1, base)
	require.NoError(t, err)

	const n = 4501 // two full batches and a remainder of one
	lapNumber := 1
	samples := make([]model.TelemetrySample, n)
	for i := range samples {
		samples[i] = model.TelemetrySample{
			ID: uuid.New(), SessionID: sess.ID, LapID: &lap.ID, LapNumber: &lapNumber,
			ElapsedS: float64(i) / 10, Lat: 39 + float64(i)/1e6, Lng: -103, SpeedMPH: float64(i % 100),
			GPSUpdate: i%3 == 0, RecordedAt: base.Add(time.Duration(i) * 100 * time.Millisecond),
		}
	}
	obd := json.RawMessage(`{"Engine RPM": 5400}`)
	samples[n-1].OBD, samples[n-1].OBDUpdate = &obd, true

	require.NoError(t, repo.BulkInsertSamples(ctx, samples))

	var count int
	require.NoError(t, db.Get(&count, `SELECT count(*) FROM telemetry_samples WHERE session_id = $1`, sess.ID))
	assert.Equal(t, n, count, "every sample from every batch is stored exactly once")

	for _, i := range []int{0, 1999, 2000, 3999, 4000, n - 1} { // each side of each batch boundary
		var lat, speed float64
		var hasOBD bool
		require.NoError(t, db.QueryRow(
			`SELECT lat, speed_mph, obd IS NOT NULL FROM telemetry_samples WHERE session_id = $1 AND elapsed_s = $2`,
			sess.ID, float64(i)/10).Scan(&lat, &speed, &hasOBD))
		assert.InDelta(t, 39+float64(i)/1e6, lat, 1e-9, "sample %d latitude", i)
		assert.Equal(t, float64(i%100), speed, "sample %d speed", i)
		assert.Equal(t, i == n-1, hasOBD, "sample %d obd presence", i)
	}
}

// A client names the layout a session is filed under, so the repository has to
// refuse one the user may not see: otherwise a driver could attach sessions to
// another driver's private layout, which locks it against its owner's edits.
func TestCreateBackfillSessionRequiresAVisibleLayout(t *testing.T) {
	db := testDB(t)
	repo := repository.NewTelemetryRepository(db, zap.NewNop())
	ctx := context.Background()
	owner, stranger := newUser(t, db), newUser(t, db)
	_, cfgs := privateTrack(t, db, owner, model.TrackBounds{North: 11.2, East: 11.2, South: 11.0, West: 11.0})
	private := cfgs[0].ID

	file := func(user uuid.UUID, cfg *uuid.UUID) error {
		_, err := repo.CreateBackfillSession(ctx, user, cfg, nil, model.SessionTypeCircuit, time.Now().UTC(), nil)
		return err
	}

	assert.NoError(t, file(owner, &private), "the owner may use their own layout")
	assert.ErrorIs(t, file(stranger, &private), model.ErrNotFound, "another driver may not use it")
	ghost := uuid.New()
	assert.ErrorIs(t, file(owner, &ghost), model.ErrNotFound, "a layout that does not exist is refused, not a 500")
	assert.NoError(t, file(stranger, nil), "a session with no layout is unaffected")

	var official uuid.UUID
	err := db.Get(&official, `SELECT tc.id FROM track_configs tc JOIN tracks t ON t.id = tc.track_id
		WHERE t.official AND tc.official AND NOT t.deleted AND NOT tc.deleted LIMIT 1`)
	require.NoError(t, err, "the test database should carry the seeded catalog")
	assert.NoError(t, file(stranger, &official), "seeded layouts stay usable by everyone")

	// A phone can still hold a drive recorded before the layout left the catalog.
	var removed uuid.UUID
	err = db.Get(&removed, `SELECT tc.id FROM track_configs tc JOIN tracks t ON t.id = tc.track_id
		WHERE t.official AND tc.official AND t.deleted AND tc.deleted LIMIT 1`)
	require.NoError(t, err, "the seeded catalog has tracks taken out of it")
	assert.NoError(t, file(stranger, &removed), "a drive at a removed seeded track still uploads")
	_, err = db.Exec(`UPDATE track_configs SET deleted = true WHERE id = $1`, private)
	require.NoError(t, err)
	assert.ErrorIs(t, file(owner, &private), model.ErrNotFound, "a driver's own deleted layout stays refused")

	var sessions int
	require.NoError(t, db.Get(&sessions, `SELECT count(*) FROM sessions WHERE user_id = $1 AND track_config_id = $2`, stranger, private))
	assert.Zero(t, sessions, "the refused request left no session behind")
}

func TestCandidateConfigsNearReturnsEveryVisibleLayout(t *testing.T) {
	db := testDB(t)
	repo := repository.NewTrackRepository(db, zap.NewNop())
	ctx := context.Background()
	owner, stranger := newUser(t, db), newUser(t, db)
	track, cfgs := privateTrack(t, db, owner, model.TrackBounds{North: 12.2, East: 12.2, South: 12.0, West: 12.0})

	got, err := repo.CandidateConfigsNear(ctx, owner, 12.1, 12.1, 0)
	require.NoError(t, err)
	require.Len(t, got, 2, "both layouts, not only the default one")
	assert.Equal(t, track.Name, got[0].TrackName)
	assert.Equal(t, cfgs[0].ID, got[0].ID, "the default layout sorts first")

	none, err := repo.CandidateConfigsNear(ctx, stranger, 12.1, 12.1, 0)
	require.NoError(t, err)
	assert.Empty(t, none, "a private track is invisible to other drivers")

	outside, err := repo.CandidateConfigsNear(ctx, owner, 12.201, 12.1, 0)
	require.NoError(t, err)
	assert.Empty(t, outside, "just outside the bounds does not match without padding")

	padded, err := repo.CandidateConfigsNear(ctx, owner, 12.201, 12.1, 0.003)
	require.NoError(t, err)
	assert.Len(t, padded, 2, "padding catches a car parked beside the pit wall")

	visible, err := repo.ConfigVisibleTo(ctx, owner, cfgs[1].ID)
	require.NoError(t, err)
	assert.True(t, visible)
	visible, err = repo.ConfigVisibleTo(ctx, stranger, cfgs[1].ID)
	require.NoError(t, err)
	assert.False(t, visible)
}
