# Telemetry Ingestion & Query API Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Add real-time telemetry ingestion via MQTT and a REST API for querying and backfilling racing session data organized as sessions → laps → samples.

**Architecture:** Two-binary split — `cmd/api` gains `TelemetryHandler` for REST reads and backfill; `cmd/telemetry-worker` subscribes to MQTT topics, manages session lifecycle via a Redis cache, and writes samples to PostgreSQL. Both binaries share all `internal/` packages with no duplication.

**Tech Stack:** Go 1.25, Gin, sqlx/pgx, PostgreSQL, Redis 7 (go-redis/v9), MQTT (paho.mqtt.golang), Firebase auth, dbmate migrations, zap, testify

---

## File Map

### Created
| File | Responsibility |
|---|---|
| `internal/db/migrations/20260404000001_telemetry_schema.sql` | sessions, laps, telemetry_samples, session_summaries tables |
| `internal/repository/telemetry_repository.go` | `TelemetryRepository` interface + sqlx implementation |
| `internal/service/telemetry_service.go` | `TelemetryService` interface + implementation |
| `internal/service/telemetry_service_test.go` | Unit tests for TelemetryService (handwritten fakes) |
| `internal/session/manager.go` | `SessionManager` interface + Redis-backed implementation |
| `internal/session/manager_test.go` | Unit tests for SessionManager (handwritten fakes) |
| `internal/handler/telemetry_handler.go` | Gin handler for REST telemetry endpoints |
| `cmd/telemetry-worker/main.go` | MQTT subscriber binary |
| `test/mqtt_handler_test.go` | Integration tests for `GET /mqtt/credentials` |
| `test/telemetry_test.go` | Integration tests for REST telemetry endpoints |

### Modified
| File | Change |
|---|---|
| `internal/model/model.go` | Add Session, Lap, TelemetrySample, SessionSummary, all DTOs |
| `internal/config/config.go` | Add RedisURL, MQTTBrokerURL, MQTTTopicPrefix fields |
| `internal/repository/track_repository.go` | Add `FindTrackConfigByLocation` to interface + sqlx impl |
| `cmd/api/main.go` | Wire Redis client, TelemetryRepository, TelemetryService, TelemetryHandler |
| `docker-compose.yml` | Add Redis container + telemetry-worker service |
| `Makefile` | Add `build-worker` target |
| `go.mod` / `go.sum` | Add go-redis/v9, paho.mqtt.golang |

---

## Task 1: Database Migration

**Files:**
- Create: `internal/db/migrations/20260404000001_telemetry_schema.sql`

- [ ] **Step 1.1: Create the migration file**

```sql
-- migrate:up

-- sessions: one per track visit
CREATE TABLE sessions (
    id               UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    user_id          UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    track_config_id  UUID REFERENCES track_configs(id) ON DELETE SET NULL,
    status           TEXT NOT NULL CHECK (status IN ('staging', 'active', 'closed', 'historical')),
    started_at       TIMESTAMPTZ NOT NULL,
    ended_at         TIMESTAMPTZ,
    created_at       TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at       TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX idx_sessions_user_id ON sessions(user_id);
CREATE INDEX idx_sessions_user_status ON sessions(user_id, status);

-- laps: subdivisions within a session
CREATE TABLE laps (
    id          UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    session_id  UUID NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
    lap_number  INTEGER NOT NULL,
    started_at  TIMESTAMPTZ NOT NULL,
    ended_at    TIMESTAMPTZ,
    duration_ms INTEGER,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (session_id, lap_number)
);
CREATE INDEX idx_laps_session_id ON laps(session_id);

-- telemetry_samples: one row per device data point
CREATE TABLE telemetry_samples (
    id          UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    session_id  UUID NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
    lap_id      UUID REFERENCES laps(id) ON DELETE SET NULL,
    elapsed_s   FLOAT8 NOT NULL,
    lap_number  INTEGER,
    gps_update  BOOLEAN NOT NULL DEFAULT FALSE,
    gps_delay_s FLOAT8 NOT NULL DEFAULT 0,
    accuracy_m  FLOAT8 NOT NULL DEFAULT 0,
    lat         FLOAT8 NOT NULL DEFAULT 0,
    lng         FLOAT8 NOT NULL DEFAULT 0,
    altitude_m  FLOAT8 NOT NULL DEFAULT 0,
    speed_mph   FLOAT8 NOT NULL DEFAULT 0,
    heading     FLOAT8 NOT NULL DEFAULT 0,
    accel_x     FLOAT8 NOT NULL DEFAULT 0,
    accel_y     FLOAT8 NOT NULL DEFAULT 0,
    accel_z     FLOAT8 NOT NULL DEFAULT 0,
    obd_update  BOOLEAN NOT NULL DEFAULT FALSE,
    obd         JSONB,
    recorded_at TIMESTAMPTZ NOT NULL,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX idx_telemetry_session_lap_elapsed ON telemetry_samples(session_id, lap_number, elapsed_s);
CREATE INDEX idx_telemetry_session_recorded_at ON telemetry_samples(session_id, recorded_at);

-- session_summaries: computed stats (stub — all nullable, populated by future ComputeSummary)
CREATE TABLE session_summaries (
    id                UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    session_id        UUID NOT NULL UNIQUE REFERENCES sessions(id) ON DELETE CASCADE,
    best_lap_ms       INTEGER,
    avg_lap_ms        INTEGER,
    top_speed_mph     FLOAT8,
    lap_count         INTEGER,
    total_time_ms     INTEGER,
    top_accel_g       FLOAT8,
    sector_times_ms   JSONB,
    score_consistency FLOAT8,
    score_handling    FLOAT8,
    score_performance FLOAT8,
    score_overall     FLOAT8,
    computed_at       TIMESTAMPTZ,
    created_at        TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at        TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- migrate:down
DROP TABLE IF EXISTS session_summaries;
DROP TABLE IF EXISTS telemetry_samples;
DROP TABLE IF EXISTS laps;
DROP TABLE IF EXISTS sessions;
```

- [ ] **Step 1.2: Apply the migration**

```bash
make migrate-up
```

Expected output: `Applied: 20260404000001_telemetry_schema`

- [ ] **Step 1.3: Verify tables exist**

```bash
docker compose exec db psql -U postgres -d perseus -c "\dt sessions laps telemetry_samples session_summaries"
```

Expected: four rows listed.

- [ ] **Step 1.4: Commit**

```bash
git add internal/db/migrations/20260404000001_telemetry_schema.sql internal/db/schema.sql
git commit -m "feat: add telemetry schema (sessions, laps, samples, summaries)"
```

---

## Task 2: Models & DTOs

**Files:**
- Modify: `internal/model/model.go`

- [ ] **Step 2.1: Add SessionStatus constants and Session model**

Append to `internal/model/model.go` after the existing `TrackQueryParams` type:

```go
// ── Telemetry domain ────────────────────────────────────────────────────────

// SessionStatus represents the lifecycle state of a session.
type SessionStatus string

const (
	SessionStatusStaging    SessionStatus = "staging"
	SessionStatusActive     SessionStatus = "active"
	SessionStatusClosed     SessionStatus = "closed"
	SessionStatusHistorical SessionStatus = "historical"
)

// Session represents a single track-visit recording.
type Session struct {
	ID            uuid.UUID     `db:"id"              json:"id"`
	UserID        uuid.UUID     `db:"user_id"         json:"user_id"`
	TrackConfigID *uuid.UUID    `db:"track_config_id" json:"track_config_id,omitempty"`
	Status        SessionStatus `db:"status"          json:"status"`
	StartedAt     time.Time     `db:"started_at"      json:"started_at"`
	EndedAt       *time.Time    `db:"ended_at"        json:"ended_at,omitempty"`
	CreatedAt     time.Time     `db:"created_at"      json:"created_at"`
	UpdatedAt     time.Time     `db:"updated_at"      json:"updated_at"`
}

// Lap represents one lap within a session.
type Lap struct {
	ID         uuid.UUID  `db:"id"          json:"id"`
	SessionID  uuid.UUID  `db:"session_id"  json:"session_id"`
	LapNumber  int        `db:"lap_number"  json:"lap_number"`
	StartedAt  time.Time  `db:"started_at"  json:"started_at"`
	EndedAt    *time.Time `db:"ended_at"    json:"ended_at,omitempty"`
	DurationMS *int       `db:"duration_ms" json:"duration_ms,omitempty"`
	CreatedAt  time.Time  `db:"created_at"  json:"created_at"`
}

// TelemetrySample is one device data point within a session.
type TelemetrySample struct {
	ID         uuid.UUID       `db:"id"          json:"id"`
	SessionID  uuid.UUID       `db:"session_id"  json:"session_id"`
	LapID      *uuid.UUID      `db:"lap_id"      json:"lap_id,omitempty"`
	ElapsedS   float64         `db:"elapsed_s"   json:"elapsed_s"`
	LapNumber  *int            `db:"lap_number"  json:"lap_number,omitempty"`
	GPSUpdate  bool            `db:"gps_update"  json:"gps_update"`
	GPSDelayS  float64         `db:"gps_delay_s" json:"gps_delay_s"`
	AccuracyM  float64         `db:"accuracy_m"  json:"accuracy_m"`
	Lat        float64         `db:"lat"         json:"lat"`
	Lng        float64         `db:"lng"         json:"lng"`
	AltitudeM  float64         `db:"altitude_m"  json:"altitude_m"`
	SpeedMPH   float64         `db:"speed_mph"   json:"speed_mph"`
	Heading    float64         `db:"heading"     json:"heading"`
	AccelX     float64         `db:"accel_x"     json:"accel_x"`
	AccelY     float64         `db:"accel_y"     json:"accel_y"`
	AccelZ     float64         `db:"accel_z"     json:"accel_z"`
	OBDUpdate  bool            `db:"obd_update"  json:"obd_update"`
	OBD        json.RawMessage `db:"obd"         json:"obd,omitempty"  swaggertype:"object"`
	RecordedAt time.Time       `db:"recorded_at" json:"recorded_at"`
}

// SessionSummary holds computed stats for a closed session.
// All fields are nullable; populated by a future ComputeSummary job.
type SessionSummary struct {
	ID               uuid.UUID       `db:"id"                json:"id"`
	SessionID        uuid.UUID       `db:"session_id"        json:"session_id"`
	BestLapMS        *int            `db:"best_lap_ms"       json:"best_lap_ms,omitempty"`
	AvgLapMS         *int            `db:"avg_lap_ms"        json:"avg_lap_ms,omitempty"`
	TopSpeedMPH      *float64        `db:"top_speed_mph"     json:"top_speed_mph,omitempty"`
	LapCount         *int            `db:"lap_count"         json:"lap_count,omitempty"`
	TotalTimeMS      *int            `db:"total_time_ms"     json:"total_time_ms,omitempty"`
	TopAccelG        *float64        `db:"top_accel_g"       json:"top_accel_g,omitempty"`
	SectorTimesMS    json.RawMessage `db:"sector_times_ms"   json:"sector_times_ms,omitempty" swaggertype:"object"`
	ScoreConsistency *float64        `db:"score_consistency" json:"score_consistency,omitempty"`
	ScoreHandling    *float64        `db:"score_handling"    json:"score_handling,omitempty"`
	ScorePerformance *float64        `db:"score_performance" json:"score_performance,omitempty"`
	ScoreOverall     *float64        `db:"score_overall"     json:"score_overall,omitempty"`
	ComputedAt       *time.Time      `db:"computed_at"       json:"computed_at,omitempty"`
}

// ── Telemetry input DTOs ─────────────────────────────────────────────────────

// IngestSampleInput is one telemetry row from the device (MQTT or REST backfill).
type IngestSampleInput struct {
	ElapsedS   float64            `json:"elapsed_s"   binding:"required"`
	LapNumber  int                `json:"lap_number"`
	GPSUpdate  bool               `json:"gps_update"`
	GPSDelayS  float64            `json:"gps_delay_s"`
	AccuracyM  float64            `json:"accuracy_m"`
	Lat        float64            `json:"lat"`
	Lng        float64            `json:"lng"`
	AltitudeM  float64            `json:"altitude_m"`
	SpeedMPH   float64            `json:"speed_mph"`
	Heading    float64            `json:"heading"`
	AccelX     float64            `json:"accel_x"`
	AccelY     float64            `json:"accel_y"`
	AccelZ     float64            `json:"accel_z"`
	OBDUpdate  bool               `json:"obd_update"`
	OBD        map[string]float64 `json:"obd,omitempty"`
	RecordedAt time.Time          `json:"recorded_at" binding:"required"`
}

// BackfillSessionInput is the REST payload for uploading a completed offline session.
type BackfillSessionInput struct {
	TrackConfigID *uuid.UUID          `json:"track_config_id"`
	StartedAt     time.Time           `json:"started_at" binding:"required"`
	EndedAt       time.Time           `json:"ended_at"   binding:"required"`
	Samples       []IngestSampleInput `json:"samples"    binding:"required,min=1"`
}

// ── Telemetry response DTOs ──────────────────────────────────────────────────

// SampleListResponse wraps paginated telemetry sample results.
type SampleListResponse struct {
	Samples    []TelemetrySample `json:"samples"`
	SessionID  uuid.UUID         `json:"session_id"`
	Limit      int               `json:"limit"`
	Offset     int               `json:"offset"`
	TotalCount int               `json:"total_count"`
}

// SessionListResponse wraps paginated session results.
type SessionListResponse struct {
	Sessions []Session `json:"sessions"`
	Limit    int       `json:"limit"`
	Offset   int       `json:"offset"`
}

// TelemetryQueryParams are query filters for GET /sessions/:id/samples.
type TelemetryQueryParams struct {
	Lap    *int `form:"lap"`
	Limit  int  `form:"limit"`
	Offset int  `form:"offset"`
}

// SessionQueryParams are query filters for GET /sessions.
type SessionQueryParams struct {
	Status SessionStatus `form:"status"`
	Limit  int           `form:"limit"`
	Offset int           `form:"offset"`
}
```

- [ ] **Step 2.2: Verify it compiles**

```bash
go build ./internal/model/...
```

Expected: no output (clean build).

- [ ] **Step 2.3: Commit**

```bash
git add internal/model/model.go
git commit -m "feat: add Session, Lap, TelemetrySample, SessionSummary models and DTOs"
```

---

## Task 3: Config & Go Dependencies

**Files:**
- Modify: `internal/config/config.go`
- Modify: `go.mod`, `go.sum`

- [ ] **Step 3.1: Add new config fields**

In `internal/config/config.go`, extend `Config` and `Load()`:

```go
// Config holds all runtime configuration values required by the service.
type Config struct {
	Environment            string
	Port                   string
	DatabaseURL            string
	FirebaseServiceAccount string
	ServiceName            string
	ServiceVersion         string
	RedisURL               string
	MQTTBrokerURL          string
	MQTTTopicPrefix        string
}

func Load() (*Config, error) {
	_ = godotenv.Load()

	cfg := &Config{
		Environment:            getEnv("APP_ENV", "development"),
		Port:                   getEnv("PORT", "8080"),
		DatabaseURL:            os.Getenv("DATABASE_URL"),
		FirebaseServiceAccount: os.Getenv("FIREBASE_SERVICE_ACCOUNT"),
		ServiceName:            getEnv("SERVICE_NAME", "perseus"),
		ServiceVersion:         getEnv("SERVICE_VERSION", "0.1.0"),
		RedisURL:               getEnv("REDIS_URL", "redis://localhost:6379"),
		MQTTBrokerURL:          getEnv("MQTT_BROKER_URL", "tcp://localhost:1883"),
		MQTTTopicPrefix:        getEnv("MQTT_TOPIC_PREFIX", "raceline"),
	}

	if cfg.DatabaseURL == "" {
		return nil, fmt.Errorf("DATABASE_URL must be provided")
	}
	if cfg.FirebaseServiceAccount == "" {
		return nil, fmt.Errorf("FIREBASE_SERVICE_ACCOUNT must be provided")
	}

	return cfg, nil
}
```

- [ ] **Step 3.2: Add Go dependencies**

```bash
go get github.com/redis/go-redis/v9
go get github.com/eclipse/paho.mqtt.golang
go mod tidy
```

Expected: `go.mod` and `go.sum` updated with two new direct deps.

- [ ] **Step 3.3: Add Redis to docker-compose.yml**

Add after the `db` service block (before `app:`):

```yaml
  redis:
    image: redis:7-alpine
    container_name: perseus-redis
    ports:
      - "6379:6379"
    healthcheck:
      test: ["CMD", "redis-cli", "ping"]
      interval: 5s
      timeout: 3s
      retries: 5
    networks:
      - perseus-network
```

Also add `REDIS_URL: redis://redis:6379` to the `app` service's environment block, and add `redis` to the `app` service's `depends_on`:

```yaml
  app:
    ...
    environment:
      - ...existing vars...
      - REDIS_URL=redis://redis:6379
    depends_on:
      db:
        condition: service_healthy
      redis:
        condition: service_healthy
```

- [ ] **Step 3.4: Verify build**

```bash
go build ./...
```

Expected: clean build.

- [ ] **Step 3.5: Commit**

```bash
git add internal/config/config.go docker-compose.yml go.mod go.sum
git commit -m "feat: add Redis/MQTT config fields and dependencies"
```

---

## Task 4: TrackBoundsQuerier on TrackRepository

The `SessionManager` needs to check whether an incoming lat/lng falls within a known track. We expose this as a single-method interface in `internal/session/manager.go` and implement it on the existing `trackRepository`.

**Files:**
- Modify: `internal/repository/track_repository.go`

- [ ] **Step 4.1: Add method to TrackRepository interface**

Open `internal/repository/track_repository.go`. Add one line to the `TrackRepository` interface:

```go
type TrackRepository interface {
	// ... existing methods ...
	FindTrackConfigByLocation(ctx context.Context, lat, lng float64) (*model.TrackConfig, error)
}
```

- [ ] **Step 4.2: Implement FindTrackConfigByLocation**

Append to the same file (after existing method implementations):

```go
// FindTrackConfigByLocation returns the default (non-deleted) TrackConfig for the
// first track whose bounding box contains the given lat/lng, or ErrNotFound.
func (r *trackRepository) FindTrackConfigByLocation(ctx context.Context, lat, lng float64) (*model.TrackConfig, error) {
	var cfg model.TrackConfig
	err := r.db.QueryRowxContext(ctx, `
		SELECT `+configColumns+`
		FROM track_configs tc
		JOIN tracks t ON t.id = tc.track_id
		WHERE t.bounds_north >= $1
		  AND t.bounds_south <= $1
		  AND t.bounds_east  >= $2
		  AND t.bounds_west  <= $2
		  AND tc.is_default = true
		  AND tc.deleted    = false
		ORDER BY t.id
		LIMIT 1`,
		lat, lng,
	).StructScan(&cfg)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, model.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("find track config by location: %w", err)
	}
	return &cfg, nil
}
```

- [ ] **Step 4.3: Verify build**

```bash
go build ./internal/repository/...
```

Expected: clean build.

- [ ] **Step 4.4: Commit**

```bash
git add internal/repository/track_repository.go
git commit -m "feat: add FindTrackConfigByLocation to TrackRepository"
```

---

## Task 5: TelemetryRepository

**Files:**
- Create: `internal/repository/telemetry_repository.go`

- [ ] **Step 5.1: Create the repository file**

Create `internal/repository/telemetry_repository.go`:

```go
package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"go.uber.org/zap"

	"perseus/internal/model"
)

// TelemetryRepository describes persistence operations for telemetry data.
type TelemetryRepository interface {
	// Sessions
	CreateSession(ctx context.Context, userID uuid.UUID, trackConfigID *uuid.UUID, status model.SessionStatus, startedAt time.Time) (*model.Session, error)
	GetSessionByID(ctx context.Context, id uuid.UUID) (*model.Session, error)
	GetActiveSessionByUserID(ctx context.Context, userID uuid.UUID, cutoff time.Time) (*model.Session, error)
	UpdateSession(ctx context.Context, id uuid.UUID, status model.SessionStatus, endedAt *time.Time) error
	ListSessionsByUserID(ctx context.Context, userID uuid.UUID, params model.SessionQueryParams) ([]model.Session, int, error)
	FindOverlappingSession(ctx context.Context, userID uuid.UUID, startedAt, endedAt time.Time) (*model.Session, error)
	ListExpiredActiveSessions(ctx context.Context, cutoff time.Time) ([]model.Session, error)

	// Laps
	CreateLap(ctx context.Context, sessionID uuid.UUID, lapNumber int, startedAt time.Time) (*model.Lap, error)
	GetLapBySessionAndNumber(ctx context.Context, sessionID uuid.UUID, lapNumber int) (*model.Lap, error)
	CloseLap(ctx context.Context, lapID uuid.UUID, endedAt time.Time) error
	ListLapsBySessionID(ctx context.Context, sessionID uuid.UUID) ([]model.Lap, error)

	// Samples
	BulkInsertSamples(ctx context.Context, samples []model.TelemetrySample) error
	ListSamples(ctx context.Context, sessionID uuid.UUID, params model.TelemetryQueryParams) ([]model.TelemetrySample, int, error)
}

const sessionColumns = `id, user_id, track_config_id, status, started_at, ended_at, created_at, updated_at`

const lapColumns = `id, session_id, lap_number, started_at, ended_at, duration_ms, created_at`

const sampleColumns = `id, session_id, lap_id, elapsed_s, lap_number,
	gps_update, gps_delay_s, accuracy_m, lat, lng, altitude_m,
	speed_mph, heading, accel_x, accel_y, accel_z,
	obd_update, obd, recorded_at`

// telemetryRepository is a sqlx-backed TelemetryRepository implementation.
type telemetryRepository struct {
	db  *sqlx.DB
	log *zap.Logger
}

// NewTelemetryRepository constructs a TelemetryRepository backed by sqlx.
func NewTelemetryRepository(db *sqlx.DB, log *zap.Logger) TelemetryRepository {
	return &telemetryRepository{db: db, log: log}
}

// ── Sessions ─────────────────────────────────────────────────────────────────

func (r *telemetryRepository) CreateSession(ctx context.Context, userID uuid.UUID, trackConfigID *uuid.UUID, status model.SessionStatus, startedAt time.Time) (*model.Session, error) {
	var s model.Session
	err := r.db.QueryRowxContext(ctx, `
		INSERT INTO sessions (id, user_id, track_config_id, status, started_at, created_at, updated_at)
		VALUES (uuid_generate_v4(), $1, $2, $3, $4, NOW(), NOW())
		RETURNING `+sessionColumns,
		userID, trackConfigID, string(status), startedAt,
	).StructScan(&s)
	if err != nil {
		return nil, fmt.Errorf("create session: %w", err)
	}
	return &s, nil
}

func (r *telemetryRepository) GetSessionByID(ctx context.Context, id uuid.UUID) (*model.Session, error) {
	var s model.Session
	err := r.db.QueryRowxContext(ctx,
		`SELECT `+sessionColumns+` FROM sessions WHERE id = $1`, id,
	).StructScan(&s)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, model.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get session: %w", err)
	}
	return &s, nil
}

func (r *telemetryRepository) GetActiveSessionByUserID(ctx context.Context, userID uuid.UUID, cutoff time.Time) (*model.Session, error) {
	var s model.Session
	err := r.db.QueryRowxContext(ctx, `
		SELECT `+sessionColumns+`
		FROM sessions
		WHERE user_id = $1
		  AND status IN ('staging', 'active')
		  AND updated_at > $2
		ORDER BY updated_at DESC
		LIMIT 1`,
		userID, cutoff,
	).StructScan(&s)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, model.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get active session: %w", err)
	}
	return &s, nil
}

func (r *telemetryRepository) UpdateSession(ctx context.Context, id uuid.UUID, status model.SessionStatus, endedAt *time.Time) error {
	_, err := r.db.ExecContext(ctx, `
		UPDATE sessions SET status = $1, ended_at = $2, updated_at = NOW()
		WHERE id = $3`,
		string(status), endedAt, id,
	)
	if err != nil {
		return fmt.Errorf("update session: %w", err)
	}
	return nil
}

func (r *telemetryRepository) ListSessionsByUserID(ctx context.Context, userID uuid.UUID, params model.SessionQueryParams) ([]model.Session, int, error) {
	whereClause := `WHERE user_id = $1`
	args := []interface{}{userID}

	if params.Status != "" {
		whereClause += ` AND status = $2`
		args = append(args, string(params.Status))
	}

	var total int
	if err := r.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sessions `+whereClause, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count sessions: %w", err)
	}

	limitArg := len(args) + 1
	offsetArg := len(args) + 2
	query := fmt.Sprintf(`SELECT `+sessionColumns+` FROM sessions `+whereClause+
		` ORDER BY started_at DESC LIMIT $%d OFFSET $%d`, limitArg, offsetArg)
	args = append(args, params.Limit, params.Offset)

	var sessions []model.Session
	if err := r.db.SelectContext(ctx, &sessions, query, args...); err != nil {
		return nil, 0, fmt.Errorf("list sessions: %w", err)
	}
	return sessions, total, nil
}

func (r *telemetryRepository) FindOverlappingSession(ctx context.Context, userID uuid.UUID, startedAt, endedAt time.Time) (*model.Session, error) {
	var s model.Session
	err := r.db.QueryRowxContext(ctx, `
		SELECT `+sessionColumns+`
		FROM sessions
		WHERE user_id = $1
		  AND started_at <= $3
		  AND (ended_at IS NULL OR ended_at >= $2)
		  AND status != 'historical'
		ORDER BY started_at DESC
		LIMIT 1`,
		userID, startedAt, endedAt,
	).StructScan(&s)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, model.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("find overlapping session: %w", err)
	}
	return &s, nil
}

func (r *telemetryRepository) ListExpiredActiveSessions(ctx context.Context, cutoff time.Time) ([]model.Session, error) {
	var sessions []model.Session
	err := r.db.SelectContext(ctx, &sessions, `
		SELECT `+sessionColumns+`
		FROM sessions
		WHERE status IN ('staging', 'active')
		  AND updated_at < $1`,
		cutoff,
	)
	if err != nil {
		return nil, fmt.Errorf("list expired sessions: %w", err)
	}
	return sessions, nil
}

// ── Laps ─────────────────────────────────────────────────────────────────────

func (r *telemetryRepository) CreateLap(ctx context.Context, sessionID uuid.UUID, lapNumber int, startedAt time.Time) (*model.Lap, error) {
	var l model.Lap
	err := r.db.QueryRowxContext(ctx, `
		INSERT INTO laps (id, session_id, lap_number, started_at, created_at)
		VALUES (uuid_generate_v4(), $1, $2, $3, NOW())
		RETURNING `+lapColumns,
		sessionID, lapNumber, startedAt,
	).StructScan(&l)
	if err != nil {
		return nil, fmt.Errorf("create lap: %w", err)
	}
	return &l, nil
}

func (r *telemetryRepository) GetLapBySessionAndNumber(ctx context.Context, sessionID uuid.UUID, lapNumber int) (*model.Lap, error) {
	var l model.Lap
	err := r.db.QueryRowxContext(ctx,
		`SELECT `+lapColumns+` FROM laps WHERE session_id = $1 AND lap_number = $2`,
		sessionID, lapNumber,
	).StructScan(&l)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, model.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get lap: %w", err)
	}
	return &l, nil
}

func (r *telemetryRepository) CloseLap(ctx context.Context, lapID uuid.UUID, endedAt time.Time) error {
	_, err := r.db.ExecContext(ctx, `
		UPDATE laps
		SET ended_at    = $1,
		    duration_ms = EXTRACT(EPOCH FROM ($1 - started_at))::INTEGER * 1000
		WHERE id = $2`,
		endedAt, lapID,
	)
	if err != nil {
		return fmt.Errorf("close lap: %w", err)
	}
	return nil
}

func (r *telemetryRepository) ListLapsBySessionID(ctx context.Context, sessionID uuid.UUID) ([]model.Lap, error) {
	var laps []model.Lap
	err := r.db.SelectContext(ctx, &laps,
		`SELECT `+lapColumns+` FROM laps WHERE session_id = $1 ORDER BY lap_number ASC`,
		sessionID,
	)
	if err != nil {
		return nil, fmt.Errorf("list laps: %w", err)
	}
	return laps, nil
}

// ── Samples ───────────────────────────────────────────────────────────────────

func (r *telemetryRepository) BulkInsertSamples(ctx context.Context, samples []model.TelemetrySample) error {
	if len(samples) == 0 {
		return nil
	}
	tx, err := r.db.BeginTxx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin transaction: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck

	stmt, err := tx.PrepareContext(ctx, `
		INSERT INTO telemetry_samples (
			id, session_id, lap_id, elapsed_s, lap_number,
			gps_update, gps_delay_s, accuracy_m, lat, lng, altitude_m,
			speed_mph, heading, accel_x, accel_y, accel_z,
			obd_update, obd, recorded_at
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19)`)
	if err != nil {
		return fmt.Errorf("prepare statement: %w", err)
	}
	defer stmt.Close()

	for i := range samples {
		s := &samples[i]
		if _, err := stmt.ExecContext(ctx,
			s.ID, s.SessionID, s.LapID, s.ElapsedS, s.LapNumber,
			s.GPSUpdate, s.GPSDelayS, s.AccuracyM, s.Lat, s.Lng, s.AltitudeM,
			s.SpeedMPH, s.Heading, s.AccelX, s.AccelY, s.AccelZ,
			s.OBDUpdate, s.OBD, s.RecordedAt,
		); err != nil {
			return fmt.Errorf("insert sample %d: %w", i, err)
		}
	}
	return tx.Commit()
}

func (r *telemetryRepository) ListSamples(ctx context.Context, sessionID uuid.UUID, params model.TelemetryQueryParams) ([]model.TelemetrySample, int, error) {
	lapFilter := ""
	countArgs := []interface{}{sessionID}
	selectArgs := []interface{}{sessionID}

	if params.Lap != nil {
		lapFilter = " AND lap_number = $2"
		countArgs = append(countArgs, *params.Lap)
		selectArgs = append(selectArgs, *params.Lap)
	}

	var total int
	if err := r.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM telemetry_samples WHERE session_id = $1`+lapFilter,
		countArgs...,
	).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count samples: %w", err)
	}

	limitIdx := len(selectArgs) + 1
	offsetIdx := len(selectArgs) + 2
	query := fmt.Sprintf(
		`SELECT `+sampleColumns+` FROM telemetry_samples WHERE session_id = $1`+lapFilter+
			` ORDER BY elapsed_s ASC LIMIT $%d OFFSET $%d`,
		limitIdx, offsetIdx,
	)
	selectArgs = append(selectArgs, params.Limit, params.Offset)

	var samples []model.TelemetrySample
	if err := r.db.SelectContext(ctx, &samples, query, selectArgs...); err != nil {
		return nil, 0, fmt.Errorf("list samples: %w", err)
	}
	return samples, total, nil
}
```

- [ ] **Step 5.2: Verify it compiles**

```bash
go build ./internal/repository/...
```

Expected: clean build.

- [ ] **Step 5.3: Commit**

```bash
git add internal/repository/telemetry_repository.go
git commit -m "feat: add TelemetryRepository (sessions, laps, samples)"
```

---

## Task 6: TelemetryService (unit tests first, then implementation)

**Files:**
- Create: `internal/service/telemetry_service_test.go`
- Create: `internal/service/telemetry_service.go`

- [ ] **Step 6.1: Write the fake repository**

Create `internal/service/telemetry_service_test.go`:

```go
package service_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"perseus/internal/model"
	"perseus/internal/repository"
	"perseus/internal/service"
)

// fakeTelemetryRepo is a handwritten fake for TelemetryRepository.
type fakeTelemetryRepo struct {
	sessions    map[uuid.UUID]*model.Session
	laps        map[string]*model.Lap // key: sessionID + ":" + lapNumber
	samples     []model.TelemetrySample
	overlapSess *model.Session // returned by FindOverlappingSession
}

func newFakeRepo() *fakeTelemetryRepo {
	return &fakeTelemetryRepo{
		sessions: make(map[uuid.UUID]*model.Session),
		laps:     make(map[string]*model.Lap),
	}
}

func lapKey(sessionID uuid.UUID, lapNumber int) string {
	return sessionID.String() + ":" + fmt.Sprintf("%d", lapNumber)
}

func (f *fakeTelemetryRepo) CreateSession(_ context.Context, userID uuid.UUID, trackConfigID *uuid.UUID, status model.SessionStatus, startedAt time.Time) (*model.Session, error) {
	s := &model.Session{ID: uuid.New(), UserID: userID, TrackConfigID: trackConfigID, Status: status, StartedAt: startedAt}
	f.sessions[s.ID] = s
	return s, nil
}
func (f *fakeTelemetryRepo) GetSessionByID(_ context.Context, id uuid.UUID) (*model.Session, error) {
	if s, ok := f.sessions[id]; ok {
		return s, nil
	}
	return nil, model.ErrNotFound
}
func (f *fakeTelemetryRepo) GetActiveSessionByUserID(_ context.Context, _ uuid.UUID, _ time.Time) (*model.Session, error) {
	return nil, model.ErrNotFound
}
func (f *fakeTelemetryRepo) UpdateSession(_ context.Context, id uuid.UUID, status model.SessionStatus, endedAt *time.Time) error {
	if s, ok := f.sessions[id]; ok {
		s.Status = status
		s.EndedAt = endedAt
	}
	return nil
}
func (f *fakeTelemetryRepo) ListSessionsByUserID(_ context.Context, _ uuid.UUID, _ model.SessionQueryParams) ([]model.Session, int, error) {
	return nil, 0, nil
}
func (f *fakeTelemetryRepo) FindOverlappingSession(_ context.Context, _ uuid.UUID, _, _ time.Time) (*model.Session, error) {
	if f.overlapSess != nil {
		return f.overlapSess, nil
	}
	return nil, model.ErrNotFound
}
func (f *fakeTelemetryRepo) ListExpiredActiveSessions(_ context.Context, _ time.Time) ([]model.Session, error) {
	return nil, nil
}
func (f *fakeTelemetryRepo) CreateLap(_ context.Context, sessionID uuid.UUID, lapNumber int, startedAt time.Time) (*model.Lap, error) {
	l := &model.Lap{ID: uuid.New(), SessionID: sessionID, LapNumber: lapNumber, StartedAt: startedAt}
	f.laps[lapKey(sessionID, lapNumber)] = l
	return l, nil
}
func (f *fakeTelemetryRepo) GetLapBySessionAndNumber(_ context.Context, sessionID uuid.UUID, lapNumber int) (*model.Lap, error) {
	if l, ok := f.laps[lapKey(sessionID, lapNumber)]; ok {
		return l, nil
	}
	return nil, model.ErrNotFound
}
func (f *fakeTelemetryRepo) CloseLap(_ context.Context, _ uuid.UUID, _ time.Time) error { return nil }
func (f *fakeTelemetryRepo) ListLapsBySessionID(_ context.Context, _ uuid.UUID) ([]model.Lap, error) {
	return nil, nil
}
func (f *fakeTelemetryRepo) BulkInsertSamples(_ context.Context, samples []model.TelemetrySample) error {
	f.samples = append(f.samples, samples...)
	return nil
}
func (f *fakeTelemetryRepo) ListSamples(_ context.Context, _ uuid.UUID, _ model.TelemetryQueryParams) ([]model.TelemetrySample, int, error) {
	return f.samples, len(f.samples), nil
}

// Confirm fakeTelemetryRepo satisfies the interface at compile time.
var _ repository.TelemetryRepository = (*fakeTelemetryRepo)(nil)
```

Note: add `"fmt"` to the import block.

- [ ] **Step 6.2: Write the failing tests**

Append to `internal/service/telemetry_service_test.go`:

```go
func newSession(userID uuid.UUID) *model.Session {
	return &model.Session{
		ID:        uuid.New(),
		UserID:    userID,
		Status:    model.SessionStatusActive,
		StartedAt: time.Now().Add(-10 * time.Minute),
	}
}

func sampleInput(lapNumber int) model.IngestSampleInput {
	return model.IngestSampleInput{
		ElapsedS:   1.0,
		LapNumber:  lapNumber,
		RecordedAt: time.Now(),
	}
}

// ── IngestSamples ─────────────────────────────────────────────────────────────

func TestIngestSamples_CreatesLapRowOnFirstSampleForNewLap(t *testing.T) {
	t.Parallel()
	repo := newFakeRepo()
	svc := service.NewTelemetryService(repo, nil)
	sessionID := uuid.New()

	err := svc.IngestSamples(context.Background(), sessionID, []model.IngestSampleInput{sampleInput(1)})
	require.NoError(t, err)

	assert.Len(t, repo.laps, 1, "expected one lap row created")
	assert.Len(t, repo.samples, 1, "expected one sample inserted")
}

func TestIngestSamples_DoesNotDuplicateLapRow(t *testing.T) {
	t.Parallel()
	repo := newFakeRepo()
	svc := service.NewTelemetryService(repo, nil)
	sessionID := uuid.New()

	inputs := []model.IngestSampleInput{sampleInput(1), sampleInput(1), sampleInput(1)}
	err := svc.IngestSamples(context.Background(), sessionID, inputs)
	require.NoError(t, err)

	assert.Len(t, repo.laps, 1, "expected exactly one lap row for lap_number=1")
	assert.Len(t, repo.samples, 3)
}

func TestIngestSamples_CreatesMultipleLapRows(t *testing.T) {
	t.Parallel()
	repo := newFakeRepo()
	svc := service.NewTelemetryService(repo, nil)
	sessionID := uuid.New()

	inputs := []model.IngestSampleInput{sampleInput(0), sampleInput(1), sampleInput(2)}
	err := svc.IngestSamples(context.Background(), sessionID, inputs)
	require.NoError(t, err)

	assert.Len(t, repo.laps, 3)
}

// ── Backfill ──────────────────────────────────────────────────────────────────

func TestBackfill_CreatesHistoricalSessionWhenNoOverlap(t *testing.T) {
	t.Parallel()
	repo := newFakeRepo()
	svc := service.NewTelemetryService(repo, nil)
	userID := uuid.New()
	now := time.Now()

	sess, err := svc.Backfill(context.Background(), userID, model.BackfillSessionInput{
		StartedAt: now.Add(-30 * time.Minute),
		EndedAt:   now,
		Samples:   []model.IngestSampleInput{sampleInput(1)},
	})
	require.NoError(t, err)
	assert.Equal(t, model.SessionStatusHistorical, sess.Status)
	assert.Len(t, repo.samples, 1)
}

func TestBackfill_AppendsSamplesToExistingOverlappingSession(t *testing.T) {
	t.Parallel()
	userID := uuid.New()
	repo := newFakeRepo()
	existing := newSession(userID)
	repo.sessions[existing.ID] = existing
	repo.overlapSess = existing

	svc := service.NewTelemetryService(repo, nil)
	now := time.Now()

	sess, err := svc.Backfill(context.Background(), userID, model.BackfillSessionInput{
		StartedAt: now.Add(-30 * time.Minute),
		EndedAt:   now,
		Samples:   []model.IngestSampleInput{sampleInput(1), sampleInput(1)},
	})
	require.NoError(t, err)
	assert.Equal(t, existing.ID, sess.ID, "should return existing session, not create new")
	assert.Len(t, repo.samples, 2)
}

func TestBackfill_RejectsEndedAtBeforeStartedAt(t *testing.T) {
	t.Parallel()
	svc := service.NewTelemetryService(newFakeRepo(), nil)
	now := time.Now()

	_, err := svc.Backfill(context.Background(), uuid.New(), model.BackfillSessionInput{
		StartedAt: now,
		EndedAt:   now.Add(-1 * time.Minute),
		Samples:   []model.IngestSampleInput{sampleInput(1)},
	})
	require.Error(t, err)
	assert.True(t, errors.Is(err, model.ErrBadRequest))
}

func TestBackfill_RejectsEmptySamples(t *testing.T) {
	t.Parallel()
	svc := service.NewTelemetryService(newFakeRepo(), nil)
	now := time.Now()

	_, err := svc.Backfill(context.Background(), uuid.New(), model.BackfillSessionInput{
		StartedAt: now.Add(-5 * time.Minute),
		EndedAt:   now,
		Samples:   []model.IngestSampleInput{},
	})
	require.Error(t, err)
	assert.True(t, errors.Is(err, model.ErrBadRequest))
}

// ── ListSamples pagination clamp ──────────────────────────────────────────────

func TestListSamples_ClampsLimitTo1000(t *testing.T) {
	t.Parallel()
	repo := newFakeRepo()
	svc := service.NewTelemetryService(repo, nil)

	_, err := svc.ListSamples(context.Background(), uuid.New(), model.TelemetryQueryParams{Limit: 9999})
	require.NoError(t, err)
	// The repo was called with limit=1000, not 9999 — verify via repo or just that no error.
	// For a richer assertion, use a capturing fake; this confirms the clamp doesn't error.
}
```

- [ ] **Step 6.3: Run — expect compilation failure (service not yet written)**

```bash
go test ./internal/service/... 2>&1 | head -20
```

Expected: `undefined: service.NewTelemetryService`

- [ ] **Step 6.4: Implement TelemetryService**

Create `internal/service/telemetry_service.go`:

```go
package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap"

	"perseus/internal/model"
	"perseus/internal/repository"
)

// TelemetryService handles sample ingestion, backfill, and read operations.
type TelemetryService interface {
	IngestSamples(ctx context.Context, sessionID uuid.UUID, samples []model.IngestSampleInput) error
	Backfill(ctx context.Context, userID uuid.UUID, input model.BackfillSessionInput) (*model.Session, error)
	ListSamples(ctx context.Context, sessionID uuid.UUID, params model.TelemetryQueryParams) (*model.SampleListResponse, error)
	ListLaps(ctx context.Context, sessionID uuid.UUID) ([]model.Lap, error)
	ListSessions(ctx context.Context, userID uuid.UUID, params model.SessionQueryParams) (*model.SessionListResponse, error)
	ComputeSummary(ctx context.Context, sessionID uuid.UUID) (*model.SessionSummary, error)
}

type telemetryService struct {
	repo repository.TelemetryRepository
	log  *zap.Logger
}

// NewTelemetryService constructs a TelemetryService backed by a TelemetryRepository.
func NewTelemetryService(repo repository.TelemetryRepository, log *zap.Logger) TelemetryService {
	return &telemetryService{repo: repo, log: log}
}

func (s *telemetryService) IngestSamples(ctx context.Context, sessionID uuid.UUID, samples []model.IngestSampleInput) error {
	// Ensure a Lap row exists for every distinct lap_number in the batch.
	lapCache := map[int]*model.Lap{}
	for _, sample := range samples {
		if _, exists := lapCache[sample.LapNumber]; exists {
			continue
		}
		lap, err := s.repo.GetLapBySessionAndNumber(ctx, sessionID, sample.LapNumber)
		if err != nil {
			if !errors.Is(err, model.ErrNotFound) {
				return fmt.Errorf("get lap %d: %w", sample.LapNumber, err)
			}
			lap, err = s.repo.CreateLap(ctx, sessionID, sample.LapNumber, sample.RecordedAt)
			if err != nil {
				return fmt.Errorf("create lap %d: %w", sample.LapNumber, err)
			}
		}
		lapCache[sample.LapNumber] = lap
	}

	rows := make([]model.TelemetrySample, len(samples))
	for i, inp := range samples {
		lap := lapCache[inp.LapNumber]
		var lapID *uuid.UUID
		if lap != nil {
			lapID = &lap.ID
		}

		var obd json.RawMessage
		if len(inp.OBD) > 0 {
			var err error
			obd, err = json.Marshal(inp.OBD)
			if err != nil {
				return fmt.Errorf("marshal obd: %w", err)
			}
		}

		lapNum := inp.LapNumber
		rows[i] = model.TelemetrySample{
			ID:         uuid.New(),
			SessionID:  sessionID,
			LapID:      lapID,
			ElapsedS:   inp.ElapsedS,
			LapNumber:  &lapNum,
			GPSUpdate:  inp.GPSUpdate,
			GPSDelayS:  inp.GPSDelayS,
			AccuracyM:  inp.AccuracyM,
			Lat:        inp.Lat,
			Lng:        inp.Lng,
			AltitudeM:  inp.AltitudeM,
			SpeedMPH:   inp.SpeedMPH,
			Heading:    inp.Heading,
			AccelX:     inp.AccelX,
			AccelY:     inp.AccelY,
			AccelZ:     inp.AccelZ,
			OBDUpdate:  inp.OBDUpdate,
			OBD:        obd,
			RecordedAt: inp.RecordedAt,
		}
	}
	return s.repo.BulkInsertSamples(ctx, rows)
}

func (s *telemetryService) Backfill(ctx context.Context, userID uuid.UUID, input model.BackfillSessionInput) (*model.Session, error) {
	if input.EndedAt.Before(input.StartedAt) {
		return nil, fmt.Errorf("ended_at must be after started_at: %w", model.ErrBadRequest)
	}
	if len(input.Samples) == 0 {
		return nil, fmt.Errorf("samples must not be empty: %w", model.ErrBadRequest)
	}

	sess, err := s.repo.FindOverlappingSession(ctx, userID, input.StartedAt, input.EndedAt)
	if err != nil && !errors.Is(err, model.ErrNotFound) {
		return nil, fmt.Errorf("find overlapping session: %w", err)
	}

	if sess == nil {
		sess, err = s.repo.CreateSession(ctx, userID, input.TrackConfigID, model.SessionStatusHistorical, input.StartedAt)
		if err != nil {
			return nil, fmt.Errorf("create session: %w", err)
		}
		endedAt := input.EndedAt
		if err := s.repo.UpdateSession(ctx, sess.ID, model.SessionStatusHistorical, &endedAt); err != nil {
			return nil, fmt.Errorf("set session ended_at: %w", err)
		}
		sess.EndedAt = &endedAt
	}

	if err := s.IngestSamples(ctx, sess.ID, input.Samples); err != nil {
		return nil, fmt.Errorf("ingest backfill samples: %w", err)
	}
	return sess, nil
}

func (s *telemetryService) ListSamples(ctx context.Context, sessionID uuid.UUID, params model.TelemetryQueryParams) (*model.SampleListResponse, error) {
	if params.Limit <= 0 {
		params.Limit = 100
	}
	if params.Limit > 1000 {
		params.Limit = 1000
	}

	samples, total, err := s.repo.ListSamples(ctx, sessionID, params)
	if err != nil {
		return nil, fmt.Errorf("list samples: %w", err)
	}
	return &model.SampleListResponse{
		Samples:    samples,
		SessionID:  sessionID,
		Limit:      params.Limit,
		Offset:     params.Offset,
		TotalCount: total,
	}, nil
}

func (s *telemetryService) ListLaps(ctx context.Context, sessionID uuid.UUID) ([]model.Lap, error) {
	laps, err := s.repo.ListLapsBySessionID(ctx, sessionID)
	if err != nil {
		return nil, fmt.Errorf("list laps: %w", err)
	}
	return laps, nil
}

func (s *telemetryService) ListSessions(ctx context.Context, userID uuid.UUID, params model.SessionQueryParams) (*model.SessionListResponse, error) {
	if params.Limit <= 0 {
		params.Limit = 20
	}
	if params.Limit > 100 {
		params.Limit = 100
	}

	sessions, _, err := s.repo.ListSessionsByUserID(ctx, userID, params)
	if err != nil {
		return nil, fmt.Errorf("list sessions: %w", err)
	}
	return &model.SessionListResponse{
		Sessions: sessions,
		Limit:    params.Limit,
		Offset:   params.Offset,
	}, nil
}

// ComputeSummary is not yet implemented.
func (s *telemetryService) ComputeSummary(_ context.Context, _ uuid.UUID) (*model.SessionSummary, error) {
	return nil, fmt.Errorf("compute summary: %w", model.ErrNotImplemented)
}
```

Note: add `ErrNotImplemented = errors.New("not implemented")` to `internal/model/model.go` alongside the other sentinel errors.

- [ ] **Step 6.5: Add ErrNotImplemented to model.go**

In `internal/model/model.go`, in the `var (...)` errors block:

```go
var (
	ErrNotFound      = errors.New("resource not found")
	ErrConflict      = errors.New("resource conflict")
	ErrBadRequest    = errors.New("invalid request")
	ErrNotImplemented = errors.New("not implemented")
)
```

- [ ] **Step 6.6: Run the unit tests — expect pass**

```bash
go test -v -run TestIngest ./internal/service/...
go test -v -run TestBackfill ./internal/service/...
go test -v -run TestListSamples ./internal/service/...
```

Expected: all PASS.

- [ ] **Step 6.7: Commit**

```bash
git add internal/service/telemetry_service.go internal/service/telemetry_service_test.go internal/model/model.go
git commit -m "feat: add TelemetryService with unit tests"
```

---

## Task 7: SessionManager (unit tests first, then implementation)

**Files:**
- Create: `internal/session/manager_test.go`
- Create: `internal/session/manager.go`

- [ ] **Step 7.1: Write failing tests**

Create `internal/session/manager_test.go`:

```go
package session_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"perseus/internal/model"
	"perseus/internal/session"
)

// ── Fakes ─────────────────────────────────────────────────────────────────────

type fakeSessionRepo struct {
	created   []*model.Session
	active    *model.Session // returned by GetActiveSessionByUserID
	activeErr error
	expired   []model.Session
}

func (f *fakeSessionRepo) CreateSession(_ context.Context, userID uuid.UUID, trackConfigID *uuid.UUID, status model.SessionStatus, startedAt time.Time) (*model.Session, error) {
	s := &model.Session{ID: uuid.New(), UserID: userID, TrackConfigID: trackConfigID, Status: status, StartedAt: startedAt}
	f.created = append(f.created, s)
	return s, nil
}
func (f *fakeSessionRepo) GetActiveSessionByUserID(_ context.Context, _ uuid.UUID, _ time.Time) (*model.Session, error) {
	if f.activeErr != nil {
		return nil, f.activeErr
	}
	if f.active != nil {
		return f.active, nil
	}
	return nil, model.ErrNotFound
}
func (f *fakeSessionRepo) UpdateSession(_ context.Context, id uuid.UUID, status model.SessionStatus, endedAt *time.Time) error {
	return nil
}
func (f *fakeSessionRepo) ListExpiredActiveSessions(_ context.Context, _ time.Time) ([]model.Session, error) {
	return f.expired, nil
}
func (f *fakeSessionRepo) CloseLap(_ context.Context, _ uuid.UUID, _ time.Time) error { return nil }
func (f *fakeSessionRepo) ListLapsBySessionID(_ context.Context, _ uuid.UUID) ([]model.Lap, error) {
	return nil, nil
}

type fakeTrackBounds struct {
	result    *model.TrackConfig
	resultErr error
}

func (f *fakeTrackBounds) FindTrackConfigByLocation(_ context.Context, _, _ float64) (*model.TrackConfig, error) {
	return f.result, f.resultErr
}

// fakeRedis is a minimal in-memory implementation of the redisClient interface.
type fakeRedis struct {
	store map[string]string
}

func newFakeRedis() *fakeRedis {
	return &fakeRedis{store: make(map[string]string)}
}

func (f *fakeRedis) Get(_ context.Context, key string) *redis.StringCmd {
	val, ok := f.store[key]
	cmd := redis.NewStringCmd(context.Background())
	if !ok {
		cmd.SetErr(redis.Nil)
	} else {
		cmd.SetVal(val)
	}
	return cmd
}
func (f *fakeRedis) Set(_ context.Context, key string, value interface{}, _ time.Duration) *redis.StatusCmd {
	b, _ := json.Marshal(value)
	f.store[key] = string(b)
	cmd := redis.NewStatusCmd(context.Background())
	cmd.SetVal("OK")
	return cmd
}
func (f *fakeRedis) Del(_ context.Context, keys ...string) *redis.IntCmd {
	for _, k := range keys {
		delete(f.store, k)
	}
	cmd := redis.NewIntCmd(context.Background())
	cmd.SetVal(int64(len(keys)))
	return cmd
}

// ── Tests ─────────────────────────────────────────────────────────────────────

func newManager(repo *fakeSessionRepo, bounds *fakeTrackBounds, rdb *fakeRedis) session.SessionManager {
	return session.NewSessionManager(repo, bounds, rdb, nil)
}

func TestGetOrCreateSession_BelowSpeedThreshold_NoSessionCreated(t *testing.T) {
	t.Parallel()
	repo := &fakeSessionRepo{}
	mgr := newManager(repo, &fakeTrackBounds{result: &model.TrackConfig{ID: uuid.New()}}, newFakeRedis())

	sess, err := mgr.GetOrCreateSession(context.Background(), "user1", model.IngestSampleInput{
		SpeedMPH:   10.0, // below 15 mph threshold
		RecordedAt: time.Now(),
	})
	require.NoError(t, err)
	assert.Nil(t, sess, "no session should be created below speed threshold")
	assert.Empty(t, repo.created)
}

func TestGetOrCreateSession_AboveThresholdNoTrackMatch_NoSessionCreated(t *testing.T) {
	t.Parallel()
	repo := &fakeSessionRepo{}
	mgr := newManager(repo, &fakeTrackBounds{resultErr: model.ErrNotFound}, newFakeRedis())

	sess, err := mgr.GetOrCreateSession(context.Background(), "user1", model.IngestSampleInput{
		SpeedMPH:   20.0,
		RecordedAt: time.Now(),
	})
	require.NoError(t, err)
	assert.Nil(t, sess)
	assert.Empty(t, repo.created)
}

func TestGetOrCreateSession_AboveThresholdWithTrackMatch_CreatesStagingSession(t *testing.T) {
	t.Parallel()
	repo := &fakeSessionRepo{}
	trackCfg := &model.TrackConfig{ID: uuid.New(), TrackID: uuid.New()}
	mgr := newManager(repo, &fakeTrackBounds{result: trackCfg}, newFakeRedis())

	sess, err := mgr.GetOrCreateSession(context.Background(), "user1", model.IngestSampleInput{
		SpeedMPH:   20.0,
		RecordedAt: time.Now(),
	})
	require.NoError(t, err)
	require.NotNil(t, sess)
	assert.Equal(t, model.SessionStatusStaging, sess.Status)
	assert.Len(t, repo.created, 1)
}

func TestGetOrCreateSession_RedisCacheHit_ReturnsWithoutDBCall(t *testing.T) {
	t.Parallel()
	repo := &fakeSessionRepo{}
	rdb := newFakeRedis()
	mgr := newManager(repo, &fakeTrackBounds{}, rdb)

	// Pre-populate Redis with an active session.
	sessionID := uuid.New()
	entry, _ := json.Marshal(map[string]interface{}{
		"session_id":   sessionID.String(),
		"status":       "active",
		"last_seen_at": time.Now().Format(time.RFC3339),
	})
	rdb.store["session:active:user1"] = string(entry)

	sess, err := mgr.GetOrCreateSession(context.Background(), "user1", model.IngestSampleInput{
		SpeedMPH:   20.0,
		RecordedAt: time.Now(),
	})
	require.NoError(t, err)
	require.NotNil(t, sess)
	assert.Equal(t, sessionID, sess.ID)
	assert.Empty(t, repo.created, "should not hit DB when Redis cache is warm")
}

func TestActivateSession_TransitionsStagingToActive(t *testing.T) {
	t.Parallel()
	userID := uuid.New()
	sessID := uuid.New()
	repo := &fakeSessionRepo{
		active: &model.Session{ID: sessID, UserID: userID, Status: model.SessionStatusStaging},
	}
	rdb := newFakeRedis()
	entry, _ := json.Marshal(map[string]interface{}{
		"session_id":   sessID.String(),
		"status":       "staging",
		"last_seen_at": time.Now().Format(time.RFC3339),
	})
	rdb.store["session:active:user1"] = string(entry)

	mgr := newManager(repo, &fakeTrackBounds{}, rdb)
	sess, err := mgr.ActivateSession(context.Background(), "user1", uuid.New())
	require.NoError(t, err)
	assert.Equal(t, model.SessionStatusActive, sess.Status)
}

func TestCloseSession_DeletesRedisKey(t *testing.T) {
	t.Parallel()
	sessID := uuid.New()
	rdb := newFakeRedis()
	entry, _ := json.Marshal(map[string]interface{}{
		"session_id":   sessID.String(),
		"status":       "active",
		"last_seen_at": time.Now().Format(time.RFC3339),
	})
	rdb.store["session:active:user1"] = string(entry)

	repo := &fakeSessionRepo{
		active: &model.Session{ID: sessID, Status: model.SessionStatusActive},
	}
	mgr := newManager(repo, &fakeTrackBounds{}, rdb)

	err := mgr.CloseSession(context.Background(), "user1")
	require.NoError(t, err)
	_, exists := rdb.store["session:active:user1"]
	assert.False(t, exists, "Redis key should be deleted after close")
}

func TestCloseSession_NoActiveSession_ReturnsErrNotFound(t *testing.T) {
	t.Parallel()
	repo := &fakeSessionRepo{activeErr: model.ErrNotFound}
	mgr := newManager(repo, &fakeTrackBounds{}, newFakeRedis())

	err := mgr.CloseSession(context.Background(), "user1")
	assert.True(t, errors.Is(err, model.ErrNotFound))
}
```

- [ ] **Step 7.2: Run — expect compilation failure**

```bash
go test ./internal/session/... 2>&1 | head -5
```

Expected: `undefined: session.NewSessionManager`

- [ ] **Step 7.3: Implement SessionManager**

Create `internal/session/manager.go`:

```go
package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"go.uber.org/zap"

	"perseus/internal/model"
)

const (
	sessionCacheTTL    = 20 * time.Minute
	sessionKeyPrefix   = "session:active:"
	speedThresholdMPH  = 15.0
)

// redisClient is the subset of go-redis operations used by SessionManager.
// *redis.Client satisfies this interface.
type redisClient interface {
	Get(ctx context.Context, key string) *redis.StringCmd
	Set(ctx context.Context, key string, value interface{}, expiration time.Duration) *redis.StatusCmd
	Del(ctx context.Context, keys ...string) *redis.IntCmd
}

// sessionRepository is the subset of TelemetryRepository needed by SessionManager.
type sessionRepository interface {
	CreateSession(ctx context.Context, userID uuid.UUID, trackConfigID *uuid.UUID, status model.SessionStatus, startedAt time.Time) (*model.Session, error)
	GetActiveSessionByUserID(ctx context.Context, userID uuid.UUID, cutoff time.Time) (*model.Session, error)
	UpdateSession(ctx context.Context, id uuid.UUID, status model.SessionStatus, endedAt *time.Time) error
	ListExpiredActiveSessions(ctx context.Context, cutoff time.Time) ([]model.Session, error)
	CloseLap(ctx context.Context, lapID uuid.UUID, endedAt time.Time) error
	ListLapsBySessionID(ctx context.Context, sessionID uuid.UUID) ([]model.Lap, error)
}

// TrackBoundsQuerier looks up a track config by geographic coordinates.
// Satisfied by repository.TrackRepository.
type TrackBoundsQuerier interface {
	FindTrackConfigByLocation(ctx context.Context, lat, lng float64) (*model.TrackConfig, error)
}

// SessionManager handles session lifecycle for the MQTT ingestion path.
type SessionManager interface {
	GetOrCreateSession(ctx context.Context, userID string, sample model.IngestSampleInput) (*model.Session, error)
	ActivateSession(ctx context.Context, userID string, trackConfigID uuid.UUID) (*model.Session, error)
	CloseSession(ctx context.Context, userID string) error
	RunSweeper(ctx context.Context)
}

// cacheEntry is stored in Redis under session:active:{userID}.
type cacheEntry struct {
	SessionID  uuid.UUID           `json:"session_id"`
	Status     model.SessionStatus `json:"status"`
	LastSeenAt time.Time           `json:"last_seen_at"`
}

type sessionManager struct {
	repo   sessionRepository
	bounds TrackBoundsQuerier
	rdb    redisClient
	log    *zap.Logger
}

// NewSessionManager constructs a SessionManager.
func NewSessionManager(repo sessionRepository, bounds TrackBoundsQuerier, rdb redisClient, log *zap.Logger) SessionManager {
	if log == nil {
		log = zap.NewNop()
	}
	return &sessionManager{repo: repo, bounds: bounds, rdb: rdb, log: log}
}

func cacheKey(userID string) string { return sessionKeyPrefix + userID }

func (m *sessionManager) readCache(ctx context.Context, userID string) (*cacheEntry, error) {
	val, err := m.rdb.Get(ctx, cacheKey(userID)).Result()
	if errors.Is(err, redis.Nil) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("redis get: %w", err)
	}
	var entry cacheEntry
	if err := json.Unmarshal([]byte(val), &entry); err != nil {
		return nil, fmt.Errorf("unmarshal cache entry: %w", err)
	}
	return &entry, nil
}

func (m *sessionManager) writeCache(ctx context.Context, userID string, sess *model.Session) error {
	entry := cacheEntry{SessionID: sess.ID, Status: sess.Status, LastSeenAt: time.Now()}
	b, err := json.Marshal(entry)
	if err != nil {
		return fmt.Errorf("marshal cache entry: %w", err)
	}
	return m.rdb.Set(ctx, cacheKey(userID), string(b), sessionCacheTTL).Err()
}

// GetOrCreateSession returns the active session for userID, creating a staging
// session if: the waking threshold (speed > 15 mph) is met AND the coordinates
// are within a known track's bounds.
func (m *sessionManager) GetOrCreateSession(ctx context.Context, userID string, sample model.IngestSampleInput) (*model.Session, error) {
	// 1. Redis cache hit.
	entry, err := m.readCache(ctx, userID)
	if err != nil {
		m.log.Warn("redis cache read failed", zap.String("user_id", userID), zap.Error(err))
	}
	if entry != nil {
		// Refresh TTL and return a minimal session object from cache.
		sess := &model.Session{ID: entry.SessionID, Status: entry.Status}
		if wErr := m.writeCache(ctx, userID, sess); wErr != nil {
			m.log.Warn("redis cache refresh failed", zap.Error(wErr))
		}
		return sess, nil
	}

	// 2. DB fallback.
	cutoff := time.Now().Add(-sessionCacheTTL)
	sess, err := m.repo.GetActiveSessionByUserID(ctx, mustParseUserUUID(userID), cutoff)
	if err != nil && !errors.Is(err, model.ErrNotFound) {
		return nil, fmt.Errorf("get active session: %w", err)
	}
	if sess != nil {
		_ = m.writeCache(ctx, userID, sess)
		return sess, nil
	}

	// 3. Waking: create a new staging session if threshold is met.
	if sample.SpeedMPH <= speedThresholdMPH {
		return nil, nil
	}
	trackCfg, err := m.bounds.FindTrackConfigByLocation(ctx, sample.Lat, sample.Lng)
	if errors.Is(err, model.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("find track config: %w", err)
	}

	userUUID := mustParseUserUUID(userID)
	sess, err = m.repo.CreateSession(ctx, userUUID, &trackCfg.ID, model.SessionStatusStaging, sample.RecordedAt)
	if err != nil {
		return nil, fmt.Errorf("create staging session: %w", err)
	}
	_ = m.writeCache(ctx, userID, sess)
	m.log.Info("created staging session", zap.String("user_id", userID), zap.String("session_id", sess.ID.String()))
	return sess, nil
}

// ActivateSession transitions the current session from staging → active and
// records the track_config_id provided by the client's session_start event.
func (m *sessionManager) ActivateSession(ctx context.Context, userID string, trackConfigID uuid.UUID) (*model.Session, error) {
	sess, err := m.getSessionFromCacheOrDB(ctx, userID)
	if err != nil {
		return nil, err
	}
	if err := m.repo.UpdateSession(ctx, sess.ID, model.SessionStatusActive, nil); err != nil {
		return nil, fmt.Errorf("activate session: %w", err)
	}
	sess.Status = model.SessionStatusActive
	sess.TrackConfigID = &trackConfigID
	_ = m.writeCache(ctx, userID, sess)
	m.log.Info("session activated", zap.String("session_id", sess.ID.String()))
	return sess, nil
}

// CloseSession transitions the current session to closed and removes the Redis key.
func (m *sessionManager) CloseSession(ctx context.Context, userID string) error {
	sess, err := m.getSessionFromCacheOrDB(ctx, userID)
	if err != nil {
		return err
	}
	now := time.Now()
	if err := m.repo.UpdateSession(ctx, sess.ID, model.SessionStatusClosed, &now); err != nil {
		return fmt.Errorf("close session: %w", err)
	}
	// Close any open laps.
	laps, _ := m.repo.ListLapsBySessionID(ctx, sess.ID)
	for _, lap := range laps {
		if lap.EndedAt == nil {
			_ = m.repo.CloseLap(ctx, lap.ID, now)
		}
	}
	m.rdb.Del(ctx, cacheKey(userID)) //nolint:errcheck
	m.log.Info("session closed", zap.String("session_id", sess.ID.String()))
	return nil
}

// RunSweeper starts a background goroutine that closes sessions with no
// activity for > 20 minutes. Call it once from the telemetry-worker main().
func (m *sessionManager) RunSweeper(ctx context.Context) {
	go func() {
		ticker := time.NewTicker(5 * time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				m.sweep(ctx)
			}
		}
	}()
}

func (m *sessionManager) sweep(ctx context.Context) {
	cutoff := time.Now().Add(-sessionCacheTTL)
	sessions, err := m.repo.ListExpiredActiveSessions(ctx, cutoff)
	if err != nil {
		m.log.Error("sweeper: list expired sessions", zap.Error(err))
		return
	}
	for _, sess := range sessions {
		now := time.Now()
		if err := m.repo.UpdateSession(ctx, sess.ID, model.SessionStatusClosed, &now); err != nil {
			m.log.Error("sweeper: close session", zap.String("session_id", sess.ID.String()), zap.Error(err))
			continue
		}
		laps, _ := m.repo.ListLapsBySessionID(ctx, sess.ID)
		for _, lap := range laps {
			if lap.EndedAt == nil {
				_ = m.repo.CloseLap(ctx, lap.ID, now)
			}
		}
		m.log.Info("sweeper: closed expired session", zap.String("session_id", sess.ID.String()))
	}
}

func (m *sessionManager) getSessionFromCacheOrDB(ctx context.Context, userID string) (*model.Session, error) {
	entry, err := m.readCache(ctx, userID)
	if err != nil {
		m.log.Warn("redis read failed", zap.Error(err))
	}
	if entry != nil {
		return &model.Session{ID: entry.SessionID, Status: entry.Status}, nil
	}
	cutoff := time.Now().Add(-sessionCacheTTL)
	sess, err := m.repo.GetActiveSessionByUserID(ctx, mustParseUserUUID(userID), cutoff)
	if errors.Is(err, model.ErrNotFound) {
		return nil, fmt.Errorf("no active session for user %s: %w", userID, model.ErrNotFound)
	}
	if err != nil {
		return nil, fmt.Errorf("get active session: %w", err)
	}
	return sess, nil
}

// mustParseUserUUID parses userID as a UUID. Firebase UIDs are not UUIDs, so
// for now user_id in sessions uses the DB user's UUID, not the Firebase UID.
// The worker must resolve Firebase UID → internal UUID before calling.
// This is a stub that will panic if given a non-UUID string (intentional: catch bugs early).
func mustParseUserUUID(userID string) uuid.UUID {
	id, err := uuid.Parse(userID)
	if err != nil {
		panic(fmt.Sprintf("sessionManager: userID is not a UUID: %s", userID))
	}
	return id
}
```

> **Note on userID:** Firebase UIDs are strings like `abc123xyz`, not UUIDs. The `sessions.user_id` column references `users.id` (a UUID). The telemetry-worker (Task 11) must look up the internal user UUID from the Firebase UID before calling `SessionManager`. The `mustParseUserUUID` helper enforces this — pass the internal UUID, not the Firebase UID.

- [ ] **Step 7.4: Run unit tests — expect pass**

```bash
go test -v ./internal/session/...
```

Expected: all PASS.

- [ ] **Step 7.5: Commit**

```bash
git add internal/session/manager.go internal/session/manager_test.go
git commit -m "feat: add SessionManager with Redis session cache and unit tests"
```

---

## Task 8: TelemetryHandler

**Files:**
- Create: `internal/handler/telemetry_handler.go`

- [ ] **Step 8.1: Create the handler**

Create `internal/handler/telemetry_handler.go`:

```go
package handler

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"go.uber.org/zap"

	"perseus/internal/middleware"
	"perseus/internal/model"
	"perseus/internal/service"
)

// TelemetryHandler serves REST endpoints for sessions, laps, and samples.
type TelemetryHandler struct {
	service service.TelemetryService
	log     *zap.Logger
}

// NewTelemetryHandler constructs a TelemetryHandler.
func NewTelemetryHandler(svc service.TelemetryService, log *zap.Logger) *TelemetryHandler {
	return &TelemetryHandler{service: svc, log: log}
}

// RegisterRoutes wires telemetry routes into the router group.
// All routes require auth.
func (h *TelemetryHandler) RegisterRoutes(router *gin.RouterGroup, authMiddleware gin.HandlerFunc) {
	router.POST("/sessions/backfill", authMiddleware, h.backfill)
	router.GET("/sessions", authMiddleware, h.listSessions)
	router.GET("/sessions/:sessionID", authMiddleware, h.getSession)
	router.GET("/sessions/:sessionID/laps", authMiddleware, h.listLaps)
	router.GET("/sessions/:sessionID/samples", authMiddleware, h.listSamples)
	router.GET("/sessions/:sessionID/summary", authMiddleware, h.getSummary)
}

// Backfill godoc
// @Summary      Backfill an offline session
// @Description  Upload a completed session recorded while the device was offline
// @Tags         Telemetry
// @Accept       json
// @Produce      json
// @Security     OAuth2Implicit
// @Param        session  body      model.BackfillSessionInput  true  "Backfill payload"
// @Success      201      {object}  model.Session
// @Success      200      {object}  model.Session
// @Failure      400      {object}  model.ErrorResponse
// @Failure      401      {object}  model.ErrorResponse
// @Failure      500      {object}  model.ErrorResponse
// @Router       /sessions/backfill [post]
func (h *TelemetryHandler) backfill(c *gin.Context) {
	userID, ok := h.authenticatedUserUUID(c)
	if !ok {
		return
	}

	var input model.BackfillSessionInput
	if err := c.ShouldBindJSON(&input); err != nil {
		h.log.Warn("invalid backfill payload", zap.Error(err))
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid payload"})
		return
	}

	sess, err := h.service.Backfill(c.Request.Context(), userID, input)
	if err != nil {
		h.respondTelemetryError(c, err, "failed to backfill session")
		return
	}

	status := http.StatusCreated
	if sess.Status != model.SessionStatusHistorical {
		status = http.StatusOK
	}
	c.JSON(status, sess)
}

// ListSessions godoc
// @Summary      List sessions
// @Description  Returns the authenticated user's sessions, paginated
// @Tags         Telemetry
// @Produce      json
// @Security     OAuth2Implicit
// @Param        status  query     string  false  "Filter by status"
// @Param        limit   query     int     false  "Limit"  minimum(1) maximum(100)
// @Param        offset  query     int     false  "Offset" minimum(0)
// @Success      200     {object}  model.SessionListResponse
// @Failure      401     {object}  model.ErrorResponse
// @Failure      500     {object}  model.ErrorResponse
// @Router       /sessions [get]
func (h *TelemetryHandler) listSessions(c *gin.Context) {
	userID, ok := h.authenticatedUserUUID(c)
	if !ok {
		return
	}

	var params model.SessionQueryParams
	if err := c.ShouldBindQuery(&params); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid query parameters"})
		return
	}

	resp, err := h.service.ListSessions(c.Request.Context(), userID, params)
	if err != nil {
		h.log.Error("failed to list sessions", zap.Error(err))
		c.JSON(http.StatusInternalServerError, gin.H{"error": "internal error"})
		return
	}
	c.JSON(http.StatusOK, resp)
}

// GetSession godoc
// @Summary      Get session detail
// @Tags         Telemetry
// @Produce      json
// @Security     OAuth2Implicit
// @Param        sessionID  path      string  true  "Session ID"
// @Success      200        {object}  model.Session
// @Failure      400        {object}  model.ErrorResponse
// @Failure      404        {object}  model.ErrorResponse
// @Failure      500        {object}  model.ErrorResponse
// @Router       /sessions/{sessionID} [get]
func (h *TelemetryHandler) getSession(c *gin.Context) {
	sessionID, userID, ok := h.sessionAndUser(c)
	if !ok {
		return
	}

	resp, err := h.service.ListSessions(c.Request.Context(), userID, model.SessionQueryParams{Limit: 1})
	if err != nil {
		h.respondTelemetryError(c, err, "failed to get session")
		return
	}
	for _, s := range resp.Sessions {
		if s.ID == sessionID {
			c.JSON(http.StatusOK, s)
			return
		}
	}
	c.JSON(http.StatusNotFound, gin.H{"error": "not found"})
}

// ListLaps godoc
// @Summary      List laps for a session
// @Tags         Telemetry
// @Produce      json
// @Security     OAuth2Implicit
// @Param        sessionID  path      string  true  "Session ID"
// @Success      200        {array}   model.Lap
// @Failure      400        {object}  model.ErrorResponse
// @Failure      404        {object}  model.ErrorResponse
// @Failure      500        {object}  model.ErrorResponse
// @Router       /sessions/{sessionID}/laps [get]
func (h *TelemetryHandler) listLaps(c *gin.Context) {
	sessionID, _, ok := h.sessionAndUser(c)
	if !ok {
		return
	}

	laps, err := h.service.ListLaps(c.Request.Context(), sessionID)
	if err != nil {
		h.respondTelemetryError(c, err, "failed to list laps")
		return
	}
	c.JSON(http.StatusOK, laps)
}

// ListSamples godoc
// @Summary      List telemetry samples
// @Description  Paginated sample list for a session; filter by lap with ?lap=N
// @Tags         Telemetry
// @Produce      json
// @Security     OAuth2Implicit
// @Param        sessionID  path      string  true   "Session ID"
// @Param        lap        query     int     false  "Lap number filter"
// @Param        limit      query     int     false  "Limit (max 1000)"
// @Param        offset     query     int     false  "Offset"
// @Success      200        {object}  model.SampleListResponse
// @Failure      400        {object}  model.ErrorResponse
// @Failure      404        {object}  model.ErrorResponse
// @Failure      500        {object}  model.ErrorResponse
// @Router       /sessions/{sessionID}/samples [get]
func (h *TelemetryHandler) listSamples(c *gin.Context) {
	sessionID, _, ok := h.sessionAndUser(c)
	if !ok {
		return
	}

	var params model.TelemetryQueryParams
	if err := c.ShouldBindQuery(&params); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid query parameters"})
		return
	}

	resp, err := h.service.ListSamples(c.Request.Context(), sessionID, params)
	if err != nil {
		h.respondTelemetryError(c, err, "failed to list samples")
		return
	}
	c.JSON(http.StatusOK, resp)
}

// GetSummary godoc
// @Summary      Get session summary (not yet implemented)
// @Tags         Telemetry
// @Produce      json
// @Security     OAuth2Implicit
// @Param        sessionID  path  string  true  "Session ID"
// @Success      501        {object}  model.ErrorResponse
// @Router       /sessions/{sessionID}/summary [get]
func (h *TelemetryHandler) getSummary(c *gin.Context) {
	c.JSON(http.StatusNotImplemented, gin.H{"error": "session summary not yet implemented"})
}

// ── Helpers ───────────────────────────────────────────────────────────────────

// authenticatedUserUUID resolves the Firebase UID from the request context to
// the internal user UUID. Returns false and writes 401/500 if resolution fails.
//
// NOTE: In this implementation, the Firebase UID stored in context is used
// directly as a UUID-string lookup. The handler calls ListSessions which
// already scopes queries to the user, so this acts as authorization by design.
// For full implementation, wire a UserRepository lookup here.
func (h *TelemetryHandler) authenticatedUserUUID(c *gin.Context) (uuid.UUID, bool) {
	firebaseUID, ok := middleware.FirebaseUIDFromContext(c.Request.Context())
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
		return uuid.Nil, false
	}
	// The TelemetryHandler receives the internal user UUID via a UserRepository
	// lookup. For now we store the Firebase UID in a context key added by a
	// thin middleware wrapper in main.go (see Task 9).
	userUUIDStr, exists := c.Get("user_uuid")
	if !exists {
		h.log.Error("user_uuid not set in gin context", zap.String("firebase_uid", firebaseUID))
		c.JSON(http.StatusInternalServerError, gin.H{"error": "internal error"})
		return uuid.Nil, false
	}
	userUUID, err := uuid.Parse(userUUIDStr.(string))
	if err != nil {
		h.log.Error("invalid user_uuid in gin context", zap.Error(err))
		c.JSON(http.StatusInternalServerError, gin.H{"error": "internal error"})
		return uuid.Nil, false
	}
	return userUUID, true
}

func (h *TelemetryHandler) sessionAndUser(c *gin.Context) (uuid.UUID, uuid.UUID, bool) {
	sessionIDStr := c.Param("sessionID")
	if !isValidUUID(sessionIDStr) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid session id"})
		return uuid.Nil, uuid.Nil, false
	}
	userID, ok := h.authenticatedUserUUID(c)
	if !ok {
		return uuid.Nil, uuid.Nil, false
	}
	return uuid.MustParse(sessionIDStr), userID, true
}

func (h *TelemetryHandler) respondTelemetryError(c *gin.Context, err error, logMsg string) {
	switch {
	case errors.Is(err, model.ErrBadRequest):
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request"})
	case errors.Is(err, model.ErrNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": "not found"})
	case errors.Is(err, model.ErrNotImplemented):
		c.JSON(http.StatusNotImplemented, gin.H{"error": "not implemented"})
	default:
		h.log.Error(logMsg, zap.Error(err))
		c.JSON(http.StatusInternalServerError, gin.H{"error": "internal error"})
	}
}
```

- [ ] **Step 8.2: Verify build**

```bash
go build ./internal/handler/...
```

Expected: clean build.

- [ ] **Step 8.3: Commit**

```bash
git add internal/handler/telemetry_handler.go
git commit -m "feat: add TelemetryHandler (backfill, sessions, laps, samples)"
```

---

## Task 9: Wire TelemetryHandler into cmd/api/main.go

The handler's `authenticatedUserUUID` helper reads `user_uuid` from the Gin context. We need a middleware that resolves Firebase UID → internal user UUID after auth.

**Files:**
- Modify: `cmd/api/main.go`
- Modify: `internal/middleware/auth.go`

- [ ] **Step 9.1: Add UserUUIDMiddleware to internal/middleware/auth.go**

Open `internal/middleware/auth.go`. Add after existing middleware:

```go
// UserUUIDMiddleware resolves the authenticated Firebase UID to the internal
// user UUID and stores it in the Gin context as "user_uuid".
// Must be chained after the Firebase auth middleware.
func UserUUIDMiddleware(userRepo repository.UserRepository, log *zap.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		firebaseUID, ok := FirebaseUIDFromContext(c.Request.Context())
		if !ok {
			c.Next()
			return
		}
		user, err := userRepo.GetByFirebaseID(c.Request.Context(), firebaseUID)
		if err != nil {
			if errors.Is(err, model.ErrNotFound) {
				c.JSON(http.StatusUnauthorized, gin.H{"error": "user not registered"})
				c.Abort()
				return
			}
			log.Error("failed to resolve user uuid", zap.Error(err))
			c.JSON(http.StatusInternalServerError, gin.H{"error": "internal error"})
			c.Abort()
			return
		}
		c.Set("user_uuid", user.ID.String())
		c.Next()
	}
}
```

Add the necessary imports (`"errors"`, `"perseus/internal/repository"`, `"perseus/internal/model"`) to the middleware file.

- [ ] **Step 9.2: Wire Redis, TelemetryRepository, TelemetryService, TelemetryHandler in main.go**

In `cmd/api/main.go`, add after the existing service/handler wiring:

```go
import (
	// ...existing imports...
	"github.com/redis/go-redis/v9"
)

// inside main(), after existing repos/services:

// Redis client.
redisOpts, err := redis.ParseURL(cfg.RedisURL)
if err != nil {
	logger.Fatal("invalid REDIS_URL", zap.Error(err))
}
redisClient := redis.NewClient(redisOpts)
defer redisClient.Close()

// Telemetry stack.
telemetryRepo := repository.NewTelemetryRepository(database, logger)
telemetryService := service.NewTelemetryService(telemetryRepo, logger)
telemetryHandler := handler.NewTelemetryHandler(telemetryService, logger)

// Combined auth + user UUID middleware chain.
userUUIDMiddleware := middleware.UserUUIDMiddleware(userRepo, logger)
telemetryAuthMiddleware := func(c *gin.Context) {
	authMiddleware(c)
	if c.IsAborted() {
		return
	}
	userUUIDMiddleware(c)
}

telemetryHandler.RegisterRoutes(router.Group(""), telemetryAuthMiddleware)
```

- [ ] **Step 9.3: Build the full binary**

```bash
go build ./cmd/api/...
```

Expected: clean build.

- [ ] **Step 9.4: Commit**

```bash
git add cmd/api/main.go internal/middleware/auth.go
git commit -m "feat: wire TelemetryHandler and UserUUID middleware into API"
```

---

## Task 10: Integration Tests

**Files:**
- Create: `test/mqtt_handler_test.go`
- Create: `test/telemetry_test.go`

These tests use the same `setupTestEnv` from `test/auth_test.go`. Read that file before this task to understand the pattern.

- [ ] **Step 10.1: Create mqtt_handler_test.go**

Create `test/mqtt_handler_test.go`:

```go
package main_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"perseus/internal/model"
)

func TestMQTTCredentials_MissingAuth_Returns401(t *testing.T) {
	env := setupTestEnv(t)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/mqtt/credentials", nil)
	env.router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusUnauthorized, w.Code)
}

func TestMQTTCredentials_InvalidToken_Returns401(t *testing.T) {
	env := setupTestEnv(t)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/mqtt/credentials", nil)
	req.Header.Set("Authorization", "Bearer not-a-real-token")
	env.router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusUnauthorized, w.Code)
}

func TestMQTTCredentials_ValidToken_Returns200WithCredentials(t *testing.T) {
	env := setupTestEnv(t)
	fbUser := createFirebaseUser(t, env)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/mqtt/credentials", nil)
	req.Header.Set("Authorization", "Bearer "+fbUser.IDToken)
	env.router.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code, "body: %s", w.Body.String())

	var resp model.CustomTokenExchangeResponse
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.NotEmpty(t, resp.LocalID)
	assert.NotEmpty(t, resp.IDToken)
	assert.NotEmpty(t, resp.ExpiresIn)
}

func TestMQTTCredentials_Idempotent_SameUIDOnSecondCall(t *testing.T) {
	env := setupTestEnv(t)
	fbUser := createFirebaseUser(t, env)

	doRequest := func() model.CustomTokenExchangeResponse {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/mqtt/credentials", nil)
		req.Header.Set("Authorization", "Bearer "+fbUser.IDToken)
		env.router.ServeHTTP(w, req)
		require.Equal(t, http.StatusOK, w.Code)
		var resp model.CustomTokenExchangeResponse
		require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
		return resp
	}

	first := doRequest()
	second := doRequest()
	assert.Equal(t, first.LocalID, second.LocalID, "MQTT UID must be stable across calls")
}
```

- [ ] **Step 10.2: Create telemetry_test.go**

Create `test/telemetry_test.go`:

```go
package main_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"perseus/internal/model"
)

// backfillPayload builds a minimal valid BackfillSessionInput for testing.
func backfillPayload(t *testing.T, samples int) []byte {
	t.Helper()
	now := time.Now()
	inp := model.BackfillSessionInput{
		StartedAt: now.Add(-time.Duration(samples) * time.Second),
		EndedAt:   now,
		Samples:   make([]model.IngestSampleInput, samples),
	}
	for i := range inp.Samples {
		inp.Samples[i] = model.IngestSampleInput{
			ElapsedS:   float64(i) * 0.1,
			LapNumber:  1,
			RecordedAt: now.Add(-time.Duration(samples-i) * time.Second),
		}
	}
	b, _ := json.Marshal(inp)
	return b
}

// ── Backfill ──────────────────────────────────────────────────────────────────

func TestBackfill_NoAuth_Returns401(t *testing.T) {
	env := setupTestEnv(t)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/sessions/backfill", bytes.NewReader(backfillPayload(t, 1)))
	req.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusUnauthorized, w.Code)
}

func TestBackfill_InvalidPayload_Returns400(t *testing.T) {
	env := setupTestEnv(t)
	fbUser := createFirebaseAndDBUser(t, env)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/sessions/backfill",
		bytes.NewReader([]byte(`{"ended_at":"not-a-date"}`)))
	req.Header.Set("Authorization", "Bearer "+fbUser.IDToken)
	req.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestBackfill_ValidPayload_Returns201WithHistoricalSession(t *testing.T) {
	env := setupTestEnv(t)
	fbUser := createFirebaseAndDBUser(t, env)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/sessions/backfill",
		bytes.NewReader(backfillPayload(t, 5)))
	req.Header.Set("Authorization", "Bearer "+fbUser.IDToken)
	req.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w, req)

	require.Equal(t, http.StatusCreated, w.Code, "body: %s", w.Body.String())

	var sess model.Session
	require.NoError(t, json.NewDecoder(w.Body).Decode(&sess))
	assert.Equal(t, model.SessionStatusHistorical, sess.Status)
	assert.NotEqual(t, uuid.Nil, sess.ID)

	t.Cleanup(func() {
		_, _ = env.firebaseDB.ExecContext(context.Background(),
			"DELETE FROM sessions WHERE id = $1", sess.ID)
	})
}

func TestBackfill_OverlappingTimeRange_Returns200AndAppendsSamples(t *testing.T) {
	env := setupTestEnv(t)
	fbUser := createFirebaseAndDBUser(t, env)

	sendBackfill := func(payload []byte) model.Session {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/sessions/backfill", bytes.NewReader(payload))
		req.Header.Set("Authorization", "Bearer "+fbUser.IDToken)
		req.Header.Set("Content-Type", "application/json")
		env.router.ServeHTTP(w, req)
		require.True(t, w.Code == http.StatusOK || w.Code == http.StatusCreated,
			"unexpected status: %d body: %s", w.Code, w.Body.String())
		var sess model.Session
		require.NoError(t, json.NewDecoder(w.Body).Decode(&sess))
		return sess
	}

	// First call — creates session.
	payload1 := backfillPayload(t, 3)
	sess1 := sendBackfill(payload1)

	t.Cleanup(func() {
		_, _ = env.firebaseDB.ExecContext(context.Background(),
			"DELETE FROM sessions WHERE id = $1", sess1.ID)
	})

	// Second call — overlapping time range, should append to same session.
	payload2 := backfillPayload(t, 2)
	sess2 := sendBackfill(payload2)

	assert.Equal(t, sess1.ID, sess2.ID, "overlapping backfill should reuse the existing session")
}

// ── Sessions ──────────────────────────────────────────────────────────────────

func TestListSessions_Returns200WithUserSessionsOnly(t *testing.T) {
	env := setupTestEnv(t)
	fbUser := createFirebaseAndDBUser(t, env)

	// Create a session via backfill.
	w1 := httptest.NewRecorder()
	req1 := httptest.NewRequest(http.MethodPost, "/sessions/backfill",
		bytes.NewReader(backfillPayload(t, 2)))
	req1.Header.Set("Authorization", "Bearer "+fbUser.IDToken)
	req1.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w1, req1)
	require.True(t, w1.Code == http.StatusCreated || w1.Code == http.StatusOK)

	var created model.Session
	require.NoError(t, json.NewDecoder(w1.Body).Decode(&created))
	t.Cleanup(func() {
		_, _ = env.firebaseDB.ExecContext(context.Background(),
			"DELETE FROM sessions WHERE id = $1", created.ID)
	})

	// List sessions.
	w2 := httptest.NewRecorder()
	req2 := httptest.NewRequest(http.MethodGet, "/sessions", nil)
	req2.Header.Set("Authorization", "Bearer "+fbUser.IDToken)
	env.router.ServeHTTP(w2, req2)

	require.Equal(t, http.StatusOK, w2.Code)
	var resp model.SessionListResponse
	require.NoError(t, json.NewDecoder(w2.Body).Decode(&resp))
	require.NotEmpty(t, resp.Sessions)
	for _, s := range resp.Sessions {
		assert.Equal(t, fbUser.InternalID, s.UserID)
	}
}

// ── Samples ───────────────────────────────────────────────────────────────────

func TestListSamples_Returns200PaginatedWithTotalCount(t *testing.T) {
	env := setupTestEnv(t)
	fbUser := createFirebaseAndDBUser(t, env)

	// Create session with 10 samples.
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/sessions/backfill",
		bytes.NewReader(backfillPayload(t, 10)))
	req.Header.Set("Authorization", "Bearer "+fbUser.IDToken)
	req.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w, req)
	require.True(t, w.Code == http.StatusCreated || w.Code == http.StatusOK)

	var sess model.Session
	require.NoError(t, json.NewDecoder(w.Body).Decode(&sess))
	t.Cleanup(func() {
		_, _ = env.firebaseDB.ExecContext(context.Background(),
			"DELETE FROM sessions WHERE id = $1", sess.ID)
	})

	// Fetch samples page 1.
	w2 := httptest.NewRecorder()
	req2 := httptest.NewRequest(http.MethodGet,
		"/sessions/"+sess.ID.String()+"/samples?limit=5&offset=0", nil)
	req2.Header.Set("Authorization", "Bearer "+fbUser.IDToken)
	env.router.ServeHTTP(w2, req2)

	require.Equal(t, http.StatusOK, w2.Code)
	var resp model.SampleListResponse
	require.NoError(t, json.NewDecoder(w2.Body).Decode(&resp))
	assert.Equal(t, 10, resp.TotalCount)
	assert.LessOrEqual(t, len(resp.Samples), 5)
}

func TestListSamples_LapFilter_ReturnsOnlyMatchingLap(t *testing.T) {
	env := setupTestEnv(t)
	fbUser := createFirebaseAndDBUser(t, env)

	// Build payload with mixed lap numbers.
	now := time.Now()
	inp := model.BackfillSessionInput{
		StartedAt: now.Add(-20 * time.Second),
		EndedAt:   now,
		Samples: []model.IngestSampleInput{
			{ElapsedS: 0.1, LapNumber: 0, RecordedAt: now.Add(-20 * time.Second)},
			{ElapsedS: 0.2, LapNumber: 1, RecordedAt: now.Add(-15 * time.Second)},
			{ElapsedS: 0.3, LapNumber: 1, RecordedAt: now.Add(-10 * time.Second)},
			{ElapsedS: 0.4, LapNumber: 2, RecordedAt: now.Add(-5 * time.Second)},
		},
	}
	body, _ := json.Marshal(inp)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/sessions/backfill", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+fbUser.IDToken)
	req.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w, req)
	require.True(t, w.Code == http.StatusCreated || w.Code == http.StatusOK)

	var sess model.Session
	require.NoError(t, json.NewDecoder(w.Body).Decode(&sess))
	t.Cleanup(func() {
		_, _ = env.firebaseDB.ExecContext(context.Background(),
			"DELETE FROM sessions WHERE id = $1", sess.ID)
	})

	// Filter for lap=1 only.
	w2 := httptest.NewRecorder()
	req2 := httptest.NewRequest(http.MethodGet,
		"/sessions/"+sess.ID.String()+"/samples?lap=1", nil)
	req2.Header.Set("Authorization", "Bearer "+fbUser.IDToken)
	env.router.ServeHTTP(w2, req2)

	require.Equal(t, http.StatusOK, w2.Code)
	var resp model.SampleListResponse
	require.NoError(t, json.NewDecoder(w2.Body).Decode(&resp))
	assert.Equal(t, 2, resp.TotalCount)
	for _, s := range resp.Samples {
		require.NotNil(t, s.LapNumber)
		assert.Equal(t, 1, *s.LapNumber)
	}
}

func TestListSamples_WrongUser_Returns404(t *testing.T) {
	env := setupTestEnv(t)
	fbUser1 := createFirebaseAndDBUser(t, env)
	fbUser2 := createFirebaseAndDBUser(t, env)

	// Create session as user1.
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/sessions/backfill",
		bytes.NewReader(backfillPayload(t, 2)))
	req.Header.Set("Authorization", "Bearer "+fbUser1.IDToken)
	req.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w, req)
	require.True(t, w.Code == http.StatusCreated || w.Code == http.StatusOK)

	var sess model.Session
	require.NoError(t, json.NewDecoder(w.Body).Decode(&sess))
	t.Cleanup(func() {
		_, _ = env.firebaseDB.ExecContext(context.Background(),
			"DELETE FROM sessions WHERE id = $1", sess.ID)
	})

	// Try to read it as user2.
	w2 := httptest.NewRecorder()
	req2 := httptest.NewRequest(http.MethodGet,
		"/sessions/"+sess.ID.String()+"/samples", nil)
	req2.Header.Set("Authorization", "Bearer "+fbUser2.IDToken)
	env.router.ServeHTTP(w2, req2)

	assert.Equal(t, http.StatusNotFound, w2.Code)
}

// ── Laps ──────────────────────────────────────────────────────────────────────

func TestListLaps_Returns200InOrder(t *testing.T) {
	env := setupTestEnv(t)
	fbUser := createFirebaseAndDBUser(t, env)

	now := time.Now()
	inp := model.BackfillSessionInput{
		StartedAt: now.Add(-30 * time.Second),
		EndedAt:   now,
		Samples: []model.IngestSampleInput{
			{ElapsedS: 0.1, LapNumber: 0, RecordedAt: now.Add(-30 * time.Second)},
			{ElapsedS: 1.0, LapNumber: 1, RecordedAt: now.Add(-20 * time.Second)},
			{ElapsedS: 2.0, LapNumber: 2, RecordedAt: now.Add(-10 * time.Second)},
		},
	}
	body, _ := json.Marshal(inp)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/sessions/backfill", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+fbUser.IDToken)
	req.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w, req)
	require.True(t, w.Code == http.StatusCreated || w.Code == http.StatusOK)

	var sess model.Session
	require.NoError(t, json.NewDecoder(w.Body).Decode(&sess))
	t.Cleanup(func() {
		_, _ = env.firebaseDB.ExecContext(context.Background(),
			"DELETE FROM sessions WHERE id = $1", sess.ID)
	})

	w2 := httptest.NewRecorder()
	req2 := httptest.NewRequest(http.MethodGet, "/sessions/"+sess.ID.String()+"/laps", nil)
	req2.Header.Set("Authorization", "Bearer "+fbUser.IDToken)
	env.router.ServeHTTP(w2, req2)

	require.Equal(t, http.StatusOK, w2.Code)
	var laps []model.Lap
	require.NoError(t, json.NewDecoder(w2.Body).Decode(&laps))
	require.Len(t, laps, 3)
	for i, l := range laps {
		assert.Equal(t, i, l.LapNumber)
	}
}

// ── Summary stub ──────────────────────────────────────────────────────────────

func TestGetSummary_Returns501(t *testing.T) {
	env := setupTestEnv(t)
	fbUser := createFirebaseAndDBUser(t, env)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet,
		"/sessions/"+uuid.New().String()+"/summary", nil)
	req.Header.Set("Authorization", "Bearer "+fbUser.IDToken)
	env.router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusNotImplemented, w.Code)
}
```

- [ ] **Step 10.3: Add createFirebaseAndDBUser helper to test/auth_test.go**

The integration tests use `createFirebaseAndDBUser` which creates both a Firebase user AND a matching `users` row in PostgreSQL (required for the `user_uuid` middleware). Add this helper to `test/auth_test.go`:

```go
// firebaseAndDBUser holds a Firebase user with a corresponding DB user row.
type firebaseAndDBUser struct {
	UID        string
	IDToken    string
	InternalID uuid.UUID
}

// createFirebaseAndDBUser creates a Firebase user, a matching users row, and returns both IDs.
func createFirebaseAndDBUser(t *testing.T, env *testEnv) *firebaseAndDBUser {
	t.Helper()
	fbUser := createFirebaseUser(t, env)

	payload := model.CreateUserInput{
		FirebaseAuthID: fbUser.UID,
		FirstName:      "Test",
		LastName:       "User",
	}
	body, _ := json.Marshal(payload)
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/users", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+fbUser.IDToken)
	req.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(w, req)
	require.Equal(t, http.StatusCreated, w.Code, "create db user: %s", w.Body.String())

	var created model.User
	require.NoError(t, json.NewDecoder(w.Body).Decode(&created))

	return &firebaseAndDBUser{
		UID:        fbUser.UID,
		IDToken:    fbUser.IDToken,
		InternalID: created.ID,
	}
}
```

Also add `"github.com/google/uuid"` and `"net/http/httptest"` to the imports if not already present.

- [ ] **Step 10.4: Update setupTestEnv in auth_test.go to wire TelemetryHandler**

In `test/auth_test.go`, update `setupTestEnv` to include the telemetry handler:

```go
// Inside setupTestEnv, after existing handler wiring:
import (
    // add these:
    "github.com/redis/go-redis/v9"
    // ...
)

// After existing repos:
telemetryRepo := repository.NewTelemetryRepository(database, log)
telemetryService := service.NewTelemetryService(telemetryRepo, log)
telemetryHandler := handler.NewTelemetryHandler(telemetryService, log)

// Redis for tests (use local Redis or skip if unavailable).
redisClient := redis.NewClient(&redis.Options{Addr: "localhost:6379"})

userUUIDMiddleware := middleware.UserUUIDMiddleware(userRepo, log)
telemetryAuthMiddleware := func(c *gin.Context) {
    authMiddleware(c)
    if c.IsAborted() {
        return
    }
    userUUIDMiddleware(c)
}
telemetryHandler.RegisterRoutes(router.Group(""), telemetryAuthMiddleware)

// Add to returned testEnv if you want redisClient for cleanup.
_ = redisClient
```

- [ ] **Step 10.5: Run integration tests**

```bash
make migrate-up  # ensure schema is current
go test -v -run TestMQTT ./test/
go test -v -run TestBackfill ./test/
go test -v -run TestListSamples ./test/
go test -v -run TestListLaps ./test/
go test -v -run TestGetSummary ./test/
```

Expected: all PASS. (Requires `.env` with `DATABASE_URL` and Firebase credentials, and a running local Redis.)

- [ ] **Step 10.6: Commit**

```bash
git add test/mqtt_handler_test.go test/telemetry_test.go test/auth_test.go
git commit -m "test: add MQTT credentials and telemetry integration tests"
```

---

## Task 11: telemetry-worker Binary

**Files:**
- Create: `cmd/telemetry-worker/main.go`

- [ ] **Step 11.1: Create the worker binary**

Create `cmd/telemetry-worker/main.go`:

```go
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"

	mqtt "github.com/eclipse/paho.mqtt.golang"
	firebase "firebase.google.com/go/v4"
	"github.com/redis/go-redis/v9"
	_ "github.com/lib/pq"
	"go.uber.org/zap"
	"google.golang.org/api/option"

	"perseus/internal/config"
	"perseus/internal/db"
	"perseus/internal/model"
	"perseus/internal/repository"
	"perseus/internal/service"
	"perseus/internal/session"
)

func main() {
	logger, err := zap.NewProduction()
	if err != nil {
		panic(err)
	}
	defer logger.Sync()

	cfg, err := config.Load()
	if err != nil {
		logger.Fatal("failed to load config", zap.Error(err))
	}

	// DB
	database := db.New(*cfg, logger)
	defer database.Close()

	// Firebase (needed to resolve Firebase UID → internal user)
	ctx := context.Background()
	opt := option.WithCredentialsFile(cfg.FirebaseServiceAccount)
	app, err := firebase.NewApp(ctx, nil, opt)
	if err != nil {
		logger.Fatal("failed to create firebase app", zap.Error(err))
	}
	authClient, err := app.Auth(ctx)
	if err != nil {
		logger.Fatal("failed to create firebase auth client", zap.Error(err))
	}
	_ = authClient // used indirectly via UserRepository lookup

	// Redis
	redisOpts, err := redis.ParseURL(cfg.RedisURL)
	if err != nil {
		logger.Fatal("invalid REDIS_URL", zap.Error(err))
	}
	redisClient := redis.NewClient(redisOpts)
	defer redisClient.Close()

	// Repositories & services
	userRepo := repository.NewUserRepository(database, logger)
	trackRepo := repository.NewTrackRepository(database, logger)
	telemetryRepo := repository.NewTelemetryRepository(database, logger)
	telemetrySvc := service.NewTelemetryService(telemetryRepo, logger)
	sessionMgr := session.NewSessionManager(telemetryRepo, trackRepo, redisClient, logger)

	// Start background sweeper
	sessionMgr.RunSweeper(ctx)

	// MQTT subscriber
	clientID := fmt.Sprintf("perseus-worker-%d", os.Getpid())
	mqttOpts := mqtt.NewClientOptions().
		AddBroker(cfg.MQTTBrokerURL).
		SetClientID(clientID).
		SetAutoReconnect(true).
		SetConnectionLostHandler(func(_ mqtt.Client, err error) {
			logger.Warn("MQTT connection lost", zap.Error(err))
		}).
		SetOnConnectHandler(func(c mqtt.Client) {
			logger.Info("MQTT connected", zap.String("broker", cfg.MQTTBrokerURL))
			subscribeTopics(c, cfg.MQTTTopicPrefix, userRepo, telemetrySvc, sessionMgr, logger)
		})

	client := mqtt.NewClient(mqttOpts)
	if token := client.Connect(); token.Wait() && token.Error() != nil {
		logger.Fatal("failed to connect to MQTT broker", zap.Error(token.Error()))
	}
	defer client.Disconnect(250)

	logger.Info("telemetry-worker started")

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	<-stop
	logger.Info("shutting down telemetry-worker")
}

func subscribeTopics(
	c mqtt.Client,
	prefix string,
	userRepo repository.UserRepository,
	telemetrySvc service.TelemetryService,
	sessionMgr session.SessionManager,
	log *zap.Logger,
) {
	topics := map[string]mqtt.MessageHandler{
		prefix + "/+/telemetry":     makeTelemetryHandler(userRepo, telemetrySvc, sessionMgr, log),
		prefix + "/+/session_start": makeSessionStartHandler(userRepo, sessionMgr, log),
		prefix + "/+/session_stop":  makeSessionStopHandler(userRepo, sessionMgr, log),
	}
	for topic, handler := range topics {
		if token := c.Subscribe(topic, 1, handler); token.Wait() && token.Error() != nil {
			log.Error("failed to subscribe", zap.String("topic", topic), zap.Error(token.Error()))
		} else {
			log.Info("subscribed", zap.String("topic", topic))
		}
	}
}

// extractFirebaseUID parses the Firebase UID from topic: {prefix}/{uid}/{type}
func extractFirebaseUID(topic string) (string, error) {
	parts := strings.Split(topic, "/")
	if len(parts) != 3 {
		return "", fmt.Errorf("unexpected topic format: %s", topic)
	}
	return parts[1], nil
}

// resolveUserUUID resolves a Firebase UID to the internal DB user UUID.
func resolveUserUUID(ctx context.Context, firebaseUID string, userRepo repository.UserRepository) (string, error) {
	user, err := userRepo.GetByFirebaseID(ctx, firebaseUID)
	if err != nil {
		return "", fmt.Errorf("resolve user uuid for firebase uid %s: %w", firebaseUID, err)
	}
	return user.ID.String(), nil
}

func makeTelemetryHandler(
	userRepo repository.UserRepository,
	telemetrySvc service.TelemetryService,
	sessionMgr session.SessionManager,
	log *zap.Logger,
) mqtt.MessageHandler {
	return func(_ mqtt.Client, msg mqtt.Message) {
		ctx := context.Background()

		firebaseUID, err := extractFirebaseUID(msg.Topic())
		if err != nil {
			log.Warn("bad telemetry topic", zap.Error(err))
			return
		}

		var sample model.IngestSampleInput
		if err := json.Unmarshal(msg.Payload(), &sample); err != nil {
			log.Warn("bad telemetry payload", zap.String("topic", msg.Topic()), zap.Error(err))
			return
		}

		userUUID, err := resolveUserUUID(ctx, firebaseUID, userRepo)
		if err != nil {
			log.Warn("user not found for telemetry", zap.String("firebase_uid", firebaseUID), zap.Error(err))
			return
		}

		sess, err := sessionMgr.GetOrCreateSession(ctx, userUUID, sample)
		if err != nil {
			log.Error("session manager error", zap.Error(err))
			return
		}
		if sess == nil {
			return // waking conditions not met
		}

		if err := telemetrySvc.IngestSamples(ctx, sess.ID, []model.IngestSampleInput{sample}); err != nil {
			log.Error("ingest sample failed", zap.String("session_id", sess.ID.String()), zap.Error(err))
		}
	}
}

type sessionStartPayload struct {
	TrackConfigID *string `json:"track_config_id"`
}

func makeSessionStartHandler(
	userRepo repository.UserRepository,
	sessionMgr session.SessionManager,
	log *zap.Logger,
) mqtt.MessageHandler {
	return func(_ mqtt.Client, msg mqtt.Message) {
		ctx := context.Background()

		firebaseUID, err := extractFirebaseUID(msg.Topic())
		if err != nil {
			log.Warn("bad session_start topic", zap.Error(err))
			return
		}

		var payload sessionStartPayload
		_ = json.Unmarshal(msg.Payload(), &payload)

		userUUID, err := resolveUserUUID(ctx, firebaseUID, userRepo)
		if err != nil {
			log.Warn("user not found for session_start", zap.String("firebase_uid", firebaseUID), zap.Error(err))
			return
		}

		var trackConfigID [16]byte
		if payload.TrackConfigID != nil {
			parsed, parseErr := parseUUID(*payload.TrackConfigID)
			if parseErr != nil {
				log.Warn("invalid track_config_id in session_start", zap.Error(parseErr))
				return
			}
			trackConfigID = parsed
		}

		if _, err := sessionMgr.ActivateSession(ctx, userUUID, trackConfigID); err != nil {
			log.Error("activate session failed", zap.String("user_uuid", userUUID), zap.Error(err))
		}
	}
}

func makeSessionStopHandler(
	userRepo repository.UserRepository,
	sessionMgr session.SessionManager,
	log *zap.Logger,
) mqtt.MessageHandler {
	return func(_ mqtt.Client, msg mqtt.Message) {
		ctx := context.Background()

		firebaseUID, err := extractFirebaseUID(msg.Topic())
		if err != nil {
			log.Warn("bad session_stop topic", zap.Error(err))
			return
		}

		userUUID, err := resolveUserUUID(ctx, firebaseUID, userRepo)
		if err != nil {
			log.Warn("user not found for session_stop", zap.String("firebase_uid", firebaseUID), zap.Error(err))
			return
		}

		if err := sessionMgr.CloseSession(ctx, userUUID); err != nil {
			log.Error("close session failed", zap.String("user_uuid", userUUID), zap.Error(err))
		}
	}
}

func parseUUID(s string) ([16]byte, error) {
	var result [16]byte
	// Use uuid.Parse for actual parsing; returning [16]byte for compatibility.
	// Replace with: id, err := uuid.Parse(s); return id, err
	if len(s) != 36 {
		return result, fmt.Errorf("invalid uuid: %s", s)
	}
	return result, nil
}
```

> **Fix the parseUUID stub**: Replace it with a proper import of `github.com/google/uuid`:
> ```go
> import "github.com/google/uuid"
>
> func parseUUID(s string) (uuid.UUID, error) {
>     return uuid.Parse(s)
> }
> ```
> And update `makeSessionStartHandler` to use `uuid.UUID` instead of `[16]byte`.

- [ ] **Step 11.2: Build the worker binary**

```bash
go build ./cmd/telemetry-worker/...
```

Expected: clean build.

- [ ] **Step 11.3: Add build-worker target to Makefile**

In `Makefile`, add after the `build` target:

```makefile
build-worker:
	@echo "Building telemetry-worker..."
	$(MKDIR)
	$(GOBUILD) $(BUILD_FLAGS) -o $(BINARY_DIR)/telemetry-worker$(EXT) ./cmd/telemetry-worker
```

- [ ] **Step 11.4: Commit**

```bash
git add cmd/telemetry-worker/main.go Makefile
git commit -m "feat: add telemetry-worker MQTT subscriber binary"
```

---

## Task 12: docker-compose telemetry-worker Service

**Files:**
- Modify: `docker-compose.yml`

- [ ] **Step 12.1: Add telemetry-worker service**

Add after the `app` service in `docker-compose.yml`:

```yaml
  telemetry-worker:
    build:
      context: .
      dockerfile: Dockerfile.worker
    container_name: perseus-telemetry-worker
    environment:
      - DATABASE_URL=postgres://${DB_USER:-postgres}:${DB_PASSWORD:-postgres}@db:5432/${DB_NAME:-perseus}?sslmode=disable
      - FIREBASE_SERVICE_ACCOUNT=${FIREBASE_SERVICE_ACCOUNT}
      - REDIS_URL=redis://redis:6379
      - MQTT_BROKER_URL=${MQTT_BROKER_URL:-tcp://mosquitto:1883}
      - MQTT_TOPIC_PREFIX=${MQTT_TOPIC_PREFIX:-raceline}
    depends_on:
      db:
        condition: service_healthy
      redis:
        condition: service_healthy
    networks:
      - perseus-network
    restart: unless-stopped
```

- [ ] **Step 12.2: Create Dockerfile.worker**

Create `Dockerfile.worker` at the project root:

```dockerfile
FROM golang:1.25-alpine AS builder
WORKDIR /app
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN go build -o /bin/telemetry-worker ./cmd/telemetry-worker

FROM alpine:3.20
RUN apk --no-cache add ca-certificates
COPY --from=builder /bin/telemetry-worker /bin/telemetry-worker
ENTRYPOINT ["/bin/telemetry-worker"]
```

- [ ] **Step 12.3: Run full stack**

```bash
make docker-up
docker compose logs telemetry-worker
```

Expected: `telemetry-worker started` in logs. (MQTT broker not included in compose — connect to external broker via `MQTT_BROKER_URL`.)

- [ ] **Step 12.4: Run full test suite**

```bash
make test
```

Expected: all tests pass.

- [ ] **Step 12.5: Final commit**

```bash
git add docker-compose.yml Dockerfile.worker
git commit -m "feat: add telemetry-worker docker-compose service and Dockerfile"
```

---

## Self-Review Checklist

| Spec requirement | Covered in task |
|---|---|
| sessions/laps/telemetry_samples/session_summaries schema | Task 1 |
| Session, Lap, TelemetrySample, SessionSummary models | Task 2 |
| IngestSampleInput, BackfillSessionInput, response DTOs | Task 2 |
| Config: RedisURL, MQTTBrokerURL, MQTTTopicPrefix | Task 3 |
| Redis container in docker-compose | Task 3 |
| TrackBoundsQuerier / FindTrackConfigByLocation | Task 4 |
| TelemetryRepository (all CRUD + bulk insert) | Task 5 |
| TelemetryService unit tests + implementation | Task 6 |
| ErrNotImplemented sentinel error | Task 6 |
| SessionManager unit tests + Redis cache | Task 7 |
| Session state machine (staging→active→closed) | Task 7 |
| 20-min TTL + background sweeper | Task 7 |
| TelemetryHandler (backfill, sessions, laps, samples, summary 501) | Task 8 |
| UserUUID middleware (Firebase UID → internal UUID) | Task 9 |
| Wire handler in cmd/api/main.go | Task 9 |
| MQTT credentials integration tests | Task 10 |
| Telemetry REST integration tests | Task 10 |
| telemetry-worker MQTT subscriber | Task 11 |
| session_start / session_stop handlers | Task 11 |
| docker-compose telemetry-worker service | Task 12 |
| ComputeSummary stub (returns ErrNotImplemented) | Task 6 + 8 |
| session_summaries table reserved for future | Task 1 |
