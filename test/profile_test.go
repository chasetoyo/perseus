package main_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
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

func TestGetProfile_OnlyYourOwn(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)

	owner := createFirebaseAndDBUser(t, env, adminUser)
	username := fmt.Sprintf("owner_%d", randomInt())
	createProfile(t, env, owner.IDToken, model.CreateProfileInput{
		FirstName: "Owner", LastName: "User", Username: username,
	})

	reader := createFirebaseAndDBUser(t, env, adminUser)
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/profiles/"+owner.InternalID.String(), nil)
	req.Header.Set("Authorization", "Bearer "+reader.IDToken)
	env.router.ServeHTTP(w, req)
	require.Equal(t, http.StatusNotFound, w.Code, "what others see is at /drivers")

	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/profiles/"+owner.InternalID.String(), nil)
	req.Header.Set("Authorization", "Bearer "+owner.IDToken)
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
	fbUser := createFirebaseAndDBUser(t, env, createAdminFirebaseUser(t, env))

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/profiles/"+fbUser.InternalID.String(), nil)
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

// photoRequest sends a photo request and returns the answer.
func photoRequest(env *testEnv, method, path, token string, body []byte) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	req := httptest.NewRequest(method, path, bytes.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	env.router.ServeHTTP(w, req)
	return w
}

func testPNG(t *testing.T, c color.Color) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 32, 32))
	draw.Draw(img, img.Bounds(), image.NewUniform(c), image.Point{}, draw.Src)
	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, img))
	return buf.Bytes()
}

func TestProfilePhoto_UploadReplaceFetchAndRemove(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	driver := createFirebaseAndDBUser(t, env, adminUser)
	createProfile(t, env, driver.IDToken, model.CreateProfileInput{
		FirstName: "Photo", LastName: "Test", Username: fmt.Sprintf("photo_%d", randomInt()),
	})
	servedAt := "/profiles/" + driver.InternalID.String() + "/photo"

	upload := func(c color.Color) string {
		w := photoRequest(env, http.MethodPut, "/profile/photo", driver.IDToken, testPNG(t, c))
		require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())
		var p model.Profile
		require.NoError(t, json.NewDecoder(w.Body).Decode(&p))
		require.NotNil(t, p.ProfilePhotoURL)
		assert.True(t, strings.HasPrefix(*p.ProfilePhotoURL, "/api/v1"+servedAt+"?v="), *p.ProfilePhotoURL)
		return *p.ProfilePhotoURL
	}

	assert.Equal(t, http.StatusNotFound, photoRequest(env, http.MethodGet, servedAt, driver.IDToken, nil).Code)
	first := upload(color.White)
	assert.Equal(t, first, upload(color.White), "the same photo keeps its URL")
	assert.NotEqual(t, first, upload(color.Black), "a new photo gets a new URL")

	// Only its driver gets it here. Others go through /drivers, which checks.
	assert.Equal(t, http.StatusNotFound, photoRequest(env, http.MethodGet, servedAt, adminUser.IDToken, nil).Code)
	w := photoRequest(env, http.MethodGet, servedAt, driver.IDToken, nil)
	require.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "image/jpeg", w.Header().Get("Content-Type"))
	img, format, err := image.Decode(w.Body)
	require.NoError(t, err)
	assert.Equal(t, "jpeg", format)
	r, _, _, _ := img.At(16, 16).RGBA()
	assert.Less(t, r, uint32(0x1000), "the second photo is the one served")
	assert.Equal(t, http.StatusUnauthorized, photoRequest(env, http.MethodGet, servedAt, "", nil).Code)

	// Something that is not a photo changes nothing.
	assert.Equal(t, http.StatusBadRequest,
		photoRequest(env, http.MethodPut, "/profile/photo", driver.IDToken, []byte("<html>")).Code)
	assert.Equal(t, http.StatusOK, photoRequest(env, http.MethodGet, servedAt, driver.IDToken, nil).Code)

	for range 2 { // removing twice is fine
		w = photoRequest(env, http.MethodDelete, "/profile/photo", driver.IDToken, nil)
		require.Equal(t, http.StatusOK, w.Code)
		assert.NotContains(t, w.Body.String(), "profile_photo_url")
	}
	assert.Equal(t, http.StatusNotFound, photoRequest(env, http.MethodGet, servedAt, driver.IDToken, nil).Code)
}

func TestProfilePhoto_NeedsAProfile(t *testing.T) {
	env := setupTestEnv(t)
	driver := createFirebaseAndDBUser(t, env, createAdminFirebaseUser(t, env))
	w := photoRequest(env, http.MethodPut, "/profile/photo", driver.IDToken, testPNG(t, color.White))
	assert.Equal(t, http.StatusNotFound, w.Code)
}

func TestProfilePhoto_GoesWithTheAccount(t *testing.T) {
	env := setupTestEnv(t)
	driver := createFirebaseAndDBUser(t, env, createAdminFirebaseUser(t, env))
	createProfile(t, env, driver.IDToken, model.CreateProfileInput{
		FirstName: "Gone", LastName: "Soon", Username: fmt.Sprintf("gone_%d", randomInt()),
	})
	require.Equal(t, http.StatusOK,
		photoRequest(env, http.MethodPut, "/profile/photo", driver.IDToken, testPNG(t, color.White)).Code)
	require.Equal(t, http.StatusNoContent,
		photoRequest(env, http.MethodDelete, "/users/"+driver.InternalID.String(), driver.IDToken, nil).Code)

	var photos, urls int
	require.NoError(t, env.firebaseDB.QueryRow(
		`SELECT (SELECT count(*) FROM profile_photos WHERE user_id = $1),
		        (SELECT count(profile_photo_url) FROM profiles WHERE user_id = $1)`,
		driver.InternalID).Scan(&photos, &urls))
	assert.Zero(t, photos)
	assert.Zero(t, urls)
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
