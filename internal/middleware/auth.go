package middleware

import (
	"context"
	"errors"
	"net/http"
	"strings"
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
			a.log.Warn("failed to verify id token", zap.String("request_id", reqID), zap.Error(err))
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "invalid token"})
			return
		}

		uid := token.UID
		ctx := context.WithValue(c.Request.Context(), firebaseUIDKey, uid)
		ctx = context.WithValue(ctx, firebaseTokenKey, token)
		c.Request = c.Request.WithContext(ctx)
		c.Set(string(firebaseUIDKey), uid)
		c.Set(string(firebaseTokenKey), token)

		c.Next()
	}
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

// UserUUIDMiddleware resolves the Firebase UID (set by AuthMiddleware) to an internal user UUID
// and stores it in the Gin context under the key "user_uuid".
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

		log.Info("request started",
			zap.String("request_id", reqID),
			zap.String("method", c.Request.Method),
			zap.String("path", path),
			zap.String("client_ip", c.ClientIP()),
		)

		c.Next()

		duration := time.Since(start)
		fields := []zap.Field{
			zap.String("request_id", reqID),
			zap.String("method", c.Request.Method),
			zap.String("path", path),
			zap.Int("status", c.Writer.Status()),
			zap.Duration("duration", duration),
			zap.Int("response_size", c.Writer.Size()),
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
