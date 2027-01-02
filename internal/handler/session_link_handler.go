package handler

import (
	"errors"
	"io"
	"net/http"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"

	"perseus/internal/service"
)

// SessionLinkHandler serves the links a driver makes to their own sessions, and
// opens the ones other drivers made. The public page is LinkPageHandler.
type SessionLinkHandler struct {
	service service.SessionLinkService
	log     *zap.Logger
}

// NewSessionLinkHandler constructs a SessionLinkHandler.
func NewSessionLinkHandler(svc service.SessionLinkService, log *zap.Logger) *SessionLinkHandler {
	return &SessionLinkHandler{service: svc, log: log}
}

// RegisterRoutes wires the routes. The middlewares must authenticate the
// caller and resolve their internal UUID.
func (h *SessionLinkHandler) RegisterRoutes(router *gin.RouterGroup, middlewares ...gin.HandlerFunc) {
	r := router.Group("", middlewares...)
	r.GET("/sessions/:sessionID/link", h.get)
	r.PUT("/sessions/:sessionID/link", h.save)
	r.DELETE("/sessions/:sessionID/link", h.stop)
	r.POST("/shared/links/:token", h.open)
}

func (h *SessionLinkHandler) fail(c *gin.Context, err error) { respondSharingError(c, h.log, err) }

// GetSessionLink godoc
// @Summary      A session's link
// @Description  404 when the session has none, and for anyone else's session.
// @Tags         Sharing
// @Produce      json
// @Security     OAuth2Password
// @Param        session_id  path  string  true  "Session UUID"
// @Success      200  {object}  model.SessionLink
// @Failure      400  {object}  model.ErrorResponse
// @Failure      401  {object}  model.ErrorResponse
// @Failure      404  {object}  model.ErrorResponse
// @Failure      500  {object}  model.ErrorResponse
// @Router       /api/v1/sessions/{session_id}/link [get]
func (h *SessionLinkHandler) get(c *gin.Context) {
	caller, ok := callerID(c)
	if !ok {
		return
	}
	session, ok := pathUUID(c, "sessionID")
	if !ok {
		return
	}
	out, err := h.service.Get(c.Request.Context(), caller, session)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, out)
}

// SaveSessionLink godoc
// @Summary      Make a link to a session
// @Description  Anyone who has the link can open the session until it is stopped. The body is the
// @Description  picture a chat shows for it. A session that has a link keeps it and only the
// @Description  picture changes. Only for the caller's own finished session.
// @Tags         Sharing
// @Accept       png,jpeg
// @Produce      json
// @Security     OAuth2Password
// @Param        session_id  path  string  true  "Session UUID"
// @Param        picture     body  string  true  "JPEG or PNG, at most 2048 pixels a side" format(binary)
// @Success      200  {object}  model.SessionLink
// @Failure      400  {object}  model.ErrorResponse
// @Failure      401  {object}  model.ErrorResponse
// @Failure      404  {object}  model.ErrorResponse
// @Failure      413  {object}  model.ErrorResponse
// @Failure      500  {object}  model.ErrorResponse
// @Router       /api/v1/sessions/{session_id}/link [put]
func (h *SessionLinkHandler) save(c *gin.Context) {
	caller, ok := callerID(c)
	if !ok {
		return
	}
	session, ok := pathUUID(c, "sessionID")
	if !ok {
		return
	}
	// Bounded by the route's body limit.
	picture, err := io.ReadAll(c.Request.Body)
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			c.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": "picture too large"})
			return
		}
		c.JSON(http.StatusBadRequest, gin.H{"error": "could not read the picture"})
		return
	}
	out, err := h.service.Save(c.Request.Context(), caller, session, picture)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, out)
}

// StopSessionLink godoc
// @Summary      Stop a session's link
// @Description  The link stops working, and drivers who opened the session with it lose it.
// @Description  Anyone it was shared with by name keeps it. Succeeds when there is no link.
// @Tags         Sharing
// @Security     OAuth2Password
// @Param        session_id  path  string  true  "Session UUID"
// @Success      204
// @Failure      400  {object}  model.ErrorResponse
// @Failure      401  {object}  model.ErrorResponse
// @Failure      500  {object}  model.ErrorResponse
// @Router       /api/v1/sessions/{session_id}/link [delete]
func (h *SessionLinkHandler) stop(c *gin.Context) {
	caller, ok := callerID(c)
	if !ok {
		return
	}
	session, ok := pathUUID(c, "sessionID")
	if !ok {
		return
	}
	if err := h.service.Stop(c.Request.Context(), caller, session); err != nil {
		h.fail(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// OpenSessionLink godoc
// @Summary      Open a link to a session
// @Description  Lets the caller open the session it leads to, which is then at
// @Description  GET /api/v1/shared/sessions/{id}, or among their own when is_own is true.
// @Description  404 for a link that was stopped, and one from a driver who is blocked.
// @Tags         Sharing
// @Produce      json
// @Security     OAuth2Password
// @Param        token  path  string  true  "The last part of the link"
// @Success      200  {object}  model.OpenedLink
// @Failure      401  {object}  model.ErrorResponse
// @Failure      404  {object}  model.ErrorResponse
// @Failure      500  {object}  model.ErrorResponse
// @Router       /api/v1/shared/links/{token} [post]
func (h *SessionLinkHandler) open(c *gin.Context) {
	caller, ok := callerID(c)
	if !ok {
		return
	}
	out, err := h.service.Open(c.Request.Context(), caller, c.Param("token"))
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, out)
}
