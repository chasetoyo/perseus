package main_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"perseus/internal/model"
)

func TestRequireAdmin_NonAdminToken_Returns403(t *testing.T) {
	env := setupTestEnv(t)
	fbUser := createFirebaseUser(t, env)

	payload := model.CreateUserInput{FirebaseAuthID: "some-uid"}
	body, _ := json.Marshal(payload)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/users", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+fbUser.IDToken)
	req.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusForbidden, w.Code)
}

func TestRequireAdmin_NoToken_Returns401(t *testing.T) {
	env := setupTestEnv(t)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/users", nil)
	env.router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusUnauthorized, w.Code)
}

func TestRequireAdmin_AdminToken_PassesThrough(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	fbUser := createFirebaseUser(t, env)

	payload := model.CreateUserInput{FirebaseAuthID: fbUser.UID}
	body, _ := json.Marshal(payload)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/users", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+adminUser.IDToken)
	req.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w, req)

	require.Equal(t, http.StatusCreated, w.Code, "admin should pass middleware: %s", w.Body.String())
}
