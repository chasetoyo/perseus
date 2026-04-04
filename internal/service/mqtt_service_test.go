package service_test

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	firebaseauth "firebase.google.com/go/v4/auth"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"perseus/internal/model"
	"perseus/internal/service"
)

// ── Fakes ─────────────────────────────────────────────────────────────────────

// fakeFirebaseAuthClient satisfies service.FirebaseAuthClient without hitting Firebase.
// GetUser always succeeds (simulates user already exists).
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
	getErr   error    // if non-nil, Get returns this error
	setErr   error    // if non-nil, Set returns this error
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

func (f *fakeMQTTCache) Set(_ context.Context, key string, _ string, _ time.Duration) error {
	if f.setErr != nil {
		return f.setErr
	}
	f.data[key] = "1"
	f.setCalls = append(f.setCalls, key)
	return nil
}

// ── Helpers ───────────────────────────────────────────────────────────────────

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
	assert.True(t, errors.Is(err, model.ErrBadRequest))
}

func TestGenerateCredentials_CacheHit_SkipsFirebase(t *testing.T) {
	t.Parallel()
	authClient := &fakeFirebaseAuthClient{}
	cache := newFakeMQTTCache()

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
	cache := newFakeMQTTCache()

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
	cache.getErr = errors.New("redis connection failed")

	uid := "test-firebase-uid-err"
	svc := newTestMQTTService(t, authClient, cache)
	resp, err := svc.GenerateCredentials(context.Background(), uid)

	require.NoError(t, err, "Redis error must not fail the overall request")
	assert.NotEmpty(t, resp.AccessToken)
	assert.Len(t, authClient.getCalls, 1, "Firebase must still be called when Redis errors")
	assert.Len(t, cache.setCalls, 1, "Redis Set must be attempted after Firebase success even when Get errored")
}

func TestGenerateCredentials_CacheSetFailure_StillReturnsCredentials(t *testing.T) {
	t.Parallel()
	authClient := &fakeFirebaseAuthClient{}
	cache := newFakeMQTTCache()
	cache.setErr = errors.New("redis write failed")

	uid := "test-firebase-uid-setfail"
	svc := newTestMQTTService(t, authClient, cache)
	resp, err := svc.GenerateCredentials(context.Background(), uid)

	require.NoError(t, err, "cache Set failure must not fail the request")
	assert.NotEmpty(t, resp.AccessToken)
	assert.Len(t, authClient.getCalls, 1, "Firebase must still be called")
}

func TestBuildMQTTUID_Short(t *testing.T) {
	t.Parallel()
	uid := service.BuildMQTTUID("abc")
	assert.Equal(t, "mqtt-abc", uid)
}

func TestBuildMQTTUID_Long(t *testing.T) {
	t.Parallel()
	longUID := strings.Repeat("a", 130)
	uid := service.BuildMQTTUID(longUID)
	assert.LessOrEqual(t, len(uid), 128)
	assert.Greater(t, len(uid), 0)
}
