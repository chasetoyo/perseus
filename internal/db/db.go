package db

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/jmoiron/sqlx"
	"go.uber.org/zap"

	"perseus/internal/config"
)

// New initializes a sqlx.DB connection backed by the pgx driver.
// Terminates the process on connection failure.
func New(cfg config.Config, log *zap.Logger) *sqlx.DB {
	log.Info("connecting to database", zap.String("dsn", cfg.DatabaseURL))

	pgxCfg, err := pgx.ParseConfig(cfg.DatabaseURL)
	if err != nil {
		log.Fatal("unable to parse database URL", zap.Error(err))
	}

	db := sqlx.NewDb(stdlib.OpenDB(*pgxCfg), "pgx")

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := db.PingContext(ctx); err != nil {
		log.Fatal("failed to connect to database", zap.Error(err))
	}

	log.Info("connected to PostgreSQL")

	return db
}
