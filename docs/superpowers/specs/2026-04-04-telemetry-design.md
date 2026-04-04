# Telemetry Ingestion & Query API — Design Spec

**Date:** 2026-04-04  
**Project:** Perseus (RaceLine backend)  
**Status:** Approved — ready for implementation planning

---

## Overview

Add real-time telemetry ingestion via MQTT and a REST API for querying and backfilling telemetry data. Data format mirrors RaceRender CSV output: GPS, accelerometer (X/Y/Z), and freeform OBD fields per sample. The system organizes data as **sessions → laps → samples**.

---

## Architecture

### Two-Binary Split (Option B)

```
cmd/
  api/main.go                  ← existing; adds TelemetryHandler + backfill routes
  telemetry-worker/main.go     ← new; MQTT subscriber + SessionManager

internal/
  session/
    manager.go                 ← SessionManager impl (Redis cache + DB)
    manager_test.go            ← unit tests (mocked repo + Redis)
  telemetry/
    service.go                 ← TelemetryService impl
    service_test.go            ← unit tests (mocked repository)
    repository.go              ← TelemetryRepository interface + sqlx impl

test/
  mqtt_handler_test.go         ← integration tests for GET /mqtt/credentials
  telemetry_test.go            ← integration tests for REST telemetry endpoints
```

Both binaries share all `internal/` packages. No code duplication.

### Infrastructure Additions

- **Redis 7** container — session cache (`REDIS_URL` env var)
- **telemetry-worker** container — MQTT subscriber binary
- New env vars: `REDIS_URL`, `MQTT_BROKER_URL`, `MQTT_TOPIC_PREFIX`

---

## Database Schema

### Migration: `20260404000001_telemetry_schema.sql`

```sql
-- sessions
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

-- laps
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

-- telemetry_samples
CREATE TABLE telemetry_samples (
    id          UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    session_id  UUID NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
    lap_id      UUID REFERENCES laps(id) ON DELETE SET NULL,
    elapsed_s   FLOAT8 NOT NULL,
    lap_number  INTEGER,          -- denormalized for fast lap-filter queries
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
    obd         JSONB,            -- freeform: {"rpm": 1694.5, "throttle_pct": 30.3, ...}
    recorded_at TIMESTAMPTZ NOT NULL,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX idx_telemetry_session_lap_elapsed ON telemetry_samples(session_id, lap_number, elapsed_s);
CREATE INDEX idx_telemetry_session_recorded_at ON telemetry_samples(session_id, recorded_at);

-- session_summaries (stub — computation logic is a future feature)
CREATE TABLE session_summaries (
    id                UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    session_id        UUID NOT NULL UNIQUE REFERENCES sessions(id) ON DELETE CASCADE,
    best_lap_ms       INTEGER,
    avg_lap_ms        INTEGER,
    top_speed_mph     FLOAT8,
    lap_count         INTEGER,
    total_time_ms     INTEGER,
    top_accel_g       FLOAT8,       -- max resultant G = sqrt(x²+y²+z²)
    sector_times_ms   JSONB,        -- [[s1_ms, s2_ms, ...], ...] per lap
    score_consistency FLOAT8,       -- 0–10
    score_handling    FLOAT8,       -- 0–10
    score_performance FLOAT8,       -- 0–10
    score_overall     FLOAT8,       -- 0–10
    computed_at       TIMESTAMPTZ,
    created_at        TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at        TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
```

---

## Session State Machine

```
[none] ──waking──▶ staging ──session_start──▶ active ──TTL/stop──▶ closed
                                                                ↑
[none] ──backfill────────────────────────────────────▶ historical
```

| Transition | Trigger |
|---|---|
| none → staging | `speed_mph > 15` AND `lat/lng` within a known track's bounds |
| staging → active | Client sends `session_start` MQTT event |
| active → closed | No MQTT data for 20 min (Redis TTL expiry + DB sweeper) OR client sends `session_stop` |
| none → historical | REST backfill with `started_at`/`ended_at` payload |

### Lap Numbering

- `lap_number = 0` — pre-start / paddock (samples before `session_start`)
- `lap_number = 1` — first racing lap
- Lap rows are created on the server when the first sample arrives with a new `lap_number`

### Session Close & Post-Processing

When a session transitions to `closed` (via TTL expiry, `session_stop`, or sweep):
1. Set `ended_at = NOW()`, `status = closed`
2. Close any open lap rows (`ended_at`, `duration_ms`)
3. Enqueue summary computation (stub — `ComputeSummary` returns `ErrNotImplemented` for now)

---

## MQTT Topics

Worker subscribes with wildcards:

| Topic | Direction | Payload |
|---|---|---|
| `raceline/{userID}/telemetry` | device → server | `IngestSampleInput` JSON |
| `raceline/{userID}/session_start` | device → server | `{ "track_config_id": "<uuid>" }` |
| `raceline/{userID}/session_stop` | device → server | `{}` |

---

## Models & DTOs

### Domain Models (internal/model/model.go additions)

```go
type SessionStatus string

const (
    SessionStatusStaging    SessionStatus = "staging"
    SessionStatusActive     SessionStatus = "active"
    SessionStatusClosed     SessionStatus = "closed"
    SessionStatusHistorical SessionStatus = "historical"
)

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

type Lap struct {
    ID         uuid.UUID  `db:"id"          json:"id"`
    SessionID  uuid.UUID  `db:"session_id"  json:"session_id"`
    LapNumber  int        `db:"lap_number"  json:"lap_number"`
    StartedAt  time.Time  `db:"started_at"  json:"started_at"`
    EndedAt    *time.Time `db:"ended_at"    json:"ended_at,omitempty"`
    DurationMS *int       `db:"duration_ms" json:"duration_ms,omitempty"`
    CreatedAt  time.Time  `db:"created_at"  json:"created_at"`
}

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
    OBD        json.RawMessage `db:"obd"         json:"obd,omitempty" swaggertype:"object"`
    RecordedAt time.Time       `db:"recorded_at" json:"recorded_at"`
}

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
```

### Input DTOs

```go
// IngestSampleInput is one telemetry row from the device (MQTT or backfill).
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

// BackfillSessionInput is the REST backfill payload.
type BackfillSessionInput struct {
    TrackConfigID *uuid.UUID          `json:"track_config_id"`
    StartedAt     time.Time           `json:"started_at"  binding:"required"`
    EndedAt       time.Time           `json:"ended_at"    binding:"required"`
    Samples       []IngestSampleInput `json:"samples"     binding:"required,min=1"`
}
```

### Response DTOs

```go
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

---

## Service Interfaces

```go
// TelemetryService handles sample ingestion and reads.
type TelemetryService interface {
    IngestSamples(ctx context.Context, sessionID uuid.UUID, samples []model.IngestSampleInput) error
    Backfill(ctx context.Context, userID uuid.UUID, input model.BackfillSessionInput) (*model.Session, error)
    ListSamples(ctx context.Context, sessionID uuid.UUID, params model.TelemetryQueryParams) (*model.SampleListResponse, error)
    ListLaps(ctx context.Context, sessionID uuid.UUID) ([]model.Lap, error)
    ListSessions(ctx context.Context, userID uuid.UUID, params model.SessionQueryParams) (*model.SessionListResponse, error)
    ComputeSummary(ctx context.Context, sessionID uuid.UUID) (*model.SessionSummary, error) // TODO: not implemented
}

// SessionManager handles session lifecycle for the MQTT ingestion path.
type SessionManager interface {
    GetOrCreateSession(ctx context.Context, userID string, sample model.IngestSampleInput) (*model.Session, error)
    ActivateSession(ctx context.Context, userID string, trackConfigID uuid.UUID) (*model.Session, error)
    CloseSession(ctx context.Context, userID string) error
}
```

---

## REST Endpoints

All routes require Firebase auth. `userID` is always derived from the verified token — never from the request body.

| Method | Path | Description |
|---|---|---|
| `POST` | `/sessions/backfill` | Upload a completed offline session |
| `GET` | `/sessions` | List authenticated user's sessions (paginated) |
| `GET` | `/sessions/:sessionID` | Get session detail |
| `GET` | `/sessions/:sessionID/laps` | List laps for a session |
| `GET` | `/sessions/:sessionID/samples` | List samples (paginated; `?lap=N` optional) |
| `GET` | `/sessions/:sessionID/summary` | Get session summary (stub — returns 501 until implemented) |

### Pagination

Consistent with existing track list pattern:
- Default `limit = 100`, max `limit = 1000` (samples are small rows)
- Response always includes `limit`, `offset`, `total_count`

---

## Redis Cache Design

**Key:** `session:active:{userID}`  
**Value:** JSON `{ "session_id": "<uuid>", "status": "staging|active", "last_seen_at": "<rfc3339>" }`  
**TTL:** 20 minutes (refreshed on every incoming sample)

### SessionManager.GetOrCreateSession logic

The `SessionManager` is constructed with a `TrackBoundsQuerier` interface (satisfied by `TrackRepository`) that exposes a single method: `FindTrackConfigByLocation(ctx, lat, lng float64) (*model.TrackConfig, error)`. This avoids importing the full track service while keeping the dependency explicit and mockable in unit tests.

1. GET `session:active:{userID}` from Redis
2. If found → decode, refresh TTL, return session
3. If missing → query DB for session where `user_id = $1 AND status IN ('staging','active') AND updated_at > NOW() - 20min`
4. If DB hit → repopulate Redis, return session
5. If no DB hit AND `speed_mph > 15` → call `FindTrackConfigByLocation(lat, lng)`:
   - If a track config is found → INSERT new `staging` session with that `track_config_id`, SET Redis key
   - If no matching track → return nil (no session created)
6. If `speed_mph <= 15` → return nil (waking threshold not met)

### Session Close Sweep

A goroutine in the telemetry-worker runs every 5 minutes:
- Finds sessions where `status IN ('staging','active') AND updated_at < NOW() - 20min`
- Closes each: `status = closed`, `ended_at = NOW()`, closes open laps
- Deletes Redis key

---

## Backfill Overlap Logic

```
1. SELECT sessions WHERE user_id = $1
     AND started_at <= $endedAt
     AND (ended_at IS NULL OR ended_at >= $startedAt)
     AND status != 'historical'
2. If found → append samples to existing session
3. If not found → INSERT session with status = 'historical', then insert samples
```

---

## Testing Plan

### Unit Tests

**`internal/session/manager_test.go`** — table-driven, parallel, mocked DB + Redis interface:
- Waking trigger: speed below threshold → no session created
- Waking trigger: speed > 15 + within bounds → staging session created
- Waking trigger: speed > 15 + outside all track bounds → no session created
- GetOrCreateSession: Redis hit → returns cached session without DB call
- GetOrCreateSession: Redis miss, DB hit → repopulates cache
- ActivateSession: staging → active, Redis updated
- CloseSession: active → closed, Redis key deleted
- CloseSession: no active session → returns ErrNotFound

**`internal/telemetry/service_test.go`** — table-driven, parallel, mocked TelemetryRepository:
- IngestSamples: new lap_number → lap row created
- IngestSamples: existing lap_number → no duplicate lap row
- Backfill: overlapping session → samples appended
- Backfill: no overlap → historical session created
- Backfill: EndedAt before StartedAt → ErrBadRequest
- Backfill: empty samples → ErrBadRequest
- ListSamples: lap filter applied correctly
- ListSamples: pagination clamp (limit > 1000 → 1000)

### Integration Tests

**`test/mqtt_handler_test.go`** — real Firebase + real DB:
- `GET /mqtt/credentials` missing auth → 401
- `GET /mqtt/credentials` invalid token → 401
- `GET /mqtt/credentials` valid token → 200, returns `localId` + `idToken` + `expiresIn`
- `GET /mqtt/credentials` idempotent: second call returns credentials for same MQTT UID

**`test/telemetry_test.go`** — real DB + real Redis:
- `POST /sessions/backfill` no auth → 401
- `POST /sessions/backfill` invalid payload (missing started_at) → 400
- `POST /sessions/backfill` valid → 201, session created with status=historical
- `POST /sessions/backfill` overlapping time range → 200, samples appended to existing session
- `GET /sessions` → 200, returns user's sessions only
- `GET /sessions/:id/samples` → 200, paginated, correct total_count
- `GET /sessions/:id/samples?lap=1` → 200, only lap 1 samples
- `GET /sessions/:id/samples` wrong user → 404
- `GET /sessions/:id/laps` → 200, laps in order
- `GET /sessions/:id/summary` → 501 (not yet implemented)

---

## Future Work (not in this implementation)

- `ComputeSummary` implementation: best lap, avg lap, top speed, top G, sector times, consistency/handling/performance/overall scores (0–10)
- Sector time detection using `split_lines` geometry from `track_configs`
- Driving score algorithm (ML or rule-based)
- WebSocket or SSE endpoint for live session monitoring
- MQTT QoS and message deduplication

---

## Open Questions / Decisions Made

| Question | Decision |
|---|---|
| Who detects start line crossing? | Client (mobile app) — sends `session_start` MQTT event |
| OBD field storage | JSONB on each sample row |
| Session cache backend | Redis 7 |
| Session auto-close | 20-min TTL + background sweeper in telemetry-worker |
| Paddock data handling | Saved as `lap_number = 0`; user can trim via app |
| Waking trigger | `speed_mph > 15` AND lat/lng within known track bounds |
