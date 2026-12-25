package repository_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"perseus/internal/model"
	"perseus/internal/repository"
)

// Direction is a generated column: the database derives it from the order of a
// layout's corners, so it cannot be set, cannot drift, and is right for seeded,
// user-made and edited layouts alike. These run the real SQL. Skipped without
// TEST_DATABASE_URL, like the rest.

func rawJSON(v string) *json.RawMessage {
	m := json.RawMessage(v)
	return &m
}

// A square traced counter-clockwise in a map's usual orientation (north up, east
// right): south-west, south-east, north-east, north-west.
const (
	ccwSquare = `[[33.00,-117.01],[33.00,-117.00],[33.01,-117.00],[33.01,-117.01]]`
	cwSquare  = `[[33.00,-117.01],[33.01,-117.01],[33.01,-117.00],[33.00,-117.00]]`
)

func TestTrackConfigDirection_DerivedFromCornerOrder(t *testing.T) {
	db := testDB(t)
	repo := repository.NewTrackRepository(db, zap.NewNop())
	ctx := context.Background()
	owner := newUser(t, db)
	track, err := repo.Create(ctx, owner, model.CreateTrackInput{Name: "Direction Test " + uuid.NewString()[:8]})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = db.Exec("DELETE FROM tracks WHERE id = $1", track.ID) })

	cases := []struct {
		name    string
		corners *json.RawMessage
		want    *string
	}{
		{"counter-clockwise", rawJSON(ccwSquare), strPtr("ccw")},
		{"clockwise", rawJSON(cwSquare), strPtr("cw")},
		{"two corners is not a polygon", rawJSON(`[[33.0,-117.0],[33.01,-117.0]]`), nil},
		{"no corners", nil, nil},
		{"empty list", rawJSON(`[]`), nil},
		{"not an array", rawJSON(`{"a":1}`), nil},
		{"three collinear points enclose nothing", rawJSON(`[[33.0,-117.0],[33.01,-117.0],[33.02,-117.0]]`), nil},
		// A malformed entry is skipped rather than failing the whole write.
		{"junk entries are ignored", rawJSON(`[[33.00,-117.01],"x",[33.00,-117.00],[1],[33.01,-117.00],[33.01,-117.01]]`), strPtr("ccw")},
	}
	for _, c := range cases {
		cfg, err := repo.CreateConfig(ctx, track.ID.String(), owner, model.CreateTrackConfigInput{Name: c.name, Corners: c.corners})
		require.NoError(t, err, c.name)
		assert.Equal(t, c.want, cfg.Direction, c.name)
	}
}

// Reversing the corner order reverses the direction, and an edit recomputes it:
// nothing has to remember to keep it in step.
func TestTrackConfigDirection_FollowsEditsToTheCorners(t *testing.T) {
	db := testDB(t)
	repo := repository.NewTrackRepository(db, zap.NewNop())
	ctx := context.Background()
	owner := newUser(t, db)
	track, err := repo.Create(ctx, owner, model.CreateTrackInput{Name: "Direction Edit " + uuid.NewString()[:8]})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = db.Exec("DELETE FROM tracks WHERE id = $1", track.ID) })

	cfg, err := repo.CreateConfig(ctx, track.ID.String(), owner, model.CreateTrackConfigInput{Name: "Full", Corners: rawJSON(ccwSquare)})
	require.NoError(t, err)
	require.Equal(t, strPtr("ccw"), cfg.Direction)

	edited, err := repo.UpdateConfig(ctx, track.ID.String(), cfg.ID.String(), model.UpdateTrackConfigInput{Corners: rawJSON(cwSquare)})
	require.NoError(t, err)
	assert.Equal(t, strPtr("cw"), edited.Direction, "the same corners the other way round")

	got, err := repo.GetWithConfigs(ctx, owner, track.ID.String())
	require.NoError(t, err)
	require.Len(t, got.Configs, 1)
	assert.Equal(t, strPtr("cw"), got.Configs[0].Direction, "and a fresh read agrees")
}

// The app's editor saves an outline and no corners, in lap order, so a user-made
// layout takes its direction from that. A curated line's order means nothing.
func TestTrackConfigDirection_FromAUserOutline(t *testing.T) {
	db := testDB(t)
	repo := repository.NewTrackRepository(db, zap.NewNop())
	ctx := context.Background()
	owner := newUser(t, db)
	track, err := repo.Create(ctx, owner, model.CreateTrackInput{Name: "Direction Outline " + uuid.NewString()[:8]})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = db.Exec("DELETE FROM tracks WHERE id = $1", track.ID) })

	const (
		ccw = `[{"lat":33.00,"lng":-117.01},{"lat":33.00,"lng":-117.00},{"lat":33.01,"lng":-117.00},{"lat":33.01,"lng":-117.01}]`
		cw  = `[{"lat":33.00,"lng":-117.01},{"lat":33.01,"lng":-117.01},{"lat":33.01,"lng":-117.00},{"lat":33.00,"lng":-117.00}]`
	)
	cases := []struct {
		name    string
		line    string
		corners *json.RawMessage
		want    *string
	}{
		{"counter-clockwise", `{"closed":true,"points":` + ccw + `}`, nil, strPtr("ccw")},
		{"clockwise", `{"closed":true,"points":` + cw + `}`, nil, strPtr("cw")},
		{"no closed key is a loop", `{"points":` + cw + `}`, nil, strPtr("cw")},
		{"open road", `{"closed":false,"points":` + cw + `}`, nil, nil},
		{"corners win", `{"closed":true,"points":` + cw + `}`, rawJSON(ccwSquare), strPtr("ccw")},
		{"no points", `{"closed":true}`, nil, nil},
		{"junk points", `{"points":["x",{"lat":1},2]}`, nil, nil},
		{"not an object", `[1,2]`, nil, nil},
	}
	for _, c := range cases {
		cfg, err := repo.CreateConfig(ctx, track.ID.String(), owner, model.CreateTrackConfigInput{
			Name: c.name, Corners: c.corners, SampleDrivingLine: rawJSON(c.line)})
		require.NoError(t, err, c.name)
		assert.Equal(t, c.want, cfg.Direction, c.name)
	}

	cfg, err := repo.CreateConfig(ctx, track.ID.String(), owner, model.CreateTrackConfigInput{
		Name: "edited", SampleDrivingLine: rawJSON(`{"closed":true,"points":` + cw + `}`)})
	require.NoError(t, err)
	edited, err := repo.UpdateConfig(ctx, track.ID.String(), cfg.ID.String(), model.UpdateTrackConfigInput{
		SampleDrivingLine: rawJSON(`{"closed":true,"points":` + ccw + `}`)})
	require.NoError(t, err)
	assert.Equal(t, strPtr("ccw"), edited.Direction, "reversing the outline reverses the direction")

	var curated *string
	require.NoError(t, db.Get(&curated,
		`UPDATE track_configs SET geometry_source = 'seed' WHERE id = $1 RETURNING direction`, cfg.ID))
	assert.Nil(t, curated, "a curated line is no evidence")
}

// A layout's name is a label a person typed; its direction is measured. When a
// seeded name says CW or CCW the two must agree, or the label is lying to the
// driver. This is the check that found Racing Xperience's swapped pair.
func TestSeededNamesAgreeWithTheirDirection(t *testing.T) {
	db := testDB(t)
	var rows []struct {
		Track     string `db:"track"`
		Name      string `db:"name"`
		Direction string `db:"direction"`
	}
	require.NoError(t, db.Select(&rows, `
		SELECT t.name AS track, tc.name, tc.direction
		FROM track_configs tc JOIN tracks t ON t.id = tc.track_id
		WHERE tc.deleted = false AND tc.geometry_source = 'seed' AND tc.direction IS NOT NULL
		  AND (   (tc.name ~* '\mccw\M|counter[- ]?clockwise|anti[- ]?clockwise' AND tc.direction = 'cw')
		       OR (tc.name ~* '\mcw\M|clockwise' AND tc.name !~* 'ccw|counter|anti' AND tc.direction = 'ccw'))`))
	for _, r := range rows {
		t.Errorf("%s / %q is named for one direction but its corners run %s", r.Track, r.Name, r.Direction)
	}
}

func TestSeededReversePairsRunOppositeWays(t *testing.T) {
	db := testDB(t)
	var rows []struct {
		Track string `db:"track"`
		Base  string `db:"base"`
		Same  bool   `db:"same"`
	}
	require.NoError(t, db.Select(&rows, `
		SELECT t.name AS track, a.name AS base, (a.direction = b.direction) AS same
		FROM track_configs a
		JOIN track_configs b ON b.track_id = a.track_id AND b.id <> a.id
		                    AND lower(b.name) = lower(a.name) || ' reverse'
		JOIN tracks t ON t.id = a.track_id
		WHERE a.deleted = false AND b.deleted = false AND a.geometry_source = 'seed'
		  AND a.direction IS NOT NULL AND b.direction IS NOT NULL`))
	for _, r := range rows {
		assert.False(t, r.Same, "%s: %q and its reverse run the same way", r.Track, r.Base)
	}
}

func strPtr(s string) *string { return &s }
