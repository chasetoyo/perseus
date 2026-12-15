package config

import (
	"fmt"
	"os"
	"strconv"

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
	CommitSHA              string
	RedisURL               string
	MQTTBrokerURL          string
	MQTTTopicPrefix        string
	RateLimitRate          string
	MQTTUsername           string
	MQTTPassword           string
	// TrustedProxyHops is how many proxies sit in front of the service and append
	// to X-Forwarded-For. 0 (default, e.g. local dev) means the header is ignored.
	// Cloud Run needs 1: it appends the real client IP as the last entry.
	TrustedProxyHops int
	// DBMaxConns caps the connection pool. Cloud SQL's smallest tiers allow only 25
	// connections in total, so production sets this lower (see docs/deploy-gcp.md).
	DBMaxConns int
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
		MQTTBrokerURL:          getEnv("MQTT_BROKER_URL", "tcp://localhost:1883"),
		MQTTTopicPrefix:        getEnv("MQTT_TOPIC_PREFIX", "orion"),
		RateLimitRate:          getEnv("RATE_LIMIT", "100-M"),
		MQTTUsername:           getEnv("MQTT_USERNAME", "admin"),
		MQTTPassword:           getEnv("MQTT_PASSWORD", "password123"),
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
