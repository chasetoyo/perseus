# Makefile for Perseus Application

# Environment and Configuration
ENV_FILE ?= .env
include $(ENV_FILE)
export

# Go parameters
GOCMD = go
GOBUILD = $(GOCMD) build
GOCLEAN = $(GOCMD) clean
GOTEST = $(GOCMD) test
GOMOD = $(GOCMD) mod
BINARY_NAME = perseus
BINARY_DIR = bin

# Database configuration
DB_DSN = postgres://${DB_USER}:${DB_PASSWORD}@${DB_HOST}:${DB_PORT}/${DB_NAME}?sslmode=disable
MIGRATE_CMD = docker compose run --rm dbmate

# Build flags
LDFLAGS = -X main.version=$(shell git describe --tags --always --dirty)
BUILD_FLAGS = -ldflags="$(LDFLAGS)" -v

.PHONY: all build clean test run docker-build docker-run docker-stop migrate-up migrate-down import-data deps

# Swagger
swagger:
	@echo "Generating Swagger documentation..."
	swag init

# Clean build files
clean:
	@echo "Cleaning..."
	$(GOCLEAN)
	@if exist $(BINARY_DIR) (rd /s /q $(BINARY_DIR))

# Build the application
build: clean swagger
	@echo "Building $(BINARY_NAME)..."
	@mkdir $(BINARY_DIR)
	$(GOBUILD) $(BUILD_FLAGS) -o $(BINARY_DIR)/$(BINARY_NAME)

# Run the application
run:
	@echo "Starting $(BINARY_NAME)..."
	@$(BINARY_DIR)/$(BINARY_NAME)

# Run tests
test:
	@echo "Running tests..."
	$(GOTEST) -v -coverprofile=coverage.out ./...

# Database migrations
migrate-up:
	@echo "Running database migrations..."
	@$(MIGRATE_CMD) up

migrate-down:
	@echo "Rolling back database migrations..."
	@$(MIGRATE_CMD) down

# Docker commands
docker-build:
	@echo "Building Docker image..."
	docker-compose build

docker-up: docker-build
	@echo "Starting containers..."
	docker-compose up -d

docker-down:
	@echo "Stopping containers..."
	docker-compose down

docker-logs:
	docker-compose logs -f

# Import track data
import-data:
	@echo "Importing track data..."
	$(GOCMD) run db/import_track_data.go

# Help
help:
	@echo "\nAvailable commands:"
	@echo "  build         : Build the application"
	@echo "  run           : Build and run the application"
	@echo "  test          : Run tests with coverage"
	@echo "  clean         : Clean build artifacts"
	@echo "  migrate-up    : Run database migrations"
	@echo "  migrate-down  : Rollback database migrations"
	@echo "  docker-build  : Build Docker images"
	@echo "  docker-up     : Start all services"
	@echo "  docker-down   : Stop all services"
	@echo "  docker-logs   : View container logs"
	@echo "  import-data   : Import track data"
	@echo "  help          : Show this help message"