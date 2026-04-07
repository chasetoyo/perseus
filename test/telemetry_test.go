package main_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"perseus/internal/model"
)

// backfillPayload builds a minimal valid BackfillSessionInput for testing.
func backfillPayload(t *testing.T, samples int) []byte {
	t.Helper()
	now := time.Now()
	inp := model.BackfillSessionInput{
		StartedAt: now.Add(-time.Duration(samples) * time.Second),
		EndedAt:   now,
		Samples:   make([]model.IngestSampleInput, samples),
	}
	for i := range inp.Samples {
		inp.Samples[i] = model.IngestSampleInput{
			ElapsedS:   float64(i) * 0.1,
			LapNumber:  1,
			RecordedAt: now.Add(-time.Duration(samples-i) * time.Second),
		}
	}
	b, _ := json.Marshal(inp)
	return b
}

func TestBackfill_NoAuth_Returns401(t *testing.T) {
	env := setupTestEnv(t)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/sessions/backfill", bytes.NewReader(backfillPayload(t, 1)))
	req.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusUnauthorized, w.Code)
}

func TestBackfill_InvalidPayload_Returns400(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	fbUser := createFirebaseAndDBUser(t, env, adminUser)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/sessions/backfill",
		bytes.NewReader([]byte(`{"ended_at":"not-a-date"}`)))
	req.Header.Set("Authorization", "Bearer "+fbUser.IDToken)
	req.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestBackfill_ValidPayload_Returns201WithHistoricalSession(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	fbUser := createFirebaseAndDBUser(t, env, adminUser)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/sessions/backfill",
		bytes.NewReader(backfillPayload(t, 5)))
	req.Header.Set("Authorization", "Bearer "+fbUser.IDToken)
	req.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w, req)

	require.Equal(t, http.StatusCreated, w.Code, "body: %s", w.Body.String())

	var sess model.Session
	require.NoError(t, json.NewDecoder(w.Body).Decode(&sess))
	assert.Equal(t, model.SessionStatusHistorical, sess.Status)
	assert.NotEqual(t, uuid.Nil, sess.ID)

	t.Cleanup(func() {
		_, _ = env.firebaseDB.ExecContext(context.Background(),
			"DELETE FROM sessions WHERE id = $1", sess.ID)
	})
}

func TestListSessions_Returns200WithUserSessionsOnly(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	fbUser := createFirebaseAndDBUser(t, env, adminUser)

	w1 := httptest.NewRecorder()
	req1 := httptest.NewRequest(http.MethodPost, "/sessions/backfill",
		bytes.NewReader(backfillPayload(t, 2)))
	req1.Header.Set("Authorization", "Bearer "+fbUser.IDToken)
	req1.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w1, req1)
	require.True(t, w1.Code == http.StatusCreated || w1.Code == http.StatusOK)

	var created model.Session
	require.NoError(t, json.NewDecoder(w1.Body).Decode(&created))
	t.Cleanup(func() {
		_, _ = env.firebaseDB.ExecContext(context.Background(),
			"DELETE FROM sessions WHERE id = $1", created.ID)
	})

	w2 := httptest.NewRecorder()
	req2 := httptest.NewRequest(http.MethodGet, "/sessions", nil)
	req2.Header.Set("Authorization", "Bearer "+fbUser.IDToken)
	env.router.ServeHTTP(w2, req2)

	require.Equal(t, http.StatusOK, w2.Code)
	var resp model.SessionListResponse
	require.NoError(t, json.NewDecoder(w2.Body).Decode(&resp))
	require.NotEmpty(t, resp.Sessions)
	for _, s := range resp.Sessions {
		assert.Equal(t, fbUser.InternalID, s.UserID)
	}
}

func TestListSamples_Returns200PaginatedWithTotalCount(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	fbUser := createFirebaseAndDBUser(t, env, adminUser)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/sessions/backfill",
		bytes.NewReader(backfillPayload(t, 10)))
	req.Header.Set("Authorization", "Bearer "+fbUser.IDToken)
	req.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w, req)
	require.True(t, w.Code == http.StatusCreated || w.Code == http.StatusOK)

	var sess model.Session
	require.NoError(t, json.NewDecoder(w.Body).Decode(&sess))
	t.Cleanup(func() {
		_, _ = env.firebaseDB.ExecContext(context.Background(),
			"DELETE FROM sessions WHERE id = $1", sess.ID)
	})

	w2 := httptest.NewRecorder()
	req2 := httptest.NewRequest(http.MethodGet,
		"/sessions/"+sess.ID.String()+"/samples?limit=5&offset=0", nil)
	req2.Header.Set("Authorization", "Bearer "+fbUser.IDToken)
	env.router.ServeHTTP(w2, req2)

	require.Equal(t, http.StatusOK, w2.Code)
	var resp model.SampleListResponse
	require.NoError(t, json.NewDecoder(w2.Body).Decode(&resp))
	assert.Equal(t, 10, resp.TotalCount)
	assert.LessOrEqual(t, len(resp.Samples), 5)
}

func TestListSamples_LapFilter_ReturnsOnlyMatchingLap(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	fbUser := createFirebaseAndDBUser(t, env, adminUser)

	now := time.Now()
	inp := model.BackfillSessionInput{
		StartedAt: now.Add(-20 * time.Second),
		EndedAt:   now,
		Samples: []model.IngestSampleInput{
			{ElapsedS: 0.1, LapNumber: 0, RecordedAt: now.Add(-20 * time.Second)},
			{ElapsedS: 0.2, LapNumber: 1, RecordedAt: now.Add(-15 * time.Second)},
			{ElapsedS: 0.3, LapNumber: 1, RecordedAt: now.Add(-10 * time.Second)},
			{ElapsedS: 0.4, LapNumber: 2, RecordedAt: now.Add(-5 * time.Second)},
		},
	}
	body, _ := json.Marshal(inp)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/sessions/backfill", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+fbUser.IDToken)
	req.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w, req)
	require.True(t, w.Code == http.StatusCreated || w.Code == http.StatusOK)

	var sess model.Session
	require.NoError(t, json.NewDecoder(w.Body).Decode(&sess))
	t.Cleanup(func() {
		_, _ = env.firebaseDB.ExecContext(context.Background(),
			"DELETE FROM sessions WHERE id = $1", sess.ID)
	})

	w2 := httptest.NewRecorder()
	req2 := httptest.NewRequest(http.MethodGet,
		"/sessions/"+sess.ID.String()+"/samples?lap=1", nil)
	req2.Header.Set("Authorization", "Bearer "+fbUser.IDToken)
	env.router.ServeHTTP(w2, req2)

	require.Equal(t, http.StatusOK, w2.Code)
	var resp model.SampleListResponse
	require.NoError(t, json.NewDecoder(w2.Body).Decode(&resp))
	assert.Equal(t, 2, resp.TotalCount)
	for _, s := range resp.Samples {
		require.NotNil(t, s.LapNumber)
		assert.Equal(t, 1, *s.LapNumber)
	}
}

func TestListLaps_Returns200InOrder(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	fbUser := createFirebaseAndDBUser(t, env, adminUser)

	now := time.Now()
	inp := model.BackfillSessionInput{
		StartedAt: now.Add(-30 * time.Second),
		EndedAt:   now,
		Samples: []model.IngestSampleInput{
			{ElapsedS: 0.1, LapNumber: 0, RecordedAt: now.Add(-30 * time.Second)},
			{ElapsedS: 1.0, LapNumber: 1, RecordedAt: now.Add(-20 * time.Second)},
			{ElapsedS: 2.0, LapNumber: 2, RecordedAt: now.Add(-10 * time.Second)},
		},
	}
	body, _ := json.Marshal(inp)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/sessions/backfill", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+fbUser.IDToken)
	req.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w, req)
	require.True(t, w.Code == http.StatusCreated || w.Code == http.StatusOK)

	var sess model.Session
	require.NoError(t, json.NewDecoder(w.Body).Decode(&sess))
	t.Cleanup(func() {
		_, _ = env.firebaseDB.ExecContext(context.Background(),
			"DELETE FROM sessions WHERE id = $1", sess.ID)
	})

	w2 := httptest.NewRecorder()
	req2 := httptest.NewRequest(http.MethodGet, "/sessions/"+sess.ID.String()+"/laps", nil)
	req2.Header.Set("Authorization", "Bearer "+fbUser.IDToken)
	env.router.ServeHTTP(w2, req2)

	require.Equal(t, http.StatusOK, w2.Code)
	var laps []model.Lap
	require.NoError(t, json.NewDecoder(w2.Body).Decode(&laps))
	require.Len(t, laps, 3)
	for i, l := range laps {
		assert.Equal(t, i, l.LapNumber)
	}
}

func TestGetSummary_Returns501(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	fbUser := createFirebaseAndDBUser(t, env, adminUser)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet,
		"/sessions/"+uuid.New().String()+"/summary", nil)
	req.Header.Set("Authorization", "Bearer "+fbUser.IDToken)
	env.router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusNotImplemented, w.Code)
}
