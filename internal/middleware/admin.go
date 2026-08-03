package middleware

import (
	"net/http"

	"firebase.google.com/go/v4/auth"
	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
)

// IsAdminToken reports whether a verified Firebase token carries the admin:true
// custom claim. Exported so callers outside this package (e.g. the track
// service, which needs admin status for authorization decisions rather than
// a hard route gate) can reuse the exact same type assertion RequireAdmin
// uses, rather than each duplicating `token.Claims["admin"].(bool)` inline.
func IsAdminToken(token *auth.Token) bool {
	if token == nil {
		return false
	}
	isAdmin, _ := token.Claims["admin"].(bool)
	return isAdmin
}

// RequireAdmin aborts with 403 if the verified Firebase token does not carry admin:true.
// Must be chained after the auth Middleware.
func RequireAdmin(log *zap.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		reqID := requestIDFromContext(c.Request.Context())

		token, ok := FirebaseTokenFromContext(c.Request.Context())
		if !ok {
			log.Warn("require_admin: token missing from context — possible middleware chain misconfiguration",
				zap.String("request_id", reqID))
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "forbidden"})
			return
		}

		if !IsAdminToken(token) {
			log.Warn("require_admin: caller lacks admin claim",
				zap.String("uid", token.UID),
				zap.String("request_id", reqID))
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "forbidden"})
			return
		}

		c.Next()
	}
}
