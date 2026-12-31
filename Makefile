# Makefile for Perseus Application

# Environment and Configuration
ENV_FILE ?= .env
include $(ENV_FILE)
export

# OS Detection
ifeq ($(OS),Windows_NT)
    RM    = if exist "$(BINARY_DIR)" (rd /s /q "$(BINARY_DIR)")
    MKDIR = if not exist "$(BINARY_DIR)" (mkdir "$(BINARY_DIR)")
    EXT   = .exe
else
    RM    = rm -rf $(BINARY_DIR)
    MKDIR = mkdir -p $(BINARY_DIR)
    EXT   =
endif

# Tool paths (resolved via go env so PATH configuration isn't required)
GOPATH_BIN = $(shell go env GOPATH)/bin
SWAG       = $(GOPATH_BIN)/swag$(EXT)

# Go parameters
GOCMD   = go
GOBUILD = $(GOCMD) build
GOCLEAN = $(GOCMD) clean
GOTEST  = $(GOCMD) test
GOMOD   = $(GOCMD) mod

BINARY_NAME = perseus
BINARY_DIR  = bin

# Database configuration
DB_DSN      = postgres://${DB_USER}:${DB_PASSWORD}@${DB_HOST}:${DB_PORT}/${DB_NAME}?sslmode=disable
MIGRATE_CMD = docker compose run --rm dbmate

# Build flags
# The version comes from the VERSION file, embedded by version.go (no ldflags needed).
BUILD_FLAGS = -v

.PHONY: check-version set-version all build clean test test-db run deps-up swagger migrate-up migrate-down jobs-worker jobs-worker-stop pgadmin pgadmin-stop docker-build docker-up docker-down docker-restart docker-reload docker-logs deps help

# Version: VERSION is the single source of truth.
check-version:
	@./scripts/check-version.sh

# Usage: make set-version V=1.2.3
set-version:
	@./scripts/set-version.sh "$(V)"

# Swagger
swagger:
	@echo "Generating Swagger documentation..."
# 	$(SWAG) init -g cmd/api/main.go -o docs
	$(SWAG) init -d cmd/api/,internal/handler,internal/model,internal/health -g main.go -o docs

# Clean build files
clean:
	@echo "Cleaning..."
	$(GOCLEAN)
	$(RM)

# Build the application
build: clean swagger
	@echo "Building $(BINARY_NAME)..."
	$(MKDIR)
	$(GOBUILD) $(BUILD_FLAGS) -o $(BINARY_DIR)/$(BINARY_NAME)$(EXT) ./cmd/api

# Local analysis-job settings. The API and the jobs-worker container must share
# the token; this default makes `make run` work with no .env entry (a value in
# .env wins). It is refused when APP_ENV=production, so it cannot reach prod.
JOBS_LOCAL_TOKEN ?= perseus-local-dev
JOBS_DISPATCHER  ?= http
JOBS_URL         ?= http://localhost:$(or $(PORT),8080)/internal/jobs/run
export JOBS_LOCAL_TOKEN JOBS_DISPATCHER JOBS_URL

# Everything the API needs that isn't the API: Postgres and Redis (waits until
# healthy), pending migrations, and the jobs-worker that scores pending
# sessions. All idempotent.
deps-up:
	@echo "Starting Postgres, Redis and the jobs worker..."
	docker compose up -d --wait db redis
	$(MIGRATE_CMD) up
	docker compose up -d jobs-worker

# Run the whole local stack: dependencies, then the API in the foreground.
# Ctrl-C stops the API and the jobs worker; Postgres and Redis keep running
# (`make docker-down` stops them).
run: build deps-up
	@echo "Starting $(BINARY_NAME)..."
	@trap 'docker compose stop jobs-worker >/dev/null 2>&1' EXIT; $(BINARY_DIR)/$(BINARY_NAME)$(EXT)

# Run tests
test:
	@echo "Running tests..."
	$(GOCLEAN) -testcache
	$(GOTEST) -v -coverpkg=./... -coverprofile=integration_coverage.out ./...

# Database migrations
migrate-up:
	@echo "Running database migrations..."
	$(MIGRATE_CMD) up

migrate-down:
	@echo "Rolling back database migrations..."
	$(MIGRATE_CMD) down

# Database-backed tests (repository, jobs). They claim from one shared job
# table, and Claim takes any user's job, so two packages running at once take
# each other's work: run them one package at a time. Point TEST_DATABASE_URL at
# a migrated database, for example:
#   TEST_DATABASE_URL='postgres://postgres:postgres@127.0.0.1:5432/perseus_test?sslmode=disable' make test-db
test-db:
	@test -n "$$TEST_DATABASE_URL" || (echo "TEST_DATABASE_URL is not set" && exit 1)
	$(GOTEST) -p 1 -count=1 ./internal/repository/ ./internal/service/

# Docker commands
docker-build:
	@echo "Building Docker image..."
	docker compose build

# deps-up applies pending migrations before the API starts.
docker-up: docker-build deps-up
	@echo "Starting containers..."
	docker compose up -d

# The profile is named so a running pgAdmin is removed too.
docker-down:
	@echo "Stopping containers..."
	docker compose --profile tools down

# Rebuild and recreate every container. Data stays in the postgres_data volume.
docker-restart: docker-down
	$(MAKE) docker-up

# The everyday restart after a code change: rebuild the API, apply pending
# migrations, then restart only the API container. A failed build or migration
# leaves the old one running.
docker-reload:
	@echo "Reloading the API..."
	docker compose build app
	$(MIGRATE_CMD) up
	docker compose up -d --force-recreate app

docker-logs:
	docker compose logs -f

# Local stand-in for Cloud Scheduler: polls POST /internal/jobs/run so pending
# sessions get scored. Needs JOBS_LOCAL_TOKEN in .env (same value for the API).
jobs-worker:
	docker compose up -d jobs-worker
	docker compose logs -f jobs-worker

jobs-worker-stop:
	docker compose stop jobs-worker

# Database browser at http://localhost:5050. Nothing else starts it.
pgadmin:
	docker compose up -d pgadmin

pgadmin-stop:
	docker compose --profile tools stop pgadmin

firebase-emulators:
	cd firebase && firebase emulators:start --import=./seed-data --export-on-exit

# Go module maintenance
deps:
	$(GOMOD) tidy

# Help
help:
	@echo "Available commands:"
	@echo "  build         : Build the application"
	@echo "  run           : Start Postgres, Redis, migrations, the jobs worker and the API"
	@echo "  deps-up       : Start everything except the API"
	@echo "  test          : Run tests with coverage"
	@echo "  clean         : Clean build artifacts"
	@echo "  swagger       : Regenerate Swagger docs"
	@echo "  migrate-up    : Run database migrations"
	@echo "  migrate-down  : Rollback database migrations"
	@echo "  docker-build  : Build Docker images"
	@echo "  docker-up     : Build, migrate and start all services except pgAdmin"
	@echo "  docker-down   : Stop all services (keeps data)"
	@echo "  docker-restart: Rebuild and restart all services (keeps data)"
	@echo "  docker-reload : Rebuild the API, migrate and restart only the API"
	@echo "  docker-logs   : View container logs"
	@echo "  pgadmin       : Start pgAdmin on http://localhost:5050"
	@echo "  pgadmin-stop  : Stop pgAdmin"
	@echo "  check-version : Verify VERSION, swagger and docs agree"
	@echo "  set-version   : Set the version everywhere (make set-version V=1.2.3)"
	@echo "  deps          : Tidy Go modules"
	@echo "  help          : Show this help message"
