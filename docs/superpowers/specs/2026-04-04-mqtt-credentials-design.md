# MQTT Credentials — Design Spec

**Date:** 2026-04-04  
**Status:** Approved

---

## Overview

Perseus issues MQTT credentials to authenticated mobile clients so they can connect directly to EMQX. The mobile app calls one endpoint, receives a signed JWT and a stable user ID, then connects to EMQX using those as password and client ID respectively. EMQX validates the JWT using the Firebase service account public key and enforces topic ACLs via a static config file.

---

## Goals

- Return MQTT credentials (user ID + signed JWT) from `GET /api/v1/mqtt/credentials`
- Avoid redundant Firebase Admin SDK calls by caching user-existence in Redis
- Ensure each Firebase user maps to exactly one deterministic MQTT user ID
- Run EMQX locally via docker-compose with JWT auth and static ACL configured out of the box
- Cover the service with unit tests (cache hit/miss/error paths) and integration tests (endpoint, JWT claims, idempotency)

## Non-Goals

- Returning topic names in the credential response (configured on the frontend)
- Per-user dynamic ACL (static ACL with `%u` placeholder is sufficient)
- Token revocation before expiry (1-hour TTL is acceptable)

---

## Topic Structure

Topics follow this pattern (configured on the frontend, not returned by the API):

```
orion/{mqttUserID}/sessions/{sessionID}/samples
orion/{mqttUserID}/sessions/{sessionID}/events
```

`mqttUserID` is the `user_id` returned by this endpoint.

---

## Architecture & Data Flow

```
Mobile App
  │
  │  GET /api/v1/mqtt/credentials
  │  Authorization: Bearer <Firebase ID token>
  ▼
Perseus (Gin)
  │
  ├─ AuthMiddleware verifies Firebase ID token → firebaseUID
  │
  ├─ Derive mqttUID = buildMQTTUID(firebaseUID)  → "mqtt-{firebaseUID}" (truncated+hashed if >128 chars)
  │
  ├─ Check Redis: mqtt:user:{mqttUID}:exists
  │     HIT  → skip Firebase Admin SDK call entirely
  │     MISS → GetUser or CreateUser in Firebase Admin SDK
  │            SET mqtt:user:{mqttUID}:exists  (TTL: 24h)
  │
  ├─ Sign RS256 JWT (TTL: 1h) with claims:
  │     iss/sub: service account email
  │     aud: Firebase Identity Toolkit
  │     uid, username, clientid: mqttUID
  │     mqtt: true
  │     parent_uid: firebaseUID
  │
  └─ Return 200: { user_id, access_token, expires_in, token_type }

Mobile App
  │
  │  MQTT CONNECT
  │    clientId  = user_id
  │    username  = user_id
  │    password  = access_token (the JWT)
  ▼
EMQX
  ├─ JWT auth plugin: verify RS256 signature using service account public key
  ├─ Extract `username` claim → enforce ACL
  └─ Static ACL:
       allow publish    orion/{username}/sessions/#
       allow subscribe  orion/{username}/sessions/#
       deny all others
```

---

## Code Changes

### `internal/service/mqtt_service.go`

- Add `redisClient *redis.Client` field to `mqttService`
- Update `NewMQTTService` signature: add `redisClient *redis.Client` parameter
- Replace inline `ensureFirebaseUser` call with `ensureFirebaseUserCached`:
  - Check `mqtt:user:{mqttUID}:exists` in Redis
  - On HIT: return nil (skip Firebase)
  - On MISS: call existing `ensureFirebaseUser`, then SET key with 24h TTL
  - Redis errors are logged but do not fail the request (fall through to Firebase)

### `cmd/api/main.go`

- Pass `redisClient` (already constructed) into `service.NewMQTTService`

### `internal/config/config.go`

- Change `MQTTTopicPrefix` default from `"raceline"` to `"orion"`

### `model/model.go`

- No changes. `CustomTokenExchangeResponse` is sufficient as-is.

---

## EMQX docker-compose

Add `emqx` service:

```yaml
emqx:
  image: emqx/emqx:5.8
  container_name: perseus-emqx
  ports:
    - "1883:1883"    # MQTT
    - "8083:8083"    # MQTT over WebSocket
    - "18083:18083"  # Dashboard (admin:public)
  volumes:
    - ./deploy/emqx/emqx.conf:/opt/emqx/etc/emqx.conf
    - ./deploy/emqx/acl.conf:/opt/emqx/etc/acl.conf
    - ./deploy/emqx/service_account_public_key.pem:/opt/emqx/etc/service_account_public_key.pem
  networks:
    - perseus-network
  restart: unless-stopped
```

The service account public key PEM is extracted from the Firebase service account JSON (one-time setup, committed to `deploy/emqx/`).

### `deploy/emqx/emqx.conf` (key sections)

```hocon
authentication = [
  {
    mechanism = jwt
    algorithm = RS256
    public_key = "/opt/emqx/etc/service_account_public_key.pem"
    from = password
    verify_claims {
      mqtt = "true"
    }
  }
]

authorization {
  sources = [ { type = file, path = "/opt/emqx/etc/acl.conf" } ]
  no_match = deny
  deny_action = disconnect
}
```

### `deploy/emqx/acl.conf`

```erlang
{allow, all, subscribe, ["orion/%u/sessions/#"]}.
{allow, all, publish,   ["orion/%u/sessions/#"]}.
{deny,  all}.
```

---

## Testing

### Unit tests: `internal/service/mqtt_service_test.go`

Uses mock Redis client and mock Firebase auth client (interfaces).

| Test | Assertion |
|---|---|
| `TestGenerateCredentials_EmptyUID` | returns `ErrBadRequest` |
| `TestGenerateCredentials_CacheHit` | Redis HIT → Firebase Admin SDK NOT called; valid JWT returned |
| `TestGenerateCredentials_CacheMiss` | Redis MISS → Firebase GetUser called; Redis SET called; valid JWT returned |
| `TestGenerateCredentials_RedisError` | Redis error → falls through to Firebase; valid JWT returned |
| `TestBuildMQTTUID_Short` | `mqtt-abc` for short UID |
| `TestBuildMQTTUID_Long` | hash fallback keeps result ≤ 128 chars |

### Integration tests: `test/mqtt_test.go`

Requires real Firebase + real DB + real Redis (loaded from `.env`).

| Test | Assertion |
|---|---|
| `TestMQTTCredentials_Unauthorized` | no bearer token → 401 |
| `TestMQTTCredentials_ReturnsValidJWT` | 200; JWT parseable; claims include `mqtt=true`, `username`, `clientid`, `parent_uid` |
| `TestMQTTCredentials_Idempotent` | two calls → same `user_id`; `access_token` is a valid (possibly different) JWT both times |
| `TestMQTTCredentials_CacheWarms` | after first call, Redis key `mqtt:user:{mqttUID}:exists` is set |

---

## Setup Notes

**Extracting the public key** (one-time, developer machine):

```bash
cat firebase-service-account.json | jq -r '.private_key' \
  | openssl rsa -pubout -in /dev/stdin \
  > deploy/emqx/service_account_public_key.pem
```

This file is committed to the repo (public key only — no secrets).

**EMQX dashboard:** `http://localhost:18083` — default credentials `admin` / `public`.
