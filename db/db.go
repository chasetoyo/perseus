// db/db.go
package db

import (
	"context"
	"time"

	"perseus/config"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/jmoiron/sqlx"
	"go.uber.org/zap"
)

func New(cfg config.Config, log *zap.Logger) *sqlx.DB {
	log.Info("Attempting to connect with DSN: '%s'\n", zap.String("dsn", cfg.DatabaseURL))

	config, err := pgx.ParseConfig(cfg.DatabaseURL)
	if err != nil {
		log.Fatal("unable to parse database URL", zap.Error(err))
	}

	db := sqlx.NewDb(stdlib.OpenDB(*config), "pgx")

	// Validate connection
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := db.PingContext(ctx); err != nil {
		log.Fatal("failed to connect to database", zap.Error(err))
	}

	log.Info("✅ Connected to PostgreSQL (pgx + sqlx)")

	return db
}
