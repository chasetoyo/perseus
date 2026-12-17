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

.PHONY: check-version set-version all build clean test test-db run swagger migrate-up migrate-down docker-build docker-up docker-down docker-logs deps help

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
	$(SWAG) init -d cmd/api/,internal/handler,internal/model -g main.go -o docs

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

# Run the application (build first)
run: build
	@echo "Starting $(BINARY_NAME)..."
	$(BINARY_DIR)/$(BINARY_NAME)$(EXT)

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

docker-up: docker-build
	@echo "Starting containers..."
	docker compose up -d

docker-down:
	@echo "Stopping containers..."
	docker compose down

docker-logs:
	docker compose logs -f

firebase-emulators:
	cd firebase && firebase emulators:start --import=./seed-data --export-on-exit

# Go module maintenance
deps:
	$(GOMOD) tidy

# Help
help:
	@echo "Available commands:"
	@echo "  build         : Build the application"
	@echo "  run           : Build and run the application"
	@echo "  test          : Run tests with coverage"
	@echo "  clean         : Clean build artifacts"
	@echo "  swagger       : Regenerate Swagger docs"
	@echo "  migrate-up    : Run database migrations"
	@echo "  migrate-down  : Rollback database migrations"
	@echo "  docker-build  : Build Docker images"
	@echo "  docker-up     : Start all services"
	@echo "  docker-down   : Stop all services"
	@echo "  docker-logs   : View container logs"
	@echo "  check-version : Verify VERSION, swagger and docs agree"
	@echo "  set-version   : Set the version everywhere (make set-version V=1.2.3)"
	@echo "  deps          : Tidy Go modules"
	@echo "  help          : Show this help message"
