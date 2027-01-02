package config

import (
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"perseus"

	"github.com/joho/godotenv"
)

// Config holds all runtime configuration values required by the service.
type Config struct {
	Environment            string
	Port                   string
	DatabaseURL            string
	FirebaseServiceAccount string
	FirebaseAPIKey         string
	ServiceName            string
	ServiceVersion         string
	// CommitSHA identifies the deployed build. Set by the deploy workflow; empty locally.
	CommitSHA     string
	RedisURL      string
	RateLimitRate string
	// TrustedProxyHops is how many proxies sit in front of the service and append
	// to X-Forwarded-For. 0 (default, e.g. local dev) means the header is ignored.
	// Cloud Run needs 1: it appends the real client IP as the last entry.
	TrustedProxyHops int
	// LinkBaseURL is what a session's link starts with, such as
	// https://example.web.app. Empty outside production means this server itself.
	LinkBaseURL string
	// DBMaxConns caps the connection pool. Cloud SQL's smallest tiers allow only 25
	// connections in total, so production sets this lower (see docs/deploy-gcp.md).
	DBMaxConns int

	// Analysis jobs live in Postgres and run inside calls to
	// POST /internal/jobs/run. These say how that call is requested and who may
	// make it; see docs/analysis-jobs.md.
	//
	// JobsDispatcher is "cloudtasks" (production), "http" (a local run, which
	// calls the endpoint directly) or empty (nothing rings the doorbell; call
	// the endpoint yourself).
	JobsDispatcher string
	// JobsURL is the full URL of the job endpoint, as Cloud Tasks or the local
	// dispatcher will call it.
	JobsURL string
	// JobsQueue is the full Cloud Tasks queue name.
	JobsQueue string
	// JobsServiceAccount signs the tasks' OIDC tokens and is the only account
	// the endpoint accepts. Setting it turns OIDC verification on.
	JobsServiceAccount string
	// JobsAudience is the token audience; it defaults to JobsURL's origin.
	JobsAudience string
	// JobsLocalToken is a shared secret for local runs. Refused in production.
	JobsLocalToken string
	// JobsRunBudget is how long one run takes new jobs before handing the rest
	// to another. It must leave room under the platform's request timeout:
	// Cloud Run's default is five minutes.
	JobsRunBudget time.Duration
}

// Load reads configuration values from environment variables, optionally loading
// them from a .env file when present.
func Load() (*Config, error) {
	_ = godotenv.Load()

	cfg := &Config{
		Environment:            getEnv("APP_ENV", "development"),
		Port:                   getEnv("PORT", "8080"),
		DatabaseURL:            os.Getenv("DATABASE_URL"),
		FirebaseServiceAccount: os.Getenv("FIREBASE_SERVICE_ACCOUNT"),
		FirebaseAPIKey:         getEnv("FIREBASE_API_KEY", ""),
		ServiceName:            getEnv("SERVICE_NAME", "perseus"),
		ServiceVersion:         perseus.Version(),
		CommitSHA:              os.Getenv("COMMIT_SHA"),
		RedisURL:               getEnv("REDIS_URL", "redis://localhost:6379"),
		RateLimitRate:          getEnv("RATE_LIMIT", "100-M"),
	}

	hops, err := strconv.Atoi(getEnv("TRUSTED_PROXY_HOPS", "0"))
	if err != nil || hops < 0 {
		return nil, fmt.Errorf("TRUSTED_PROXY_HOPS must be a non-negative integer")
	}
	cfg.TrustedProxyHops = hops

	maxConns, err := strconv.Atoi(getEnv("DB_MAX_CONNS", "25"))
	if err != nil || maxConns < 1 {
		return nil, fmt.Errorf("DB_MAX_CONNS must be a positive integer")
	}
	cfg.DBMaxConns = maxConns

	if err := cfg.loadLinkBaseURL(); err != nil {
		return nil, err
	}

	if err := cfg.loadJobs(); err != nil {
		return nil, err
	}

	if cfg.DatabaseURL == "" {
		return nil, fmt.Errorf("DATABASE_URL must be provided")
	}

	if cfg.FirebaseServiceAccount == "" {
		return nil, fmt.Errorf("FIREBASE_SERVICE_ACCOUNT must be provided")
	}

	return cfg, nil
}

func getEnv(key, fallback string) string {
	val := os.Getenv(key)
	if val == "" {
		return fallback
	}
	return val
}

// loadLinkBaseURL allows plain HTTP outside production only: the link is the
// permission to open a session.
func (c *Config) loadLinkBaseURL() error {
	raw := strings.TrimRight(os.Getenv("LINK_BASE_URL"), "/")
	if raw == "" {
		// Not a reason to refuse to start: everything but links still works.
		if c.Environment != "production" {
			c.LinkBaseURL = "http://localhost:" + c.Port
		}
		return nil
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || (u.Scheme != "https" && (u.Scheme != "http" || c.Environment == "production")) {
		return fmt.Errorf("LINK_BASE_URL must be a full https address")
	}
	c.LinkBaseURL = raw
	return nil
}

func (c *Config) loadJobs() error {
	c.JobsDispatcher = strings.ToLower(os.Getenv("JOBS_DISPATCHER"))
	c.JobsURL = os.Getenv("JOBS_URL")
	c.JobsQueue = os.Getenv("JOBS_QUEUE")
	c.JobsServiceAccount = os.Getenv("JOBS_SERVICE_ACCOUNT")
	c.JobsAudience = os.Getenv("JOBS_AUDIENCE")
	c.JobsLocalToken = os.Getenv("JOBS_LOCAL_TOKEN")

	budget, err := time.ParseDuration(getEnv("JOBS_RUN_BUDGET", "4m"))
	if err != nil || budget <= 0 || budget > 4*time.Minute+30*time.Second {
		return fmt.Errorf("JOBS_RUN_BUDGET must be a duration up to 4m30s, so a run ends inside Cloud Run's five-minute request timeout")
	}
	c.JobsRunBudget = budget

	if c.JobsAudience == "" && c.JobsURL != "" {
		if u, err := url.Parse(c.JobsURL); err == nil && u.Scheme != "" && u.Host != "" {
			c.JobsAudience = u.Scheme + "://" + u.Host
		}
	}

	if c.JobsLocalToken != "" && strings.EqualFold(c.Environment, "production") {
		return fmt.Errorf("JOBS_LOCAL_TOKEN must not be set when APP_ENV is production")
	}
	switch c.JobsDispatcher {
	case "":
	case "cloudtasks":
		if c.JobsURL == "" || c.JobsQueue == "" || c.JobsServiceAccount == "" {
			return fmt.Errorf("JOBS_DISPATCHER=cloudtasks needs JOBS_URL, JOBS_QUEUE and JOBS_SERVICE_ACCOUNT")
		}
	case "http":
		if c.JobsURL == "" || c.JobsLocalToken == "" {
			return fmt.Errorf("JOBS_DISPATCHER=http needs JOBS_URL and JOBS_LOCAL_TOKEN")
		}
	default:
		return fmt.Errorf("JOBS_DISPATCHER must be cloudtasks, http or empty")
	}
	return nil
}
