package middleware

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
)

const (
	// DefaultMaxBodyBytes caps every request body unless a route is listed in
	// RouteBodyLimits. Gin sets no limit of its own, so without this one request
	// could make the server buffer an arbitrarily large JSON document.
	DefaultMaxBodyBytes int64 = 2 << 20 // 2 MiB

	// BackfillMaxBodyBytes covers an uploaded recording. 50,000 samples at roughly
	// 350 bytes each is about 17.5 MB, so this admits the largest accepted request.
	BackfillMaxBodyBytes int64 = 20 << 20 // 20 MiB

	// ImportMaxBodyBytes covers an uploaded RaceRender CSV. A file runs about
	// 150 bytes a row, so 300,000 rows (the parser's limit, roughly eight hours
	// at 10 Hz) is under 50 MB; this leaves room for loggers with wide rows.
	ImportMaxBodyBytes int64 = 64 << 20 // 64 MiB
)

// RouteBodyLimits raises the cap for routes that legitimately carry more data.
// Keys are Gin route templates (c.FullPath()), not concrete URLs.
var RouteBodyLimits = map[string]int64{
	"/api/v1/sessions/backfill": BackfillMaxBodyBytes,
	"/api/v1/sessions/import":   ImportMaxBodyBytes,
}

// BodyLimit rejects request bodies over the route's limit. A declared
// Content-Length that is too large is refused with 413 before a byte is read; a
// body that lies about its length, or is chunked, is cut off at the limit while
// being read, which makes the handler's JSON decoding fail.
func BodyLimit(defaultLimit int64, overrides map[string]int64) gin.HandlerFunc {
	return func(c *gin.Context) {
		limit := defaultLimit
		if v, ok := overrides[c.FullPath()]; ok {
			limit = v
		}
		if c.Request.ContentLength > limit {
			c.AbortWithStatusJSON(http.StatusRequestEntityTooLarge,
				gin.H{"error": "request body too large"})
			return
		}
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, limit)
		c.Next()
	}
}

// RejectNUL stops NUL characters before they reach the database. They are valid
// in JSON ("\u0000") and in URLs ("%00") but Postgres refuses them in text, so
// they would otherwise surface as a 500 from deep inside a query.
//
// Run it after BodyLimit: it buffers JSON bodies in memory to inspect them, which
// is only safe because the body is already capped.
func RejectNUL() gin.HandlerFunc {
	return func(c *gin.Context) {
		if strings.Contains(c.Request.URL.RawQuery, "%00") ||
			strings.ContainsRune(c.Request.URL.Path, 0) {
			badRequest(c)
			return
		}

		if c.Request.Body != nil && c.Request.Body != http.NoBody &&
			c.ContentType() == "application/json" {
			body, err := io.ReadAll(c.Request.Body)
			if err != nil {
				var tooBig *http.MaxBytesError
				if errors.As(err, &tooBig) {
					c.AbortWithStatusJSON(http.StatusRequestEntityTooLarge,
						gin.H{"error": "request body too large"})
					return
				}
				badRequest(c)
				return
			}
			if hasEscapedNUL(body) {
				badRequest(c)
				return
			}
			// Hand the bytes back so the handler can still decode them.
			c.Request.Body = io.NopCloser(bytes.NewReader(body))
		}
		c.Next()
	}
}

func badRequest(c *gin.Context) {
	c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": "invalid characters in request"})
}

// hasEscapedNUL reports whether b contains the JSON escape \u0000. A backslash
// only starts an escape when an even number of backslashes precede it, so the
// text "\\u0000" (an escaped backslash followed by plain characters) is not one.
func hasEscapedNUL(b []byte) bool {
	needle := []byte(`\u0000`)
	for off := 0; off < len(b); {
		i := bytes.Index(b[off:], needle)
		if i < 0 {
			return false
		}
		i += off
		preceding := 0
		for k := i - 1; k >= 0 && b[k] == '\\'; k-- {
			preceding++
		}
		if preceding%2 == 0 {
			return true
		}
		off = i + 1
	}
	return false
}
