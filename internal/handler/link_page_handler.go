package handler

import (
	"bytes"
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"errors"
	"fmt"
	"html/template"
	"net/http"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"

	"perseus/internal/model"
	"perseus/internal/service"
)

// appScheme opens the app from a browser. The app registers it on both
// platforms, so changing it breaks the button for everyone who hasn't updated.
const appScheme = "com.chasetoyo.orion"

//go:embed link_page.html
var linkPageHTML string

var linkPage = template.Must(template.New("link").Parse(linkPageHTML))

const linkPageStyle = `:root{color-scheme:light dark;--bg:#f5f6f8;--ink:#14171c;--muted:#5a6270;--button:#1f6feb}
@media(prefers-color-scheme:dark){:root{--bg:#0e1013;--ink:#f2f4f7;--muted:#9aa3b2}}
body{margin:0;min-height:100vh;display:grid;place-items:center;background:var(--bg);color:var(--ink);font:17px/1.5 system-ui,sans-serif}
main{box-sizing:border-box;width:100%;max-width:440px;padding:24px;text-align:center}
img{display:block;width:100%;height:auto;border-radius:16px}
h1{font-size:24px;line-height:1.3;margin:0 0 8px}
a{display:block;margin:20px 0 12px;padding:14px;border-radius:12px;background:var(--button);color:#fff;font-weight:600;text-decoration:none}
p{margin:0;color:var(--muted);font-size:15px}`

// linkPagePolicy lets the page load its picture and its one style sheet, and
// nothing else: no script runs on it, and no other site can frame it.
var linkPagePolicy = func() string {
	sum := sha256.Sum256([]byte(linkPageStyle))
	return fmt.Sprintf("default-src 'none'; img-src 'self'; style-src 'sha256-%s'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'",
		base64.StdEncoding.EncodeToString(sum[:]))
}()

// LinkPageHandler serves what a session's link shows outside the app: a small
// page with the session's picture, which is also where chats read the preview.
//
// The only part of the service open to people without an account. It says no
// more than the picture and the name of the track, and never whose session it is.
type LinkPageHandler struct {
	service service.SessionLinkService
	log     *zap.Logger
}

// NewLinkPageHandler constructs a LinkPageHandler.
func NewLinkPageHandler(svc service.SessionLinkService, log *zap.Logger) *LinkPageHandler {
	return &LinkPageHandler{service: svc, log: log}
}

// RegisterRoutes wires the pages at the root, where links point.
func (h *LinkPageHandler) RegisterRoutes(router gin.IRouter, middlewares ...gin.HandlerFunc) {
	r := router.Group("/s", middlewares...)
	for _, method := range []string{http.MethodGet, http.MethodHead} {
		r.Handle(method, "/:token", h.page)
		r.Handle(method, "/:token/picture.jpg", h.picture)
	}
}

type linkPageData struct {
	Title, Text, URL, Picture string
	App                       template.URL
	Style                     template.CSS
}

func (h *LinkPageHandler) page(c *gin.Context) {
	token := c.Param("token")
	preview, err := h.service.Preview(c.Request.Context(), token)
	if err != nil {
		h.missing(c, err)
		return
	}
	url := h.service.URL(token)
	h.render(c, http.StatusOK, linkPageData{
		Title: linkTitle(preview),
		Text:  "See the whole session in the Orion app.",
		URL:   url,
		// A new picture gets a new address, since chats keep the old one.
		Picture: fmt.Sprintf("%s/picture.jpg?v=%d", url, preview.UpdatedAt.Unix()),
		// Safe to trust: the token is letters, digits, - and _, or it would not
		// have been found.
		App: template.URL(appScheme + "://s/" + token),
	})
}

func (h *LinkPageHandler) picture(c *gin.Context) {
	picture, err := h.service.Picture(c.Request.Context(), c.Param("token"))
	if err != nil {
		h.missing(c, err)
		return
	}
	linkHeaders(c)
	c.Data(http.StatusOK, "image/jpeg", picture)
}

// missing answers for a link that leads nowhere, without saying why.
func (h *LinkPageHandler) missing(c *gin.Context, err error) {
	if !errors.Is(err, model.ErrNotFound) {
		h.log.Error("link page failed", zap.Error(err))
		h.render(c, http.StatusInternalServerError, linkPageData{
			Title: "Something went wrong", Text: "Please try again in a moment.",
		})
		return
	}
	h.render(c, http.StatusNotFound, linkPageData{
		Title: "This link isn't available",
		Text:  "The driver may have stopped sharing the session or deleted it.",
	})
}

func (h *LinkPageHandler) render(c *gin.Context, status int, data linkPageData) {
	data.Style = linkPageStyle
	var out bytes.Buffer
	if err := linkPage.Execute(&out, data); err != nil {
		h.log.Error("render link page", zap.Error(err))
		c.Status(http.StatusInternalServerError)
		return
	}
	linkHeaders(c)
	if status != http.StatusOK {
		c.Header("Cache-Control", "no-store")
	}
	c.Data(status, "text/html; charset=utf-8", out.Bytes())
}

func linkHeaders(c *gin.Context) {
	// Short, because a stopped link must stop. Firebase Hosting answers from its
	// own copy until this runs out.
	c.Header("Cache-Control", "public, max-age=60")
	c.Header("Content-Security-Policy", linkPagePolicy)
	c.Header("Referrer-Policy", "no-referrer")
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("X-Robots-Tag", "noindex")
}

// linkTitle names the session the way the app's own share sheet does.
func linkTitle(p *model.LinkPreview) string {
	switch {
	case p.SessionType == model.SessionTypeFreeDrive || p.TrackName == nil:
		return "A drive on Orion"
	case p.BestLapMS != nil && *p.BestLapMS > 0:
		return formatLap(*p.BestLapMS) + " at " + *p.TrackName
	}
	return "A session at " + *p.TrackName
}

func formatLap(ms int) string {
	return fmt.Sprintf("%d:%02d.%02d", ms/60_000, ms/1000%60, ms%1000/10)
}
