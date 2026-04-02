# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## What This Is

**Perseus** is the Go REST API backend for **RaceLine**, a mobile racing lap timer app for track-day drivers. It handles user auth, car/track management, and will serve telemetry, lap timing, session analysis, and live location sharing.

The Flutter mobile app is a separate project; this repo is backend-only.

## Commands

```bash
make build          # Compile binary to bin/perseus
make run            # Build and run the server (port 8080 by default)
make test           # go test -v ./...
make test-cover     # (run manually) go test -cover ./...
make deps           # go mod tidy
make swagger        # Regenerate Swagger docs (requires swag CLI)
make install-deps   # Install swag and migrate CLIs
make migrate-up     # Apply pending DB migrations
make migrate-down   # Roll back latest migration
make docker-run     # Start full stack (app + PostgreSQL + Keycloak + pgAdmin)
make docker-stop    # Stop all containers
```

Run a single test: `go test -v -run TestFunctionName ./internal/service/`

Requires a `.env` file at the project root with `DB_*`, `JWT_*`, `FIREBASE_*`, and `PORT` variables.

## Architecture

Clean Architecture with three main layers, all wired together in `cmd/api/main.go`:

```
cmd/api/main.go             → Entry point: loads config, injects deps, starts Gin router
internal/config/            → Env-based config struct
internal/models/            → GORM domain models (User, Track, Outline, Car, Profile)
internal/repository/        → Repository interfaces + postgres/ implementations (GORM)
internal/service/           → Business logic; depends only on repository interfaces
internal/api/handlers/      → Gin handlers; depend only on service interfaces
internal/api/middleware/    → JWT auth, CORS, request ID, role-based authorization
internal/api/routes.go      → Wires middleware + handlers to Gin engine
pkg/auth/                   → JWT generate/parse utilities
pkg/logger/                 → Logrus wrapper with context support
tracks/                     → Static JSON data for seeding track catalog (~33 MB)
```

All layers communicate through interfaces. `service/service.go` defines `Services` (the interface) and `service.go` holds the implementation. `repository/repository.go` defines `Repositories`. Handlers accept a `Services` interface; services accept a `Repositories` interface.

## Key Design Decisions

- **Auth**: JWT-based. Firebase Auth is the intended final identity provider (replacing Keycloak); middleware lives in `internal/api/middleware/`.
- **ORM**: GORM with PostgreSQL. Repository layer isolates all DB access — services never touch GORM directly.
- **Enums**: Track type, surface type, direction, and user roles are typed string enums in `internal/models/`.
- **Swagger**: Annotations live in handler files; regenerate with `make swagger`. Served at `/swagger/*`.
- **Track data**: `tracks/tracks.json` and `tracks/outlines.json` are the canonical source for seeding — do not auto-load these at startup without pagination/batching (they are large).

## Error Handling Convention

Wrap errors with context: `fmt.Errorf("service.CreateCar: %w", err)`. Handlers translate service errors into HTTP responses; services must not import `net/http`.
