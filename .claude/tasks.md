# 🏁 RaceLine — Development Tasks

> Tasks are organized by epic, ordered by recommended build sequence.
> Each task includes a rough effort estimate: **S** (< 1 day) · **M** (1–3 days) · **L** (3–7 days) · **XL** (1–2 weeks)

---

## Legend

- `[ ]` Not started
- `[x]` Complete
- `[~]` In progress
- `[?]` Blocked / needs clarification

---

## Epic 1 — Project Setup & Infrastructure

- [x] **INFRA-01** · Scaffold Flutter project (iOS + Android targets) · **M** ✅ _Decision: Flutter_
- [x] **INFRA-02** · Scaffold Go + Echo backend project (module init, folder structure, Makefile) · **S** ✅ _Decision: Go/Echo_
- [ ] **INFRA-03** · Set up monorepo or separate repos for Flutter app + Go backend · **S**
- [ ] **INFRA-04** · Configure CI/CD pipeline — Flutter (lint, test, build iOS + Android) · **M**
- [x] **INFRA-05** · Configure CI/CD pipeline — Go (lint, test, build, Docker image) · **M** ✅ _.github/workflows/go.yml_
- [x] **INFRA-06** · Provision PostgreSQL instance (local dev via Docker + staging/prod DB) · **S** ✅ _docker-compose.yml_
- [ ] **INFRA-07** · Run and configure EMQX broker (Docker for local dev; hosted or VPS for prod) · **M**
- [ ] **INFRA-08** · Set up backend hosting environment (VPS / cloud, domain, TLS) · **M**
- [ ] **INFRA-09** · Set up local SQLite schema on device via `drift` (sessions, laps, tracks, OBD2 logs) · **M**
- [ ] **INFRA-10** · Integrate map SDK (Mapbox or Google Maps Flutter plugin) with base config · **S**
- [x] **INFRA-11** · Database migrations tooling for PostgreSQL (e.g., `golang-migrate`) · **S** ✅ _migrations/ directory with 000001 + 000002_

---

## Epic 2 — Authentication

> **Stack:** Firebase Auth handles identity. Flutter uses `firebase_auth` package. Go backend uses Firebase Admin SDK to verify ID tokens on every protected request — no custom JWT issuance needed.

- [ ] **AUTH-01** · Set up Firebase project — enable Email/Password provider · **S**
- [ ] **AUTH-02** · Flutter: integrate `firebase_auth` + `firebase_core` packages · **S**
- [ ] **AUTH-03** · Flutter: Sign Up screen (email + password via Firebase Auth) · **S**
- [ ] **AUTH-04** · Flutter: Sign In screen · **S**
- [ ] **AUTH-05** · Flutter: Password reset screen (Firebase `sendPasswordResetEmail`) · **S**
- [ ] **AUTH-06** · Flutter: Persist auth session (Firebase handles token refresh automatically) · **S**
- [ ] **AUTH-07** · Flutter: Sign out · **S**
- [x] **AUTH-08** · Go: integrate Firebase Admin SDK (`firebase.google.com/go`) · **S** ✅ _pkg/firebase/firebase.go_
- [x] **AUTH-09** · Go: middleware to verify Firebase ID token on protected routes · **M** ✅ _internal/api/middleware/auth.go_
- [x] **AUTH-10** · Go: On first verified login, upsert user record in PostgreSQL (`users` table) · **S** ✅ _UpsertByFirebaseUID, migration 000002_

---

## Epic 3 — Track Management

- [x] **TRACK-01** · Go: PostgreSQL `tracks` table schema + migration · **S** ✅ _migrations/20260402000001_track_schema_upgrade.sql_
- [x] **TRACK-02** · Go: Echo REST endpoints — `GET /tracks`, `GET /tracks/:id`, `GET /tracks?search=` · **M** ✅ _internal/handler/track_handler.go_
- [x] **TRACK-03** · Go: Seed initial track data in PostgreSQL (popular circuits with GPS boundaries as GeoJSON) · **L** ✅ _migrations/20260402000002_seed_tracks.sql (295 US car tracks + 701 configs, stable UUIDs)_
- [ ] **TRACK-04** · Flutter: Track Browser screen — list + search (calls `GET /tracks`) · **M**
- [ ] **TRACK-05** · Flutter: Track Detail screen — name, layout image, location, circuit length · **M**
- [ ] **TRACK-06** · Flutter: Custom track creation — place start/finish line on map · **L**
- [ ] **TRACK-07** · Flutter: Custom track — optional sector boundary placement · **M**
- [ ] **TRACK-08** · Flutter: Save custom tracks to local SQLite (drift) · **S**
- [x] **TRACK-09** · Go: `POST /tracks` endpoint — accept custom track from user, store in PostgreSQL · **M** ✅ _internal/handler/track_handler.go, full CRUD for tracks + configs_
- [ ] **TRACK-10** · Flutter: Publish custom track to backend (optional, user-triggered) · **S**

---

## Epic 4 — GPS Integration

- [ ] **GPS-01** · Flutter: Request and handle location permissions — `permission_handler` package (iOS + Android) · **S**
- [ ] **GPS-02** · Flutter: Stream device GPS at ≥ 10 Hz during active session via `geolocator` · **M**
- [ ] **GPS-03** · Flutter: GPS accuracy indicator UI component · **S**
- [ ] **GPS-04** · Flutter: External Bluetooth GPS support — parse NMEA sentences over BT serial · **L**
- [ ] **GPS-05** · Flutter: GPS source selector in Pre-Session Setup (device vs. external) · **S**
- [ ] **GPS-06** · Flutter: Write GPS samples to local `drift` DB incrementally during session · **M**

---

## Epic 5 — OBD2 Integration

- [ ] **OBD-01** · Flutter: Scan and discover ELM327 adapters via Bluetooth (`flutter_blue_plus`) · **M**
- [ ] **OBD-02** · Flutter: Scan and discover ELM327 adapters via WiFi (TCP socket) · **M**
- [ ] **OBD-03** · Flutter: ELM327 connection manager (connect, disconnect, auto-reconnect) · **M**
- [ ] **OBD-04** · Flutter: OBD2 PID polling loop — RPM, vehicle speed, throttle position, coolant temp · **L**
- [ ] **OBD-05** · Flutter: OBD2 PID polling — brake pressure (supported vehicles only) · **M**
- [ ] **OBD-06** · Flutter: Gear estimate derived from RPM + speed ratio · **S**
- [ ] **OBD-07** · Flutter: Live OBD2 gauge display during session · **M**
- [ ] **OBD-08** · Flutter: Graceful GPS-only fallback when OBD2 unavailable or disconnects mid-session · **S**
- [ ] **OBD-09** · Flutter: Write OBD2 samples to local `drift` DB incrementally during session · **M**

---

## Epic 6 — Lap Timer & Session Engine

- [ ] **LAP-01** · Flutter: Session state machine (idle → active → ended) using Riverpod or BLoC · **M**
- [ ] **LAP-02** · Flutter: Manual session start / stop controls · **S**
- [ ] **LAP-03** · Flutter: Geofence-based start/finish line crossing detection (< 200 ms latency) · **L**
- [ ] **LAP-04** · Flutter: Automatic lap split on start/finish crossing · **M**
- [ ] **LAP-05** · Flutter: Current lap timer (running clock) · **S**
- [ ] **LAP-06** · Flutter: Delta calculation — current lap vs. previous lap · **M**
- [ ] **LAP-07** · Flutter: Delta calculation — current lap vs. session best (purple) · **M**
- [ ] **LAP-08** · Flutter: Full-screen lap timer UI — sunlight-readable, minimal distraction · **L**
- [ ] **LAP-09** · Flutter: Delta color coding — green / red / purple · **S**
- [ ] **LAP-10** · Flutter: Live speed display on timer screen (OBD2 or GPS-derived) · **S**
- [ ] **LAP-11** · Flutter: Sector split display on timer screen (if sectors defined) · **M**
- [ ] **LAP-12** · Flutter: Keep screen awake during active session (`wakelock_plus`) · **S**

---

## Epic 7 — Session & Lap Analysis

- [ ] **ANALYSIS-01** · Flutter: Session Summary screen — total laps, best time, avg time, duration · **M**
- [ ] **ANALYSIS-02** · Flutter: Lap list on Session Summary — tap to open Lap Analysis · **S**
- [ ] **ANALYSIS-03** · Flutter: Lap Analysis screen — GPS trace rendered on track map · **L**
- [ ] **ANALYSIS-04** · Flutter: GPS trace color-coded by speed · **M**
- [ ] **ANALYSIS-05** · Flutter: Braking zone detection from deceleration events (OBD2 or GPS G-force) · **L**
- [ ] **ANALYSIS-06** · Flutter: Braking zones highlighted on track map overlay · **M**
- [ ] **ANALYSIS-07a** · Flutter: Define mini-sector boundaries from track definition (evenly spaced or user-defined) · **M**
- [ ] **ANALYSIS-07b** · Flutter: Per-lap, record best time through each mini-sector across the session · **M**
- [ ] **ANALYSIS-07c** · Flutter: Composite optimal line — stitch GPS trace segments from the fastest mini-sector of each zone · **L**
- [ ] **ANALYSIS-07d** · Flutter: Render composite optimal line on track map overlay (distinct color from lap trace) · **M**
- [ ] **ANALYSIS-08** · ~~Covered by ANALYSIS-07d~~ _Merged_
- [ ] **ANALYSIS-09** · Flutter: OBD2 channel graphs (throttle, RPM, speed) synced to track position · **L**
- [ ] **ANALYSIS-10** · Flutter: Lap Comparison screen — select two laps · **M**
- [ ] **ANALYSIS-11** · Flutter: Lap Comparison — overlay both GPS traces on map · **M**
- [ ] **ANALYSIS-12** · Flutter: Lap Comparison — time delta graph (gain/loss vs. distance) · **L**

---

## Epic 8 — Data Export

- [ ] **EXPORT-01** · Flutter: Generate full-session CSV (timestamp, lat/lon, speed, heading, OBD2 channels, lap number, lap time) from local `drift` DB · **M**
- [ ] **EXPORT-02** · Flutter: Generate per-lap summary CSV · **S**
- [ ] **EXPORT-03** · Flutter: Trigger native OS share sheet via `share_plus` package · **S**

---

## Epic 9 — Live Session Sharing (Multiplayer)

> **Decision:** Location sharing is opt-in. Users must explicitly enable sharing before or during a session. Sharing state is independent of the session being active.
> **Stack:** EMQX broker; Flutter uses `mqtt_client` package; Go backend can publish system messages or monitor presence via EMQX HTTP API.

- [ ] **LIVE-01** · Flutter: Integrate `mqtt_client` package and configure EMQX connection (TLS) · **M**
- [ ] **LIVE-02** · Flutter: "Share my location" toggle in Pre-Session Setup — off by default · **S**
- [ ] **LIVE-03** · Flutter: Persist sharing preference per session (can be toggled mid-session) · **S**
- [ ] **LIVE-04** · Flutter: Publish location + stats at ~1 Hz to EMQX topic `raceline/{trackId}/cars/{userId}` only when sharing is enabled · **M**
- [ ] **LIVE-05** · Go: EMQX ACL/auth rules — only authenticated users can publish to their own topic · **M**
- [ ] **LIVE-06** · Flutter: Live Track Map screen — subscribe to `raceline/{trackId}/cars/+` for all cars on track · **L**
- [ ] **LIVE-07** · Flutter: Render each opted-in car as a marker on track map with driver label + lap time · **M**
- [ ] **LIVE-08** · Flutter: Live leaderboard panel sorted by best lap time (opted-in drivers only) · **M**
- [ ] **LIVE-09** · Flutter: Silent retry on EMQX disconnection — local session unaffected · **S**
- [ ] **LIVE-10** · Flutter: Stop publishing and clear markers when session ends or sharing is disabled · **S**

---

## Epic 10 — Leaderboard & Driver Profile

- [ ] **SOCIAL-01** · Go: PostgreSQL `lap_results` table + migration (user, track, lap time, timestamp) · **S**
- [ ] **SOCIAL-02** · Go: `GET /tracks/:id/leaderboard` endpoint — ranked best lap per driver · **M**
- [ ] **SOCIAL-03** · Go: `POST /tracks/:id/leaderboard` endpoint — submit best lap from session · **S**
- [ ] **SOCIAL-04** · Flutter: Leaderboard screen — fetch and display top times for selected track · **M**
- [ ] **SOCIAL-05** · Flutter: Submit best lap to leaderboard from Session Summary · **S**
- [ ] **SOCIAL-06** · Go: PostgreSQL `users` table — display name, car info, created_at · **S**
- [ ] **SOCIAL-07** · Go: `GET /users/:id/profile` and `PATCH /users/:id/profile` endpoints · **M**
- [ ] **SOCIAL-08** · Flutter: Driver Profile screen — editable display name and car details · **M**
- [ ] **SOCIAL-09** · Flutter: Session history list on Driver Profile · **M**

---

## Epic 11 — Settings

- [ ] **SETTINGS-01** · Flutter: Settings screen — saved OBD2 adapter (BT address or WiFi host) · **S**
- [ ] **SETTINGS-02** · Flutter: Settings — GPS source preference (device / external) · **S**
- [ ] **SETTINGS-03** · Flutter: Settings — units toggle (mph / kph), persisted via `shared_preferences` · **S**
- [ ] **SETTINGS-04** · Flutter: Settings — account management (sign out, reset password via Firebase) · **S**

---

## Epic 12 — QA & Polish

- [ ] **QA-01** · Test automatic lap detection accuracy on-track (target: ≥ 95%) · **L**
- [ ] **QA-02** · Test OBD2 connectivity with ELM327 Bluetooth v2.1 adapter · **M**
- [ ] **QA-03** · Test OBD2 connectivity with ELM327 WiFi adapter · **M**
- [ ] **QA-04** · Test GPS-only mode (no OBD2) — full session flow · **M**
- [ ] **QA-05** · Test external Bluetooth GPS receiver (Bad Elf or equivalent) · **M**
- [ ] **QA-06** · Soak test: 4-hour session — no crash, no memory leak · **L**
- [ ] **QA-07** · Battery usage test: GPS + BLE + EMQX MQTT for 30 minutes · **M**
- [ ] **QA-08** · Test EMQX disconnect recovery mid-session · **S**
- [ ] **QA-09** · Test OBD2 disconnect recovery mid-session (GPS-only fallback) · **S**
- [ ] **QA-10** · Go backend load test — simulate 10 concurrent users hitting REST + EMQX · **M**
- [ ] **QA-11** · Firebase Auth token expiry + refresh cycle test (Flutter + Go middleware) · **S**
- [ ] **QA-12** · iOS device testing — iPhone 14 · **M**
- [ ] **QA-13** · Android device testing — mid-range device (Pixel 7 equivalent) · **M**
- [ ] **QA-14** · Sunlight readability test — full-screen lap timer outdoors · **S**

---

## Deferred / Out of Scope (V1)

> These are captured here for future planning but are NOT in the current build.

- [ ] Video recording / camera overlay
- [ ] AI/ML coaching beyond optimal line
- [ ] In-app purchases / subscription billing
- [ ] Web dashboard
- [ ] Push notifications
- [ ] > 10 concurrent live users per track
- [ ] Manufacturer-specific ECU protocols beyond OBD2
