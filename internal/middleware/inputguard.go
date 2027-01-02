package middleware

import (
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

	// ImportMaxBodyBytes covers an uploaded telemetry file. A file runs about
	// 150 bytes a row, so 300,000 rows (the parser's limit, roughly eight hours
	// at 10 Hz) is under 50 MB; this leaves room for loggers with wide rows.
	ImportMaxBodyBytes int64 = 64 << 20 // 64 MiB

	// ProfilePhotoMaxBodyBytes covers a 1024 pixel PNG, the largest thing the app
	// sends: at four bytes a pixel it cannot pass 4 MiB by much.
	ProfilePhotoMaxBodyBytes int64 = 5 << 20 // 5 MiB

	// LinkPictureMaxBodyBytes covers the 1080 pixel PNG a session's link shows,
	// with the same room to spare.
	LinkPictureMaxBodyBytes int64 = 5 << 20 // 5 MiB

	// ProblemReportMaxBodyBytes covers a note and the app's log. The app keeps at
	// most 2 MB of log, and JSON escaping adds to it.
	ProblemReportMaxBodyBytes int64 = 4 << 20 // 4 MiB
)

// RouteBodyLimits raises the cap for routes that legitimately carry more data.
// Keys are Gin route templates (c.FullPath()), not concrete URLs.
var RouteBodyLimits = map[string]int64{
	"/api/v1/sessions/backfill":        BackfillMaxBodyBytes,
	"/api/v1/sessions/import":          ImportMaxBodyBytes,
	"/api/v1/profile/photo":            ProfilePhotoMaxBodyBytes,
	"/api/v1/me/problem-reports":       ProblemReportMaxBodyBytes,
	"/api/v1/sessions/:sessionID/link": LinkPictureMaxBodyBytes,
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

// ErrNULInBody is returned by a JSON request body's Read once it has passed the
// escape \u0000. The handler's decode then fails, and it answers 400.
var ErrNULInBody = errors.New("request body contains a NUL character")

// RejectNUL stops NUL characters before they reach the database. They are valid
// in JSON ("\u0000") and in URLs ("%00") but Postgres refuses them in text, so
// they would otherwise surface as a 500 from deep inside a query.
//
// The URL is checked here. A JSON body is checked as the handler reads it, so
// nothing is buffered and nothing is read before route auth has run.
func RejectNUL() gin.HandlerFunc {
	return func(c *gin.Context) {
		if strings.Contains(c.Request.URL.RawQuery, "%00") ||
			strings.ContainsRune(c.Request.URL.Path, 0) {
			c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": "invalid characters in request"})
			return
		}
		if c.Request.Body != nil && c.Request.Body != http.NoBody &&
			c.ContentType() == "application/json" {
			c.Request.Body = &nulGuard{ReadCloser: c.Request.Body}
		}
		c.Next()
	}
}

// nulGuard scans JSON for the escape \u0000 as it streams past. A backslash
// starts an escape only when it is not itself escaped, so the text "\\u0000"
// (an escaped backslash, then plain characters) is not one. State carries
// across reads, so an escape split between two reads is still caught.
type nulGuard struct {
	io.ReadCloser
	escaped bool // the previous byte began an escape
	matched int  // bytes of "u0000" matched after an escaping backslash
	found   bool
}

func (g *nulGuard) Read(p []byte) (int, error) {
	if g.found {
		return 0, ErrNULInBody
	}
	n, err := g.ReadCloser.Read(p)
	for _, b := range p[:n] {
		if g.matched > 0 {
			if b == "u0000"[g.matched] {
				if g.matched++; g.matched == len("u0000") {
					g.found = true
					return 0, ErrNULInBody
				}
				continue
			}
			g.matched = 0
		}
		switch {
		case g.escaped:
			g.escaped = false
			if b == 'u' {
				g.matched = 1
			}
		case b == '\\':
			g.escaped = true
		}
	}
	return n, err
}
