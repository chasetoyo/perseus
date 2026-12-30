package repository_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"perseus/internal/model"
	"perseus/internal/repository"
)

// These exercise the real SQL behind the ownership model: Create persisting
// user_id, the (official = true OR user_id = $n) scoping predicate on List
// and Get, and the Owner lookup the service uses to authorize a mutation.
// A fake repository (see internal/service/track_service_test.go) cannot
// catch a typo in a column name or a scoping predicate that doesn't fire the
// way the migration intends.
//
// Skipped unless TEST_DATABASE_URL is set — see testDB in
// telemetry_repository_test.go, shared across this package's tests.

func TestTrackRepository_CreateSetsOwner(t *testing.T) {
	db := testDB(t)
	repo := repository.NewTrackRepository(db, zap.NewNop())
	ctx := context.Background()
	userID := newUser(t, db)

	track, err := repo.Create(ctx, userID, model.CreateTrackInput{Name: "Owner Test Circuit"})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = db.Exec("DELETE FROM tracks WHERE id = $1", track.ID) })

	require.NotNil(t, track.UserID, "a user-created track must record its owner")
	assert.Equal(t, userID, *track.UserID)
	// Nothing in the request asked for official — Create must not default a
	// user-created track into the seeded circuits' bucket.
	assert.False(t, track.Official)
}

func TestTrackRepository_ListScopesToOwnerAndOfficial(t *testing.T) {
	db := testDB(t)
	repo := repository.NewTrackRepository(db, zap.NewNop())
	ctx := context.Background()
	owner := newUser(t, db)
	other := newUser(t, db)

	mine, err := repo.Create(ctx, owner, model.CreateTrackInput{Name: "Scope Test Mine"})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = db.Exec("DELETE FROM tracks WHERE id = $1", mine.ID) })

	theirs, err := repo.Create(ctx, other, model.CreateTrackInput{Name: "Scope Test Theirs"})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = db.Exec("DELETE FROM tracks WHERE id = $1", theirs.ID) })

	// An official track has no owner (like the seeded circuits) — inserted
	// directly since CreateTrackInput.Official is service-gated, not repo-gated.
	var officialID string
	err = db.QueryRowContext(ctx, `
		INSERT INTO tracks (id, name, official, track_type, created_at, updated_at)
		VALUES (uuid_generate_v4(), $1, true, 'car', NOW(), NOW())
		RETURNING id`, "Scope Test Official").Scan(&officialID)
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = db.Exec("DELETE FROM tracks WHERE id = $1", officialID) })

	name := "Scope Test"
	results, err := repo.ListWithConfigs(ctx, owner, model.TrackQueryParams{Name: &name, Limit: 100})
	require.NoError(t, err)

	ids := make(map[string]bool, len(results))
	for _, r := range results {
		ids[r.Track.ID.String()] = true
	}
	assert.True(t, ids[mine.ID.String()], "the caller's own track should be listed")
	assert.True(t, ids[officialID], "an official track should be listed for everyone")
	assert.False(t, ids[theirs.ID.String()], "another user's track must not be listed")
}

func TestTrackRepository_ListExcludesKartOnly(t *testing.T) {
	db := testDB(t)
	repo := repository.NewTrackRepository(db, zap.NewNop())
	ctx := context.Background()
	owner := newUser(t, db)

	car, kart := model.TrackTypeCar, model.TrackTypeKart
	for name, input := range map[string]model.CreateTrackInput{
		"kart":              {TrackType: &kart, Types: model.TrackTypeList{kart}},
		"kart, no types":    {TrackType: &kart},
		"kart, only types":  {Types: model.TrackTypeList{kart}},
		"car":               {TrackType: &car, Types: model.TrackTypeList{car}},
		"both":              {TrackType: &car, Types: model.TrackTypeList{car, kart}},
		"both, kart first":  {TrackType: &kart, Types: model.TrackTypeList{kart, car}},
		"drawn by a driver": {Types: model.TrackTypeList{car}},
		"untyped":           {},
		"untyped, empty":    {Types: model.TrackTypeList{}},
	} {
		input.Name = "Kart Filter Test " + name
		track, err := repo.Create(ctx, owner, input)
		require.NoError(t, err)
		t.Cleanup(func() { _, _ = db.Exec("DELETE FROM tracks WHERE id = $1", track.ID) })
	}

	list := func(exclude bool) []string {
		prefix := "Kart Filter Test "
		results, err := repo.ListWithConfigs(ctx, owner, model.TrackQueryParams{
			Name: &prefix, ExcludeKartOnly: exclude, Limit: 100,
		})
		require.NoError(t, err)
		names := make([]string, 0, len(results))
		for _, r := range results {
			names = append(names, r.Track.Name[len(prefix):])
		}
		return names
	}

	assert.Len(t, list(false), 9, "without the filter nothing is left out")
	assert.ElementsMatch(t, []string{
		"car", "both", "both, kart first", "drawn by a driver", "untyped", "untyped, empty",
	}, list(true))
}

// The count and the ids are what a client drops tracks by, so they have to
// agree with the list on every track: another driver's, a deleted one, a
// kart-only one and one that has not changed lately.
func TestTrackRepository_CountAndIDsMatchTheList(t *testing.T) {
	db := testDB(t)
	repo := repository.NewTrackRepository(db, zap.NewNop())
	ctx := context.Background()
	owner, other := newUser(t, db), newUser(t, db)

	prefix := "Count Test"
	create := func(user uuid.UUID, name string, types ...model.TrackType) uuid.UUID {
		track, err := repo.Create(ctx, user, model.CreateTrackInput{Name: prefix + " " + name, Types: types})
		require.NoError(t, err)
		t.Cleanup(func() { _, _ = db.Exec("DELETE FROM tracks WHERE id = $1", track.ID) })
		return track.ID
	}
	mine := create(owner, "mine", model.TrackTypeCar)
	removed := create(owner, "removed", model.TrackTypeCar)
	create(owner, "kart", model.TrackTypeKart)
	create(other, "theirs", model.TrackTypeCar)

	later := time.Now().Add(time.Hour)
	filters := model.TrackQueryParams{Name: &prefix, ExcludeKartOnly: true, UpdatedAfter: &later, Limit: 1}
	check := func(want ...uuid.UUID) {
		t.Helper()
		ids, err := repo.ListIDs(ctx, owner, filters)
		require.NoError(t, err)
		assert.ElementsMatch(t, want, ids)
		count, err := repo.Count(ctx, owner, filters)
		require.NoError(t, err)
		assert.Equal(t, len(want), count)
	}
	check(mine, removed)

	require.NoError(t, repo.Delete(ctx, removed.String()))
	check(mine)

	// The same on the whole catalog, paged the way a client pages it.
	all := model.TrackQueryParams{ExcludeKartOnly: true, Limit: 100}
	var listed []uuid.UUID
	for {
		page, err := repo.ListWithConfigs(ctx, owner, all)
		require.NoError(t, err)
		for _, tr := range page {
			listed = append(listed, tr.Track.ID)
		}
		if len(page) < all.Limit {
			break
		}
		all.Offset += all.Limit
	}
	ids, err := repo.ListIDs(ctx, owner, all)
	require.NoError(t, err)
	assert.ElementsMatch(t, listed, ids)
}

func TestTrackRepository_GetScopesToOwnerAndOfficial(t *testing.T) {
	db := testDB(t)
	repo := repository.NewTrackRepository(db, zap.NewNop())
	ctx := context.Background()
	owner := newUser(t, db)
	other := newUser(t, db)

	theirs, err := repo.Create(ctx, other, model.CreateTrackInput{Name: "Get Scope Theirs"})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = db.Exec("DELETE FROM tracks WHERE id = $1", theirs.ID) })

	// Collapsed to 404, not 403 — a caller must not learn a track exists by
	// guessing its UUID.
	_, err = repo.GetWithConfigs(ctx, owner, theirs.ID.String())
	assert.ErrorIs(t, err, model.ErrNotFound)

	got, err := repo.GetWithConfigs(ctx, other, theirs.ID.String())
	require.NoError(t, err)
	assert.Equal(t, theirs.ID, got.Track.ID)
}

func TestTrackRepository_Owner(t *testing.T) {
	db := testDB(t)
	repo := repository.NewTrackRepository(db, zap.NewNop())
	ctx := context.Background()
	owner := newUser(t, db)

	track, err := repo.Create(ctx, owner, model.CreateTrackInput{Name: "Owner Lookup Circuit"})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = db.Exec("DELETE FROM tracks WHERE id = $1", track.ID) })

	ownerID, official, err := repo.Owner(ctx, track.ID.String())
	require.NoError(t, err)
	require.NotNil(t, ownerID)
	assert.Equal(t, owner, *ownerID)
	assert.False(t, official)

	_, _, err = repo.Owner(ctx, "00000000-0000-0000-0000-000000000001")
	assert.ErrorIs(t, err, model.ErrNotFound)
}

func TestTrackRepository_DeleteIsSoft(t *testing.T) {
	db := testDB(t)
	repo := repository.NewTrackRepository(db, zap.NewNop())
	ctx := context.Background()
	owner := newUser(t, db)

	track, err := repo.Create(ctx, owner, model.CreateTrackInput{Name: "Airfield Sprint"})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = db.Exec("DELETE FROM tracks WHERE id = $1", track.ID) })

	require.NoError(t, repo.Delete(ctx, track.ID.String()))

	// The row must survive so sessions keep their track_config_id.
	var deleted bool
	err = db.GetContext(ctx, &deleted,
		"SELECT deleted FROM tracks WHERE id = $1", track.ID)
	require.NoError(t, err, "row must still exist after delete")
	assert.True(t, deleted, "delete must set deleted = true")

	// A second delete finds nothing undeleted and says so.
	assert.ErrorIs(t, repo.Delete(ctx, track.ID.String()), model.ErrNotFound)
}

func TestTrackRepository_CreateConfigSetsCreatedBy(t *testing.T) {
	db := testDB(t)
	repo := repository.NewTrackRepository(db, zap.NewNop())
	ctx := context.Background()
	owner := newUser(t, db)

	track, err := repo.Create(ctx, owner, model.CreateTrackInput{Name: "Config Owner Circuit"})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = db.Exec("DELETE FROM tracks WHERE id = $1", track.ID) })

	cfg, err := repo.CreateConfig(ctx, track.ID.String(), owner, model.CreateTrackConfigInput{Name: "Layout A"})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = db.Exec("DELETE FROM track_configs WHERE id = $1", cfg.ID) })

	require.NotNil(t, cfg.CreatedBy)
	assert.Equal(t, owner, *cfg.CreatedBy)
}

func TestConfigVisibility(t *testing.T) {
	db := testDB(t)
	repo := repository.NewTrackRepository(db, zap.NewNop())
	ctx := context.Background()
	owner := newUser(t, db)
	stranger := newUser(t, db)

	track, err := repo.Create(ctx, owner, model.CreateTrackInput{Name: "Config Visibility Circuit"})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = db.Exec("DELETE FROM tracks WHERE id = $1", track.ID) })
	trackID := track.ID.String()

	mine, err := repo.CreateConfig(ctx, trackID, owner, model.CreateTrackConfigInput{Name: "My layout"})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = db.Exec("DELETE FROM track_configs WHERE id = $1", mine.ID) })

	theirs, err := repo.CreateConfig(ctx, trackID, stranger, model.CreateTrackConfigInput{Name: "Their layout"})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = db.Exec("DELETE FROM track_configs WHERE id = $1", theirs.ID) })

	got, err := repo.GetWithConfigs(ctx, owner, trackID)
	require.NoError(t, err)

	names := map[string]bool{}
	for _, c := range got.Configs {
		names[c.ID.String()] = true
	}
	require.True(t, names[mine.ID.String()], "my own layout must be visible")
	require.False(t, names[theirs.ID.String()], "another driver's layout must not be")
}

// TestConfigVisibility_OfficialLayoutVisibleToStranger covers the other half
// of the matrix: a seeded circuit's config (official = true, created_by
// NULL) must stay visible to a caller who neither owns the track nor
// created the config — otherwise scoping configs to their creator would
// hide the catalog from everybody.
func TestConfigVisibility_OfficialLayoutVisibleToStranger(t *testing.T) {
	db := testDB(t)
	repo := repository.NewTrackRepository(db, zap.NewNop())
	ctx := context.Background()
	stranger := newUser(t, db)

	var trackID string
	err := db.QueryRowContext(ctx, `
		INSERT INTO tracks (id, name, official, track_type, created_at, updated_at)
		VALUES (uuid_generate_v4(), $1, true, 'car', NOW(), NOW())
		RETURNING id`, "Config Visibility Official Circuit").Scan(&trackID)
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = db.Exec("DELETE FROM tracks WHERE id = $1", trackID) })

	var configID string
	err = db.QueryRowContext(ctx, `
		INSERT INTO track_configs (id, track_id, name, official, deleted, created_at, updated_at)
		VALUES (uuid_generate_v4(), $1, $2, true, false, NOW(), NOW())
		RETURNING id`, trackID, "Seeded layout").Scan(&configID)
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = db.Exec("DELETE FROM track_configs WHERE id = $1", configID) })

	got, err := repo.GetWithConfigs(ctx, stranger, trackID)
	require.NoError(t, err)

	names := map[string]bool{}
	for _, c := range got.Configs {
		names[c.ID.String()] = true
	}
	require.True(t, names[configID], "an official layout must stay visible to a stranger")
}

// HasSessions is a computed column on every read and on the RETURNING of a
// config insert or update — the real SQL is the only place a wrong table
// reference in that subquery would show up.
func TestTrackRepository_HasSessionsReflectsLiveSessions(t *testing.T) {
	db := testDB(t)
	repo := repository.NewTrackRepository(db, zap.NewNop())
	telemetry := repository.NewTelemetryRepository(db, zap.NewNop())
	ctx := context.Background()
	owner := newUser(t, db)

	track, err := repo.Create(ctx, owner, model.CreateTrackInput{Name: "Locking Circuit"})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = db.Exec("DELETE FROM tracks WHERE id = $1", track.ID) })
	cfg, err := repo.CreateConfig(ctx, track.ID.String(), owner, model.CreateTrackConfigInput{Name: "Full Course"})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = db.Exec("DELETE FROM track_configs WHERE id = $1", cfg.ID) })
	assert.False(t, cfg.HasSessions, "a new layout has nothing timed on it")

	has, err := repo.ConfigHasSessions(ctx, cfg.ID.String())
	require.NoError(t, err)
	assert.False(t, has)

	session, err := telemetry.CreateSession(ctx, owner, &cfg.ID, nil, model.SessionTypeCircuit, model.SessionStatusActive, time.Now().UTC())
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = db.Exec("DELETE FROM sessions WHERE id = $1", session.ID) })

	has, err = repo.ConfigHasSessions(ctx, cfg.ID.String())
	require.NoError(t, err)
	assert.True(t, has)
	has, err = repo.TrackHasSessions(ctx, track.ID.String())
	require.NoError(t, err)
	assert.True(t, has)

	got, err := repo.GetWithConfigs(ctx, owner, track.ID.String())
	require.NoError(t, err)
	require.Len(t, got.Configs, 1)
	assert.True(t, got.Configs[0].HasSessions)

	listed, err := repo.ListWithConfigs(ctx, owner, model.TrackQueryParams{Name: &track.Name, Limit: 100})
	require.NoError(t, err)
	found := false
	for _, tw := range listed {
		for _, c := range tw.Configs {
			if c.ID == cfg.ID {
				found = true
				assert.True(t, c.HasSessions)
			}
		}
	}
	assert.True(t, found, "the layout is listed")

	line := json.RawMessage(`[]`)
	updated, err := repo.UpdateConfig(ctx, track.ID.String(), cfg.ID.String(),
		model.UpdateTrackConfigInput{SampleDrivingLine: &line})
	require.NoError(t, err)
	assert.True(t, updated.HasSessions, "RETURNING reports the lock too")

	// A deleted session no longer holds the layout in place.
	require.NoError(t, telemetry.DeleteSession(ctx, session.ID))
	has, err = repo.ConfigHasSessions(ctx, cfg.ID.String())
	require.NoError(t, err)
	assert.False(t, has)
	}

	// A search for "100%" must find tracks whose name contains the text "100%", not
	// every track whose name starts with "100": the user's % is text, not a wildcard.
	func TestTrackRepository_ListNameSearchTreatsWildcardsAsText(t *testing.T) {
		db := testDB(t)
		repo := repository.NewTrackRepository(db, zap.NewNop())
		ctx := context.Background()
		userID := newUser(t, db)

		literal, err := repo.Create(ctx, userID, model.CreateTrackInput{Name: "Wildcard 100% Circuit"})
		require.NoError(t, err)
		decoy, err := repo.Create(ctx, userID, model.CreateTrackInput{Name: "Wildcard 100X Circuit"})
		require.NoError(t, err)
		t.Cleanup(func() {
			_, _ = db.Exec("DELETE FROM tracks WHERE id IN ($1, $2)", literal.ID, decoy.ID)
		})

		query := "Wildcard 100%"
		got, err := repo.ListWithConfigs(ctx, userID, model.TrackQueryParams{Name: &query})
		require.NoError(t, err)

		names := make([]string, 0, len(got))
		for _, tr := range got {
			names = append(names, tr.Track.Name)
		}
		assert.Contains(t, names, "Wildcard 100% Circuit")
		assert.NotContains(t, names, "Wildcard 100X Circuit",
			"an unescaped % would have matched this one too")
	}
