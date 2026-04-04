# MQTT Credentials Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Wire Redis user-existence caching into the existing MQTT credential service, add unit + integration tests, and add EMQX to docker-compose with JWT auth and static ACL so local development works end-to-end.

**Architecture:** The existing `MQTTService.GenerateCredentials` already signs a Firebase custom JWT and creates an idempotent Firebase user. We extract a `FirebaseAuthClient` interface and a `MQTTCache` interface so the service is testable without real Firebase or Redis. A Redis cache key `mqtt:user:{mqttUID}:exists` is checked before every Firebase Admin SDK call; on miss the call proceeds and the key is set with a 24-hour TTL. EMQX 5.8 is added to docker-compose, configured via a mounted `emqx.conf` to verify JWT signatures using the Firebase service account public key and enforce per-user topic ACL with a static `acl.conf`.

**Tech Stack:** Go 1.23, Gin, Firebase Admin SDK (`firebase.google.com/go/v4`), go-redis v9 (`github.com/redis/go-redis/v9`), golang-jwt v4, EMQX 5.8, docker-compose

---

## File Map

| Action | Path | Responsibility |
|--------|------|---------------|
| Modify | `internal/service/mqtt_service.go` | Add `FirebaseAuthClient` + `MQTTCache` interfaces, `NewRedisCache`, Redis caching in `ensureFirebaseUserCached` |
| Create | `internal/service/mqtt_service_test.go` | Unit tests for caching logic using in-memory fakes |
| Modify | `cmd/api/main.go` | Pass `service.NewRedisCache(redisClient)` to `NewMQTTService` |
| Modify | `test/auth_test.go` | Add Redis client to `setupTestEnv`, update `NewMQTTService` call |
| Modify | `test/mqtt_handler_test.go` | Add JWT claims + cache-warming integration tests |
| Modify | `internal/config/config.go` | Change `MQTTTopicPrefix` default from `"raceline"` to `"orion"` |
| Create | `deploy/emqx/emqx.conf` | EMQX JWT auth + file ACL config |
| Create | `deploy/emqx/acl.conf` | Static per-user topic ACL rules |
| Create | `deploy/emqx/README.md` | Public key extraction instructions |
| Modify | `docker-compose.yml` | Add `emqx` service |

---

## Task 1: Write failing unit tests for mqttService caching

**Files:**
- Create: `internal/service/mqtt_service_test.go`

These tests will fail to compile until Task 2 introduces the interfaces and caching logic. That is expected — write them first to drive the implementation.

- [ ] **Step 1: Create the test file**

```go
package service_test

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"os"
	"testing"

	firebaseauth "firebase.google.com/go/v4/auth"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"perseus/internal/service"
)

// ── Fakes ─────────────────────────────────────────────────────────────────────

// fakeFirebaseAuthClient satisfies service.FirebaseAuthClient without hitting Firebase.
// GetUser always succeeds (simulates user already exists), CreateUser always succeeds.
type fakeFirebaseAuthClient struct {
	getCalls    []string
	createCalls []string
}

func (f *fakeFirebaseAuthClient) GetUser(_ context.Context, uid string) (*firebaseauth.UserRecord, error) {
	f.getCalls = append(f.getCalls, uid)
	return nil, nil // nil error = user exists
}

func (f *fakeFirebaseAuthClient) CreateUser(_ context.Context, _ *firebaseauth.UserToCreate) (*firebaseauth.UserRecord, error) {
	f.createCalls = append(f.createCalls, "called")
	return nil, nil
}

// fakeMQTTCache satisfies service.MQTTCache using an in-memory map.
type fakeMQTTCache struct {
	data     map[string]string
	getErr   error // if non-nil, Get returns this error
	setErr   error // if non-nil, Set returns this error
	setCalls []string
}

func newFakeMQTTCache() *fakeMQTTCache {
	return &fakeMQTTCache{data: make(map[string]string)}
}

func (f *fakeMQTTCache) Get(_ context.Context, key string) (string, error) {
	if f.getErr != nil {
		return "", f.getErr
	}
	val, ok := f.data[key]
	if !ok {
		return "", redis.Nil
	}
	return val, nil
}

func (f *fakeMQTTCache) Set(_ context.Context, key string, _ string, _ interface{}) error {
	if f.setErr != nil {
		return f.setErr
	}
	f.data[key] = "1"
	f.setCalls = append(f.setCalls, key)
	return nil
}

// ── Helpers ───────────────────────────────────────────────────────────────────

// makeTestServiceAccountFile writes a temporary service account JSON with a freshly
// generated RSA key so NewMQTTService can load it without touching real credentials.
func makeTestServiceAccountFile(t *testing.T) string {
	t.Helper()

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)

	pkcs8, err := x509.MarshalPKCS8PrivateKey(key)
	require.NoError(t, err)

	privPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pkcs8})

	sa := map[string]string{
		"client_email":   "test@test-project.iam.gserviceaccount.com",
		"private_key":    string(privPEM),
		"private_key_id": "test-key-id",
	}

	data, err := json.Marshal(sa)
	require.NoError(t, err)

	f, err := os.CreateTemp(t.TempDir(), "sa-*.json")
	require.NoError(t, err)
	_, _ = f.Write(data)
	_ = f.Close()

	return f.Name()
}

func newTestMQTTService(t *testing.T, authClient service.FirebaseAuthClient, cache service.MQTTCache) service.MQTTService {
	t.Helper()
	saPath := makeTestServiceAccountFile(t)
	svc, err := service.NewMQTTService(authClient, saPath, cache, zap.NewNop())
	require.NoError(t, err)
	return svc
}

// ── Tests ─────────────────────────────────────────────────────────────────────

func TestGenerateCredentials_EmptyUID(t *testing.T) {
	t.Parallel()
	svc := newTestMQTTService(t, &fakeFirebaseAuthClient{}, newFakeMQTTCache())
	_, err := svc.GenerateCredentials(context.Background(), "")
	require.Error(t, err)
	assert.ErrorIs(t, err, service.ErrBadRequest)
}

func TestGenerateCredentials_CacheHit_SkipsFirebase(t *testing.T) {
	t.Parallel()
	authClient := &fakeFirebaseAuthClient{}
	cache := newFakeMQTTCache()

	// Pre-populate cache so the service sees a hit.
	uid := "test-firebase-uid"
	mqttUID := "mqtt-" + uid
	cache.data["mqtt:user:"+mqttUID+":exists"] = "1"

	svc := newTestMQTTService(t, authClient, cache)
	resp, err := svc.GenerateCredentials(context.Background(), uid)

	require.NoError(t, err)
	assert.Equal(t, mqttUID, resp.UserID)
	assert.NotEmpty(t, resp.AccessToken)
	assert.Empty(t, authClient.getCalls, "Firebase GetUser must NOT be called on cache hit")
}

func TestGenerateCredentials_CacheMiss_CallsFirebaseAndSetsCache(t *testing.T) {
	t.Parallel()
	authClient := &fakeFirebaseAuthClient{}
	cache := newFakeMQTTCache() // empty cache → miss

	uid := "test-firebase-uid-miss"
	svc := newTestMQTTService(t, authClient, cache)
	resp, err := svc.GenerateCredentials(context.Background(), uid)

	require.NoError(t, err)
	assert.NotEmpty(t, resp.AccessToken)
	assert.Len(t, authClient.getCalls, 1, "Firebase GetUser must be called on cache miss")
	assert.Len(t, cache.setCalls, 1, "Redis Set must be called after Firebase success")
}

func TestGenerateCredentials_RedisError_FallsThroughToFirebase(t *testing.T) {
	t.Parallel()
	authClient := &fakeFirebaseAuthClient{}
	cache := newFakeMQTTCache()
	cache.getErr = assert.AnError // Redis Get fails

	uid := "test-firebase-uid-err"
	svc := newTestMQTTService(t, authClient, cache)
	resp, err := svc.GenerateCredentials(context.Background(), uid)

	require.NoError(t, err, "Redis error must not fail the overall request")
	assert.NotEmpty(t, resp.AccessToken)
	assert.Len(t, authClient.getCalls, 1, "Firebase must still be called when Redis errors")
}

func TestBuildMQTTUID_Short(t *testing.T) {
	t.Parallel()
	uid := service.BuildMQTTUID("abc")
	assert.Equal(t, "mqtt-abc", uid)
}

func TestBuildMQTTUID_Long(t *testing.T) {
	t.Parallel()
	// UIDs > 123 chars after prepending "mqtt-" trigger the hash fallback.
	longUID := string(make([]byte, 130))
	uid := service.BuildMQTTUID(longUID)
	assert.LessOrEqual(t, len(uid), 128)
	assert.True(t, len(uid) > 0)
}
```

- [ ] **Step 2: Run the tests — expect compile error**

```bash
cd /Users/chasetoyo/Documents/perseus
go test ./internal/service/... 2>&1 | head -30
```

Expected: compile errors referencing `service.FirebaseAuthClient`, `service.MQTTCache`, `service.NewMQTTService` signature mismatch, `service.BuildMQTTUID` not exported, `service.ErrBadRequest` not in service package (it's in model).

Note the exact errors — Task 2 fixes each one.

---

## Task 2: Add interfaces and Redis caching to mqtt_service.go

**Files:**
- Modify: `internal/service/mqtt_service.go`

Replace the entire file with the version below. Key changes vs the current file:
- Export `FirebaseAuthClient` interface (extracted from `*firebaseauth.Client`)
- Export `MQTTCache` interface with simple `(string, error)` returns
- Export `NewRedisCache(c *redis.Client) MQTTCache` for production use
- Change `mqttService.authClient` field from `*firebaseauth.Client` to `FirebaseAuthClient`
- Add `mqttService.cache MQTTCache` field
- Change `NewMQTTService` signature: `authClient FirebaseAuthClient`, `cache MQTTCache` (drop `*redis.Client`)
- Add `ensureFirebaseUserCached` that checks Redis before calling Firebase
- Export `BuildMQTTUID` (rename from `buildMQTTUID`) so tests can call it directly

- [ ] **Step 1: Replace mqtt_service.go**

```go
package service

import (
	"context"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"time"

	firebaseauth "firebase.google.com/go/v4/auth"
	"github.com/golang-jwt/jwt/v4"
	"github.com/redis/go-redis/v9"
	"go.uber.org/zap"

	"perseus/internal/model"
)

// FirebaseAuthClient is the minimal Firebase auth interface used by MQTTService.
// *firebaseauth.Client satisfies this interface.
type FirebaseAuthClient interface {
	GetUser(ctx context.Context, uid string) (*firebaseauth.UserRecord, error)
	CreateUser(ctx context.Context, user *firebaseauth.UserToCreate) (*firebaseauth.UserRecord, error)
}

// MQTTCache is the minimal Redis interface used by MQTTService.
// Use NewRedisCache to wrap a *redis.Client for production; use a fake in tests.
type MQTTCache interface {
	Get(ctx context.Context, key string) (string, error)
	Set(ctx context.Context, key string, value string, ttl interface{}) error
}

// MQTTService generates MQTT credentials for authenticated users.
type MQTTService interface {
	GenerateCredentials(ctx context.Context, ownerUID string) (*model.CustomTokenExchangeResponse, error)
}

// redisMQTTCache adapts *redis.Client to MQTTCache.
type redisMQTTCache struct{ c *redis.Client }

// NewRedisCache wraps a *redis.Client as an MQTTCache for use in production.
func NewRedisCache(c *redis.Client) MQTTCache {
	return &redisMQTTCache{c: c}
}

func (r *redisMQTTCache) Get(ctx context.Context, key string) (string, error) {
	return r.c.Get(ctx, key).Result()
}

func (r *redisMQTTCache) Set(ctx context.Context, key string, value string, ttl interface{}) error {
	dur, ok := ttl.(time.Duration)
	if !ok {
		return fmt.Errorf("ttl must be time.Duration")
	}
	return r.c.Set(ctx, key, value, dur).Err()
}

type mqttService struct {
	authClient          FirebaseAuthClient
	log                 *zap.Logger
	serviceAccountEmail string
	privateKey          *rsa.PrivateKey
	privateKeyID        string
	cache               MQTTCache
}

type serviceAccountCreds struct {
	ClientEmail  string `json:"client_email"`
	PrivateKey   string `json:"private_key"`
	PrivateKeyID string `json:"private_key_id"`
}

const firebaseAudience = "https://identitytoolkit.googleapis.com/google.identity.identitytoolkit.v1.IdentityToolkit"
const mqttTokenTTL = time.Hour
const mqttUserCacheTTL = 24 * time.Hour

// NewMQTTService constructs an MQTTService. Pass service.NewRedisCache(redisClient) for cache in production.
func NewMQTTService(authClient FirebaseAuthClient, serviceAccountPath string, cache MQTTCache, log *zap.Logger) (MQTTService, error) {
	if authClient == nil {
		return nil, fmt.Errorf("firebase auth client is required")
	}
	if serviceAccountPath == "" {
		return nil, fmt.Errorf("service account path is required")
	}
	if cache == nil {
		return nil, fmt.Errorf("cache is required")
	}

	creds, err := loadServiceAccountCreds(serviceAccountPath)
	if err != nil {
		return nil, fmt.Errorf("load service account credentials: %w", err)
	}

	privateKey, err := parsePrivateKey(creds.PrivateKey)
	if err != nil {
		return nil, fmt.Errorf("parse service account private key: %w", err)
	}

	return &mqttService{
		authClient:          authClient,
		log:                 log,
		serviceAccountEmail: creds.ClientEmail,
		privateKey:          privateKey,
		privateKeyID:        creds.PrivateKeyID,
		cache:               cache,
	}, nil
}

func (s *mqttService) GenerateCredentials(ctx context.Context, ownerUID string) (*model.CustomTokenExchangeResponse, error) {
	if ownerUID == "" {
		return nil, model.ErrBadRequest
	}

	uid := BuildMQTTUID(ownerUID)

	if err := s.ensureFirebaseUserCached(ctx, uid); err != nil {
		return nil, err
	}

	claims := map[string]interface{}{
		"mqtt":       true,
		"parent_uid": ownerUID,
		"clientid":   uid,
		"username":   uid,
	}

	token, err := s.signJWT(uid, claims)
	if err != nil {
		s.log.Error("failed to sign custom JWT", zap.String("owner_uid", ownerUID), zap.Error(err))
		return nil, fmt.Errorf("sign custom JWT: %w", err)
	}

	s.log.Info("issued mqtt credentials", zap.String("parent_uid", ownerUID), zap.String("mqtt_uid", uid))

	return &model.CustomTokenExchangeResponse{
		UserID:      uid,
		AccessToken: token,
		ExpiresIn:   fmt.Sprintf("%d", int(mqttTokenTTL.Seconds())),
		TokenType:   "Bearer",
	}, nil
}

// ensureFirebaseUserCached checks Redis before calling Firebase Admin SDK.
// On a cache hit it returns immediately. On a miss it calls ensureFirebaseUser
// and, on success, writes the existence flag to Redis with a 24-hour TTL.
// Redis errors are logged but do not fail the request — Firebase is called as fallback.
func (s *mqttService) ensureFirebaseUserCached(ctx context.Context, uid string) error {
	cacheKey := "mqtt:user:" + uid + ":exists"

	_, err := s.cache.Get(ctx, cacheKey)
	if err == nil {
		// Cache hit — skip Firebase.
		return nil
	}

	if !errors.Is(err, redis.Nil) {
		// Redis is misbehaving; log and fall through to Firebase.
		s.log.Warn("redis get failed for mqtt user cache, falling through to firebase",
			zap.String("uid", uid), zap.Error(err))
	}

	if firebaseErr := s.ensureFirebaseUser(ctx, uid); firebaseErr != nil {
		return firebaseErr
	}

	if setErr := s.cache.Set(ctx, cacheKey, "1", mqttUserCacheTTL); setErr != nil {
		// Cache write failure is non-fatal; the user was created successfully.
		s.log.Warn("failed to set mqtt user cache key", zap.String("uid", uid), zap.Error(setErr))
	}

	return nil
}

func (s *mqttService) ensureFirebaseUser(ctx context.Context, uid string) error {
	_, err := s.authClient.GetUser(ctx, uid)
	if err == nil {
		return nil
	}

	if !firebaseauth.IsUserNotFound(err) {
		s.log.Error("failed to lookup mqtt firebase user", zap.String("uid", uid), zap.Error(err))
		return fmt.Errorf("lookup firebase user: %w", err)
	}

	params := (&firebaseauth.UserToCreate{}).UID(uid)
	if _, err := s.authClient.CreateUser(ctx, params); err != nil {
		if firebaseauth.IsUIDAlreadyExists(err) {
			s.log.Debug("mqtt firebase user already exists after create attempt", zap.String("uid", uid))
			return nil
		}
		s.log.Error("failed to create mqtt firebase user", zap.String("uid", uid), zap.Error(err))
		return fmt.Errorf("create firebase user: %w", err)
	}

	s.log.Debug("created mqtt firebase user", zap.String("uid", uid))
	return nil
}

func (s *mqttService) signJWT(uid string, customClaims map[string]interface{}) (string, error) {
	now := time.Now().UTC()

	claims := jwt.MapClaims{
		"iss": s.serviceAccountEmail,
		"sub": s.serviceAccountEmail,
		"aud": firebaseAudience,
		"iat": now.Unix(),
		"exp": now.Add(mqttTokenTTL).Unix(),
		"uid": uid,
	}

	for key, val := range customClaims {
		claims[key] = val
	}

	token := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
	if s.privateKeyID != "" {
		token.Header["kid"] = s.privateKeyID
	}

	return token.SignedString(s.privateKey)
}

// BuildMQTTUID derives a stable MQTT user ID from a Firebase UID.
// Result is always ≤ 128 characters.
func BuildMQTTUID(ownerUID string) string {
	uid := fmt.Sprintf("mqtt-%s", ownerUID)
	if len(uid) <= 128 {
		return uid
	}
	sum := sha256.Sum256([]byte(ownerUID))
	return "mqtt-" + hex.EncodeToString(sum[:16])
}

func loadServiceAccountCreds(path string) (*serviceAccountCreds, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}

	var creds serviceAccountCreds
	if err := json.Unmarshal(data, &creds); err != nil {
		return nil, err
	}

	if creds.ClientEmail == "" || creds.PrivateKey == "" {
		return nil, fmt.Errorf("service account credentials missing required fields")
	}

	return &creds, nil
}

func parsePrivateKey(privateKey string) (*rsa.PrivateKey, error) {
	block, _ := pem.Decode([]byte(privateKey))
	if block == nil {
		return nil, fmt.Errorf("invalid PEM private key")
	}

	if parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes); err == nil {
		if key, ok := parsed.(*rsa.PrivateKey); ok {
			return key, nil
		}
		return nil, fmt.Errorf("pkcs8 private key is not RSA")
	}

	key, err := x509.ParsePKCS1PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("parse private key: %w", err)
	}

	return key, nil
}
```

Note: `ErrBadRequest` in the test must be changed to `model.ErrBadRequest` — fix the test file to import `"perseus/internal/model"` and use `model.ErrBadRequest`.

- [ ] **Step 2: Fix the ErrBadRequest import in the test**

In `internal/service/mqtt_service_test.go`, update the import block and the assertion:

```go
import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"os"
	"testing"

	firebaseauth "firebase.google.com/go/v4/auth"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"perseus/internal/model"
	"perseus/internal/service"
)
```

And in `TestGenerateCredentials_EmptyUID`:
```go
assert.True(t, errors.Is(err, model.ErrBadRequest))
```

Also fix the `fakeMQTTCache.Set` signature — the interface above uses `ttl interface{}`. Update the fake:

```go
func (f *fakeMQTTCache) Set(_ context.Context, key string, _ string, _ interface{}) error {
	if f.setErr != nil {
		return f.setErr
	}
	if f.data == nil {
		f.data = make(map[string]string)
	}
	f.data[key] = "1"
	f.setCalls = append(f.setCalls, key)
	return nil
}
```

- [ ] **Step 3: Run unit tests — expect PASS**

```bash
cd /Users/chasetoyo/Documents/perseus
go test -v -run "TestGenerateCredentials|TestBuildMQTTUID" ./internal/service/...
```

Expected output:
```
--- PASS: TestGenerateCredentials_EmptyUID
--- PASS: TestGenerateCredentials_CacheHit_SkipsFirebase
--- PASS: TestGenerateCredentials_CacheMiss_CallsFirebaseAndSetsCache
--- PASS: TestGenerateCredentials_RedisError_FallsThroughToFirebase
--- PASS: TestBuildMQTTUID_Short
--- PASS: TestBuildMQTTUID_Long
PASS
```

- [ ] **Step 4: Commit**

```bash
git add internal/service/mqtt_service.go internal/service/mqtt_service_test.go
git commit -m "feat(mqtt): extract interfaces and add redis user-existence caching"
```

---

## Task 3: Wire Redis cache into main.go and integration test setup

**Files:**
- Modify: `cmd/api/main.go` (line 121 — `NewMQTTService` call)
- Modify: `test/auth_test.go` (lines 75–76 — `NewMQTTService` call in `setupTestEnv`)

`NewMQTTService` now requires a `MQTTCache` argument. The `*redis.Client` is already constructed in both files; wrap it with `service.NewRedisCache`.

- [ ] **Step 1: Update main.go**

In `cmd/api/main.go`, find the line:
```go
mqttService, err := service.NewMQTTService(authClient, cfg.FirebaseServiceAccount, logger)
```

Replace it with:
```go
mqttService, err := service.NewMQTTService(authClient, cfg.FirebaseServiceAccount, service.NewRedisCache(redisClient), logger)
```

Note: `redisClient` is already declared below that line. Move the Redis client construction above the MQTT service construction. The block currently looks like:

```go
mqttService, err := service.NewMQTTService(authClient, cfg.FirebaseServiceAccount, logger)
if err != nil {
    logger.Fatal("failed to initialize mqtt service", zap.Error(err))
}
firebaseAuthService := service.NewFirebaseAuthService(cfg, logger)
// ...
// Redis client   ← currently below mqtt service
redisOpts, err := redis.ParseURL(cfg.RedisURL)
if err != nil {
    logger.Fatal("invalid REDIS_URL", zap.Error(err))
}
redisClient := redis.NewClient(redisOpts)
defer redisClient.Close()
```

Reorder so Redis is constructed first:

```go
// Redis client
redisOpts, err := redis.ParseURL(cfg.RedisURL)
if err != nil {
    logger.Fatal("invalid REDIS_URL", zap.Error(err))
}
redisClient := redis.NewClient(redisOpts)
defer redisClient.Close()

mqttService, err := service.NewMQTTService(authClient, cfg.FirebaseServiceAccount, service.NewRedisCache(redisClient), logger)
if err != nil {
    logger.Fatal("failed to initialize mqtt service", zap.Error(err))
}
firebaseAuthService := service.NewFirebaseAuthService(cfg, logger)
```

Remove the original Redis client block that was further down (now it will be a duplicate).

- [ ] **Step 2: Update test/auth_test.go setupTestEnv**

Find the block in `setupTestEnv` that currently reads:
```go
mqttService, err := service.NewMQTTService(authClient, cfg.FirebaseServiceAccount, log)
require.NoError(t, err, "failed to initialize mqtt service")
```

Replace with:
```go
redisOpts, err := redis.ParseURL(cfg.RedisURL)
require.NoError(t, err, "invalid REDIS_URL")
redisClient := redis.NewClient(redisOpts)
t.Cleanup(func() { redisClient.Close() })

mqttService, err := service.NewMQTTService(authClient, cfg.FirebaseServiceAccount, service.NewRedisCache(redisClient), log)
require.NoError(t, err, "failed to initialize mqtt service")
```

Add the import `"github.com/redis/go-redis/v9"` to `test/auth_test.go` if it isn't already present.

- [ ] **Step 3: Verify it compiles**

```bash
cd /Users/chasetoyo/Documents/perseus
go build ./...
```

Expected: no errors.

- [ ] **Step 4: Commit**

```bash
git add cmd/api/main.go test/auth_test.go
git commit -m "feat(mqtt): wire redis cache into main.go and integration test setup"
```

---

## Task 4: Fix MQTTTopicPrefix default

**Files:**
- Modify: `internal/config/config.go` (line 39)

- [ ] **Step 1: Change the default**

In `internal/config/config.go`, find:
```go
MQTTTopicPrefix: getEnv("MQTT_TOPIC_PREFIX", "raceline"),
```

Replace with:
```go
MQTTTopicPrefix: getEnv("MQTT_TOPIC_PREFIX", "orion"),
```

- [ ] **Step 2: Verify build**

```bash
go build ./...
```

- [ ] **Step 3: Commit**

```bash
git add internal/config/config.go
git commit -m "config: change MQTTTopicPrefix default to orion"
```

---

## Task 5: Enhance integration tests — JWT claims and cache warming

**Files:**
- Modify: `test/mqtt_handler_test.go`

Add two tests to the existing file. The existing four tests remain unchanged.

- [ ] **Step 1: Add JWT claims and cache-warming tests**

Append to `test/mqtt_handler_test.go`:

```go
import (
	// existing imports plus:
	"strings"
	"encoding/base64"
	"encoding/json"
	"context"

	"github.com/redis/go-redis/v9"
)
```

Actually rather than modifying imports in a snippet, add the full two test functions at the bottom of the existing file. The imports needed (`encoding/base64`, `strings`, `encoding/json`, `context`, `github.com/redis/go-redis/v9`) — check which are already imported and add any missing ones.

```go
// TestMQTTCredentials_JWTClaimsAreCorrect verifies the returned access_token is a
// well-formed JWT whose payload contains the expected MQTT-specific claims.
func TestMQTTCredentials_JWTClaimsAreCorrect(t *testing.T) {
	env := setupTestEnv(t)
	fbUser := createFirebaseUser(t, env)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/mqtt/credentials", nil)
	req.Header.Set("Authorization", "Bearer "+fbUser.IDToken)
	env.router.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code)

	var resp model.CustomTokenExchangeResponse
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))

	// A JWT has three base64url-encoded sections separated by dots.
	parts := strings.Split(resp.AccessToken, ".")
	require.Len(t, parts, 3, "access_token must be a three-part JWT")

	// Decode the payload (second part). Add padding if needed.
	payload := parts[1]
	if rem := len(payload) % 4; rem != 0 {
		payload += strings.Repeat("=", 4-rem)
	}
	raw, err := base64.URLEncoding.DecodeString(payload)
	require.NoError(t, err, "JWT payload must be valid base64url")

	var claims map[string]interface{}
	require.NoError(t, json.Unmarshal(raw, &claims))

	assert.Equal(t, true, claims["mqtt"], "mqtt claim must be true")
	assert.Equal(t, fbUser.UID, claims["parent_uid"], "parent_uid must equal the Firebase UID")
	assert.Equal(t, resp.UserID, claims["username"], "username claim must match returned user_id")
	assert.Equal(t, resp.UserID, claims["clientid"], "clientid claim must match returned user_id")
}

// TestMQTTCredentials_CacheWarms verifies that after a successful credential request
// the Redis key mqtt:user:{mqttUID}:exists is set.
func TestMQTTCredentials_CacheWarms(t *testing.T) {
	env := setupTestEnv(t)
	fbUser := createFirebaseUser(t, env)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/mqtt/credentials", nil)
	req.Header.Set("Authorization", "Bearer "+fbUser.IDToken)
	env.router.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code)

	var resp model.CustomTokenExchangeResponse
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))

	// Inspect Redis directly.
	cfg, err := config.Load()
	require.NoError(t, err)
	opts, err := redis.ParseURL(cfg.RedisURL)
	require.NoError(t, err)
	rc := redis.NewClient(opts)
	t.Cleanup(func() { rc.Close() })

	cacheKey := "mqtt:user:" + resp.UserID + ":exists"
	val, err := rc.Get(context.Background(), cacheKey).Result()
	require.NoError(t, err, "cache key %s must exist after credential request", cacheKey)
	assert.Equal(t, "1", val)
}
```

Add any missing imports to the existing import block at the top of `test/mqtt_handler_test.go`:
```go
import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"perseus/internal/config"
	"perseus/internal/model"
)
```

- [ ] **Step 2: Verify it compiles**

```bash
go build ./test/...
```

- [ ] **Step 3: Commit**

```bash
git add test/mqtt_handler_test.go
git commit -m "test(mqtt): add JWT claims and cache warming integration tests"
```

---

## Task 6: Add EMQX to docker-compose

**Files:**
- Create: `deploy/emqx/emqx.conf`
- Create: `deploy/emqx/acl.conf`
- Create: `deploy/emqx/README.md`
- Modify: `docker-compose.yml`

- [ ] **Step 1: Create deploy/emqx/ directory and config files**

```bash
mkdir -p /Users/chasetoyo/Documents/perseus/deploy/emqx
```

Create `deploy/emqx/emqx.conf`:

```hocon
## EMQX local-dev configuration for Perseus.
## JWT authentication using the Firebase service account public key.
## Static file ACL — users may only pub/sub under their own orion/{username}/sessions/# namespace.

authentication = [
  {
    mechanism = jwt
    use_jwks = false
    algorithm = RS256
    public_key = "/opt/emqx/etc/jwt_public_key.pem"
    from = password
    verify_claims {
      mqtt = "true"
      username = "${username}"
    }
    enable = true
  }
]

authorization {
  no_match = deny
  deny_action = disconnect
  cache {
    enable = true
    max_size = 32
    ttl = 1m
  }
  sources = [
    {
      type = file
      enable = true
      path = "/opt/emqx/etc/acl.conf"
    }
  ]
}
```

Create `deploy/emqx/acl.conf`:

```erlang
%% Perseus MQTT ACL rules.
%% %u is substituted with the authenticated MQTT username (= mqtt-{firebaseUID}).
%% Users may publish and subscribe only within their own orion namespace.

{allow, all, subscribe, ["orion/%u/sessions/#"]}.
{allow, all, publish,   ["orion/%u/sessions/#"]}.
{deny,  all}.
```

Create `deploy/emqx/README.md`:

```markdown
# EMQX Local Dev Setup

## One-time: extract the Firebase service account public key

EMQX verifies JWT signatures using the RSA public key from the Firebase service account.
Run this once and commit the result (it is a public key — no secrets).

```bash
cat /path/to/firebase-service-account.json \
  | jq -r '.private_key' \
  | openssl rsa -pubout \
  > deploy/emqx/jwt_public_key.pem
```

The `jwt_public_key.pem` file is mounted into the EMQX container at
`/opt/emqx/etc/jwt_public_key.pem`.

## Dashboard

http://localhost:18083 — default credentials: `admin` / `public`

## Topic structure

```
orion/{mqttUserID}/sessions/{sessionID}/samples
orion/{mqttUserID}/sessions/{sessionID}/events
```

`mqttUserID` is the `user_id` returned by `GET /api/v1/mqtt/credentials`.
```
```

- [ ] **Step 2: Add EMQX service to docker-compose.yml**

In `docker-compose.yml`, add the following service block after the `telemetry-worker` service and before `dbmate`:

```yaml
  emqx:
    image: emqx/emqx:5.8
    container_name: perseus-emqx
    ports:
      - "1883:1883"    # MQTT TCP
      - "8083:8083"    # MQTT over WebSocket
      - "18083:18083"  # EMQX dashboard (admin/public)
    volumes:
      - ./deploy/emqx/emqx.conf:/opt/emqx/etc/emqx.conf
      - ./deploy/emqx/acl.conf:/opt/emqx/etc/acl.conf
      - ./deploy/emqx/jwt_public_key.pem:/opt/emqx/etc/jwt_public_key.pem
    networks:
      - perseus-network
    restart: unless-stopped
    healthcheck:
      test: ["CMD", "/opt/emqx/bin/emqx", "ctl", "status"]
      interval: 10s
      timeout: 5s
      retries: 10
```

- [ ] **Step 3: Create a placeholder for jwt_public_key.pem**

The `jwt_public_key.pem` file must exist before `docker-compose up` will succeed (Docker bind-mount fails on missing files). Add a `.gitkeep`-style placeholder with instructions:

```bash
echo "# Run the command in deploy/emqx/README.md to generate this file." \
  > /Users/chasetoyo/Documents/perseus/deploy/emqx/jwt_public_key.pem
```

Add `jwt_public_key.pem` to `.gitignore` if it will eventually contain a real key (it shouldn't — public keys are safe to commit — but the placeholder content above is harmless either way).

Actually: since this IS a public key file it's safe to commit once generated. Leave the placeholder so docker-compose doesn't fail when the repo is freshly cloned without running the README setup step.

- [ ] **Step 4: Verify docker-compose config parses**

```bash
cd /Users/chasetoyo/Documents/perseus
docker compose config --quiet
```

Expected: no errors.

- [ ] **Step 5: Commit**

```bash
git add deploy/emqx/ docker-compose.yml
git commit -m "feat(emqx): add EMQX 5.8 to docker-compose with JWT auth and static ACL"
```

---

## Task 7: Smoke-test the full stack locally

This task verifies everything works together before the PR. It is manual/observational.

- [ ] **Step 1: Extract the public key (if not done)**

```bash
cat /path/to/firebase-service-account.json \
  | jq -r '.private_key' \
  | openssl rsa -pubout \
  > deploy/emqx/jwt_public_key.pem
```

- [ ] **Step 2: Start the stack**

```bash
docker compose up -d db redis emqx
```

Wait for EMQX to be healthy (watch `docker compose ps` until `emqx` shows `healthy`).

- [ ] **Step 3: Run unit tests**

```bash
go test -v -run "TestGenerateCredentials|TestBuildMQTTUID" ./internal/service/...
```

Expected: all 6 tests PASS.

- [ ] **Step 4: Run integration tests**

```bash
go test -v ./test/... -run "TestMQTT"
```

Expected: all 6 MQTT integration tests PASS (4 existing + 2 new).

- [ ] **Step 5: Verify EMQX authentication end-to-end**

```bash
# 1. Get a test Firebase ID token (reuse one from a recent integration test run or use curl)
# 2. Call the credentials endpoint
curl -s -H "Authorization: Bearer <ID_TOKEN>" http://localhost:8080/api/v1/mqtt/credentials | jq .

# Expected: { "user_id": "mqtt-...", "access_token": "eyJ...", "expires_in": "3600", "token_type": "Bearer" }

# 3. Connect to EMQX using mosquitto_pub (install with: brew install mosquitto)
USER_ID="<user_id from above>"
TOKEN="<access_token from above>"
mosquitto_pub \
  -h localhost -p 1883 \
  -i "$USER_ID" \
  -u "$USER_ID" \
  -P "$TOKEN" \
  -t "orion/$USER_ID/sessions/test-session/samples" \
  -m '{"test": true}'
```

Expected: `mosquitto_pub` exits with code 0 (no error = authenticated and message published).

- [ ] **Step 6: Final build check**

```bash
go build ./...
go test ./internal/... 
```

Expected: clean build, all unit tests pass.

---

## Self-Review

**Spec coverage check:**

| Spec requirement | Task |
|---|---|
| Redis user-existence caching (option C) | Task 2 (`ensureFirebaseUserCached`) |
| `FirebaseAuthClient` interface for testability | Task 2 |
| `MQTTCache` interface + `NewRedisCache` | Task 2 |
| `NewMQTTService` accepts cache | Task 2 |
| Wire Redis in `main.go` | Task 3 |
| Wire Redis in `setupTestEnv` | Task 3 |
| `MQTTTopicPrefix` default → `"orion"` | Task 4 |
| Unit tests: EmptyUID, CacheHit, CacheMiss, RedisError, BuildMQTTUID | Tasks 1–2 |
| Integration tests: JWT claims + cache warming | Task 5 |
| EMQX JWT auth config | Task 6 |
| EMQX static ACL (`orion/%u/sessions/#`) | Task 6 |
| EMQX in docker-compose | Task 6 |
| Public key extraction instructions | Task 6 (README) |
| Smoke test | Task 7 |

All spec requirements are covered.

**Type consistency check:**
- `MQTTCache.Set` signature uses `ttl interface{}` — both the `redisMQTTCache` adapter and `fakeMQTTCache` implement this. The `ensureFirebaseUserCached` calls `s.cache.Set(ctx, cacheKey, "1", mqttUserCacheTTL)` where `mqttUserCacheTTL` is `time.Duration` — consistent.
- `BuildMQTTUID` is exported in Task 2 and referenced as `service.BuildMQTTUID` in unit tests — consistent.
- `service.FirebaseAuthClient` is the interface; `fakeFirebaseAuthClient` implements it — consistent.
- `service.MQTTCache` is the interface; `fakeMQTTCache` implements it — consistent.
- `service.NewRedisCache(redisClient)` is called in both `main.go` and `test/auth_test.go` — consistent.

**Placeholder scan:** No TBDs, no "similar to Task N" references, all code blocks are complete.
