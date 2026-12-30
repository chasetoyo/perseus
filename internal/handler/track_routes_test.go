package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"perseus/internal/model"
	"perseus/internal/service"
)

// catalogStub answers the two calls a syncing client makes.
type catalogStub struct {
	service.TrackService
	ids []uuid.UUID
}

func (s catalogStub) ListTracks(context.Context, uuid.UUID, model.TrackQueryParams) ([]model.TrackWithConfigs, error) {
	return []model.TrackWithConfigs{}, nil
}

func (s catalogStub) CountTracks(context.Context, uuid.UUID, model.TrackQueryParams) (int, error) {
	return len(s.ids), nil
}

func (s catalogStub) ListTrackIDs(context.Context, uuid.UUID, model.TrackQueryParams) ([]uuid.UUID, error) {
	return s.ids, nil
}

// "ids" sits where /tracks/:trackID expects an id, so the route has to win.
func TestTrackCatalogCountAndIDs(t *testing.T) {
	gin.SetMode(gin.TestMode)
	id := uuid.New()
	router := gin.New()
	pass := func(c *gin.Context) {}
	asUser := func(c *gin.Context) { c.Set("user_uuid", uuid.NewString()) }
	NewTrackHandler(catalogStub{ids: []uuid.UUID{id}}, zap.NewNop()).
		RegisterRoutes(router.Group("/api/v1"), pass, asUser)

	get := func(path string, into any) {
		t.Helper()
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), into))
	}

	var list model.TrackListResponse
	get("/api/v1/tracks?updated_after=2026-01-01T00:00:00Z", &list)
	assert.Empty(t, list.Tracks)
	assert.Equal(t, 1, list.CatalogCount, "an empty diff still carries the catalog's size")

	var ids model.TrackIDsResponse
	get("/api/v1/tracks/ids?exclude_kart_only=true", &ids)
	assert.Equal(t, model.TrackIDsResponse{IDs: []uuid.UUID{id}, Count: 1}, ids)
}
