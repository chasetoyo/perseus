package config

import (
	"fmt"
	"os"

	"github.com/joho/godotenv"
)

// Config holds all runtime configuration values required by the service.
type Config struct {
	Environment       string
	Port              string
	DatabaseURL       string
	FirebaseProjectID string
	FirebaseAPIKey    string
	ServiceName       string
	ServiceVersion    string
}

// Load reads configuration values from environment variables, optionally loading
// them from a .env file when present.
func Load() (*Config, error) {
	_ = godotenv.Load()

	cfg := &Config{
		Environment:       getEnv("APP_ENV", "development"),
		Port:              getEnv("PORT", "8080"),
		DatabaseURL:       os.Getenv("DATABASE_URL"),
		FirebaseProjectID: os.Getenv("FIREBASE_PROJECT_ID"),
		FirebaseAPIKey:    os.Getenv("FIREBASE_API_KEY"),
		ServiceName:       getEnv("SERVICE_NAME", "perseus"),
		ServiceVersion:    getEnv("SERVICE_VERSION", "0.1.0"),
	}

	if cfg.DatabaseURL == "" {
		return nil, fmt.Errorf("DATABASE_URL must be provided")
	}

	if cfg.FirebaseProjectID == "" {
		return nil, fmt.Errorf("FIREBASE_PROJECT_ID must be provided")
	}

	if cfg.FirebaseAPIKey == "" {
		return nil, fmt.Errorf("FIREBASE_API_KEY must be provided")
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
