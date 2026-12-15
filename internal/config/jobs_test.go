package config

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func jobsEnv(t *testing.T, env map[string]string) *Config {
	t.Helper()
	for _, k := range []string{"JOBS_DISPATCHER", "JOBS_URL", "JOBS_QUEUE", "JOBS_SERVICE_ACCOUNT", "JOBS_AUDIENCE", "JOBS_LOCAL_TOKEN", "JOBS_RUN_BUDGET"} {
		t.Setenv(k, env[k])
	}
	c := &Config{Environment: env["APP_ENV"]}
	if err := c.loadJobs(); err != nil {
		t.Logf("loadJobs: %v", err)
		return nil
	}
	return c
}

func TestJobs_DefaultsAreOffWithAFourMinuteBudget(t *testing.T) {
	c := jobsEnv(t, map[string]string{})

	require.NotNil(t, c)
	assert.Empty(t, c.JobsDispatcher)
	assert.Equal(t, 4*time.Minute, c.JobsRunBudget)
}

func TestJobs_CloudTasksNeedsItsSettingsAndDerivesTheAudience(t *testing.T) {
	assert.Nil(t, jobsEnv(t, map[string]string{"JOBS_DISPATCHER": "cloudtasks", "JOBS_URL": "https://x.run.app/internal/jobs/run"}))

	c := jobsEnv(t, map[string]string{
		"JOBS_DISPATCHER": "cloudtasks", "JOBS_URL": "https://x.run.app/internal/jobs/run",
		"JOBS_QUEUE": "projects/p/locations/l/queues/q", "JOBS_SERVICE_ACCOUNT": "a@b.iam.gserviceaccount.com",
	})
	require.NotNil(t, c)
	assert.Equal(t, "https://x.run.app", c.JobsAudience)
}

func TestJobs_TheLocalTokenIsRefusedInProduction(t *testing.T) {
	env := map[string]string{"JOBS_DISPATCHER": "http", "JOBS_URL": "http://localhost:8080/internal/jobs/run", "JOBS_LOCAL_TOKEN": "t"}
	assert.NotNil(t, jobsEnv(t, env))

	env["APP_ENV"] = "production"
	assert.Nil(t, jobsEnv(t, env))
}

func TestJobs_ABudgetThatCannotFinishInsideCloudRunsTimeoutIsRefused(t *testing.T) {
	assert.Nil(t, jobsEnv(t, map[string]string{"JOBS_RUN_BUDGET": "5m"}))
	assert.NotNil(t, jobsEnv(t, map[string]string{"JOBS_RUN_BUDGET": "4m30s"}))
	assert.Nil(t, jobsEnv(t, map[string]string{"JOBS_RUN_BUDGET": "nonsense"}))
}

func TestJobs_AnUnknownDispatcherIsRefused(t *testing.T) {
	assert.Nil(t, jobsEnv(t, map[string]string{"JOBS_DISPATCHER": "pubsub"}))
}
