package main_test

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

// createTestDevice pairs a device for dbUser and registers a cleanup to
// delete it, mirroring createTestTrack in track_test.go.
func createTestDevice(t *testing.T, env *testEnv, idToken string, mac string) *model.Device {
	t.Helper()
	payload := model.CreateDeviceInput{
		DeviceType: model.DeviceTypeRaceBoxMini,
		DeviceName: "Test Device",
		MacAddress: mac,
	}
	body, _ := json.Marshal(payload)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/devices", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+idToken)
	req.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w, req)
	require.Equal(t, http.StatusCreated, w.Code, "createTestDevice failed: %s", w.Body.String())

	var device model.Device
	require.NoError(t, json.NewDecoder(w.Body).Decode(&device))

	t.Cleanup(func() {
		_, _ = env.firebaseDB.ExecContext(context.Background(),
			"DELETE FROM devices WHERE id = $1", device.ID)
	})

	return &device
}

func randomMAC() string {
	return fmt.Sprintf("AA:BB:CC:DD:%02X:%02X", (randomInt()>>8)&0xFF, randomInt()&0xFF)
}

func TestCreateDevice_Success(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	dbUser := createFirebaseAndDBUser(t, env, adminUser)

	payload := model.CreateDeviceInput{
		DeviceType: model.DeviceTypeVeepeak,
		DeviceName: "My Veepeak",
		MacAddress: "aa:bb:cc:dd:ee:" + fmt.Sprintf("%02x", randomInt()&0xFF),
	}
	body, _ := json.Marshal(payload)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/devices", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+dbUser.IDToken)
	req.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w, req)

	require.Equal(t, http.StatusCreated, w.Code, "body: %s", w.Body.String())

	var created model.Device
	require.NoError(t, json.NewDecoder(w.Body).Decode(&created))
	assert.Equal(t, dbUser.InternalID, created.UserID)
	assert.Equal(t, model.DeviceTypeVeepeak, created.DeviceType)
	assert.Equal(t, "My Veepeak", created.DeviceName)

	t.Cleanup(func() {
		_, _ = env.firebaseDB.ExecContext(context.Background(),
			"DELETE FROM devices WHERE id = $1", created.ID)
	})
}

func TestCreateDevice_UnsupportedType_Returns400(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	dbUser := createFirebaseAndDBUser(t, env, adminUser)

	payload := model.CreateDeviceInput{
		DeviceType: model.DeviceType(99),
		DeviceName: "Unsupported",
		MacAddress: randomMAC(),
	}
	body, _ := json.Marshal(payload)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/devices", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+dbUser.IDToken)
	req.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestCreateDevice_DuplicateMAC_Returns409(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	owner := createFirebaseAndDBUser(t, env, adminUser)
	other := createFirebaseAndDBUser(t, env, adminUser)

	mac := randomMAC()
	createTestDevice(t, env, owner.IDToken, mac)

	payload := model.CreateDeviceInput{
		DeviceType: model.DeviceTypeVeepeak,
		DeviceName: "Claiming the same hardware",
		MacAddress: mac,
	}
	body, _ := json.Marshal(payload)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/devices", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+other.IDToken)
	req.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusConflict, w.Code)
	assert.Contains(t, w.Body.String(), "device already paired")
}

// One of each type per account. Different hardware, same type, same user —
// refused, because a session has no honest way to choose between two adapters
// and the app used to choose silently.
func TestCreateDevice_SameTypeTwice_Returns409(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	dbUser := createFirebaseAndDBUser(t, env, adminUser)

	// createTestDevice pairs a RaceBox Mini.
	createTestDevice(t, env, dbUser.IDToken, randomMAC())

	payload := model.CreateDeviceInput{
		DeviceType: model.DeviceTypeRaceBoxMini,
		DeviceName: "A second RaceBox",
		MacAddress: randomMAC(),
	}
	body, _ := json.Marshal(payload)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/devices", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+dbUser.IDToken)
	req.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w, req)

	require.Equal(t, http.StatusConflict, w.Code, "body: %s", w.Body.String())
	// Distinct copy from the MAC conflict above: this one the driver can fix
	// by unpairing what they already have.
	assert.Contains(t, w.Body.String(), "device type already paired")
}

// The other half of the rule: one of each is fine, which is the whole point.
func TestCreateDevice_DifferentTypes_BothSucceed(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	dbUser := createFirebaseAndDBUser(t, env, adminUser)

	createTestDevice(t, env, dbUser.IDToken, randomMAC())

	payload := model.CreateDeviceInput{
		DeviceType: model.DeviceTypeVeepeak,
		DeviceName: "My adapter",
		MacAddress: randomMAC(),
	}
	body, _ := json.Marshal(payload)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/devices", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+dbUser.IDToken)
	req.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w, req)

	require.Equal(t, http.StatusCreated, w.Code, "body: %s", w.Body.String())

	var created model.Device
	require.NoError(t, json.NewDecoder(w.Body).Decode(&created))
	t.Cleanup(func() {
		_, _ = env.firebaseDB.ExecContext(context.Background(),
			"DELETE FROM devices WHERE id = $1", created.ID)
	})
}

func TestListDevices_OnlyReturnsCallersDevices(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	owner := createFirebaseAndDBUser(t, env, adminUser)
	other := createFirebaseAndDBUser(t, env, adminUser)

	createTestDevice(t, env, owner.IDToken, randomMAC())
	createTestDevice(t, env, other.IDToken, randomMAC())

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/devices", nil)
	req.Header.Set("Authorization", "Bearer "+owner.IDToken)
	env.router.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())

	var devices []model.Device
	require.NoError(t, json.NewDecoder(w.Body).Decode(&devices))
	assert.Len(t, devices, 1)
	assert.Equal(t, owner.InternalID, devices[0].UserID)
}

func TestDeleteDevice_Returns204(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	dbUser := createFirebaseAndDBUser(t, env, adminUser)
	device := createTestDevice(t, env, dbUser.IDToken, randomMAC())

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodDelete, "/devices/"+device.ID.String(), nil)
	req.Header.Set("Authorization", "Bearer "+dbUser.IDToken)
	env.router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusNoContent, w.Code)

	w2 := httptest.NewRecorder()
	req2 := httptest.NewRequest(http.MethodGet, "/devices/"+device.ID.String(), nil)
	req2.Header.Set("Authorization", "Bearer "+dbUser.IDToken)
	env.router.ServeHTTP(w2, req2)

	assert.Equal(t, http.StatusNotFound, w2.Code)
}

// The ownership test every owned resource in this codebase carries: a foreign
// device is 404, never 403, so its existence isn't leaked to someone who
// doesn't own it.
func TestDeleteDevice_WrongUser_Returns404(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	owner := createFirebaseAndDBUser(t, env, adminUser)
	other := createFirebaseAndDBUser(t, env, adminUser)
	device := createTestDevice(t, env, owner.IDToken, randomMAC())

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodDelete, "/devices/"+device.ID.String(), nil)
	req.Header.Set("Authorization", "Bearer "+other.IDToken)
	env.router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusNotFound, w.Code)

	// Still there — the wrong-owner delete must not have removed it.
	w2 := httptest.NewRecorder()
	req2 := httptest.NewRequest(http.MethodGet, "/devices/"+device.ID.String(), nil)
	req2.Header.Set("Authorization", "Bearer "+owner.IDToken)
	env.router.ServeHTTP(w2, req2)
	assert.Equal(t, http.StatusOK, w2.Code)
}

// The PUT endpoint the app itself never calls, present for API completeness.
func TestUpdateDevice_Success(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	dbUser := createFirebaseAndDBUser(t, env, adminUser)
	device := createTestDevice(t, env, dbUser.IDToken, randomMAC())

	newName := "Renamed"
	payload := model.UpdateDeviceInput{DeviceName: &newName}
	body, _ := json.Marshal(payload)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "/devices/"+device.ID.String(), bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+dbUser.IDToken)
	req.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())

	var updated model.Device
	require.NoError(t, json.NewDecoder(w.Body).Decode(&updated))
	assert.Equal(t, "Renamed", updated.DeviceName)
}
