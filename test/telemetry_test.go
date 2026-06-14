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

func TestGetSummary_ActiveSession_Returns404(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	fbUser := createFirebaseAndDBUser(t, env, adminUser)

	ctx := context.Background()
	sessID := uuid.New()
	userID := fbUser.InternalID
	_, err := env.firebaseDB.ExecContext(ctx, `
		INSERT INTO sessions (id, user_id, status, started_at, created_at, updated_at)
		VALUES ($1, $2, 'active', NOW(), NOW(), NOW())`, sessID, userID)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = env.firebaseDB.ExecContext(ctx, "DELETE FROM sessions WHERE id = $1", sessID)
	})

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/sessions/"+sessID.String()+"/summary", nil)
	req.Header.Set("Authorization", "Bearer "+fbUser.IDToken)
	env.router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusNotFound, w.Code)
}

func TestGetSummary_ClosedSessionNoSummary_Returns202(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	fbUser := createFirebaseAndDBUser(t, env, adminUser)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/sessions/backfill",
		bytes.NewReader(backfillPayload(t, 5)))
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
	req2 := httptest.NewRequest(http.MethodGet, "/sessions/"+sess.ID.String()+"/summary", nil)
	req2.Header.Set("Authorization", "Bearer "+fbUser.IDToken)
	env.router.ServeHTTP(w2, req2)

	assert.True(t, w2.Code == http.StatusAccepted || w2.Code == http.StatusOK,
		"expected 202 or 200, got %d: %s", w2.Code, w2.Body.String())
}

func TestGetSummary_AfterCompute_Returns200(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	fbUser := createFirebaseAndDBUser(t, env, adminUser)

	now := time.Now()
	inp := model.BackfillSessionInput{
		StartedAt: now.Add(-10 * time.Minute),
		EndedAt:   now,
		Samples:   make([]model.IngestSampleInput, 20),
	}
	for i := range inp.Samples {
		lapNum := (i / 5) + 1
		inp.Samples[i] = model.IngestSampleInput{
			ElapsedS:   float64(i) * 30.0,
			LapNumber:  lapNum,
			SpeedMPH:   float64(50 + i),
			RecordedAt: now.Add(-time.Duration(20-i) * time.Second * 30),
		}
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

	var summaryResp model.SessionSummary
	var finalCode int
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		w3 := httptest.NewRecorder()
		req3 := httptest.NewRequest(http.MethodGet, "/sessions/"+sess.ID.String()+"/summary", nil)
		req3.Header.Set("Authorization", "Bearer "+fbUser.IDToken)
		env.router.ServeHTTP(w3, req3)
		finalCode = w3.Code
		if finalCode == http.StatusOK {
			require.NoError(t, json.NewDecoder(w3.Body).Decode(&summaryResp))
			break
		}
		time.Sleep(100 * time.Millisecond)
	}

	require.Equal(t, http.StatusOK, finalCode, "summary did not become available within 3s")
	assert.Equal(t, sess.ID, summaryResp.SessionID)
	assert.NotNil(t, summaryResp.TopSpeedMPH)
	assert.NotNil(t, summaryResp.ScoreOverall)
	assert.NotNil(t, summaryResp.ComputedAt)
}

func TestGetSummary_WrongUser_Returns404(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	owner := createFirebaseAndDBUser(t, env, adminUser)
	other := createFirebaseAndDBUser(t, env, adminUser)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/sessions/backfill",
		bytes.NewReader(backfillPayload(t, 3)))
	req.Header.Set("Authorization", "Bearer "+owner.IDToken)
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
	req2 := httptest.NewRequest(http.MethodGet, "/sessions/"+sess.ID.String()+"/summary", nil)
	req2.Header.Set("Authorization", "Bearer "+other.IDToken)
	env.router.ServeHTTP(w2, req2)

	assert.Equal(t, http.StatusNotFound, w2.Code)
}

func TestDeleteSession_Returns204(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	fbUser := createFirebaseAndDBUser(t, env, adminUser)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/sessions/backfill",
		bytes.NewReader(backfillPayload(t, 5)))
	req.Header.Set("Authorization", "Bearer "+fbUser.IDToken)
	req.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w, req)
	require.True(t, w.Code == http.StatusCreated || w.Code == http.StatusOK)

	var sess model.Session
	require.NoError(t, json.NewDecoder(w.Body).Decode(&sess))

	// Soft delete the session
	w2 := httptest.NewRecorder()
	req2 := httptest.NewRequest(http.MethodDelete, "/sessions/"+sess.ID.String(), nil)
	req2.Header.Set("Authorization", "Bearer "+fbUser.IDToken)
	env.router.ServeHTTP(w2, req2)
	assert.Equal(t, http.StatusNoContent, w2.Code)

	// Verify session is marked as deleted
	w3 := httptest.NewRecorder()
	req3 := httptest.NewRequest(http.MethodGet, "/sessions/"+sess.ID.String(), nil)
	req3.Header.Set("Authorization", "Bearer "+fbUser.IDToken)
	env.router.ServeHTTP(w3, req3)
	assert.Equal(t, http.StatusNotFound, w3.Code)
}

func TestListLaps_WrongUser_Returns404(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	owner := createFirebaseAndDBUser(t, env, adminUser)
	other := createFirebaseAndDBUser(t, env, adminUser)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/sessions/backfill",
		bytes.NewReader(backfillPayload(t, 2)))
	req.Header.Set("Authorization", "Bearer "+owner.IDToken)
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
	req2.Header.Set("Authorization", "Bearer "+other.IDToken)
	env.router.ServeHTTP(w2, req2)

	assert.Equal(t, http.StatusNotFound, w2.Code)
}

func TestListSamples_WrongUser_Returns404(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	owner := createFirebaseAndDBUser(t, env, adminUser)
	other := createFirebaseAndDBUser(t, env, adminUser)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/sessions/backfill",
		bytes.NewReader(backfillPayload(t, 2)))
	req.Header.Set("Authorization", "Bearer "+owner.IDToken)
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
	req2 := httptest.NewRequest(http.MethodGet, "/sessions/"+sess.ID.String()+"/samples", nil)
	req2.Header.Set("Authorization", "Bearer "+other.IDToken)
	env.router.ServeHTTP(w2, req2)

	assert.Equal(t, http.StatusNotFound, w2.Code)
}

func TestDeleteSession_WrongUser_Returns404(t *testing.T) {
	env := setupTestEnv(t)
	adminUser := createAdminFirebaseUser(t, env)
	owner := createFirebaseAndDBUser(t, env, adminUser)
	other := createFirebaseAndDBUser(t, env, adminUser)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/sessions/backfill",
		bytes.NewReader(backfillPayload(t, 2)))
	req.Header.Set("Authorization", "Bearer "+owner.IDToken)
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
	req2 := httptest.NewRequest(http.MethodDelete, "/sessions/"+sess.ID.String(), nil)
	req2.Header.Set("Authorization", "Bearer "+other.IDToken)
	env.router.ServeHTTP(w2, req2)

	assert.Equal(t, http.StatusNotFound, w2.Code)
}
