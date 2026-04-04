package main_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"perseus/internal/config"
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

// TestMQTTCredentials_JWTClaimsAreCorrect verifies the returned access_token is a
// well-formed JWT whose payload contains the expected MQTT-specific claims.
func TestMQTTCredentials_JWTClaimsAreCorrect(t *testing.T) {
	env := setupTestEnv(t)
	fbUser := createFirebaseUser(t, env)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/mqtt/credentials", nil)
	req.Header.Set("Authorization", "Bearer "+fbUser.IDToken)
	env.router.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code)

	var resp model.CustomTokenExchangeResponse
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))

	// A JWT has three base64url-encoded sections separated by dots.
	parts := strings.Split(resp.AccessToken, ".")
	require.Len(t, parts, 3, "access_token must be a three-part JWT")

	// Decode the payload (second part). Add padding if needed.
	payload := parts[1]
	if rem := len(payload) % 4; rem != 0 {
		payload += strings.Repeat("=", 4-rem)
	}
	raw, err := base64.URLEncoding.DecodeString(payload)
	require.NoError(t, err, "JWT payload must be valid base64url")

	var claims map[string]any
	require.NoError(t, json.Unmarshal(raw, &claims))

	assert.Equal(t, true, claims["mqtt"], "mqtt claim must be true")
	assert.Equal(t, fbUser.UID, claims["parent_uid"], "parent_uid must equal the Firebase UID")
	assert.Equal(t, resp.UserID, claims["username"], "username claim must match returned user_id")
	assert.Equal(t, resp.UserID, claims["clientid"], "clientid claim must match returned user_id")
}

// TestMQTTCredentials_CacheWarms verifies that after a successful credential request
// the Redis key mqtt:user:{mqttUID}:exists is set.
func TestMQTTCredentials_CacheWarms(t *testing.T) {
	env := setupTestEnv(t)
	fbUser := createFirebaseUser(t, env)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/mqtt/credentials", nil)
	req.Header.Set("Authorization", "Bearer "+fbUser.IDToken)
	env.router.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code)

	var resp model.CustomTokenExchangeResponse
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))

	// Inspect Redis directly.
	cfg, err := config.Load()
	require.NoError(t, err)
	opts, err := redis.ParseURL(cfg.RedisURL)
	require.NoError(t, err)
	rc := redis.NewClient(opts)
	t.Cleanup(func() { rc.Close() })

	cacheKey := "mqtt:user:" + resp.UserID + ":exists"
	val, err := rc.Get(context.Background(), cacheKey).Result()
	require.NoError(t, err, "cache key %s must exist after credential request", cacheKey)
	assert.Equal(t, "1", val)
}
