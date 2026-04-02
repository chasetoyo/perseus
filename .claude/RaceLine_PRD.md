# 🏁 RaceLine — Product Requirements Document

**Version:** 1.0 · March 2026
**Platform:** iOS & Android (Cross-Platform)
**Stage:** In Development
**Audience:** Internal / Early Access Users

---

## 1. Product Overview

RaceLine is a cross-platform mobile app designed for casual and enthusiast car racers who want a modern, data-driven experience on track. It connects to OBD2 scanners and GPS hardware to capture real-time telemetry, automatically detect lap crossings, and provide actionable analysis after each session.

The closest analog is the Porsche Track Precision App — but RaceLine is built for all cars, not just one manufacturer's ecosystem.

### 1.1 Problem Statement

Enthusiast track-day drivers lack a modern, affordable tool that combines:

- Automatic lap timing with delta feedback
- OBD2 telemetry integration (engine data, braking, throttle)
- GPS/external GPS support for sub-meter accuracy
- Post-session lap analysis with line and braking zone insights
- Social layer — live location sharing and leaderboard on a track map overlay

### 1.2 Vision

> "A pocket race engineer for every track-day driver — regardless of what they drive."

---

## 2. Target Users

| Attribute | Detail |
|---|---|
| Primary User | Casual / enthusiast car racer (street cars, not professional motorsport) |
| Technical Level | Comfortable with mobile apps; some familiarity with OBD2 adapters |
| Use Context | Track days, autocross events, time-attack sessions |
| Launch Cohort | ≤ 10 invited early-access users |
| Motivation | Improve lap times, compare with friends, understand driving weaknesses |

---

## 3. Success Metrics

For the early access launch, success is defined by:

| Metric | Target |
|---|---|
| Automatic lap detection accuracy | ≥ 95% correct start/finish crossing detection |
| Lap data export | User can export CSV of all lap statistics after a session |
| Delta timer display | Full-screen delta shown in real-time with red/green/purple color coding |
| Live location sharing | Other users can see real-time car positions on track overlay |
| Lap comparison | User can compare any two laps side-by-side |
| OBD2 connectivity | Successful connection to a standard ELM327 Bluetooth/WiFi adapter |

---

## 4. Feature Requirements

### 4.1 Authentication

- Sign up with email and password
- Sign in / sign out
- Password reset via email
- Persistent session (stay logged in between app opens)

### 4.2 Track Selection & Management

- Browse and search a catalog of pre-loaded tracks fetched from backend API
- Track detail view: name, layout image/overlay, location, circuit length
- Create a custom track: user draws start/finish line and optional sector boundaries on a map
- Save custom tracks locally and optionally publish to backend for others to use

### 4.3 OBD2 Integration

- Discover and connect to ELM327-compatible adapters via Bluetooth or WiFi
- Stream real-time PIDs: engine RPM, vehicle speed, throttle position, brake pressure (if supported), coolant temp, gear estimate
- Display live OBD2 values during session
- Graceful fallback if OBD2 is unavailable — GPS-only mode

### 4.4 GPS Integration

- Use device built-in GPS as default
- Support external Bluetooth GPS receivers for higher accuracy (e.g., Bad Elf, Garmin GLO)
- Display current GPS accuracy indicator to user
- Record GPS track log at ≥ 10 Hz when in-session

### 4.5 Lap Timer

#### Lap Start / Stop

- Manual start: user taps a button to begin session
- Automatic detection: when user crosses the defined start/finish line, a new lap begins
- Automatic lap split: each crossing of start/finish line saves the completed lap and begins the next
- Manual stop: user taps to end session

#### Full-Screen Lap Timer Display

- Large, high-contrast display readable in sunlight
- Current lap time prominently displayed
- Delta to previous lap shown continuously:
  - 🟢 Green = currently faster than reference lap
  - 🔴 Red = currently slower than reference lap
  - 🟣 Purple = personal best (fastest lap of the session)
- Current sector splits if sectors are defined
- Live speed (from GPS or OBD2)
- Minimal UI distraction — optimized for quick glances

### 4.6 Session & Lap Analysis

#### Session Summary

- Total laps completed
- Best lap time
- Session duration
- Average lap time

#### Per-Lap Analysis

- Lap time, delta to best, delta to previous
- GPS trace overlaid on track map — color-coded by speed
- Braking zones highlighted (deceleration events from OBD2/GPS-derived G-force)
- Optimal line recommendation — composite of the fastest GPS trace segment from each mini-sector across the session, stitched together and rendered as a distinct overlay
- Mini-sector breakdown if sectors configured
- OBD2 channel graphs synced to track position (throttle, RPM, speed vs. distance)

#### Lap Comparison

- Select any two laps to compare side-by-side
- Overlay GPS traces on track map
- Time delta graph (gain/loss vs. distance)

### 4.7 Data Export

- Export session data as CSV: timestamp, lat/lon, speed, heading, all OBD2 channels, lap number, lap time
- Export per-lap summary CSV
- Share export file via native OS share sheet (email, AirDrop, etc.)

### 4.8 Live Session Sharing (Multiplayer)

- Location sharing is **opt-in** — users must explicitly enable a "Share my location" toggle before or during a session. It is off by default.
- When sharing is enabled and a session is active, publish car location and key stats at ~1 Hz via MQTT to the backend
- Topic structure: `raceline/{trackId}/cars/{userId}`
- Other users viewing the Live Track Map can see all opted-in cars as markers with driver name label and current lap time
- Live leaderboard panel: sorted by best lap time, showing only opted-in drivers
- Sharing can be toggled on/off mid-session without ending the session
- Data is ephemeral — publishing stops and data is cleared when session ends or sharing is disabled

### 4.9 Leaderboard & Social

- View lap times posted by other drivers on the same track (all-time or filtered by date)
- Submit your best lap to the track leaderboard
- Driver profile: display name, car info (user-entered), session history

---

## 5. Technical Architecture

| Layer | Approach / Technology |
|---|---|
| Mobile Framework | **Flutter** (cross-platform iOS + Android) |
| Backend Language | **Go** with **Echo** framework |
| Authentication | **Firebase Auth** (email/password); Flutter uses Firebase SDK; backend verifies Firebase ID tokens via Firebase Admin SDK for Go |
| Database | **PostgreSQL** — tracks, users, sessions, laps, leaderboard |
| Real-Time Messaging | **EMQX** MQTT broker; Flutter uses `mqtt_client`; Go backend integrates via EMQX HTTP API or Go MQTT client |
| OBD2 Communication | Bluetooth Low Energy or WiFi socket to ELM327 adapter; parse OBD-II PIDs |
| GPS | Native location APIs; external GPS via Bluetooth NMEA stream |
| Map Rendering | Mapbox or Google Maps SDK with custom track overlay layer |
| Local Storage | SQLite on-device via `drift` or `sqflite` (sessions, laps, tracks, OBD2 logs) |
| Data Export | CSV generation on-device; share via native OS share sheet |

---

## 6. Key Screens & User Flows

### 6.1 Core Screen List

| Screen | Purpose |
|---|---|
| Sign Up / Sign In | Account creation and authentication |
| Track Browser | Search and select a track or create custom |
| Pre-Session Setup | Connect OBD2, choose GPS source, configure session |
| Full-Screen Lap Timer | Active session view with delta, speed, lap count |
| Session Summary | Post-session overview: laps, best time, total time |
| Lap Analysis | Per-lap GPS trace, braking zones, OBD2 graphs |
| Lap Comparison | Side-by-side trace and delta graph for two laps |
| Live Track Map | Real-time car positions for active drivers on track |
| Leaderboard | Best times by driver on a given track |
| Driver Profile | Username, car info, session history |
| Settings | OBD2 preferences, GPS source, units (mph/kph), account |

### 6.2 Primary User Flow

1. Open app → Sign In
2. Select Track from catalog or create custom
3. Pre-Session: connect OBD2, confirm GPS signal
4. Start Session → Full-Screen Lap Timer activates
5. Drive → Laps detected automatically at start/finish line
6. End Session → View Session Summary
7. Tap any lap → Lap Analysis view
8. Export CSV or submit best lap to leaderboard

---

## 7. Non-Functional Requirements

### 7.1 Performance

- Lap crossing detection latency: < 200 ms from GPS crossing to timer split
- OBD2 polling rate: ≥ 5 Hz for critical PIDs (speed, RPM, throttle)
- GPS logging rate: ≥ 10 Hz during active session
- App must remain stable for sessions up to 4 hours without crash or memory leak
- Map and trace rendering should not drop below 30 fps on mid-range devices

### 7.2 Reliability

- Session data must be written to local storage incrementally — no data loss if app is backgrounded or crashes
- OBD2 disconnection during session: gracefully continue GPS-only without ending session
- MQTT/WebSocket failure during live sharing: retry silently, local session unaffected

### 7.3 Battery & Resource Usage

- GPS, BLE/WiFi, and MQTT together must not cause device to overheat or drop below 20% in a 30-minute session on a typical device
- Minimize background CPU usage when app is not in active session

### 7.4 Privacy & Security

- JWT tokens expire and refresh automatically
- Live location is only shared while session is explicitly active
- No location data is retained server-side after session ends
- OBD2 data never leaves the device except as part of user-exported CSV

### 7.5 Platform Support

- iOS 16+ and Android 11+
- Tested on iPhone 14 and a mid-range Android (e.g., Pixel 7 equivalent)

---

## 8. Out of Scope (V1)

- Video recording or camera overlay
- AI/ML coaching beyond basic optimal line from session data
- In-app purchase or subscription billing
- Web dashboard / browser-based session review
- Support for more than 10 concurrent live users on a single track
- Integration with manufacturer-specific ECUs or proprietary protocols beyond OBD2
- Push notifications

---

## 9. Open Questions & Risks

| # | Question / Risk | Notes |
|---|---|---|
| 1 | Which OBD2 adapters will be officially tested and supported? | ELM327 Bluetooth v2.1 is the baseline. WiFi variant should also be validated. |
| 2 | ~~What MQTT broker will be used for live sharing?~~ | ✅ **Decided:** EMQX |
| 3 | ~~How is 'optimal line' computed from session data?~~ | ✅ **Decided:** Composite of fastest GPS trace segment per mini-sector across the session. |
| 4 | Custom track creation UX — how does user define start/finish? | Likely a map tap-to-place polyline. Edge case: oval vs. road course. |
| 5 | How accurate is automatic lap detection without external GPS? | Phone GPS at 1 Hz may miss the line. May require 10 Hz or external GPS for reliable detection. |
| 6 | ~~What backend stack / hosting?~~ | ✅ **Decided:** Go + Echo, Firebase Auth, PostgreSQL, EMQX |

---

## 10. Appendix — Glossary

| Term | Definition |
|---|---|
| OBD2 | On-Board Diagnostics II — a standardised vehicle diagnostics port and protocol present on most cars since 1996 |
| ELM327 | A popular microcontroller chip (and compatible clones) that bridges OBD2 to Bluetooth/WiFi for mobile apps |
| PID | Parameter ID — a specific data channel available via OBD2 (e.g., engine RPM, vehicle speed) |
| Delta | The time difference between the current lap and a reference lap (positive = slower, negative = faster) |
| MQTT | A lightweight publish/subscribe messaging protocol well-suited to real-time IoT and location telemetry |
| GPS Trace | The recorded path of GPS coordinates taken during a lap, used to overlay on the track map |
| Sector | A sub-division of a lap circuit, used to compare performance in specific track zones |
| Braking Zone | A section of track where the driver decelerates significantly before a corner |
