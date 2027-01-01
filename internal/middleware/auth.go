package middleware

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"firebase.google.com/go/v4/auth"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"go.uber.org/zap"

	"perseus/internal/model"
	"perseus/internal/repository"
)

type contextKey string

const (
	authorizationHeader = "Authorization"
	bearerPrefix        = "Bearer "
	firebaseUIDKey      = contextKey("firebase_uid")
	firebaseTokenKey    = contextKey("firebase_token")
	requestIDKey        = contextKey("request_id")
	requestIDHeader     = "X-Request-ID"
)

// Authenticator handles Firebase Authentication token verification.
type Authenticator struct {
	client *auth.Client
	log    *zap.Logger
}

// NewAuthenticator creates a new Authenticator instance.
func NewAuthenticator(client *auth.Client, log *zap.Logger) *Authenticator {
	return &Authenticator{client: client, log: log}
}

// Middleware validates Firebase ID tokens and enriches request context with the UID.
func (a *Authenticator) Middleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		reqID := requestIDFromContext(c.Request.Context())

		authHeader := c.GetHeader(authorizationHeader)
		if authHeader == "" {
			a.log.Warn("missing authorization header", zap.String("request_id", reqID))
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "missing authorization header"})
			return
		}

		if !strings.HasPrefix(authHeader, bearerPrefix) {
			a.log.Warn("invalid authorization header format", zap.String("request_id", reqID))
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "invalid authorization header"})
			return
		}

		tokenString := strings.TrimPrefix(authHeader, bearerPrefix)
		token, err := a.client.VerifyIDToken(c.Request.Context(), tokenString)
		if err != nil {
			if isRejectedToken(err) {
				a.log.Warn("failed to verify id token", zap.String("request_id", reqID), zap.Error(err))
				c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "invalid token"})
				return
			}
			a.log.Error("cannot verify id tokens", zap.String("request_id", reqID), zap.Error(err))
			c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"error": "cannot verify token"})
			return
		}

		uid := token.UID
		ctx := WithFirebaseUID(c.Request.Context(), uid)
		ctx = context.WithValue(ctx, firebaseTokenKey, token)
		c.Request = c.Request.WithContext(ctx)
		c.Set(string(firebaseUIDKey), uid)
		c.Set(string(firebaseTokenKey), token)

		c.Next()
	}
}

// isRejectedToken reports whether the token itself is bad, rather than this
// server being unable to check it: no project id, or Google's public keys out
// of reach. The app signs the driver out on a 401, so only a bad token may
// earn one.
//
// A user who no longer exists is only ever reported by the auth emulator, which
// looks the account up on every check.
func isRejectedToken(err error) bool {
	return auth.IsIDTokenInvalid(err) || auth.IsUserNotFound(err)
}

// WithFirebaseUID returns a context carrying a verified Firebase UID.
func WithFirebaseUID(ctx context.Context, uid string) context.Context {
	return context.WithValue(ctx, firebaseUIDKey, uid)
}

// FirebaseUIDFromContext retrieves the Firebase UID from context if available.
func FirebaseUIDFromContext(ctx context.Context) (string, bool) {
	val := ctx.Value(firebaseUIDKey)
	if uid, ok := val.(string); ok && uid != "" {
		return uid, true
	}
	return "", false
}

// FirebaseTokenFromContext retrieves the verified Firebase token from context.
func FirebaseTokenFromContext(ctx context.Context) (*auth.Token, bool) {
	val := ctx.Value(firebaseTokenKey)
	if t, ok := val.(*auth.Token); ok && t != nil {
		return t, true
	}
	return nil, false
}

// RequestIDFromContext retrieves the request ID from context.
func requestIDFromContext(ctx context.Context) string {
	val := ctx.Value(requestIDKey)
	if id, ok := val.(string); ok {
		return id
	}
	return ""
}

// userIDCacheTTL bounds how long a resolved user id is reused: how long a
// deleted user can keep resolving on an instance that saw them recently.
const userIDCacheTTL = time.Minute

// userIDCacheMax caps the entries; past it the cache is emptied and refills.
const userIDCacheMax = 10_000

type userIDEntry struct {
	id      string
	expires time.Time
}

// UserUUIDMiddleware resolves the Firebase UID (set by AuthMiddleware) to an internal user UUID
// and stores it in the Gin context under the key "user_uuid".
//
// The mapping never changes for a user, so it is cached in process for
// userIDCacheTTL rather than read from the database on every request. Misses
// are not cached, so a user who has just registered resolves at once.
func UserUUIDMiddleware(userRepo repository.UserRepository, log *zap.Logger) gin.HandlerFunc {
	var (
		mu    sync.Mutex
		cache = map[string]userIDEntry{}
	)
	return func(c *gin.Context) {
		firebaseUID, ok := FirebaseUIDFromContext(c.Request.Context())
		if !ok {
			c.Next()
			return
		}
		now := time.Now()
		mu.Lock()
		entry, hit := cache[firebaseUID]
		mu.Unlock()
		if hit && now.Before(entry.expires) {
			c.Set("user_uuid", entry.id)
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
		id := user.ID.String()
		mu.Lock()
		if len(cache) >= userIDCacheMax {
			clear(cache)
		}
		cache[firebaseUID] = userIDEntry{id: id, expires: now.Add(userIDCacheTTL)}
		mu.Unlock()
		c.Set("user_uuid", id)
		c.Next()
	}
}

// Logger provides structured logging for each HTTP request, including a unique request ID.
func Logger(log *zap.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		path := c.FullPath()
		if path == "" {
			path = c.Request.URL.Path
		}

		// Generate or propagate request ID.
		reqID := c.GetHeader(requestIDHeader)
		if reqID == "" {
			reqID = uuid.New().String()
		}
		ctx := context.WithValue(c.Request.Context(), requestIDKey, reqID)
		c.Request = c.Request.WithContext(ctx)
		c.Header(requestIDHeader, reqID)

		c.Next()

		duration := time.Since(start)
		fields := []zap.Field{
			zap.String("request_id", reqID),
			zap.String("method", c.Request.Method),
			zap.String("path", path),
			zap.Int("status", c.Writer.Status()),
			zap.Duration("duration", duration),
			zap.Int("response_size", c.Writer.Size()),
			zap.String("client_ip", c.ClientIP()),
		}

		if len(c.Errors) > 0 {
			for _, err := range c.Errors {
				fields = append(fields, zap.Error(err))
			}
			log.Error("request completed with errors", fields...)
			return
		}

		log.Info("request completed", fields...)
	}
}
