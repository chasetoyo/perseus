package jobs

import (
	"context"
	"fmt"
	"time"

	"perseus/internal/config"
)

// Dispatcher is the doorbell; it matches service.JobDispatcher.
type Dispatcher interface {
	Dispatch(ctx context.Context, delay time.Duration) error
}

// FromConfig builds the doorbell and the endpoint's gatekeeper from
// configuration. Either is nil when its settings are absent: no dispatcher
// leaves jobs to whoever calls the endpoint, and no verifier means the endpoint
// is not mounted at all, so it can never be open by accident.
func FromConfig(ctx context.Context, cfg *config.Config) (Dispatcher, Verifier, error) {
	var (
		dispatcher Dispatcher
		verifier   Verifier
	)
	switch cfg.JobsDispatcher {
	case "cloudtasks":
		d, err := NewCloudTasks(ctx, CloudTasksConfig{
			Queue:          cfg.JobsQueue,
			URL:            cfg.JobsURL,
			ServiceAccount: cfg.JobsServiceAccount,
			Audience:       cfg.JobsAudience,
			Deadline:       cfg.JobsRunBudget + time.Minute,
		})
		if err != nil {
			return nil, nil, fmt.Errorf("job dispatcher: %w", err)
		}
		dispatcher = d
	case "http":
		dispatcher = NewHTTP(cfg.JobsURL, cfg.JobsLocalToken)
	}

	switch {
	case cfg.JobsServiceAccount != "" && cfg.JobsAudience != "":
		verifier = NewOIDC(cfg.JobsAudience, cfg.JobsServiceAccount)
	case cfg.JobsLocalToken != "":
		verifier = NewToken(cfg.JobsLocalToken)
	}
	return dispatcher, verifier, nil
}
