package handler_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"perseus/internal/handler"
	"perseus/internal/middleware"
	"perseus/internal/model"
	"perseus/internal/service"
)

type savedReports struct {
	userID  uuid.UUID
	reports []model.ProblemReportInput
}

func (s *savedReports) Create(_ context.Context, userID uuid.UUID, p model.ProblemReportInput) error {
	s.userID = userID
	s.reports = append(s.reports, p)
	return nil
}

func TestCreateProblemReport(t *testing.T) {
	gin.SetMode(gin.TestMode)
	userID, reportID := uuid.New(), uuid.New()
	valid := map[string]any{
		"id": reportID, "message": "  No GPS\nall day ", "app_version": "0.1.0+3",
		"platform": "ios 27.1", "log": "a\nb\n",
	}
	with := func(key string, value any) map[string]any {
		m := map[string]any{}
		for k, v := range valid {
			m[k] = v
		}
		m[key] = value
		return m
	}
	cases := []struct {
		name string
		body map[string]any
		want int
	}{
		{"valid", valid, http.StatusNoContent},
		{"no log", with("log", ""), http.StatusNoContent},
		{"a log past the default 2 MiB", with("log", strings.Repeat("x", 3<<20)), http.StatusNoContent},
		{"a log past the limit", with("log", strings.Repeat("x", 5<<20)), http.StatusRequestEntityTooLarge},
		{"blank message", with("message", " \n"), http.StatusBadRequest},
		{"message too long", with("message", strings.Repeat("é", 2001)), http.StatusBadRequest},
		{"no id", with("id", uuid.Nil), http.StatusBadRequest},
		{"bad id", with("id", "nope"), http.StatusBadRequest},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			saved := &savedReports{}
			r := gin.New()
			r.Use(
				middleware.BodyLimit(middleware.DefaultMaxBodyBytes, middleware.RouteBodyLimits),
				middleware.GunzipBody(middleware.GzipBodyRoutes),
				middleware.RejectNUL(),
			)
			handler.NewProblemReportHandler(service.NewProblemReportService(saved, zap.NewNop()), zap.NewNop()).
				RegisterRoutes(r.Group("/api/v1"), func(c *gin.Context) { c.Set("user_uuid", userID.String()) })

			raw, err := json.Marshal(tc.body)
			require.NoError(t, err)
			var body bytes.Buffer
			zw := gzip.NewWriter(&body)
			_, _ = zw.Write(raw)
			require.NoError(t, zw.Close())
			req := httptest.NewRequest(http.MethodPost, "/api/v1/me/problem-reports", &body)
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Content-Encoding", "gzip")
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)

			assert.Equal(t, tc.want, w.Code, w.Body.String())
			if tc.want != http.StatusNoContent {
				assert.Empty(t, saved.reports)
				return
			}
			require.Len(t, saved.reports, 1)
			assert.Equal(t, userID, saved.userID)
			assert.Equal(t, reportID, saved.reports[0].ID)
			assert.Equal(t, "No GPS\nall day", saved.reports[0].Message)
		})
	}
}
