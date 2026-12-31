package main_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	firebaseauth "firebase.google.com/go/v4/auth"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"perseus/internal/model"
)

func TestDeleteUser_Self_Returns204(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	dbUser := createFirebaseAndDBUser(t, env, adminUser)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodDelete, "/users/"+dbUser.InternalID.String(), nil)
	req.Header.Set("Authorization", "Bearer "+dbUser.IDToken)
	env.router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusNoContent, w.Code)

	var deleted bool
	err := env.firebaseDB.QueryRowContext(context.Background(),
		"SELECT deleted FROM users WHERE id = $1", dbUser.InternalID,
	).Scan(&deleted)
	require.NoError(t, err)
	assert.True(t, deleted)

	_, err = env.authClient.GetUser(context.Background(), dbUser.UID)
	assert.True(t, firebaseauth.IsUserNotFound(err), "the sign-in goes with the account")
}

func TestDeleteUser_AsAdmin_Returns204(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	dbUser := createFirebaseAndDBUser(t, env, adminUser)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodDelete, "/users/"+dbUser.InternalID.String(), nil)
	req.Header.Set("Authorization", "Bearer "+adminUser.IDToken)
	env.router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusNoContent, w.Code)

	var deleted bool
	err := env.firebaseDB.QueryRowContext(context.Background(),
		"SELECT deleted FROM users WHERE id = $1", dbUser.InternalID,
	).Scan(&deleted)
	require.NoError(t, err)
	assert.True(t, deleted)
}

func TestDeleteUser_NonAdminDeletesOther_Returns403(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)

	victim := createFirebaseAndDBUser(t, env, adminUser)
	attacker := createFirebaseUser(t, env)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodDelete, "/users/"+victim.InternalID.String(), nil)
	req.Header.Set("Authorization", "Bearer "+attacker.IDToken)
	env.router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusForbidden, w.Code)

	var deleted bool
	err := env.firebaseDB.QueryRowContext(context.Background(),
		"SELECT deleted FROM users WHERE id = $1", victim.InternalID,
	).Scan(&deleted)
	require.NoError(t, err)
	assert.False(t, deleted)
}

func TestDeleteUser_CascadeSessions(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	dbUser := createFirebaseAndDBUser(t, env, adminUser)

	ctx := context.Background()
	var sessionID string
	err := env.firebaseDB.QueryRowContext(ctx,
		`INSERT INTO sessions (id, user_id, status, started_at, created_at, updated_at)
		 VALUES (uuid_generate_v4(), $1, 'closed', NOW(), NOW(), NOW())
		 RETURNING id`,
		dbUser.InternalID,
	).Scan(&sessionID)
	require.NoError(t, err)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodDelete, "/users/"+dbUser.InternalID.String(), nil)
	req.Header.Set("Authorization", "Bearer "+dbUser.IDToken)
	env.router.ServeHTTP(w, req)
	require.Equal(t, http.StatusNoContent, w.Code)

	var sessionDeleted bool
	err = env.firebaseDB.QueryRowContext(ctx,
		"SELECT deleted FROM sessions WHERE id = $1", sessionID,
	).Scan(&sessionDeleted)
	require.NoError(t, err)
	assert.True(t, sessionDeleted, "session should be soft-deleted when user is deleted")
}

func TestDeleteUser_CascadeTracks(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	dbUser := createFirebaseAndDBUser(t, env, adminUser)

	ctx := context.Background()
	trackName := fmt.Sprintf("Test Track %d", randomInt())
	var trackID string
	err := env.firebaseDB.QueryRowContext(ctx,
		`INSERT INTO tracks (id, name, user_id, track_type, created_at, updated_at)
		 VALUES (uuid_generate_v4(), $1, $2, 'car', NOW(), NOW())
		 RETURNING id`,
		trackName, dbUser.InternalID,
	).Scan(&trackID)
	require.NoError(t, err)
	t.Cleanup(func() {
		env.firebaseDB.ExecContext(ctx, "DELETE FROM tracks WHERE id = $1", trackID)
	})

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodDelete, "/users/"+dbUser.InternalID.String(), nil)
	req.Header.Set("Authorization", "Bearer "+dbUser.IDToken)
	env.router.ServeHTTP(w, req)
	require.Equal(t, http.StatusNoContent, w.Code)

	var trackDeleted bool
	err = env.firebaseDB.QueryRowContext(ctx,
		"SELECT deleted FROM tracks WHERE id = $1", trackID,
	).Scan(&trackDeleted)
	require.NoError(t, err)
	assert.True(t, trackDeleted, "user-created track should be soft-deleted when user is deleted")
}

// A deleted account's garage goes with it. is_default is cleared too, so the
// partial unique index stops counting these rows and a restored account does
// not come back holding a default on a car it can no longer see.
func TestDeleteUser_CascadeVehicles(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	dbUser := createFirebaseAndDBUser(t, env, adminUser)

	ctx := context.Background()
	vehicle := createTestVehicle(t, env, dbUser.IDToken,
		model.CreateVehicleInput{Name: uniqueVehicleName("Cascade Miata")})
	require.True(t, vehicle.IsDefault)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodDelete, "/users/"+dbUser.InternalID.String(), nil)
	req.Header.Set("Authorization", "Bearer "+dbUser.IDToken)
	env.router.ServeHTTP(w, req)
	require.Equal(t, http.StatusNoContent, w.Code)

	var deleted, isDefault bool
	err := env.firebaseDB.QueryRowContext(ctx,
		"SELECT deleted, is_default FROM vehicles WHERE id = $1", vehicle.ID,
	).Scan(&deleted, &isDefault)
	require.NoError(t, err)
	assert.True(t, deleted, "a deleted user's vehicle should be soft-deleted too")
	assert.False(t, isDefault, "a deleted vehicle must not stay the default")
}

func TestDeleteUser_NotFound_Returns404(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)

	nonExistentID := "00000000-0000-0000-0000-000000000001"

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodDelete, "/users/"+nonExistentID, nil)
	req.Header.Set("Authorization", "Bearer "+adminUser.IDToken)
	env.router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusNotFound, w.Code)
}

// TestCreateUser_AfterDelete_Restores verifies that a user who deleted their account
// and re-registers with the same Firebase UID gets a fresh active record (not a 409).
// Their old profile is cleared so they start clean.
func TestCreateUser_AfterDelete_Restores(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	dbUser := createFirebaseAndDBUser(t, env, adminUser)

	ctx := context.Background()

	// Create a profile for the user.
	profilePayload := fmt.Sprintf(`{"first_name":"Old","last_name":"Name","username":"rst%d"}`, randomInt()%1000000)
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/profile", bytes.NewReader([]byte(profilePayload)))
	req.Header.Set("Authorization", "Bearer "+dbUser.IDToken)
	req.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w, req)
	require.Equal(t, http.StatusCreated, w.Code, "create profile: %s", w.Body.String())

	// Soft-delete the user.
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodDelete, "/users/"+dbUser.InternalID.String(), nil)
	req.Header.Set("Authorization", "Bearer "+dbUser.IDToken)
	env.router.ServeHTTP(w, req)
	require.Equal(t, http.StatusNoContent, w.Code)

	// Re-register with the same Firebase UID — should restore, not 409.
	payload, _ := json.Marshal(model.CreateUserInput{FirebaseAuthID: dbUser.UID})
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/users", bytes.NewReader(payload))
	req.Header.Set("Authorization", "Bearer "+adminUser.IDToken)
	req.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w, req)
	require.Equal(t, http.StatusCreated, w.Code, "re-register: %s", w.Body.String())

	var restored model.User
	require.NoError(t, json.NewDecoder(w.Body).Decode(&restored))
	assert.Equal(t, dbUser.UID, restored.FirebaseAuthID)
	assert.False(t, restored.Deleted)
	assert.Equal(t, dbUser.InternalID, restored.ID, "same internal UUID is preserved")

	// Old profile should be gone.
	var profileCount int
	err := env.firebaseDB.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM profiles WHERE user_id = $1", dbUser.InternalID,
	).Scan(&profileCount)
	require.NoError(t, err)
	assert.Equal(t, 0, profileCount, "profile should be cleared on restore")
}
