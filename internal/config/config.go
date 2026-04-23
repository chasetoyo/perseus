package config

import (
	"fmt"
	"os"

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
	RedisURL               string
	MQTTBrokerURL          string
	MQTTTopicPrefix        string
	RateLimitRate          string
	MQTTUsername           string
	MQTTPassword           string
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
		ServiceVersion:         getEnv("SERVICE_VERSION", "0.1.0"),
		RedisURL:               getEnv("REDIS_URL", "redis://localhost:6379"),
		MQTTBrokerURL:          getEnv("MQTT_BROKER_URL", "tcp://localhost:1883"),
		MQTTTopicPrefix:        getEnv("MQTT_TOPIC_PREFIX", "orion"),
		RateLimitRate:          getEnv("RATE_LIMIT", "100-M"),
		MQTTUsername:           getEnv("MQTT_USERNAME", "admin"),
		MQTTPassword:           getEnv("MQTT_PASSWORD", "password123"),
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
