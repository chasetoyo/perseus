package middleware

import (
	"github.com/gin-gonic/gin"
	limiter "github.com/ulule/limiter/v3"
	limitergin "github.com/ulule/limiter/v3/drivers/middleware/gin"
)

// RateLimit returns a Gin middleware that enforces the given limiter.
// Requests that exceed the rate return 429 with X-RateLimit-* headers.
// The key is derived from the client IP (c.ClientIP()).
func RateLimit(l *limiter.Limiter) gin.HandlerFunc {
	return limitergin.NewMiddleware(l)
}
