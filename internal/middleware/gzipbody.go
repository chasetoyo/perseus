package middleware

import (
	"compress/gzip"
	"io"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
)

// GzipBodyRoutes lists the routes that take a gzipped request body, with the
// most it may unpack to. The limit matches what the route takes uncompressed,
// so compressing a body never gets a larger one in.
// Keys are Gin route templates (c.FullPath()), not concrete URLs.
var GzipBodyRoutes = map[string]int64{
	"/api/v1/sessions/backfill":  BackfillMaxBodyBytes,
	"/api/v1/me/problem-reports": ProblemReportMaxBodyBytes,
}

// GunzipBody unpacks a body sent with Content-Encoding: gzip on the given
// routes, so everything after it reads plain JSON. Other routes and encodings
// are left alone.
//
// Register it after BodyLimit, which then caps the compressed size, and before
// RejectNUL, which has to see the text. Unpacking happens as the handler reads,
// so nothing is unpacked before route auth has run. A body that is not gzip, is
// cut short, or unpacks past its limit fails that read; past the limit the
// error is an *http.MaxBytesError.
func GunzipBody(routes map[string]int64) gin.HandlerFunc {
	return func(c *gin.Context) {
		limit, ok := routes[c.FullPath()]
		if !ok || !strings.EqualFold(c.GetHeader("Content-Encoding"), "gzip") {
			c.Next()
			return
		}
		c.Request.Body = http.MaxBytesReader(c.Writer, &gunzipBody{raw: c.Request.Body}, limit)
		c.Request.ContentLength = -1 // the unpacked size is not known yet
		c.Request.Header.Del("Content-Encoding")
		c.Request.Header.Del("Content-Length")
		c.Next()
	}
}

// gunzipBody opens the gzip stream on the first Read, because opening it reads
// the header off the network.
type gunzipBody struct {
	raw io.ReadCloser
	zr  *gzip.Reader
}

func (b *gunzipBody) Read(p []byte) (int, error) {
	if b.zr == nil {
		zr, err := gzip.NewReader(b.raw)
		if err != nil {
			return 0, err
		}
		b.zr = zr
	}
	return b.zr.Read(p)
}

func (b *gunzipBody) Close() error { return b.raw.Close() }
