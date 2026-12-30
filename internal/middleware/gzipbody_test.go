package middleware_test

import (
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"perseus/internal/middleware"
)

func gzipped(t *testing.T, s string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	_, err := zw.Write([]byte(s))
	require.NoError(t, err)
	require.NoError(t, zw.Close())
	return buf.Bytes()
}

// gunzipRouter has the production order: size limit, unpacking, NUL check.
func gunzipRouter(limit int64) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(
		middleware.BodyLimit(limit, nil),
		middleware.GunzipBody(map[string]int64{"/zip": limit}),
		middleware.RejectNUL(),
	)
	handler := func(c *gin.Context) {
		body, err := io.ReadAll(c.Request.Body)
		var tooBig *http.MaxBytesError
		switch {
		case errors.As(err, &tooBig):
			c.Status(http.StatusRequestEntityTooLarge)
		case err != nil:
			c.Status(http.StatusBadRequest)
		default:
			c.Data(http.StatusOK, "application/json", body)
		}
	}
	r.POST("/zip", handler)
	r.POST("/plain", handler)
	return r
}

func postEncoded(r *gin.Engine, path, encoding string, body []byte) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if encoding != "" {
		req.Header.Set("Content-Encoding", encoding)
	}
	r.ServeHTTP(w, req)
	return w
}

func TestGunzipBody(t *testing.T) {
	t.Parallel()
	const body = `{"name":"ok"}`
	zipped := gzipped(t, body)
	r := gunzipRouter(1 << 10)

	tests := []struct {
		name     string
		path     string
		encoding string
		body     []byte
		want     int
		echoed   string
	}{
		{"unpacks gzip", "/zip", "gzip", zipped, http.StatusOK, body},
		{"plain body still works", "/zip", "", []byte(body), http.StatusOK, body},
		{"other routes are left alone", "/plain", "gzip", zipped, http.StatusOK, string(zipped)},
		{"body that is not gzip", "/zip", "gzip", []byte(body), http.StatusBadRequest, ""},
		{"body cut short", "/zip", "gzip", zipped[:len(zipped)-6], http.StatusBadRequest, ""},
		{"NUL inside gzip", "/zip", "gzip", gzipped(t, `{"name":"a\u0000b"}`), http.StatusBadRequest, ""},
		{"small body that unpacks past the limit", "/zip", "gzip",
			gzipped(t, strings.Repeat("x", 100<<10)), http.StatusRequestEntityTooLarge, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			w := postEncoded(r, tc.path, tc.encoding, tc.body)
			assert.Equal(t, tc.want, w.Code)
			assert.Equal(t, tc.echoed, w.Body.String())
		})
	}
}
