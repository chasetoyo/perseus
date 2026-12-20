package middleware_test

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"

	"perseus/internal/middleware"
)

// guardedRouter echoes the body length so tests can see the handler still gets
// the bytes after RejectNUL has read them.
func guardedRouter(limit int64, overrides map[string]int64) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(middleware.BodyLimit(limit, overrides), middleware.RejectNUL())
	handler := func(c *gin.Context) {
		body, err := io.ReadAll(c.Request.Body)
		if errors.Is(err, middleware.ErrNULInBody) {
			c.Status(http.StatusBadRequest) // what a handler's failed decode answers
			return
		}
		if err != nil {
			c.Status(http.StatusRequestEntityTooLarge)
			return
		}
		c.JSON(http.StatusOK, gin.H{"bytes": len(body)})
	}
	r.POST("/small", handler)
	r.POST("/big", handler)
	r.GET("/q", handler)
	return r
}

func post(r *gin.Engine, path, contentType, body string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Content-Type", contentType)
	r.ServeHTTP(w, req)
	return w
}

func TestBodyLimit_RejectsDeclaredOversizeBody(t *testing.T) {
	t.Parallel()
	r := guardedRouter(10, nil)

	assert.Equal(t, http.StatusOK, post(r, "/small", "application/json", `{"a":1}`).Code)
	assert.Equal(t, http.StatusRequestEntityTooLarge,
		post(r, "/small", "application/json", `{"a":"0123456789"}`).Code)
}

func TestBodyLimit_RouteOverrideRaisesTheLimit(t *testing.T) {
	t.Parallel()
	r := guardedRouter(10, map[string]int64{"/big": 100})

	body := `{"a":"0123456789"}` // 18 bytes: over the default, under the override
	assert.Equal(t, http.StatusRequestEntityTooLarge, post(r, "/small", "application/json", body).Code)
	assert.Equal(t, http.StatusOK, post(r, "/big", "application/json", body).Code)
}

func TestBodyLimit_CutsOffBodyThatHidesItsLength(t *testing.T) {
	t.Parallel()
	r := guardedRouter(10, nil)

	// ContentLength -1 is what a chunked upload looks like: no up-front size to check.
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/small", strings.NewReader(strings.Repeat("x", 500)))
	req.ContentLength = -1
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusRequestEntityTooLarge, w.Code)
}

func TestRejectNUL_Body(t *testing.T) {
	t.Parallel()
	r := guardedRouter(1<<20, nil)

	tests := []struct {
		name string
		body string
		want int
	}{
		{"escaped NUL is refused", `{"name":"a\u0000b"}`, http.StatusBadRequest},
		{"NUL after an escaped backslash is real", `{"name":"a\\\u0000b"}`, http.StatusBadRequest},
		{"text that looks like an escape is allowed", `{"name":"a\\u0000b"}`, http.StatusOK},
		{"ordinary body passes", `{"name":"ok"}`, http.StatusOK},
		{"other unicode escapes pass", `{"name":"café"}`, http.StatusOK},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, post(r, "/small", "application/json", tc.body).Code)
		})
	}
}

func TestRejectNUL_HandlerStillReadsTheBody(t *testing.T) {
	t.Parallel()
	r := guardedRouter(1<<20, nil)

	w := post(r, "/small", "application/json", `{"name":"ok"}`)

	assert.Equal(t, http.StatusOK, w.Code)
	assert.JSONEq(t, `{"bytes":13}`, w.Body.String())
}

func TestRejectNUL_Query(t *testing.T) {
	t.Parallel()
	r := guardedRouter(1<<20, nil)

	for query, want := range map[string]int{
		"name=a%00b":  http.StatusBadRequest,
		"name=ab":     http.StatusOK,
		"name=100%25": http.StatusOK,
	} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/q?"+query, nil))
		assert.Equal(t, want, w.Code, query)
	}
}

func TestRejectNUL_EscapeSplitAcrossReads(t *testing.T) {
	t.Parallel()
	r := guardedRouter(1<<20, nil)

	// iotest.OneByteReader hands the guard one byte per Read.
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/small", iotest.OneByteReader(strings.NewReader(`{"name":"a\\\u0000b"}`)))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestRejectNUL_IgnoresNonJSONBodies(t *testing.T) {
	t.Parallel()
	r := guardedRouter(1<<20, nil)

	// Only JSON bodies are inspected: the check is about the JSON escape syntax.
	assert.Equal(t, http.StatusOK, post(r, "/small", "text/plain", `a\u0000b`).Code)
}
