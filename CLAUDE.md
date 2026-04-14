# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## What This Is

**Perseus** is the Go REST API backend for **RaceLine**, a mobile racing lap timer app for track-day drivers. It handles user auth, car/track management, and will serve telemetry, lap timing, session analysis, and live location sharing.

The Flutter mobile app is a separate project; this repo is backend-only.

## Commands

```bash
make build          # Compile binary to bin/perseus
make run            # Build and run the server (port 8080)
make test           # go test -v ./...
make deps           # go mod tidy
make swagger        # Regenerate Swagger docs (requires swag CLI)
make migrate-up     # Apply pending DB migrations via dbmate (requires Docker)
make migrate-down   # Roll back latest migration
make docker-up      # Start full stack (app + PostgreSQL + pgAdmin)
make docker-down    # Stop all containers
```

Run a single test: `go test -v -run TestFunctionName ./test/`

Run all integration tests: `go test -v ./test/` (requires DB + Firebase; loads `.env` automatically)

Requires a `.env` file at the project root with `DATABASE_URL`, `FIREBASE_SERVICE_ACCOUNT`, `FIREBASE_API_KEY`, and `PORT` variables.

## Architecture

Clean Architecture wired in `cmd/api/main.go`:

```
cmd/api/main.go           → Entry point: config, Firebase client, DB, router
internal/config/          → Env-based Config struct (DATABASE_URL, FIREBASE_SERVICE_ACCOUNT)
internal/db/              → sqlx/pgx DB factory; migrations in internal/db/migrations/ (dbmate format)
internal/model/model.go   → Domain types: User, Track, TrackConfig, TrackBounds, TrackCenter, etc.
internal/repository/      → Interface + sqlx implementations (user_repository, track_repository)
internal/service/         → Business logic + input validation; wraps errors with fmt.Errorf("%w", model.ErrXxx)
internal/handler/         → Gin HTTP handlers; use errors.Is() for domain error translation
internal/middleware/      → Firebase ID token verification, request logging with request IDs
test/                     → Integration tests (package main_test); use real Firebase + real DB
```

All layers communicate through interfaces. Handlers depend on service interfaces; services depend on repository interfaces. No layer imports the one above it. Import paths follow `perseus/internal/<package>`.

## Key Design Decisions

- **Auth**: Firebase Admin SDK verifies ID tokens in `internal/middleware/auth.go`. No custom JWT issuance. Firebase UID is stored in request context via `middleware.FirebaseUIDFromContext()`.
- **Request IDs**: Logger middleware generates a UUID request ID per request, sets `X-Request-ID` response header, and includes it in all log fields. Propagated via context.
- **DB driver**: pgx v5 via stdlib + sqlx. Use `errors.As(err, &pgconn.PgError{})` to detect PostgreSQL error codes — NOT `*pq.Error` (pgx doesn't return that type).
- **Track bounds/center**: Stored as four separate `FLOAT8` columns (`bounds_north/east/south/west`) and two center columns (`center_lat/lng`) for efficient viewport range queries. The `Track.PopulateComputed()` method builds the response-level `Bounds` and `Center` structs after scanning.
- **Track geo data**: Line data (`start_line`, `finish_line`, `split_lines`, `corners`, `sample_driving_line`) stored as JSONB. Format: flat `[lat1,lng1,lat2,lng2]` for lines, `[[lat,lng],...]` for point arrays.
- **Seed data**: 295 US tracks + 701 configs seeded via migration `20260402000002_seed_tracks.sql` with stable UUIDs. Idempotent (`ON CONFLICT DO NOTHING`).
- **Enums**: `track_type` is a PostgreSQL enum (`'car'`, `'kart'`, `'rc'`). Serialized via `TrackTypeList` with `pq.StringArray` (compatible with pgx enum arrays).
- **Swagger**: Annotations in handler files; regenerate with `make swagger`. Served at `/swagger/*`.

## Error Handling Convention

Services wrap errors: `fmt.Errorf("context: %w", model.ErrBadRequest)`. Handlers must use `errors.Is(err, model.ErrXxx)` — NOT `err == model.ErrXxx` — because wrapped errors won't match with direct equality. The shared `respondTrackError` helper in `internal/handler/track_handler.go` is the canonical pattern.

## Migrations

dbmate format in `internal/db/migrations/`. Run `make migrate-up`. The `internal/db/schema.sql` is auto-updated by dbmate after each migration run — do not edit it manually.

Migration naming: `YYYYMMDDHHMMSS_description.sql`. Every file must have `-- migrate:up` and `-- migrate:down` headers.
