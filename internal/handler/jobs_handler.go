package handler

import (
	"context"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"

	"perseus/internal/service"
)

// jobsHardStopGrace is how long past its budget a run may go before its
// context is cancelled. The budget is checked between jobs, so this is what
// bounds the job that is running when it expires.
const jobsHardStopGrace = 30 * time.Second

// JobsHandler is the endpoint Cloud Tasks and Cloud Scheduler call to run
// analysis jobs. It is not part of the public API and is not in the Swagger
// document.
type JobsHandler struct {
	runner     service.AnalysisJobRunner
	dispatcher service.JobDispatcher
	budget     time.Duration
	log        *zap.Logger
}

// NewJobsHandler constructs a JobsHandler. dispatcher may be nil.
func NewJobsHandler(runner service.AnalysisJobRunner, dispatcher service.JobDispatcher, budget time.Duration, log *zap.Logger) *JobsHandler {
	return &JobsHandler{runner: runner, dispatcher: dispatcher, budget: budget, log: log}
}

// RegisterRoutes mounts POST /internal/jobs/run behind auth.
func (h *JobsHandler) RegisterRoutes(r gin.IRouter, auth gin.HandlerFunc) {
	r.POST("/internal/jobs/run", auth, h.run)
}

// run takes due jobs until none are left or the budget is spent. If it stopped
// for the budget it rings the doorbell again, so a long backlog is worked
// through in successive requests, each with its own CPU and its own deadline.
func (h *JobsHandler) run(c *gin.Context) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), h.budget+jobsHardStopGrace)
	defer cancel()

	res, err := h.runner.RunFor(ctx, h.budget)
	if err != nil {
		// A 5xx makes Cloud Tasks retry the task on the queue's own schedule.
		h.log.Error("job run failed", zap.Int("processed", res.Processed), zap.Error(err))
		c.JSON(http.StatusInternalServerError, gin.H{"error": "internal error"})
		return
	}
	if res.More && h.dispatcher != nil {
		bell, stop := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer stop()
		if err := h.dispatcher.Dispatch(bell, 0); err != nil {
			h.log.Warn("job run: could not ring the doorbell for the rest", zap.Error(err))
		}
	}
	c.JSON(http.StatusOK, res)
}
