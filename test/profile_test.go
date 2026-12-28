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

func TestCreateProfile_Success(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	dbUser := createFirebaseAndDBUser(t, env, adminUser)

	payload := model.CreateProfileInput{
		FirstName: "Alice",
		LastName:  "Smith",
		Username:  fmt.Sprintf("alice_%d", randomInt()),
	}
	body, _ := json.Marshal(payload)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/profile", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+dbUser.IDToken)
	req.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w, req)

	require.Equal(t, http.StatusCreated, w.Code, "body: %s", w.Body.String())

	var created model.Profile
	require.NoError(t, json.NewDecoder(w.Body).Decode(&created))
	assert.Equal(t, dbUser.InternalID, created.UserID)
	assert.Equal(t, "Alice", created.FirstName)
	assert.Equal(t, payload.Username, created.Username)

	t.Cleanup(func() {
		env.firebaseDB.ExecContext(context.Background(),
			"DELETE FROM profiles WHERE user_id = $1", dbUser.InternalID)
	})
}

func TestCreateProfile_DuplicateUsername_Returns409(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	dbUser1 := createFirebaseAndDBUser(t, env, adminUser)
	dbUser2 := createFirebaseAndDBUser(t, env, adminUser)

	sharedUsername := fmt.Sprintf("shared_%d", randomInt())

	payload1 := model.CreateProfileInput{FirstName: "Bob", LastName: "A", Username: sharedUsername}
	body1, _ := json.Marshal(payload1)
	w1 := httptest.NewRecorder()
	req1 := httptest.NewRequest(http.MethodPost, "/profile", bytes.NewReader(body1))
	req1.Header.Set("Authorization", "Bearer "+dbUser1.IDToken)
	req1.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w1, req1)
	require.Equal(t, http.StatusCreated, w1.Code)

	payload2 := model.CreateProfileInput{FirstName: "Carol", LastName: "B", Username: sharedUsername}
	body2, _ := json.Marshal(payload2)
	w2 := httptest.NewRecorder()
	req2 := httptest.NewRequest(http.MethodPost, "/profile", bytes.NewReader(body2))
	req2.Header.Set("Authorization", "Bearer "+dbUser2.IDToken)
	req2.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w2, req2)

	assert.Equal(t, http.StatusConflict, w2.Code)

	t.Cleanup(func() {
		env.firebaseDB.ExecContext(context.Background(),
			"DELETE FROM profiles WHERE user_id IN ($1, $2)", dbUser1.InternalID, dbUser2.InternalID)
	})
}

func TestCreateProfile_Conflict_SameUser_Returns409(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	dbUser := createFirebaseAndDBUser(t, env, adminUser)

	payload := model.CreateProfileInput{
		FirstName: "Dave",
		LastName:  "Test",
		Username:  fmt.Sprintf("dave_%d", randomInt()),
	}

	body, _ := json.Marshal(payload)
	w1 := httptest.NewRecorder()
	req1 := httptest.NewRequest(http.MethodPost, "/profile", bytes.NewReader(body))
	req1.Header.Set("Authorization", "Bearer "+dbUser.IDToken)
	req1.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w1, req1)
	require.Equal(t, http.StatusCreated, w1.Code)

	body2, _ := json.Marshal(payload)
	w2 := httptest.NewRecorder()
	req2 := httptest.NewRequest(http.MethodPost, "/profile", bytes.NewReader(body2))
	req2.Header.Set("Authorization", "Bearer "+dbUser.IDToken)
	req2.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w2, req2)

	assert.Equal(t, http.StatusConflict, w2.Code)

	t.Cleanup(func() {
		env.firebaseDB.ExecContext(context.Background(),
			"DELETE FROM profiles WHERE user_id = $1", dbUser.InternalID)
	})
}

func TestGetProfile_AnyAuthenticatedUser(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)

	owner := createFirebaseAndDBUser(t, env, adminUser)
	username := fmt.Sprintf("owner_%d", randomInt())
	createProfile(t, env, owner.IDToken, model.CreateProfileInput{
		FirstName: "Owner", LastName: "User", Username: username,
	})

	reader := createFirebaseUser(t, env)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/profiles/"+owner.InternalID.String(), nil)
	req.Header.Set("Authorization", "Bearer "+reader.IDToken)
	env.router.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())

	var profile model.Profile
	require.NoError(t, json.NewDecoder(w.Body).Decode(&profile))
	assert.Equal(t, owner.InternalID, profile.UserID)
	assert.Equal(t, "Owner", profile.FirstName)
	assert.Equal(t, username, profile.Username)

	t.Cleanup(func() {
		env.firebaseDB.ExecContext(context.Background(),
			"DELETE FROM profiles WHERE user_id = $1", owner.InternalID)
	})
}

func TestGetProfile_NotFound_Returns404(t *testing.T) {
	env := setupTestEnv(t)
	fbUser := createFirebaseUser(t, env)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/profiles/00000000-0000-0000-0000-000000000001", nil)
	req.Header.Set("Authorization", "Bearer "+fbUser.IDToken)
	env.router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusNotFound, w.Code)
}

func TestUpdateProfile_Success(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	dbUser := createFirebaseAndDBUser(t, env, adminUser)

	username := fmt.Sprintf("upd_%d", randomInt())
	createProfile(t, env, dbUser.IDToken, model.CreateProfileInput{
		FirstName: "Before", LastName: "Update", Username: username,
	})

	newName := "After"
	update := model.UpdateProfileInput{FirstName: &newName}
	body, _ := json.Marshal(update)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "/profile", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+dbUser.IDToken)
	req.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())

	var updated model.Profile
	require.NoError(t, json.NewDecoder(w.Body).Decode(&updated))
	assert.Equal(t, "After", updated.FirstName)
	assert.Equal(t, "Update", updated.LastName)
	assert.Equal(t, username, updated.Username)
	assert.Nil(t, updated.ProfilePhotoURL)

	t.Cleanup(func() {
		env.firebaseDB.ExecContext(context.Background(),
			"DELETE FROM profiles WHERE user_id = $1", dbUser.InternalID)
	})
}

// Installed apps still send the demographic fields. They are neither saved nor
// sent back, and do not fail the request.
func TestProfile_IgnoresDemographicsFromOlderApps(t *testing.T) {
	env := setupTestEnv(t)
	dbUser := createFirebaseAndDBUser(t, env, createAdminFirebaseUser(t, env))
	t.Cleanup(func() {
		env.firebaseDB.ExecContext(context.Background(),
			"DELETE FROM profiles WHERE user_id = $1", dbUser.InternalID)
	})

	send := func(method, body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(method, "/profile", bytes.NewBufferString(body))
		req.Header.Set("Authorization", "Bearer "+dbUser.IDToken)
		req.Header.Set("Content-Type", "application/json")
		env.router.ServeHTTP(w, req)
		return w
	}
	const extra = `"gender":"male","birthday":"1990-01-02","height_cm":180,"weight_kg":75`

	created := send(http.MethodPost, fmt.Sprintf(
		`{"first_name":"Old","last_name":"App","username":"old_%d",%s}`, randomInt(), extra))
	require.Equal(t, http.StatusCreated, created.Code, "body: %s", created.Body.String())
	updated := send(http.MethodPut, `{"first_name":"Older",`+extra+`}`)
	require.Equal(t, http.StatusOK, updated.Code, "body: %s", updated.Body.String())

	assert.Contains(t, updated.Body.String(), "Older")
	for _, field := range []string{"gender", "birthday", "height_cm", "weight_kg"} {
		assert.NotContains(t, created.Body.String()+updated.Body.String(), field)
	}
}

func TestUpdateProfilePhoto_Success(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	dbUser := createFirebaseAndDBUser(t, env, adminUser)

	createProfile(t, env, dbUser.IDToken, model.CreateProfileInput{
		FirstName: "Photo", LastName: "Test", Username: fmt.Sprintf("photo_%d", randomInt()),
	})

	photoInput := model.UpdateProfilePhotoInput{
		ProfilePhotoURL: "https://storage.example.com/photos/test.jpg",
	}
	body, _ := json.Marshal(photoInput)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "/profile/photo", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+dbUser.IDToken)
	req.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())

	var updated model.Profile
	require.NoError(t, json.NewDecoder(w.Body).Decode(&updated))
	require.NotNil(t, updated.ProfilePhotoURL)
	assert.Equal(t, "https://storage.example.com/photos/test.jpg", *updated.ProfilePhotoURL)

	t.Cleanup(func() {
		env.firebaseDB.ExecContext(context.Background(),
			"DELETE FROM profiles WHERE user_id = $1", dbUser.InternalID)
	})
}

// createProfile is a test helper that creates a profile and asserts success.
func createProfile(t *testing.T, env *testEnv, idToken string, input model.CreateProfileInput) *model.Profile {
	t.Helper()

	body, _ := json.Marshal(input)
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/profile", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+idToken)
	req.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w, req)
	require.Equal(t, http.StatusCreated, w.Code, "createProfile helper: %s", w.Body.String())

	var p model.Profile
	require.NoError(t, json.NewDecoder(w.Body).Decode(&p))
	return &p
}
