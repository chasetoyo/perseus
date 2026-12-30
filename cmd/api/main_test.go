package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"

	"perseus/internal/health"
)

func TestVersionHandler(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cases := []struct {
		name   string
		commit string
		want   versionResponse
	}{
		{"with commit", "abc123", versionResponse{Service: "perseus", Version: "1.2.3", Commit: "abc123"}},
		{"without commit", "", versionResponse{Service: "perseus", Version: "1.2.3"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := gin.New()
			r.GET("/version", versionHandler("perseus", "1.2.3", tc.commit))
			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/version", nil))
			if w.Code != http.StatusOK {
				t.Fatalf("status = %d", w.Code)
			}
			var got versionResponse
			if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestHealthHandler(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cases := []struct {
		name     string
		dbErr    error
		wantCode int
		wantBody string
	}{
		{"healthy", nil, http.StatusOK, `{"status":"ok","checks":{"auth":"ok","database":"ok"}}`},
		{"database down", errors.New("dial tcp 10.10.0.2:5432: refused"), http.StatusServiceUnavailable,
			`{"status":"unavailable","checks":{"auth":"ok","database":"unavailable"}}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			checker := health.NewChecker(map[string]health.Check{
				"auth":     func(context.Context) error { return nil },
				"database": func(context.Context) error { return tc.dbErr },
			}, time.Second, time.Minute, zap.NewNop())
			r := gin.New()
			r.GET("/health", healthHandler(checker))
			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/health", nil))
			if w.Code != tc.wantCode {
				t.Errorf("status = %d, want %d", w.Code, tc.wantCode)
			}
			// The exact body, because the reason for a failure must not be in it.
			if got := strings.TrimSpace(w.Body.String()); got != tc.wantBody {
				t.Errorf("body = %s, want %s", got, tc.wantBody)
			}
		})
	}
}
