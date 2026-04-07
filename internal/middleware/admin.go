package middleware

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
)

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

		isAdmin, _ := token.Claims["admin"].(bool)
		if !isAdmin {
			log.Warn("require_admin: caller lacks admin claim",
				zap.String("uid", token.UID),
				zap.String("request_id", reqID))
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "forbidden"})
			return
		}

		c.Next()
	}
}
