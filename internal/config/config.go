package config

import (
	"os"
	"time"

	"github.com/joho/godotenv"
)

type Config struct {
	Environment   string
	ServerAddress string
	DB            DBConfig
	Keycloak      KeycloakConfig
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

type KeycloakConfig struct {
	Realm          string
	ClientID       string
	ClientSecret   string
	AdminUsername  string
	AdminPassword  string
	BaseURL        string
	RealmPublicKey string
}

type JWTConfig struct {
	SecretKey  string
	Expiration time.Duration
}

func LoadConfig() (*Config, error) {
	// Load environment variables from .env file
	err := godotenv.Load("../../.env")
	if err != nil {
		return nil, err
	}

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
		Keycloak: KeycloakConfig{
			Realm:          getEnv("KEYCLOAK_REALM", "perseus"),
			ClientID:       getEnv("KEYCLOAK_CLIENT_ID", "perseus-api"),
			ClientSecret:   getEnv("KEYCLOAK_CLIENT_SECRET", ""),
			AdminUsername:  getEnv("KEYCLOAK_ADMIN_USERNAME", "admin"),
			AdminPassword:  getEnv("KEYCLOAK_ADMIN_PASSWORD", ""),
			BaseURL:        getEnv("KEYCLOAK_BASE_URL", "http://localhost:8081"),
			RealmPublicKey: getEnv("KEYCLOAK_REALM_PUBLIC_KEY", ""),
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
