package main_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"perseus/internal/model"
)

func TestMQTTCredentials_MissingAuth_Returns401(t *testing.T) {
	env := setupTestEnv(t)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/mqtt/credentials", nil)
	env.router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusUnauthorized, w.Code)
}

func TestMQTTCredentials_InvalidToken_Returns401(t *testing.T) {
	env := setupTestEnv(t)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/mqtt/credentials", nil)
	req.Header.Set("Authorization", "Bearer not-a-real-token")
	env.router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusUnauthorized, w.Code)
}

func TestMQTTCredentials_ValidToken_Returns200WithCredentials(t *testing.T) {
	env := setupTestEnv(t)
	fbUser := createFirebaseUser(t, env)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/mqtt/credentials", nil)
	req.Header.Set("Authorization", "Bearer "+fbUser.IDToken)
	env.router.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())

	var resp model.CustomTokenExchangeResponse
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.NotEmpty(t, resp.UserID)
	assert.NotEmpty(t, resp.AccessToken)
	assert.NotEmpty(t, resp.ExpiresIn)
	assert.NotEmpty(t, resp.TokenType)
}

func TestMQTTCredentials_Idempotent_SameUIDOnSecondCall(t *testing.T) {
	env := setupTestEnv(t)
	fbUser := createFirebaseUser(t, env)

	doRequest := func() model.CustomTokenExchangeResponse {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/mqtt/credentials", nil)
		req.Header.Set("Authorization", "Bearer "+fbUser.IDToken)
		env.router.ServeHTTP(w, req)
		require.Equal(t, http.StatusOK, w.Code)
		var resp model.CustomTokenExchangeResponse
		require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
		return resp
	}

	first := doRequest()
	second := doRequest()
	assert.Equal(t, first.UserID, second.UserID, "MQTT UID must be stable across calls")
}
