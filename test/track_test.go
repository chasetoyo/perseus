package main_test

// Epic 3 — Track Management integration tests.
//
// Prerequisites: run `make migrate-up` before executing these tests so the
// schema is current and seed data is present.
//
// All tests that mutate the DB clean up after themselves via t.Cleanup.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"perseus/internal/model"
)

// summitPointUUID is a stable seeded track UUID from the JSON catalog.
const summitPointUUID = "0b342c1e-9a18-4e35-9064-6d41911d101a"

// clubConfigUUID is the default "Club" config for Summit Point.
const clubConfigUUID = "394244fa-379e-4de7-b64c-63535d3911f1"

// ─── List tracks ─────────────────────────────────────────────────────────────

func TestListTracks_DefaultPagination(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	dbUser := createFirebaseAndDBUser(t, env, adminUser)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/tracks?limit=5&offset=0", nil)
	req.Header.Set("Authorization", "Bearer "+dbUser.IDToken)
	env.router.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code)

	var resp model.TrackListResponse
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.LessOrEqual(t, len(resp.Tracks), 5)
	assert.Equal(t, 5, resp.Limit)
}

func TestListTracks_SearchByName(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	dbUser := createFirebaseAndDBUser(t, env, adminUser)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/tracks?name=summit&limit=10", nil)
	req.Header.Set("Authorization", "Bearer "+dbUser.IDToken)
	env.router.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code)

	var resp model.TrackListResponse
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	require.NotEmpty(t, resp.Tracks, "expected at least one result for 'summit'")
	found := false
	for _, tr := range resp.Tracks {
		if tr.Track.ID.String() == summitPointUUID {
			found = true
		}
	}
	assert.True(t, found, "Summit Point should appear in search results")
}

func TestListTracks_FilterByCountry(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	dbUser := createFirebaseAndDBUser(t, env, adminUser)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/tracks?country=United+States&limit=5", nil)
	req.Header.Set("Authorization", "Bearer "+dbUser.IDToken)
	env.router.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code)

	var resp model.TrackListResponse
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	for _, tr := range resp.Tracks {
		if tr.Track.Country != nil {
			assert.Equal(t, "United States", *tr.Track.Country)
		}
	}
}

func TestListTracks_LimitClamped(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	dbUser := createFirebaseAndDBUser(t, env, adminUser)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/tracks?limit=9999", nil)
	req.Header.Set("Authorization", "Bearer "+dbUser.IDToken)
	env.router.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code)

	var resp model.TrackListResponse
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.LessOrEqual(t, len(resp.Tracks), 100, "limit should be clamped to 100")
}

// ─── Get single track ─────────────────────────────────────────────────────────

func TestGetTrack_WithConfigs_Seeded(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	dbUser := createFirebaseAndDBUser(t, env, adminUser)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/tracks/"+summitPointUUID, nil)
	req.Header.Set("Authorization", "Bearer "+dbUser.IDToken)
	env.router.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())

	var resp model.TrackWithConfigs
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.Equal(t, summitPointUUID, resp.Track.ID.String())
	assert.Equal(t, "Summit point", resp.Track.Name)
	assert.NotNil(t, resp.Track.Bounds, "bounds should be populated")
	assert.NotNil(t, resp.Track.Center, "center should be populated")
	assert.InDelta(t, 39.24, resp.Track.Bounds.North, 0.01)
	assert.InDelta(t, 39.23, resp.Track.Bounds.South, 0.01)
	assert.NotEmpty(t, resp.Configs, "Summit Point should have at least one config")

	foundClub := false
	for _, cfg := range resp.Configs {
		if cfg.ID.String() == clubConfigUUID {
			foundClub = true
			assert.NotNil(t, cfg.StartLine, "Club config should have a start line")
		}
	}
	assert.True(t, foundClub, "Club config should be present")
}

func TestGetTrack_InvalidUUID(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	dbUser := createFirebaseAndDBUser(t, env, adminUser)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/tracks/not-a-uuid", nil)
	req.Header.Set("Authorization", "Bearer "+dbUser.IDToken)
	env.router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestGetTrack_NotFound(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	dbUser := createFirebaseAndDBUser(t, env, adminUser)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/tracks/00000000-0000-0000-0000-000000000001", nil)
	req.Header.Set("Authorization", "Bearer "+dbUser.IDToken)
	env.router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusNotFound, w.Code)
}

// ─── Create track ─────────────────────────────────────────────────────────────

func TestCreateTrack_MinimumFields(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	dbUser := createFirebaseAndDBUser(t, env, adminUser)

	payload := model.CreateTrackInput{Name: "My Test Circuit"}
	body, _ := json.Marshal(payload)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/tracks", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+dbUser.IDToken)
	req.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w, req)

	require.Equal(t, http.StatusCreated, w.Code, "body: %s", w.Body.String())

	var created model.Track
	require.NoError(t, json.NewDecoder(w.Body).Decode(&created))
	assert.Equal(t, "My Test Circuit", created.Name)
	assert.Nil(t, created.Bounds, "no bounds provided — should be nil")
	assert.Nil(t, created.Center, "no center provided — should be nil")

	t.Cleanup(func() {
		_, _ = env.firebaseDB.ExecContext(context.Background(),
			"DELETE FROM tracks WHERE id = $1", created.ID)
	})
}

func TestCreateTrack_WithBoundsAndCenter(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	dbUser := createFirebaseAndDBUser(t, env, adminUser)

	north, east, south, west := 39.30, -77.90, 39.20, -78.10
	lat, lng := 39.25, -78.00

	payload := model.CreateTrackInput{
		Name: "Bounds Test Circuit",
		Bounds: &model.TrackBounds{
			North: north, East: east, South: south, West: west,
		},
		Center: &model.TrackCenter{Lat: lat, Lng: lng},
	}
	body, _ := json.Marshal(payload)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/tracks", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+dbUser.IDToken)
	req.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w, req)

	require.Equal(t, http.StatusCreated, w.Code, "body: %s", w.Body.String())

	var created model.Track
	require.NoError(t, json.NewDecoder(w.Body).Decode(&created))
	require.NotNil(t, created.Bounds)
	assert.InDelta(t, north, created.Bounds.North, 0.0001)
	assert.InDelta(t, east, created.Bounds.East, 0.0001)
	assert.InDelta(t, south, created.Bounds.South, 0.0001)
	assert.InDelta(t, west, created.Bounds.West, 0.0001)
	require.NotNil(t, created.Center)
	assert.InDelta(t, lat, created.Center.Lat, 0.0001)
	assert.InDelta(t, lng, created.Center.Lng, 0.0001)

	t.Cleanup(func() {
		_, _ = env.firebaseDB.ExecContext(context.Background(),
			"DELETE FROM tracks WHERE id = $1", created.ID)
	})
}

func TestCreateTrack_NameTooLong(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	dbUser := createFirebaseAndDBUser(t, env, adminUser)

	longName := make([]byte, 256)
	for i := range longName {
		longName[i] = 'A'
	}
	payload := map[string]interface{}{"name": string(longName)}
	body, _ := json.Marshal(payload)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/tracks", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+dbUser.IDToken)
	req.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestCreateTrack_NorthSouthSwapped(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	dbUser := createFirebaseAndDBUser(t, env, adminUser)

	// south > north is geographically invalid.
	payload := model.CreateTrackInput{
		Name: "Invalid Bounds",
		Bounds: &model.TrackBounds{
			North: 39.20, East: -77.90, South: 39.30, West: -78.10, // south > north
		},
	}
	body, _ := json.Marshal(payload)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/tracks", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+dbUser.IDToken)
	req.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestCreateTrack_InvalidLatitude(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	dbUser := createFirebaseAndDBUser(t, env, adminUser)

	payload := model.CreateTrackInput{
		Name: "Out of Range",
		Bounds: &model.TrackBounds{
			North: 95.0, East: -77.90, South: 39.20, West: -78.10, // lat > 90
		},
	}
	body, _ := json.Marshal(payload)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/tracks", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+dbUser.IDToken)
	req.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestCreateTrack_InvalidLongitude(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	dbUser := createFirebaseAndDBUser(t, env, adminUser)

	payload := model.CreateTrackInput{
		Name: "Out of Range Lng",
		Bounds: &model.TrackBounds{
			North: 39.30, East: 200.0, South: 39.20, West: -78.10, // lng > 180
		},
	}
	body, _ := json.Marshal(payload)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/tracks", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+dbUser.IDToken)
	req.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestCreateTrack_NegativeLengthM(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	dbUser := createFirebaseAndDBUser(t, env, adminUser)

	neg := -100
	payload := model.CreateTrackInput{Name: "Negative Length", LengthM: &neg}
	body, _ := json.Marshal(payload)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/tracks", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+dbUser.IDToken)
	req.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
}

// ─── Update track ─────────────────────────────────────────────────────────────

func TestUpdateTrack_Success(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	dbUser := createFirebaseAndDBUser(t, env, adminUser)

	// Create a track to update.
	created := createTestTrack(t, env, dbUser.IDToken, "Update Me Circuit")

	newName := "Updated Circuit Name"
	payload := model.UpdateTrackInput{Name: &newName}
	body, _ := json.Marshal(payload)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "/tracks/"+created.ID.String(), bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+dbUser.IDToken)
	req.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())

	var updated model.Track
	require.NoError(t, json.NewDecoder(w.Body).Decode(&updated))
	assert.Equal(t, newName, updated.Name)
}

func TestUpdateTrack_EmptyBody(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	dbUser := createFirebaseAndDBUser(t, env, adminUser)

	created := createTestTrack(t, env, dbUser.IDToken, "Empty Update Circuit")

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "/tracks/"+created.ID.String(),
		bytes.NewReader([]byte(`{}`)))
	req.Header.Set("Authorization", "Bearer "+dbUser.IDToken)
	req.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestUpdateTrack_NotFound(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	dbUser := createFirebaseAndDBUser(t, env, adminUser)

	newName := "Ghost"
	payload := model.UpdateTrackInput{Name: &newName}
	body, _ := json.Marshal(payload)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "/tracks/00000000-0000-0000-0000-000000000001",
		bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+dbUser.IDToken)
	req.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusNotFound, w.Code)
}

// ─── Delete track ─────────────────────────────────────────────────────────────

// TestDeleteTrack_HidesTrackAndConfigs asserts the soft-delete contract: a
// deleted track's row survives (so sessions keep their track_config_id link),
// but the track and its configs become unreachable through the API. This
// used to be TestDeleteTrack_CascadesConfigs and asserted the FK actually
// removed the config row — that stopped being true once DELETE became a soft
// delete (`deleted = true`), which never fires the cascade. The row surviving
// is correct; configs staying reachable would not be.
func TestDeleteTrack_HidesTrackAndConfigs(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	dbUser := createFirebaseAndDBUser(t, env, adminUser)

	track := createTestTrack(t, env, dbUser.IDToken, "Delete Cascade Circuit")

	// Create a config on the track.
	configPayload := model.CreateTrackConfigInput{Name: "Layout A"}
	cfgBody, _ := json.Marshal(configPayload)
	cfgW := httptest.NewRecorder()
	cfgReq := httptest.NewRequest(http.MethodPost, "/tracks/"+track.ID.String()+"/configs",
		bytes.NewReader(cfgBody))
	cfgReq.Header.Set("Authorization", "Bearer "+dbUser.IDToken)
	cfgReq.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(cfgW, cfgReq)
	require.Equal(t, http.StatusCreated, cfgW.Code)

	var cfg model.TrackConfig
	require.NoError(t, json.NewDecoder(cfgW.Body).Decode(&cfg))

	// Delete the track.
	delW := httptest.NewRecorder()
	delReq := httptest.NewRequest(http.MethodDelete, "/tracks/"+track.ID.String(), nil)
	delReq.Header.Set("Authorization", "Bearer "+dbUser.IDToken)
	env.router.ServeHTTP(delW, delReq)
	require.Equal(t, http.StatusNoContent, delW.Code)

	// The track row must survive the delete — sessions reference
	// track_config_id with ON DELETE SET NULL, and a hard delete would
	// silently strip the track from every session recorded there.
	var trackRowCount int
	err := env.firebaseDB.GetContext(context.Background(), &trackRowCount,
		"SELECT COUNT(*) FROM tracks WHERE id = $1", track.ID)
	require.NoError(t, err)
	assert.Equal(t, 1, trackRowCount, "soft-deleted track row must still exist")

	// The config row must survive too — it hangs off the surviving track row,
	// not a cascade.
	var configRowCount int
	err = env.firebaseDB.GetContext(context.Background(), &configRowCount,
		"SELECT COUNT(*) FROM track_configs WHERE id = $1", cfg.ID)
	require.NoError(t, err)
	assert.Equal(t, 1, configRowCount, "config row hangs off the surviving track row")

	// But neither is reachable through the API: GET must 404 the track...
	getW := httptest.NewRecorder()
	getReq := httptest.NewRequest(http.MethodGet, "/tracks/"+track.ID.String(), nil)
	getReq.Header.Set("Authorization", "Bearer "+dbUser.IDToken)
	env.router.ServeHTTP(getW, getReq)
	assert.Equal(t, http.StatusNotFound, getW.Code, "a deleted track must not be gettable")

	// ...and it must not surface in a list search for its name either, which
	// would leak both the track and its configs back into view.
	listW := httptest.NewRecorder()
	listReq := httptest.NewRequest(http.MethodGet, "/tracks?name=Delete+Cascade+Circuit&limit=10", nil)
	listReq.Header.Set("Authorization", "Bearer "+dbUser.IDToken)
	env.router.ServeHTTP(listW, listReq)
	require.Equal(t, http.StatusOK, listW.Code)

	var listResp model.TrackListResponse
	require.NoError(t, json.NewDecoder(listW.Body).Decode(&listResp))
	for _, tr := range listResp.Tracks {
		assert.NotEqual(t, track.ID, tr.Track.ID, "a deleted track must not appear in list results")
	}
}

// ─── Track configs ────────────────────────────────────────────────────────────

func TestCreateTrackConfig_MinimumFields(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	dbUser := createFirebaseAndDBUser(t, env, adminUser)

	track := createTestTrack(t, env, dbUser.IDToken, "Config Host Circuit")

	payload := model.CreateTrackConfigInput{Name: "Full Layout"}
	body, _ := json.Marshal(payload)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/tracks/"+track.ID.String()+"/configs",
		bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+dbUser.IDToken)
	req.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w, req)

	require.Equal(t, http.StatusCreated, w.Code, "body: %s", w.Body.String())

	var cfg model.TrackConfig
	require.NoError(t, json.NewDecoder(w.Body).Decode(&cfg))
	assert.Equal(t, "Full Layout", cfg.Name)
	assert.Equal(t, track.ID, cfg.TrackID)
}

func TestCreateTrackConfig_DuplicateName(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	dbUser := createFirebaseAndDBUser(t, env, adminUser)

	track := createTestTrack(t, env, dbUser.IDToken, "Duplicate Config Circuit")

	payload := model.CreateTrackConfigInput{Name: "Layout A"}
	body, _ := json.Marshal(payload)

	// First create.
	w1 := httptest.NewRecorder()
	r1 := httptest.NewRequest(http.MethodPost, "/tracks/"+track.ID.String()+"/configs",
		bytes.NewReader(body))
	r1.Header.Set("Authorization", "Bearer "+dbUser.IDToken)
	r1.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w1, r1)
	require.Equal(t, http.StatusCreated, w1.Code)

	// Duplicate create.
	body2, _ := json.Marshal(payload)
	w2 := httptest.NewRecorder()
	r2 := httptest.NewRequest(http.MethodPost, "/tracks/"+track.ID.String()+"/configs",
		bytes.NewReader(body2))
	r2.Header.Set("Authorization", "Bearer "+dbUser.IDToken)
	r2.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w2, r2)
	assert.Equal(t, http.StatusConflict, w2.Code)
}

func TestCreateTrackConfig_WithStartLine(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	dbUser := createFirebaseAndDBUser(t, env, adminUser)

	track := createTestTrack(t, env, dbUser.IDToken, "StartLine Circuit")

	startLine := json.RawMessage(`[39.235, -77.969, 39.235, -77.969]`)
	payload := model.CreateTrackConfigInput{
		Name:      "Main Layout",
		StartLine: &startLine,
	}
	body, _ := json.Marshal(payload)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/tracks/"+track.ID.String()+"/configs",
		bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+dbUser.IDToken)
	req.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w, req)

	require.Equal(t, http.StatusCreated, w.Code, "body: %s", w.Body.String())

	var cfg model.TrackConfig
	require.NoError(t, json.NewDecoder(w.Body).Decode(&cfg))
	assert.NotNil(t, cfg.StartLine)
}

func TestCreateTrackConfig_TrackNotFound(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	dbUser := createFirebaseAndDBUser(t, env, adminUser)

	payload := model.CreateTrackConfigInput{Name: "Orphan Config"}
	body, _ := json.Marshal(payload)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost,
		"/tracks/00000000-0000-0000-0000-000000000001/configs",
		bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+dbUser.IDToken)
	req.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusNotFound, w.Code)
}

func TestUpdateTrackConfig_Success(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	dbUser := createFirebaseAndDBUser(t, env, adminUser)

	track := createTestTrack(t, env, dbUser.IDToken, "Config Update Circuit")
	cfg := createTestConfig(t, env, dbUser.IDToken, track.ID.String(), "Original Name")

	newName := "Revised Name"
	payload := model.UpdateTrackConfigInput{Name: &newName}
	body, _ := json.Marshal(payload)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut,
		fmt.Sprintf("/tracks/%s/configs/%s", track.ID.String(), cfg.ID.String()),
		bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+dbUser.IDToken)
	req.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())

	var updated model.TrackConfig
	require.NoError(t, json.NewDecoder(w.Body).Decode(&updated))
	assert.Equal(t, newName, updated.Name)
}

func TestDeleteTrackConfig_Success(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	dbUser := createFirebaseAndDBUser(t, env, adminUser)

	track := createTestTrack(t, env, dbUser.IDToken, "Config Delete Circuit")
	cfg := createTestConfig(t, env, dbUser.IDToken, track.ID.String(), "Deletable Layout")

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodDelete,
		fmt.Sprintf("/tracks/%s/configs/%s", track.ID.String(), cfg.ID.String()),
		nil)
	req.Header.Set("Authorization", "Bearer "+dbUser.IDToken)
	env.router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusNoContent, w.Code)

	// Verify gone via DB.
	var count int
	err := env.firebaseDB.GetContext(context.Background(), &count,
		"SELECT COUNT(*) FROM track_configs WHERE id = $1", cfg.ID)
	require.NoError(t, err)
	assert.Equal(t, 0, count, "deleted config should not exist in DB")
}

// ─── Ownership ────────────────────────────────────────────────────────────────

func TestListTracks_ExcludesOtherUsersTracksButIncludesOfficial(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	owner := createFirebaseAndDBUser(t, env, adminUser)
	other := createFirebaseAndDBUser(t, env, adminUser)

	suffix := fmt.Sprintf("%d", randomInt())
	mine := createTestTrack(t, env, owner.IDToken, "Owner Scope Circuit "+suffix)
	_ = createTestTrack(t, env, other.IDToken, "Other Scope Circuit "+suffix)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/tracks?name=Scope+Circuit+"+suffix+"&limit=100", nil)
	req.Header.Set("Authorization", "Bearer "+owner.IDToken)
	env.router.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())

	var resp model.TrackListResponse
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))

	found := false
	for _, tr := range resp.Tracks {
		if tr.Track.ID == mine.ID {
			found = true
		}
	}
	assert.True(t, found, "the caller's own track should be listed")
	assert.Len(t, resp.Tracks, 1, "another user's track must not be listed")

	// Summit Point is an official seeded track — visible regardless of owner.
	w2 := httptest.NewRecorder()
	req2 := httptest.NewRequest(http.MethodGet, "/tracks?name=summit&limit=5", nil)
	req2.Header.Set("Authorization", "Bearer "+owner.IDToken)
	env.router.ServeHTTP(w2, req2)
	require.Equal(t, http.StatusOK, w2.Code)

	var resp2 model.TrackListResponse
	require.NoError(t, json.NewDecoder(w2.Body).Decode(&resp2))
	assert.NotEmpty(t, resp2.Tracks, "official tracks should be visible to any caller")
}

func TestGetTrack_OtherUsersTrack_NotFound(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	owner := createFirebaseAndDBUser(t, env, adminUser)
	other := createFirebaseAndDBUser(t, env, adminUser)

	track := createTestTrack(t, env, owner.IDToken, "Private Get Circuit")

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/tracks/"+track.ID.String(), nil)
	req.Header.Set("Authorization", "Bearer "+other.IDToken)
	env.router.ServeHTTP(w, req)

	// Collapsed to 404, never 403 — a caller must not learn a track exists by
	// guessing its UUID.
	assert.Equal(t, http.StatusNotFound, w.Code)
}

func TestUpdateTrack_NonOwner_Forbidden(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	owner := createFirebaseAndDBUser(t, env, adminUser)
	other := createFirebaseAndDBUser(t, env, adminUser)

	track := createTestTrack(t, env, owner.IDToken, "Private Update Circuit")

	newName := "Hijacked Name"
	payload := model.UpdateTrackInput{Name: &newName}
	body, _ := json.Marshal(payload)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "/tracks/"+track.ID.String(), bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+other.IDToken)
	req.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusForbidden, w.Code)
}

func TestDeleteTrack_NonOwner_Forbidden(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	owner := createFirebaseAndDBUser(t, env, adminUser)
	other := createFirebaseAndDBUser(t, env, adminUser)

	track := createTestTrack(t, env, owner.IDToken, "Private Delete Circuit")

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodDelete, "/tracks/"+track.ID.String(), nil)
	req.Header.Set("Authorization", "Bearer "+other.IDToken)
	env.router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusForbidden, w.Code)
}

func TestUpdateTrack_Admin_CanMutateOfficialTrack(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	official := createTestOfficialTrack(t, env, "Admin-Editable Official Circuit")

	newName := "Renamed By Admin"
	payload := model.UpdateTrackInput{Name: &newName}
	body, _ := json.Marshal(payload)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "/tracks/"+official, bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+adminUser.IDToken)
	req.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())

	var updated model.Track
	require.NoError(t, json.NewDecoder(w.Body).Decode(&updated))
	assert.Equal(t, newName, updated.Name)
}

func TestUpdateTrack_NonAdmin_CannotMutateOfficialTrack(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	dbUser := createFirebaseAndDBUser(t, env, adminUser)
	official := createTestOfficialTrack(t, env, "Non-Admin-Blocked Official Circuit")

	newName := "Should Not Apply"
	payload := model.UpdateTrackInput{Name: &newName}
	body, _ := json.Marshal(payload)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "/tracks/"+official, bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+dbUser.IDToken)
	req.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusForbidden, w.Code)
}

func TestCreateTrack_NonAdmin_ForcesOfficialFalse(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	dbUser := createFirebaseAndDBUser(t, env, adminUser)

	official := true
	payload := model.CreateTrackInput{Name: "Not Really Official Circuit", Official: &official}
	body, _ := json.Marshal(payload)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/tracks", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+dbUser.IDToken)
	req.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w, req)

	require.Equal(t, http.StatusCreated, w.Code, "body: %s", w.Body.String())

	var created model.Track
	require.NoError(t, json.NewDecoder(w.Body).Decode(&created))
	assert.False(t, created.Official, "a non-admin must not be able to self-declare a track official")

	t.Cleanup(func() {
		_, _ = env.firebaseDB.ExecContext(context.Background(),
			"DELETE FROM tracks WHERE id = $1", created.ID)
	})
}

// ─── Config scoping ─────────────────────────────────────────────────────────

// TestCreateTrackConfig_NonOwner_Succeeds_ForcesOfficialAndDefaultFalse covers
// P2 through the router: any signed-in driver may add a private layout to a
// track they do not own, but the response can never claim official status or
// default-layout status for itself.
func TestCreateTrackConfig_NonOwner_Succeeds_ForcesOfficialAndDefaultFalse(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	owner := createFirebaseAndDBUser(t, env, adminUser)
	other := createFirebaseAndDBUser(t, env, adminUser)

	track := createTestTrack(t, env, owner.IDToken, "Config Scoping Host Circuit")

	official := true
	isDefault := true
	payload := model.CreateTrackConfigInput{
		Name:      "Other's Private Layout",
		Official:  &official,
		IsDefault: &isDefault,
	}
	body, _ := json.Marshal(payload)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/tracks/"+track.ID.String()+"/configs",
		bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+other.IDToken)
	req.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w, req)

	require.Equal(t, http.StatusCreated, w.Code, "body: %s", w.Body.String())

	var cfg model.TrackConfig
	require.NoError(t, json.NewDecoder(w.Body).Decode(&cfg))
	assert.False(t, cfg.Official, "a non-admin must not be able to self-declare a config official")
	assert.False(t, cfg.IsDefault, "a caller who isn't the track's owner must not be able to set the default layout")

	t.Cleanup(func() {
		_, _ = env.firebaseDB.ExecContext(context.Background(),
			"DELETE FROM track_configs WHERE id = $1", cfg.ID)
	})
}

// TestGetTrack_HidesOtherDriversPrivateConfigsButIncludesOfficial covers P3's
// read scoping through the router: a stranger's GET must not surface another
// driver's private layout, but seeded/official layouts stay visible to
// everyone.
func TestGetTrack_HidesOtherDriversPrivateConfigsButIncludesOfficial(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	owner := createFirebaseAndDBUser(t, env, adminUser)
	stranger := createFirebaseAndDBUser(t, env, adminUser)

	// Summit Point is a seeded, official track — any config the owner adds to
	// it is a private layout on a track neither of them owns.
	private := createTestConfig(t, env, owner.IDToken, summitPointUUID, fmt.Sprintf("Owner Private Layout %d", randomInt()))

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/tracks/"+summitPointUUID, nil)
	req.Header.Set("Authorization", "Bearer "+stranger.IDToken)
	env.router.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())

	var resp model.TrackWithConfigs
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))

	foundPrivate := false
	foundOfficial := false
	for _, cfg := range resp.Configs {
		if cfg.ID == private.ID {
			foundPrivate = true
		}
		if cfg.ID.String() == clubConfigUUID {
			foundOfficial = true
		}
	}
	assert.False(t, foundPrivate, "a stranger must not see another driver's private layout")
	assert.True(t, foundOfficial, "official/seeded layouts must remain visible to a stranger")
}

// TestUpdateTrackConfig_Creator_NonOwner_Succeeds covers P3's write scoping:
// the config's creator may edit it even though they do not own the track it
// lives on.
func TestUpdateTrackConfig_Creator_NonOwner_Succeeds(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	owner := createFirebaseAndDBUser(t, env, adminUser)
	creator := createFirebaseAndDBUser(t, env, adminUser)

	track := createTestTrack(t, env, owner.IDToken, "Creator Update Circuit")
	cfg := createTestConfig(t, env, creator.IDToken, track.ID.String(), "Creator's Layout")

	newName := "Creator's Revised Layout"
	payload := model.UpdateTrackConfigInput{Name: &newName}
	body, _ := json.Marshal(payload)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut,
		fmt.Sprintf("/tracks/%s/configs/%s", track.ID.String(), cfg.ID.String()),
		bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+creator.IDToken)
	req.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())

	var updated model.TrackConfig
	require.NoError(t, json.NewDecoder(w.Body).Decode(&updated))
	assert.Equal(t, newName, updated.Name)
}

// TestDeleteTrackConfig_Creator_NonOwner_Succeeds is the delete-side
// counterpart of TestUpdateTrackConfig_Creator_NonOwner_Succeeds.
func TestDeleteTrackConfig_Creator_NonOwner_Succeeds(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	owner := createFirebaseAndDBUser(t, env, adminUser)
	creator := createFirebaseAndDBUser(t, env, adminUser)

	track := createTestTrack(t, env, owner.IDToken, "Creator Delete Circuit")
	cfg := createTestConfig(t, env, creator.IDToken, track.ID.String(), "Creator's Deletable Layout")

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodDelete,
		fmt.Sprintf("/tracks/%s/configs/%s", track.ID.String(), cfg.ID.String()),
		nil)
	req.Header.Set("Authorization", "Bearer "+creator.IDToken)
	env.router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusNoContent, w.Code)
}

// TestUpdateTrackConfig_NonCreatorNonOwner_Forbidden covers the negative
// case: a caller who neither created the config nor owns the track it lives
// on must be rejected. This is the case a swapped {trackID}/{configID} route
// param would silently let through.
func TestUpdateTrackConfig_NonCreatorNonOwner_Forbidden(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	owner := createFirebaseAndDBUser(t, env, adminUser)
	creator := createFirebaseAndDBUser(t, env, adminUser)
	stranger := createFirebaseAndDBUser(t, env, adminUser)

	track := createTestTrack(t, env, owner.IDToken, "Forbidden Update Circuit")
	cfg := createTestConfig(t, env, creator.IDToken, track.ID.String(), "Not Yours To Edit")

	newName := "Hijacked Layout Name"
	payload := model.UpdateTrackConfigInput{Name: &newName}
	body, _ := json.Marshal(payload)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut,
		fmt.Sprintf("/tracks/%s/configs/%s", track.ID.String(), cfg.ID.String()),
		bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+stranger.IDToken)
	req.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusForbidden, w.Code)
}

// TestDeleteTrackConfig_NonCreatorNonOwner_Forbidden is the delete-side
// counterpart of TestUpdateTrackConfig_NonCreatorNonOwner_Forbidden.
func TestDeleteTrackConfig_NonCreatorNonOwner_Forbidden(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	owner := createFirebaseAndDBUser(t, env, adminUser)
	creator := createFirebaseAndDBUser(t, env, adminUser)
	stranger := createFirebaseAndDBUser(t, env, adminUser)

	track := createTestTrack(t, env, owner.IDToken, "Forbidden Delete Circuit")
	cfg := createTestConfig(t, env, creator.IDToken, track.ID.String(), "Not Yours To Delete")

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodDelete,
		fmt.Sprintf("/tracks/%s/configs/%s", track.ID.String(), cfg.ID.String()),
		nil)
	req.Header.Set("Authorization", "Bearer "+stranger.IDToken)
	env.router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusForbidden, w.Code)
}

// ─── Helpers ──────────────────────────────────────────────────────────────────

// createTestOfficialTrack inserts an unowned, official track directly — the
// shape a seeded circuit takes — and returns its ID. Not reachable through
// the API since a non-admin caller can never leave a track ownerless.
func createTestOfficialTrack(t *testing.T, env *testEnv, name string) string {
	t.Helper()

	var id string
	err := env.firebaseDB.QueryRowContext(context.Background(), `
		INSERT INTO tracks (id, name, official, track_type, created_at, updated_at)
		VALUES (uuid_generate_v4(), $1, true, 'car', NOW(), NOW())
		RETURNING id`, name).Scan(&id)
	require.NoError(t, err)

	t.Cleanup(func() {
		_, _ = env.firebaseDB.ExecContext(context.Background(),
			"DELETE FROM tracks WHERE id = $1", id)
	})

	return id
}

// createTestTrack creates a track and registers a cleanup to delete it.
func createTestTrack(t *testing.T, env *testEnv, idToken, name string) *model.Track {
	t.Helper()

	payload := model.CreateTrackInput{Name: name}
	body, _ := json.Marshal(payload)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/tracks", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+idToken)
	req.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w, req)
	require.Equal(t, http.StatusCreated, w.Code, "createTestTrack failed: %s", w.Body.String())

	var track model.Track
	require.NoError(t, json.NewDecoder(w.Body).Decode(&track))

	t.Cleanup(func() {
		_, _ = env.firebaseDB.ExecContext(context.Background(),
			"DELETE FROM tracks WHERE id = $1", track.ID)
	})

	return &track
}

// createTestConfig creates a config on a track and registers cleanup.
func createTestConfig(t *testing.T, env *testEnv, idToken, trackID, name string) *model.TrackConfig {
	t.Helper()

	payload := model.CreateTrackConfigInput{Name: name}
	body, _ := json.Marshal(payload)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/tracks/"+trackID+"/configs",
		bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+idToken)
	req.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w, req)
	require.Equal(t, http.StatusCreated, w.Code, "createTestConfig failed: %s", w.Body.String())

	var cfg model.TrackConfig
	require.NoError(t, json.NewDecoder(w.Body).Decode(&cfg))

	t.Cleanup(func() {
		_, _ = env.firebaseDB.ExecContext(context.Background(),
			"DELETE FROM track_configs WHERE id = $1", cfg.ID)
	})

	return &cfg
}
