package main_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"perseus/internal/model"
)

// ─── Helpers ──────────────────────────────────────────────────────────────────

// doVehicleRequest issues an authenticated request against the vehicle API.
// body may be nil for GET and DELETE.
func doVehicleRequest(t *testing.T, env *testEnv, method, path, idToken string, body interface{}) *httptest.ResponseRecorder {
	t.Helper()

	var reader *bytes.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		require.NoError(t, err)
		reader = bytes.NewReader(raw)
	} else {
		reader = bytes.NewReader(nil)
	}

	w := httptest.NewRecorder()
	req := httptest.NewRequest(method, path, reader)
	req.Header.Set("Authorization", "Bearer "+idToken)
	req.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w, req)
	return w
}

// createTestVehicle adds a vehicle through the API and registers cleanup.
func createTestVehicle(t *testing.T, env *testEnv, idToken string, input model.CreateVehicleInput) *model.Vehicle {
	t.Helper()

	w := doVehicleRequest(t, env, http.MethodPost, "/vehicles", idToken, input)
	require.Equal(t, http.StatusCreated, w.Code, "createTestVehicle failed: %s", w.Body.String())

	var v model.Vehicle
	require.NoError(t, json.NewDecoder(w.Body).Decode(&v))

	t.Cleanup(func() {
		_, _ = env.firebaseDB.ExecContext(context.Background(),
			"DELETE FROM vehicles WHERE id = $1", v.ID)
	})

	return &v
}

// uniqueVehicleName keeps parallel runs and leftover rows from colliding on
// the per-driver unique name.
func uniqueVehicleName(prefix string) string {
	return fmt.Sprintf("%s-%d", prefix, randomInt())
}

// ─── CRUD ─────────────────────────────────────────────────────────────────────

func TestCreateVehicle_MinimumFields(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	driver := createFirebaseAndDBUser(t, env, adminUser)

	v := createTestVehicle(t, env, driver.IDToken, model.CreateVehicleInput{Name: uniqueVehicleName("Miata")})

	assert.Equal(t, driver.InternalID, v.UserID)
	assert.True(t, v.IsDefault, "the first vehicle in an empty garage is the default")
	assert.Nil(t, v.Make)
	assert.Nil(t, v.Year)
}

func TestCreateVehicle_AllFields(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	driver := createFirebaseAndDBUser(t, env, adminUser)

	makeName, modelName := "Mazda", "MX-5 Miata"
	mods := "Coilovers, RB exhaust, 949 wheels"
	year, hp, weight := 1999, 140, 2300

	v := createTestVehicle(t, env, driver.IDToken, model.CreateVehicleInput{
		Name:               uniqueVehicleName("Track Miata"),
		Make:               &makeName,
		Model:              &modelName,
		Year:               &year,
		Horsepower:         &hp,
		WeightLbs:          &weight,
		OtherModifications: &mods,
	})

	require.NotNil(t, v.Make)
	assert.Equal(t, makeName, *v.Make)
	require.NotNil(t, v.Model)
	assert.Equal(t, modelName, *v.Model)
	require.NotNil(t, v.Year)
	assert.Equal(t, year, *v.Year)
	require.NotNil(t, v.Horsepower)
	assert.Equal(t, hp, *v.Horsepower)
	require.NotNil(t, v.WeightLbs)
	assert.Equal(t, weight, *v.WeightLbs)
	require.NotNil(t, v.OtherModifications)
	assert.Equal(t, mods, *v.OtherModifications)
}

func TestCreateVehicle_MissingName_Returns400(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	driver := createFirebaseAndDBUser(t, env, adminUser)

	w := doVehicleRequest(t, env, http.MethodPost, "/vehicles", driver.IDToken,
		map[string]any{"make": "Mazda"})

	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestCreateVehicle_NoAuth_Returns401(t *testing.T) {
	env := setupTestEnv(t)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/vehicles", bytes.NewReader([]byte(`{"name":"Miata"}`)))
	req.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusUnauthorized, w.Code)
}

// The name is unique within one garage. Two drivers both running a "Miata"
// is the expected case; one driver holding two is not.
func TestCreateVehicle_DuplicateNameSameDriver_Returns409(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	driver := createFirebaseAndDBUser(t, env, adminUser)

	name := uniqueVehicleName("Miata")
	createTestVehicle(t, env, driver.IDToken, model.CreateVehicleInput{Name: name})

	w := doVehicleRequest(t, env, http.MethodPost, "/vehicles", driver.IDToken,
		model.CreateVehicleInput{Name: name})

	assert.Equal(t, http.StatusConflict, w.Code)
}

func TestCreateVehicle_SameNameDifferentDrivers_Succeeds(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	driverA := createFirebaseAndDBUser(t, env, adminUser)
	driverB := createFirebaseAndDBUser(t, env, adminUser)

	name := uniqueVehicleName("Miata")
	a := createTestVehicle(t, env, driverA.IDToken, model.CreateVehicleInput{Name: name})
	b := createTestVehicle(t, env, driverB.IDToken, model.CreateVehicleInput{Name: name})

	assert.NotEqual(t, a.ID, b.ID)
	assert.Equal(t, name, a.Name)
	assert.Equal(t, name, b.Name)
}

func TestListVehicles_ScopedToDriverAndDefaultFirst(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	driver := createFirebaseAndDBUser(t, env, adminUser)
	stranger := createFirebaseAndDBUser(t, env, adminUser)

	first := createTestVehicle(t, env, driver.IDToken, model.CreateVehicleInput{Name: uniqueVehicleName("Miata")})
	second := createTestVehicle(t, env, driver.IDToken, model.CreateVehicleInput{Name: uniqueVehicleName("M3")})
	theirs := createTestVehicle(t, env, stranger.IDToken, model.CreateVehicleInput{Name: uniqueVehicleName("Civic")})

	w := doVehicleRequest(t, env, http.MethodGet, "/vehicles", driver.IDToken, nil)
	require.Equal(t, http.StatusOK, w.Code)

	var vehicles []model.Vehicle
	require.NoError(t, json.NewDecoder(w.Body).Decode(&vehicles))
	require.Len(t, vehicles, 2)

	assert.Equal(t, first.ID, vehicles[0].ID, "the default vehicle is listed first")
	assert.True(t, vehicles[0].IsDefault)
	assert.Equal(t, second.ID, vehicles[1].ID)

	for _, v := range vehicles {
		assert.NotEqual(t, theirs.ID, v.ID, "another driver's vehicle must not be listed")
	}
}

func TestGetVehicle_OtherDriversVehicle_Returns404(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	owner := createFirebaseAndDBUser(t, env, adminUser)
	stranger := createFirebaseAndDBUser(t, env, adminUser)

	v := createTestVehicle(t, env, owner.IDToken, model.CreateVehicleInput{Name: uniqueVehicleName("Miata")})

	w := doVehicleRequest(t, env, http.MethodGet, "/vehicles/"+v.ID.String(), stranger.IDToken, nil)

	// 404, never 403 — a driver must not learn another's vehicle exists by
	// guessing its UUID.
	assert.Equal(t, http.StatusNotFound, w.Code)
}

func TestUpdateVehicle_Success(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	driver := createFirebaseAndDBUser(t, env, adminUser)

	v := createTestVehicle(t, env, driver.IDToken, model.CreateVehicleInput{Name: uniqueVehicleName("Miata")})

	hp := 205
	mods := "Supercharger"
	w := doVehicleRequest(t, env, http.MethodPut, "/vehicles/"+v.ID.String(), driver.IDToken,
		model.UpdateVehicleInput{Horsepower: &hp, OtherModifications: &mods})
	require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())

	var updated model.Vehicle
	require.NoError(t, json.NewDecoder(w.Body).Decode(&updated))
	require.NotNil(t, updated.Horsepower)
	assert.Equal(t, hp, *updated.Horsepower)
	assert.Equal(t, v.Name, updated.Name, "an unmentioned field must be left alone")
}

func TestUpdateVehicle_OtherDriversVehicle_Returns404(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	owner := createFirebaseAndDBUser(t, env, adminUser)
	stranger := createFirebaseAndDBUser(t, env, adminUser)

	v := createTestVehicle(t, env, owner.IDToken, model.CreateVehicleInput{Name: uniqueVehicleName("Miata")})

	hijacked := "Hijacked"
	w := doVehicleRequest(t, env, http.MethodPut, "/vehicles/"+v.ID.String(), stranger.IDToken,
		model.UpdateVehicleInput{Name: &hijacked})

	assert.Equal(t, http.StatusNotFound, w.Code)
}

func TestUpdateVehicle_EmptyBody_Returns400(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	driver := createFirebaseAndDBUser(t, env, adminUser)

	v := createTestVehicle(t, env, driver.IDToken, model.CreateVehicleInput{Name: uniqueVehicleName("Miata")})

	w := doVehicleRequest(t, env, http.MethodPut, "/vehicles/"+v.ID.String(), driver.IDToken,
		model.UpdateVehicleInput{})

	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestDeleteVehicle_Success(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	driver := createFirebaseAndDBUser(t, env, adminUser)

	v := createTestVehicle(t, env, driver.IDToken, model.CreateVehicleInput{Name: uniqueVehicleName("Miata")})

	w := doVehicleRequest(t, env, http.MethodDelete, "/vehicles/"+v.ID.String(), driver.IDToken, nil)
	require.Equal(t, http.StatusNoContent, w.Code)

	w = doVehicleRequest(t, env, http.MethodGet, "/vehicles/"+v.ID.String(), driver.IDToken, nil)
	assert.Equal(t, http.StatusNotFound, w.Code, "a deleted vehicle must read as missing")
}

// Deleting frees the name. The recreated car is a new row, so sessions
// already recorded stay with the car they were actually run in.
func TestDeleteVehicle_ThenRecreateSameName_Succeeds(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	driver := createFirebaseAndDBUser(t, env, adminUser)

	name := uniqueVehicleName("Miata")
	original := createTestVehicle(t, env, driver.IDToken, model.CreateVehicleInput{Name: name})

	w := doVehicleRequest(t, env, http.MethodDelete, "/vehicles/"+original.ID.String(), driver.IDToken, nil)
	require.Equal(t, http.StatusNoContent, w.Code)

	recreated := createTestVehicle(t, env, driver.IDToken, model.CreateVehicleInput{Name: name})
	assert.NotEqual(t, original.ID, recreated.ID, "recreating must mint a new vehicle, not revive the old one")
	assert.True(t, recreated.IsDefault, "the only vehicle in the garage is the default again")
}

// ─── Default vehicle ──────────────────────────────────────────────────────────

func TestCreateVehicle_SecondVehicleIsNotDefault(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	driver := createFirebaseAndDBUser(t, env, adminUser)

	first := createTestVehicle(t, env, driver.IDToken, model.CreateVehicleInput{Name: uniqueVehicleName("Miata")})
	second := createTestVehicle(t, env, driver.IDToken, model.CreateVehicleInput{Name: uniqueVehicleName("M3")})

	assert.True(t, first.IsDefault)
	assert.False(t, second.IsDefault, "adding a car must not silently change which one is default")
}

func TestUpdateVehicle_PromoteToDefaultDemotesIncumbent(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	driver := createFirebaseAndDBUser(t, env, adminUser)

	first := createTestVehicle(t, env, driver.IDToken, model.CreateVehicleInput{Name: uniqueVehicleName("Miata")})
	second := createTestVehicle(t, env, driver.IDToken, model.CreateVehicleInput{Name: uniqueVehicleName("M3")})

	yes := true
	w := doVehicleRequest(t, env, http.MethodPut, "/vehicles/"+second.ID.String(), driver.IDToken,
		model.UpdateVehicleInput{IsDefault: &yes})
	require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())

	var promoted model.Vehicle
	require.NoError(t, json.NewDecoder(w.Body).Decode(&promoted))
	assert.True(t, promoted.IsDefault)

	w = doVehicleRequest(t, env, http.MethodGet, "/vehicles/"+first.ID.String(), driver.IDToken, nil)
	require.Equal(t, http.StatusOK, w.Code)
	var demoted model.Vehicle
	require.NoError(t, json.NewDecoder(w.Body).Decode(&demoted))
	assert.False(t, demoted.IsDefault, "only one vehicle per driver may be the default")
}

// Demoting on its own would leave a garage with no default and nothing named
// to take over, so it is rejected rather than silently ignored.
func TestUpdateVehicle_IsDefaultFalse_Returns400(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	driver := createFirebaseAndDBUser(t, env, adminUser)

	v := createTestVehicle(t, env, driver.IDToken, model.CreateVehicleInput{Name: uniqueVehicleName("Miata")})

	no := false
	w := doVehicleRequest(t, env, http.MethodPut, "/vehicles/"+v.ID.String(), driver.IDToken,
		model.UpdateVehicleInput{IsDefault: &no})

	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestDeleteVehicle_DefaultPassesToOldestRemaining(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	driver := createFirebaseAndDBUser(t, env, adminUser)

	oldest := createTestVehicle(t, env, driver.IDToken, model.CreateVehicleInput{Name: uniqueVehicleName("Miata")})
	newer := createTestVehicle(t, env, driver.IDToken, model.CreateVehicleInput{Name: uniqueVehicleName("M3")})

	// Promote the newer one so the delete below removes the default.
	yes := true
	w := doVehicleRequest(t, env, http.MethodPut, "/vehicles/"+newer.ID.String(), driver.IDToken,
		model.UpdateVehicleInput{IsDefault: &yes})
	require.Equal(t, http.StatusOK, w.Code)

	w = doVehicleRequest(t, env, http.MethodDelete, "/vehicles/"+newer.ID.String(), driver.IDToken, nil)
	require.Equal(t, http.StatusNoContent, w.Code)

	w = doVehicleRequest(t, env, http.MethodGet, "/vehicles/"+oldest.ID.String(), driver.IDToken, nil)
	require.Equal(t, http.StatusOK, w.Code)
	var promoted model.Vehicle
	require.NoError(t, json.NewDecoder(w.Body).Decode(&promoted))
	assert.True(t, promoted.IsDefault, "a garage with cars left must still have a default")
}

// ─── Session association ──────────────────────────────────────────────────────

// backfillWithVehicle builds a backfill payload whose vehicle_id key is
// controlled precisely: omitted, explicit null, or a named vehicle. Built as
// raw JSON rather than through the struct because the whole point is which
// keys are on the wire.
func backfillWithVehicle(t *testing.T, vehicleIDJSON string) []byte {
	t.Helper()
	now := time.Now()

	vehicleKey := ""
	if vehicleIDJSON != "" {
		vehicleKey = fmt.Sprintf(`"vehicle_id": %s,`, vehicleIDJSON)
	}

	payload := fmt.Sprintf(`{
		"session_type": "circuit",
		%s
		"started_at": %q,
		"ended_at": %q,
		"samples": [{"elapsed_s": 0.1, "lap_number": 1, "recorded_at": %q}]
	}`, vehicleKey,
		now.Add(-time.Minute).Format(time.RFC3339Nano),
		now.Format(time.RFC3339Nano),
		now.Add(-30*time.Second).Format(time.RFC3339Nano))

	return []byte(payload)
}

func postBackfill(t *testing.T, env *testEnv, idToken string, body []byte) *model.Session {
	t.Helper()

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/sessions/backfill", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+idToken)
	req.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w, req)
	require.Equal(t, http.StatusCreated, w.Code, "backfill failed: %s", w.Body.String())

	var sess model.Session
	require.NoError(t, json.NewDecoder(w.Body).Decode(&sess))

	t.Cleanup(func() {
		_, _ = env.firebaseDB.ExecContext(context.Background(),
			"DELETE FROM sessions WHERE id = $1", sess.ID)
	})

	return &sess
}

// Omitting vehicle_id means "the car I always drive" — the reason is_default
// exists at all.
func TestBackfill_OmittedVehicle_UsesDefault(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	driver := createFirebaseAndDBUser(t, env, adminUser)

	def := createTestVehicle(t, env, driver.IDToken, model.CreateVehicleInput{Name: uniqueVehicleName("Miata")})

	sess := postBackfill(t, env, driver.IDToken, backfillWithVehicle(t, ""))

	require.NotNil(t, sess.VehicleID, "a session with no vehicle named should take the default")
	assert.Equal(t, def.ID, *sess.VehicleID)
}

// A driver with no cars can still record: an empty garage is a legitimate
// state, not an error.
func TestBackfill_OmittedVehicle_EmptyGarage_HasNoVehicle(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	driver := createFirebaseAndDBUser(t, env, adminUser)

	sess := postBackfill(t, env, driver.IDToken, backfillWithVehicle(t, ""))

	assert.Nil(t, sess.VehicleID)
}

// Explicit null is how a driver records a session in a car that is not in
// their garage without disturbing their default.
func TestBackfill_ExplicitNullVehicle_RunsWithoutOne(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	driver := createFirebaseAndDBUser(t, env, adminUser)

	createTestVehicle(t, env, driver.IDToken, model.CreateVehicleInput{Name: uniqueVehicleName("Miata")})

	sess := postBackfill(t, env, driver.IDToken, backfillWithVehicle(t, "null"))

	assert.Nil(t, sess.VehicleID, "an explicit null must beat the default")
}

func TestBackfill_NamedVehicle_IsUsed(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	driver := createFirebaseAndDBUser(t, env, adminUser)

	createTestVehicle(t, env, driver.IDToken, model.CreateVehicleInput{Name: uniqueVehicleName("Miata")})
	other := createTestVehicle(t, env, driver.IDToken, model.CreateVehicleInput{Name: uniqueVehicleName("M3")})

	sess := postBackfill(t, env, driver.IDToken, backfillWithVehicle(t, `"`+other.ID.String()+`"`))

	require.NotNil(t, sess.VehicleID)
	assert.Equal(t, other.ID, *sess.VehicleID, "a named vehicle must win over the default")
}

// A session must never be attributed to someone else's car.
func TestBackfill_OtherDriversVehicle_Returns404(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	driver := createFirebaseAndDBUser(t, env, adminUser)
	stranger := createFirebaseAndDBUser(t, env, adminUser)

	theirs := createTestVehicle(t, env, stranger.IDToken, model.CreateVehicleInput{Name: uniqueVehicleName("Civic")})

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/sessions/backfill",
		bytes.NewReader(backfillWithVehicle(t, `"`+theirs.ID.String()+`"`)))
	req.Header.Set("Authorization", "Bearer "+driver.IDToken)
	req.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusNotFound, w.Code)
}

// Deleting a vehicle must not strip it from sessions already recorded — that
// is the whole reason the delete is soft.
func TestDeleteVehicle_PastSessionsKeepTheAssociation(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	driver := createFirebaseAndDBUser(t, env, adminUser)

	v := createTestVehicle(t, env, driver.IDToken, model.CreateVehicleInput{Name: uniqueVehicleName("Miata")})
	sess := postBackfill(t, env, driver.IDToken, backfillWithVehicle(t, `"`+v.ID.String()+`"`))
	require.NotNil(t, sess.VehicleID)

	w := doVehicleRequest(t, env, http.MethodDelete, "/vehicles/"+v.ID.String(), driver.IDToken, nil)
	require.Equal(t, http.StatusNoContent, w.Code)

	w = doVehicleRequest(t, env, http.MethodGet, "/sessions/"+sess.ID.String(), driver.IDToken, nil)
	require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())

	var after model.Session
	require.NoError(t, json.NewDecoder(w.Body).Decode(&after))
	require.NotNil(t, after.VehicleID, "lap history must still show which car it was run in")
	assert.Equal(t, v.ID, *after.VehicleID)
}
