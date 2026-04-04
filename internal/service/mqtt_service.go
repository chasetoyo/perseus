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
	Set(ctx context.Context, key string, value string, ttl time.Duration) error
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

func (r *redisMQTTCache) Set(ctx context.Context, key string, value string, ttl time.Duration) error {
	return r.c.Set(ctx, key, value, ttl).Err()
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

// NewMQTTService constructs an MQTTService.
// Pass service.NewRedisCache(redisClient) for cache in production.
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
// Result is always <= 128 characters.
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
