package middleware_test

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	limiter "github.com/ulule/limiter/v3"
	memstore "github.com/ulule/limiter/v3/drivers/store/memory"

	"perseus/internal/middleware"
)

func newTestRouter(l *limiter.Limiter) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(middleware.RateLimit(l))
	r.GET("/ping", func(c *gin.Context) { c.Status(http.StatusOK) })
	return r
}

func newLimiter(limit int64, period time.Duration) *limiter.Limiter {
	rate := limiter.Rate{Limit: limit, Period: period}
	store := memstore.NewStore()
	return limiter.New(store, rate)
}

// TestRateLimit_AllowsRequestsWithinLimit verifies that requests below the limit are passed through.
func TestRateLimit_AllowsRequestsWithinLimit(t *testing.T) {
	t.Parallel()
	l := newLimiter(3, time.Minute)
	router := newTestRouter(l)

	for i := 0; i < 3; i++ {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/ping", nil)
		req.RemoteAddr = "10.0.0.1:1234"
		router.ServeHTTP(w, req)
		assert.Equal(t, http.StatusOK, w.Code, "request %d of 3 should be allowed", i+1)
	}
}

// TestRateLimit_BlocksRequestsOverLimit verifies that the (limit+1)th request returns 429.
func TestRateLimit_BlocksRequestsOverLimit(t *testing.T) {
	t.Parallel()
	l := newLimiter(3, time.Minute)
	router := newTestRouter(l)

	for i := 0; i < 3; i++ {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/ping", nil)
		req.RemoteAddr = "10.0.0.2:1234"
		router.ServeHTTP(w, req)
		assert.Equal(t, http.StatusOK, w.Code)
	}

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/ping", nil)
	req.RemoteAddr = "10.0.0.2:1234"
	router.ServeHTTP(w, req)
	assert.Equal(t, http.StatusTooManyRequests, w.Code, "4th request should be rate limited")
}

// TestRateLimit_IsolatesClientsByIP verifies that different IPs have independent counters.
func TestRateLimit_IsolatesClientsByIP(t *testing.T) {
	t.Parallel()
	l := newLimiter(2, time.Minute)
	router := newTestRouter(l)

	// Exhaust limit for first IP.
	for i := 0; i < 2; i++ {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/ping", nil)
		req.RemoteAddr = "10.0.0.10:1234"
		router.ServeHTTP(w, req)
	}
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/ping", nil)
	req.RemoteAddr = "10.0.0.10:1234"
	router.ServeHTTP(w, req)
	assert.Equal(t, http.StatusTooManyRequests, w.Code, "first IP should be rate limited")

	// Second IP should still be allowed.
	w2 := httptest.NewRecorder()
	req2 := httptest.NewRequest(http.MethodGet, "/ping", nil)
	req2.RemoteAddr = "10.0.0.11:1234"
	router.ServeHTTP(w2, req2)
	assert.Equal(t, http.StatusOK, w2.Code, "second IP should not be affected")
}

func newProxiedRouter(l *limiter.Limiter, hops int) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(middleware.RateLimitBehindProxy(l, hops))
	r.GET("/ping", func(c *gin.Context) { c.Status(http.StatusOK) })
	return r
}

func proxiedRequest(router *gin.Engine, forwardedFor string) int {
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/ping", nil)
	req.RemoteAddr = "169.254.8.1:1234"
	if forwardedFor != "" {
		req.Header.Set("X-Forwarded-For", forwardedFor)
	}
	router.ServeHTTP(w, req)
	return w.Code
}

// TestRateLimitBehindProxy_IgnoresSpoofedForwardedEntries verifies that a caller who
// prepends fake addresses is still counted under the address the proxy appended.
func TestRateLimitBehindProxy_IgnoresSpoofedForwardedEntries(t *testing.T) {
	t.Parallel()
	router := newProxiedRouter(newLimiter(2, time.Minute), 1)

	assert.Equal(t, http.StatusOK, proxiedRequest(router, "1.1.1.1, 203.0.113.9"))
	assert.Equal(t, http.StatusOK, proxiedRequest(router, "2.2.2.2, 203.0.113.9"))
	assert.Equal(t, http.StatusTooManyRequests, proxiedRequest(router, "3.3.3.3, 203.0.113.9"),
		"a fresh spoofed prefix must not reset the limit")
}

// TestRateLimitBehindProxy_SeparatesRealClients verifies different real addresses stay independent.
func TestRateLimitBehindProxy_SeparatesRealClients(t *testing.T) {
	t.Parallel()
	router := newProxiedRouter(newLimiter(1, time.Minute), 1)

	assert.Equal(t, http.StatusOK, proxiedRequest(router, "203.0.113.1"))
	assert.Equal(t, http.StatusOK, proxiedRequest(router, "203.0.113.2"))
	assert.Equal(t, http.StatusTooManyRequests, proxiedRequest(router, "203.0.113.1"))
}

// TestRateLimitBehindProxy_FallsBackToSocketAddress verifies a missing or garbage
// header is keyed by the connecting address instead of being trusted.
func TestRateLimitBehindProxy_FallsBackToSocketAddress(t *testing.T) {
	t.Parallel()
	router := newProxiedRouter(newLimiter(1, time.Minute), 1)

	assert.Equal(t, http.StatusOK, proxiedRequest(router, ""))
	assert.Equal(t, http.StatusTooManyRequests, proxiedRequest(router, "not-an-ip"))
}
