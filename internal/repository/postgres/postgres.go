package postgres

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"perseus/internal/config"
	"perseus/internal/models"
	"perseus/internal/repository"
	"perseus/pkg/logger"

	"github.com/google/uuid"
	_ "github.com/lib/pq"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

// gormLogger is a custom logger that implements gorm's logger.Interface
type gormLogger struct {
	logger *logger.Logger
	gormlogger.Config
}

// LogMode sets the log mode for the logger
func (l *gormLogger) LogMode(level gormlogger.LogLevel) gormlogger.Interface {
	newLogger := *l
	newLogger.LogLevel = level
	return &newLogger
}

// Info logs info-level messages
func (l *gormLogger) Info(ctx context.Context, msg string, data ...interface{}) {
	if l.LogLevel >= gormlogger.Info {
		l.logger.Info(fmt.Sprintf(msg, data...))
	}
}

// Warn logs warn-level messages
func (l *gormLogger) Warn(ctx context.Context, msg string, data ...interface{}) {
	if l.LogLevel >= gormlogger.Warn {
		l.logger.Warn(fmt.Sprintf(msg, data...))
	}
}

// Error logs error-level messages
func (l *gormLogger) Error(ctx context.Context, msg string, data ...interface{}) {
	if l.LogLevel >= gormlogger.Error {
		l.logger.Error(fmt.Sprintf(msg, data...))
	}
}

// Trace logs SQL queries and other trace information
func (l *gormLogger) Trace(ctx context.Context, begin time.Time, fc func() (string, int64), err error) {
	if l.LogLevel <= gormlogger.Silent {
		return
	}

	elapsed := time.Since(begin)
	sql, rows := fc()

	if err != nil && !(errors.Is(err, gorm.ErrRecordNotFound) && l.IgnoreRecordNotFoundError) {
		l.logger.Error("SQL Error", "error", err, "elapsed", elapsed, "rows", rows, "sql", sql)
		return
	}

	if l.SlowThreshold != 0 && elapsed > l.SlowThreshold {
		l.logger.Warn("Slow SQL Query", "elapsed", elapsed, "rows", rows, "sql", sql)
		return
	}

	if l.LogLevel >= gormlogger.Info {
		l.logger.Debug("SQL Query", "elapsed", elapsed, "rows", rows, "sql", sql)
	}
}

type postgresRepository struct {
	db     *gorm.DB
	logger *logger.Logger
}


// NewPostgresRepository creates a new PostgreSQL repository
func NewPostgresRepository(cfg *config.Config, log *logger.Logger) (repository.Repository, error) {
	dsn := fmt.Sprintf("host=%s port=%s user=%s password=%s dbname=%s sslmode=%s",
		cfg.DB.Host,
		cfg.DB.Port,
		cfg.DB.User,
		cfg.DB.Password,
		cfg.DB.Name,
		cfg.DB.SSLMode,
	)

	// Create database connection with custom logger
	customLogger := &gormLogger{
		logger: log,
		Config: gormlogger.Config{
			SlowThreshold:             time.Second,     // Slow SQL threshold
			LogLevel:                  gormlogger.Info, // Log level
			IgnoreRecordNotFoundError: true,            // Ignore ErrRecordNotFound error for logger
		},
	}

	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{
		Logger: customLogger,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to connect to database: %w", err)
	}

	sqlDB, err := db.DB()
	if err != nil {
		return nil, fmt.Errorf("failed to get database instance: %w", err)
	}

	sqlDB.SetMaxIdleConns(cfg.DB.MaxIdleConns)
	sqlDB.SetMaxOpenConns(cfg.DB.MaxOpenConns)
	sqlDB.SetConnMaxLifetime(cfg.DB.ConnMaxLifetime)

	// Enable UUID extension
	err = db.Exec("CREATE EXTENSION IF NOT EXISTS \"uuid-ossp\"").Error
	if err != nil {
		return nil, fmt.Errorf("failed to create uuid extension: %w", err)
	}

	// Create custom types
	err = db.Exec(`
		DO $$
		BEGIN
			IF NOT EXISTS (SELECT 1 FROM pg_type WHERE typname = 'user_role') THEN
				CREATE TYPE user_role AS ENUM ('admin', 'user');
			END IF;
			IF NOT EXISTS (SELECT 1 FROM pg_type WHERE typname = 'track_type') THEN
				CREATE TYPE track_type AS ENUM ('road_course', 'oval', 'street', 'rally', 'drift');
			END IF;
			IF NOT EXISTS (SELECT 1 FROM pg_type WHERE typname = 'surface_type') THEN
				CREATE TYPE surface_type AS ENUM ('asphalt', 'concrete', 'dirt', 'gravel');
			END IF;
			IF NOT EXISTS (SELECT 1 FROM pg_type WHERE typname = 'direction') THEN
				CREATE TYPE direction AS ENUM ('clockwise', 'counter_clockwise');
			END IF;
		END
		$$;
	`).Error
	if err != nil {
		return nil, fmt.Errorf("failed to create custom types: %w", err)
	}

	// Auto migrate models
	err = db.AutoMigrate(
		&models.User{},
		&models.Profile{},
		&models.Car{},
		&models.Track{},
		&models.Outline{},
	)
	if err != nil {
		return nil, fmt.Errorf("failed to migrate database: %w", err)
	}

	// Enable GIN index for JSONB columns
	if err := enableGinIndexes(db); err != nil {
		return nil, fmt.Errorf("failed to create GIN indexes: %w", err)
	}

	repo := &postgresRepository{
		db:     db,
		logger: log,
	}

	// Auto-migrate the schema
	err = db.AutoMigrate(
		&models.Car{},
		&models.Track{},
	)
	if err != nil {
		return nil, fmt.Errorf("failed to auto-migrate database: %w", err)
	}

	return repo, nil
}

// enableGinIndexes creates GIN indexes for JSONB columns
func enableGinIndexes(db *gorm.DB) error {
	// Add GIN indexes for JSONB columns
	err := db.Exec(`
		-- Create indexes for better JSONB query performance
		CREATE INDEX IF NOT EXISTS idx_tracks_geojson ON tracks USING GIN (geojson jsonb_path_ops);
	`).Error

	return err
}

// Close closes the database connection
func (r *postgresRepository) Close() error {
	sqlDB, err := r.db.DB()
	if err != nil {
		return fmt.Errorf("failed to get database instance: %w", err)
	}
	return sqlDB.Close()
}

// withTimeout adds a timeout to the context
func (r *postgresRepository) withTimeout(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, 5*time.Second)
}

// handleError handles database errors
func (r *postgresRepository) handleError(err error, operation string) error {
	if err == nil {
		return nil
	}

	switch {
	case err == gorm.ErrRecordNotFound:
		return repository.ErrNotFound
	case strings.Contains(err.Error(), "duplicate key value violates unique constraint"):
		return repository.ErrDuplicate
	case strings.Contains(err.Error(), "violates foreign key constraint"):
		return repository.ErrForeignKeyViolation
	default:
		r.logger.Errorf("Database %s error: %v", operation, err)
		return repository.ErrDatabase
	}
}

// parseUUID parses a string UUID and returns an error if it's invalid
func parseUUID(id string) (uuid.UUID, error) {
	parsed, err := uuid.Parse(id)
	if err != nil {
		return uuid.Nil, repository.ErrInvalidUUID
	}
	return parsed, nil
}
