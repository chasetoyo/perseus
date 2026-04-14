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
	fbUser := createFirebaseUser(t, env)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/tracks?limit=5&offset=0", nil)
	req.Header.Set("Authorization", "Bearer "+fbUser.IDToken)
	env.router.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code)

	var resp model.TrackListResponse
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.LessOrEqual(t, len(resp.Tracks), 5)
	assert.Equal(t, 5, resp.Limit)
}

func TestListTracks_SearchByName(t *testing.T) {
	env := setupTestEnv(t)
	fbUser := createFirebaseUser(t, env)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/tracks?search=summit&limit=10", nil)
	req.Header.Set("Authorization", "Bearer "+fbUser.IDToken)
	env.router.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code)

	var resp model.TrackListResponse
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	require.NotEmpty(t, resp.Tracks, "expected at least one result for 'summit'")
	found := false
	for _, tr := range resp.Tracks {
		if tr.ID.String() == summitPointUUID {
			found = true
		}
	}
	assert.True(t, found, "Summit Point should appear in search results")
}

func TestListTracks_FilterByCountry(t *testing.T) {
	env := setupTestEnv(t)
	fbUser := createFirebaseUser(t, env)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/tracks?country=United+States&limit=5", nil)
	req.Header.Set("Authorization", "Bearer "+fbUser.IDToken)
	env.router.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code)

	var resp model.TrackListResponse
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	for _, tr := range resp.Tracks {
		if tr.Country != nil {
			assert.Equal(t, "United States", *tr.Country)
		}
	}
}

func TestListTracks_ViewportFilter(t *testing.T) {
	env := setupTestEnv(t)
	fbUser := createFirebaseUser(t, env)

	// Viewport that contains Summit Point (bounds_north~39.24, east~-77.97, south~39.23, west~-77.98).
	req := httptest.NewRequest(http.MethodGet,
		"/tracks?bounds_north=39.3&bounds_east=-77.9&bounds_south=39.2&bounds_west=-78.1&limit=20", nil)
	req.Header.Set("Authorization", "Bearer "+fbUser.IDToken)
	w := httptest.NewRecorder()
	env.router.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code)

	var resp model.TrackListResponse
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	found := false
	for _, tr := range resp.Tracks {
		if tr.ID.String() == summitPointUUID {
			found = true
		}
	}
	assert.True(t, found, "viewport filter should include Summit Point")
}

func TestListTracks_LimitClamped(t *testing.T) {
	env := setupTestEnv(t)
	fbUser := createFirebaseUser(t, env)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/tracks?limit=9999", nil)
	req.Header.Set("Authorization", "Bearer "+fbUser.IDToken)
	env.router.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code)

	var resp model.TrackListResponse
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.LessOrEqual(t, len(resp.Tracks), 100, "limit should be clamped to 100")
}

// ─── Get single track ─────────────────────────────────────────────────────────

func TestGetTrack_WithConfigs_Seeded(t *testing.T) {
	env := setupTestEnv(t)
	fbUser := createFirebaseUser(t, env)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/tracks/"+summitPointUUID, nil)
	req.Header.Set("Authorization", "Bearer "+fbUser.IDToken)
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
	fbUser := createFirebaseUser(t, env)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/tracks/not-a-uuid", nil)
	req.Header.Set("Authorization", "Bearer "+fbUser.IDToken)
	env.router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestGetTrack_NotFound(t *testing.T) {
	env := setupTestEnv(t)
	fbUser := createFirebaseUser(t, env)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/tracks/00000000-0000-0000-0000-000000000001", nil)
	req.Header.Set("Authorization", "Bearer "+fbUser.IDToken)
	env.router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusNotFound, w.Code)
}

// ─── Create track ─────────────────────────────────────────────────────────────

func TestCreateTrack_MinimumFields(t *testing.T) {
	env := setupTestEnv(t)
	fbUser := createFirebaseUser(t, env)

	payload := model.CreateTrackInput{Name: "My Test Circuit"}
	body, _ := json.Marshal(payload)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/tracks", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+fbUser.IDToken)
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
	fbUser := createFirebaseUser(t, env)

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
	req.Header.Set("Authorization", "Bearer "+fbUser.IDToken)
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
	fbUser := createFirebaseUser(t, env)

	longName := make([]byte, 256)
	for i := range longName {
		longName[i] = 'A'
	}
	payload := map[string]interface{}{"name": string(longName)}
	body, _ := json.Marshal(payload)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/tracks", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+fbUser.IDToken)
	req.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestCreateTrack_NorthSouthSwapped(t *testing.T) {
	env := setupTestEnv(t)
	fbUser := createFirebaseUser(t, env)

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
	req.Header.Set("Authorization", "Bearer "+fbUser.IDToken)
	req.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestCreateTrack_InvalidLatitude(t *testing.T) {
	env := setupTestEnv(t)
	fbUser := createFirebaseUser(t, env)

	payload := model.CreateTrackInput{
		Name: "Out of Range",
		Bounds: &model.TrackBounds{
			North: 95.0, East: -77.90, South: 39.20, West: -78.10, // lat > 90
		},
	}
	body, _ := json.Marshal(payload)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/tracks", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+fbUser.IDToken)
	req.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestCreateTrack_InvalidLongitude(t *testing.T) {
	env := setupTestEnv(t)
	fbUser := createFirebaseUser(t, env)

	payload := model.CreateTrackInput{
		Name: "Out of Range Lng",
		Bounds: &model.TrackBounds{
			North: 39.30, East: 200.0, South: 39.20, West: -78.10, // lng > 180
		},
	}
	body, _ := json.Marshal(payload)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/tracks", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+fbUser.IDToken)
	req.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestCreateTrack_NegativeLengthM(t *testing.T) {
	env := setupTestEnv(t)
	fbUser := createFirebaseUser(t, env)

	neg := -100
	payload := model.CreateTrackInput{Name: "Negative Length", LengthM: &neg}
	body, _ := json.Marshal(payload)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/tracks", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+fbUser.IDToken)
	req.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
}

// ─── Update track ─────────────────────────────────────────────────────────────

func TestUpdateTrack_Success(t *testing.T) {
	env := setupTestEnv(t)
	fbUser := createFirebaseUser(t, env)

	// Create a track to update.
	created := createTestTrack(t, env, fbUser.IDToken, "Update Me Circuit")

	newName := "Updated Circuit Name"
	payload := model.UpdateTrackInput{Name: &newName}
	body, _ := json.Marshal(payload)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "/tracks/"+created.ID.String(), bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+fbUser.IDToken)
	req.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())

	var updated model.Track
	require.NoError(t, json.NewDecoder(w.Body).Decode(&updated))
	assert.Equal(t, newName, updated.Name)
}

func TestUpdateTrack_EmptyBody(t *testing.T) {
	env := setupTestEnv(t)
	fbUser := createFirebaseUser(t, env)

	created := createTestTrack(t, env, fbUser.IDToken, "Empty Update Circuit")

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "/tracks/"+created.ID.String(),
		bytes.NewReader([]byte(`{}`)))
	req.Header.Set("Authorization", "Bearer "+fbUser.IDToken)
	req.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestUpdateTrack_NotFound(t *testing.T) {
	env := setupTestEnv(t)
	fbUser := createFirebaseUser(t, env)

	newName := "Ghost"
	payload := model.UpdateTrackInput{Name: &newName}
	body, _ := json.Marshal(payload)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "/tracks/00000000-0000-0000-0000-000000000001",
		bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+fbUser.IDToken)
	req.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusNotFound, w.Code)
}

// ─── Delete track ─────────────────────────────────────────────────────────────

func TestDeleteTrack_CascadesConfigs(t *testing.T) {
	env := setupTestEnv(t)
	fbUser := createFirebaseUser(t, env)

	track := createTestTrack(t, env, fbUser.IDToken, "Delete Cascade Circuit")

	// Create a config on the track.
	configPayload := model.CreateTrackConfigInput{Name: "Layout A"}
	cfgBody, _ := json.Marshal(configPayload)
	cfgW := httptest.NewRecorder()
	cfgReq := httptest.NewRequest(http.MethodPost, "/tracks/"+track.ID.String()+"/configs",
		bytes.NewReader(cfgBody))
	cfgReq.Header.Set("Authorization", "Bearer "+fbUser.IDToken)
	cfgReq.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(cfgW, cfgReq)
	require.Equal(t, http.StatusCreated, cfgW.Code)

	var cfg model.TrackConfig
	require.NoError(t, json.NewDecoder(cfgW.Body).Decode(&cfg))

	// Delete the track.
	delW := httptest.NewRecorder()
	delReq := httptest.NewRequest(http.MethodDelete, "/tracks/"+track.ID.String(), nil)
	delReq.Header.Set("Authorization", "Bearer "+fbUser.IDToken)
	env.router.ServeHTTP(delW, delReq)
	require.Equal(t, http.StatusNoContent, delW.Code)

	// Config should also be gone (FK cascade).
	var count int
	err := env.firebaseDB.GetContext(context.Background(), &count,
		"SELECT COUNT(*) FROM track_configs WHERE id = $1", cfg.ID)
	require.NoError(t, err)
	assert.Equal(t, 0, count, "cascaded config should be deleted")
}

// ─── Track configs ────────────────────────────────────────────────────────────

func TestCreateTrackConfig_MinimumFields(t *testing.T) {
	env := setupTestEnv(t)
	fbUser := createFirebaseUser(t, env)

	track := createTestTrack(t, env, fbUser.IDToken, "Config Host Circuit")

	payload := model.CreateTrackConfigInput{Name: "Full Layout"}
	body, _ := json.Marshal(payload)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/tracks/"+track.ID.String()+"/configs",
		bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+fbUser.IDToken)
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
	fbUser := createFirebaseUser(t, env)

	track := createTestTrack(t, env, fbUser.IDToken, "Duplicate Config Circuit")

	payload := model.CreateTrackConfigInput{Name: "Layout A"}
	body, _ := json.Marshal(payload)

	// First create.
	w1 := httptest.NewRecorder()
	r1 := httptest.NewRequest(http.MethodPost, "/tracks/"+track.ID.String()+"/configs",
		bytes.NewReader(body))
	r1.Header.Set("Authorization", "Bearer "+fbUser.IDToken)
	r1.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w1, r1)
	require.Equal(t, http.StatusCreated, w1.Code)

	// Duplicate create.
	body2, _ := json.Marshal(payload)
	w2 := httptest.NewRecorder()
	r2 := httptest.NewRequest(http.MethodPost, "/tracks/"+track.ID.String()+"/configs",
		bytes.NewReader(body2))
	r2.Header.Set("Authorization", "Bearer "+fbUser.IDToken)
	r2.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w2, r2)
	assert.Equal(t, http.StatusConflict, w2.Code)
}

func TestCreateTrackConfig_WithStartLine(t *testing.T) {
	env := setupTestEnv(t)
	fbUser := createFirebaseUser(t, env)

	track := createTestTrack(t, env, fbUser.IDToken, "StartLine Circuit")

	startLine := json.RawMessage(`[39.235, -77.969, 39.235, -77.969]`)
	payload := model.CreateTrackConfigInput{
		Name:      "Main Layout",
		StartLine: &startLine,
	}
	body, _ := json.Marshal(payload)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/tracks/"+track.ID.String()+"/configs",
		bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+fbUser.IDToken)
	req.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w, req)

	require.Equal(t, http.StatusCreated, w.Code, "body: %s", w.Body.String())

	var cfg model.TrackConfig
	require.NoError(t, json.NewDecoder(w.Body).Decode(&cfg))
	assert.NotNil(t, cfg.StartLine)
}

func TestCreateTrackConfig_TrackNotFound(t *testing.T) {
	env := setupTestEnv(t)
	fbUser := createFirebaseUser(t, env)

	payload := model.CreateTrackConfigInput{Name: "Orphan Config"}
	body, _ := json.Marshal(payload)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost,
		"/tracks/00000000-0000-0000-0000-000000000001/configs",
		bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+fbUser.IDToken)
	req.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusNotFound, w.Code)
}

func TestUpdateTrackConfig_Success(t *testing.T) {
	env := setupTestEnv(t)
	fbUser := createFirebaseUser(t, env)

	track := createTestTrack(t, env, fbUser.IDToken, "Config Update Circuit")
	cfg := createTestConfig(t, env, fbUser.IDToken, track.ID.String(), "Original Name")

	newName := "Revised Name"
	payload := model.UpdateTrackConfigInput{Name: &newName}
	body, _ := json.Marshal(payload)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut,
		fmt.Sprintf("/tracks/%s/configs/%s", track.ID.String(), cfg.ID.String()),
		bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+fbUser.IDToken)
	req.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())

	var updated model.TrackConfig
	require.NoError(t, json.NewDecoder(w.Body).Decode(&updated))
	assert.Equal(t, newName, updated.Name)
}

func TestDeleteTrackConfig_Success(t *testing.T) {
	env := setupTestEnv(t)
	fbUser := createFirebaseUser(t, env)

	track := createTestTrack(t, env, fbUser.IDToken, "Config Delete Circuit")
	cfg := createTestConfig(t, env, fbUser.IDToken, track.ID.String(), "Deletable Layout")

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodDelete,
		fmt.Sprintf("/tracks/%s/configs/%s", track.ID.String(), cfg.ID.String()),
		nil)
	req.Header.Set("Authorization", "Bearer "+fbUser.IDToken)
	env.router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusNoContent, w.Code)

	// Verify gone.
	getW := httptest.NewRecorder()
	getReq := httptest.NewRequest(http.MethodGet,
		fmt.Sprintf("/tracks/%s/configs", track.ID.String()),
		nil)
	getReq.Header.Set("Authorization", "Bearer "+fbUser.IDToken)
	env.router.ServeHTTP(getW, getReq)
	require.Equal(t, http.StatusOK, getW.Code)

	var configs []model.TrackConfig
	require.NoError(t, json.NewDecoder(getW.Body).Decode(&configs))
	for _, c := range configs {
		assert.NotEqual(t, cfg.ID, c.ID, "deleted config should not appear")
	}
}

// ─── Helpers ──────────────────────────────────────────────────────────────────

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
