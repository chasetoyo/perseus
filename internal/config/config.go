package config

import (
	"os"
	"time"
)

type Config struct {
	Environment   string
	ServerAddress string
	DB            DBConfig
	Firebase      FirebaseConfig
	JWT           JWTConfig
}

type DBConfig struct {
	Host            string
	Port            string
	User            string
	Password        string
	Name            string
	SSLMode         string
	MaxIdleConns    int
	MaxOpenConns    int
	ConnMaxLifetime time.Duration
}

type FirebaseConfig struct {
	ServiceAccountPath string
}

type JWTConfig struct {
	SecretKey  string
	Expiration time.Duration
}

func LoadConfig() (*Config, error) {
	return &Config{
		Environment:   getEnv("ENV", "development"),
		ServerAddress: getEnv("SERVER_ADDRESS", ":8080"),
		DB: DBConfig{
			Host:            getEnv("DB_HOST", "localhost"),
			Port:            getEnv("DB_PORT", "5432"),
			User:            getEnv("DB_USER", "postgres"),
			Password:        getEnv("DB_PASSWORD", "postgres"),
			Name:            getEnv("DB_NAME", "perseus"),
			SSLMode:         getEnv("DB_SSLMODE", "disable"),
			MaxIdleConns:    10,
			MaxOpenConns:    100,
			ConnMaxLifetime: time.Hour,
		},
		Firebase: FirebaseConfig{
			ServiceAccountPath: getEnv("FIREBASE_SERVICE_ACCOUNT", ""),
		},
		JWT: JWTConfig{
			SecretKey:  getEnv("JWT_SECRET_KEY", "default-secret-key"),
			Expiration: 24 * time.Hour,
		},
	}, nil
}

func getEnv(key, defaultValue string) string {
	value := os.Getenv(key)
	if value == "" {
		return defaultValue
	}
	return value
}
