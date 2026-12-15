package middleware

import (
	"net"
	"strings"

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

// RateLimitBehindProxy is RateLimit for a service that sits behind hops proxies
// (Cloud Run is one). Gin trusts X-Forwarded-For from anyone by default, so a
// caller could send a fresh fake address on every request and never be limited.
// Each proxy appends the address it saw to the end of the header, so the entry
// hops places from the right is the only one the caller can't forge.
// hops <= 0 behaves exactly like RateLimit.
func RateLimitBehindProxy(l *limiter.Limiter, hops int) gin.HandlerFunc {
	if hops <= 0 {
		return RateLimit(l)
	}
	return limitergin.NewMiddleware(l, limitergin.WithKeyGetter(func(c *gin.Context) string {
		return trustedClientIP(c, hops)
	}))
}

// trustedClientIP returns the forwarded address hops entries from the right, or the
// socket address when the header is missing or malformed (a request that skipped
// the proxy is keyed by who actually connected).
func trustedClientIP(c *gin.Context, hops int) string {
	entries := strings.Split(c.GetHeader("X-Forwarded-For"), ",")
	if i := len(entries) - hops; i >= 0 && i < len(entries) {
		if ip := strings.TrimSpace(entries[i]); net.ParseIP(ip) != nil {
			return ip
		}
	}
	return c.RemoteIP()
}
