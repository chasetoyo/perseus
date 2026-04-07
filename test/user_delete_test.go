package main_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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
