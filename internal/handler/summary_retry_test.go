package handler

import (
	"context"
	"net/http"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"go.uber.org/zap"

	"perseus/internal/middleware"
	"perseus/internal/model"
	"perseus/internal/service"
)

type retryService struct {
	service.TelemetryService
	owner  uuid.UUID
	status string
}

func (s *retryService) GetSessionByID(_ context.Context, id, userID uuid.UUID) (*model.Session, error) {
	if userID != s.owner {
		return nil, model.ErrNotFound
	}
	return &model.Session{ID: id, UserID: userID, SummaryStatus: s.status}, nil
}

type retryQueue struct {
	service.AnalysisQueue
	enqueued []uuid.UUID
}

func (q *retryQueue) EnqueueSummary(_ context.Context, _, sessionID uuid.UUID) error {
	q.enqueued = append(q.enqueued, sessionID)
	return nil
}

func TestRetrySummary(t *testing.T) {
	gin.SetMode(gin.TestMode)
	owner, session := uuid.New(), uuid.New()

	for name, tc := range map[string]struct {
		status   string
		caller   uuid.UUID
		code     int
		enqueued int
	}{
		"a failed session is scored again":  {model.SummaryStatusFailed, owner, http.StatusAccepted, 1},
		"one already running is left alone": {model.SummaryStatusProcessing, owner, http.StatusAccepted, 0},
		"a scored one is left alone":        {model.SummaryStatusReady, owner, http.StatusAccepted, 0},
		"someone else's is not found":       {model.SummaryStatusFailed, uuid.New(), http.StatusNotFound, 0},
	} {
		t.Run(name, func(t *testing.T) {
			queue := &retryQueue{}
			r := gin.New()
			NewTelemetryHandler(TelemetryHandlerDeps{
				Service: &retryService{owner: owner, status: tc.status},
				Queue:   queue,
				Log:     zap.NewNop(),
			}).RegisterRoutes(r.Group("/api/v1"), func(c *gin.Context) {
				c.Set("user_uuid", tc.caller.String())
				c.Request = c.Request.WithContext(middleware.WithFirebaseUID(c.Request.Context(), "uid"))
				c.Next()
			})

			rec := post(r, "/api/v1/sessions/"+session.String()+"/summary/retry", nil, "application/json")

			assert.Equal(t, tc.code, rec.Code, rec.Body.String())
			assert.Len(t, queue.enqueued, tc.enqueued)
		})
	}
}
