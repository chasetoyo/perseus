package handler_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"go.uber.org/zap"

	"perseus/internal/handler"
	"perseus/internal/service"
)

type stubRunner struct {
	service.AnalysisJobRunner
	res    service.RunResult
	err    error
	budget time.Duration
}

func (s *stubRunner) RunFor(_ context.Context, budget time.Duration) (service.RunResult, error) {
	s.budget = budget
	return s.res, s.err
}

type countingBell struct{ rung int }

func (b *countingBell) Dispatch(context.Context, time.Duration) error { b.rung++; return nil }

func runJobs(t *testing.T, runner *stubRunner, bell service.JobDispatcher) *httptest.ResponseRecorder {
	t.Helper()
	gin.SetMode(gin.TestMode)
	r := gin.New()
	pass := func(c *gin.Context) { c.Next() }
	handler.NewJobsHandler(runner, bell, 4*time.Minute, zap.NewNop()).RegisterRoutes(r, pass)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/internal/jobs/run", nil))
	return w
}

func TestJobsRun_ReportsWhatItDidWithItsBudget(t *testing.T) {
	runner := &stubRunner{res: service.RunResult{Processed: 3}}
	bell := &countingBell{}

	w := runJobs(t, runner, bell)

	assert.Equal(t, http.StatusOK, w.Code)
	assert.JSONEq(t, `{"processed":3,"more":false}`, w.Body.String())
	assert.Equal(t, 4*time.Minute, runner.budget)
	assert.Zero(t, bell.rung, "nothing left, nothing to ring for")
}

func TestJobsRun_RingsAgainWhenTheBudgetRanOut(t *testing.T) {
	bell := &countingBell{}

	w := runJobs(t, &stubRunner{res: service.RunResult{Processed: 9, More: true}}, bell)

	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, 1, bell.rung, "the rest goes to the next request")
}

func TestJobsRun_AFailureIsA500SoTheQueueRetries(t *testing.T) {
	w := runJobs(t, &stubRunner{err: errors.New("db down")}, &countingBell{})

	assert.Equal(t, http.StatusInternalServerError, w.Code)
	assert.NotContains(t, w.Body.String(), "db down", "no internals in the response")
}
