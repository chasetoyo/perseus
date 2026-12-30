// Package health reports whether the services Perseus depends on are usable.
package health

import (
	"context"
	"fmt"
	"sync"
	"time"

	"go.uber.org/zap"
)

const (
	// StatusOK means the dependency, or the service as a whole, is usable.
	StatusOK = "ok"
	// StatusUnavailable means it is not. The reason is only ever logged.
	StatusUnavailable = "unavailable"
)

// reasonTimeout outlasts the Firebase client's retries, about 8 seconds. It
// retries even a rejected service account, and only then says what is wrong.
const reasonTimeout = 12 * time.Second

// Check tests one dependency. A nil error means it is usable.
type Check func(ctx context.Context) error

// Report is the outcome of running every check. It is served to anyone who
// asks, so it says which dependency failed and never why.
type Report struct {
	Status string            `json:"status" example:"ok"`
	Checks map[string]string `json:"checks" example:"database:ok,auth:ok,redis:ok"`
}

// Healthy reports whether every dependency is usable.
func (r Report) Healthy() bool { return r.Status == StatusOK }

// Checker runs the checks and holds on to the answer for a while. The endpoint
// is public, so however often it is called the dependencies see at most one
// round of checks per ttl.
type Checker struct {
	checks  map[string]Check
	timeout time.Duration
	ttl     time.Duration
	log     *zap.Logger

	mu      sync.Mutex
	last    Report
	expires time.Time
}

// NewChecker creates a Checker. timeout bounds each check; they run at the same
// time, so it bounds the whole round too.
func NewChecker(checks map[string]Check, timeout, ttl time.Duration, log *zap.Logger) *Checker {
	return &Checker{checks: checks, timeout: timeout, ttl: ttl, log: log}
}

// Report returns the last answer while it is fresh, and otherwise runs every
// check. Callers that arrive during a round wait for it and share its answer.
//
// It takes no context on purpose: the answer is shared, so one caller hanging
// up must not turn it into a failure for the rest.
func (c *Checker) Report() Report {
	c.mu.Lock()
	defer c.mu.Unlock()
	if time.Now().Before(c.expires) {
		return c.last
	}

	type result struct {
		name string
		err  error
	}
	results := make(chan result, len(c.checks))
	for name, check := range c.checks {
		go func() { results <- result{name, c.run(name, check)} }()
	}

	report := Report{Status: StatusOK, Checks: make(map[string]string, len(c.checks))}
	for range c.checks {
		r := <-results
		if r.err != nil {
			c.log.Error("health check failed", zap.String("check", r.name), zap.Error(r.err))
			report.Status = StatusUnavailable
			report.Checks[r.name] = StatusUnavailable
			continue
		}
		report.Checks[r.name] = StatusOK
	}
	c.last, c.expires = report, time.Now().Add(c.ttl)
	return report
}

// run gives up on the check at the timeout, but leaves it going until
// reasonTimeout so that the log can still say what was wrong.
func (c *Checker) run(name string, check Check) error {
	ctx, cancel := context.WithTimeout(context.Background(), max(c.timeout, reasonTimeout))
	done := make(chan error, 1)
	go func() {
		defer cancel()
		done <- check(ctx)
	}()
	select {
	case err := <-done:
		return err
	case <-time.After(c.timeout):
		go func() {
			if err := <-done; err != nil {
				c.log.Error("health check failed after its timeout", zap.String("check", name), zap.Error(err))
			}
		}()
		return fmt.Errorf("no answer within %s", c.timeout)
	}
}
