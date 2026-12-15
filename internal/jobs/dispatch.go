// Package jobs is how a run of the analysis job endpoint gets asked for, and
// how that endpoint knows who is asking.
//
// The jobs themselves live in Postgres. Everything here is the doorbell:
// Cloud Tasks in production, a plain HTTP call from a laptop.
package jobs

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"time"

	cloudtasks "google.golang.org/api/cloudtasks/v2"
	"google.golang.org/api/option"
)

// CloudTasks creates a Cloud Tasks task that calls the job endpoint.
//
// Cloud Run gives an instance CPU only while it is handling a request, so work
// done after a response is sent stalls. A task is a request: the run it
// triggers has the whole instance for as long as it takes.
type CloudTasks struct {
	svc            *cloudtasks.Service
	queue          string
	url            string
	serviceAccount string
	audience       string
	deadline       time.Duration
}

// CloudTasksConfig is what CloudTasks needs to create a task.
type CloudTasksConfig struct {
	// Queue is the full queue name: projects/P/locations/L/queues/Q.
	Queue string
	// URL is the job endpoint the task calls.
	URL string
	// ServiceAccount signs the OIDC token the task carries; the endpoint only
	// accepts this account.
	ServiceAccount string
	// Audience is the token's audience. For Cloud Run it is the service URL.
	Audience string
	// Deadline is how long Cloud Tasks waits for the endpoint to answer.
	Deadline time.Duration
}

// NewCloudTasks connects to the Cloud Tasks API with the instance's own
// credentials. opts are for tests.
func NewCloudTasks(ctx context.Context, cfg CloudTasksConfig, opts ...option.ClientOption) (*CloudTasks, error) {
	svc, err := cloudtasks.NewService(ctx, opts...)
	if err != nil {
		return nil, fmt.Errorf("cloud tasks client: %w", err)
	}
	return &CloudTasks{
		svc:            svc,
		queue:          cfg.Queue,
		url:            cfg.URL,
		serviceAccount: cfg.ServiceAccount,
		audience:       cfg.Audience,
		deadline:       cfg.Deadline,
	}, nil
}

// Dispatch creates one task, due after delay. Tasks are not named, so they are
// not deduplicated: a second one is a run that finds nothing due.
func (c *CloudTasks) Dispatch(ctx context.Context, delay time.Duration) error {
	task := &cloudtasks.Task{
		HttpRequest: &cloudtasks.HttpRequest{
			HttpMethod: "POST",
			Url:        c.url,
			OidcToken: &cloudtasks.OidcToken{
				ServiceAccountEmail: c.serviceAccount,
				Audience:            c.audience,
			},
		},
		DispatchDeadline: fmt.Sprintf("%ds", int(c.deadline.Seconds())),
	}
	if delay > 0 {
		task.ScheduleTime = time.Now().Add(delay).UTC().Format(time.RFC3339)
	}
	_, err := c.svc.Projects.Locations.Queues.Tasks.
		Create(c.queue, &cloudtasks.CreateTaskRequest{Task: task}).
		Context(ctx).Do()
	if err != nil {
		return fmt.Errorf("create task: %w", err)
	}
	return nil
}

// HTTP calls the job endpoint directly. It is for running Perseus on a laptop
// or in CI, where there is no Cloud Tasks; the call is made in the background
// because a run can take minutes and nothing is throttling it here.
type HTTP struct {
	client *http.Client
	url    string
	token  string
}

// NewHTTP returns a dispatcher that POSTs to url with the shared token.
func NewHTTP(url, token string) *HTTP {
	return &HTTP{client: &http.Client{Timeout: 10 * time.Minute}, url: url, token: token}
}

// Dispatch starts the call and returns; delay is honoured with a timer.
func (h *HTTP) Dispatch(_ context.Context, delay time.Duration) error {
	call := func() {
		req, err := http.NewRequest(http.MethodPost, h.url, bytes.NewReader(nil))
		if err != nil {
			return
		}
		req.Header.Set("Authorization", "Bearer "+h.token)
		resp, err := h.client.Do(req)
		if err != nil {
			return // the sweeper, or the next enqueue, tries again
		}
		_ = resp.Body.Close()
	}
	if delay > 0 {
		time.AfterFunc(delay, call)
		return nil
	}
	go call()
	return nil
}
