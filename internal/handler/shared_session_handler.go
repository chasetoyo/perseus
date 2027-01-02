package handler

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"

	"perseus/internal/model"
	"perseus/internal/service"
)

// SharedSessionHandler serves other drivers' sessions.
//
// Apart from the routes of a driver's own sessions on purpose: those check
// ownership, these check access, and nothing here can change a session. A
// session the caller can't open answers 404, like one that was deleted.
type SharedSessionHandler struct {
	service service.SharedSessionService
	sharing service.SharingService
	log     *zap.Logger
}

// NewSharedSessionHandler constructs a SharedSessionHandler.
func NewSharedSessionHandler(svc service.SharedSessionService, sharing service.SharingService, log *zap.Logger) *SharedSessionHandler {
	return &SharedSessionHandler{service: svc, sharing: sharing, log: log}
}

// RegisterRoutes wires the routes. The middlewares must authenticate the
// caller and resolve their internal UUID.
func (h *SharedSessionHandler) RegisterRoutes(router *gin.RouterGroup, middlewares ...gin.HandlerFunc) {
	r := router.Group("", middlewares...)
	r.GET("/drivers/:id/sessions", h.driverSessions)
	r.GET("/shared/sessions", h.feed)
	r.GET("/shared/sessions/:id", h.session)
	r.GET("/shared/sessions/:id/summary", h.summary)
	r.GET("/shared/sessions/:id/laps", h.laps)
	r.GET("/shared/sessions/:id/samples", h.samples)
	r.GET("/shared/sessions/:id/segments", h.segments)
	r.GET("/shared/sessions/:id/opportunities", h.opportunities)
	r.GET("/shared/sessions/:id/corners", h.corners)
	r.GET("/shared/sessions/:id/delta", h.delta)
	r.GET("/shared/sessions/:id/analysis/gg", h.gg)
	r.GET("/shared/sessions/:id/analysis/trace", h.trace)
	// The one thing a viewer can do to a session: stop having it shared with
	// them. It changes their list and not the session.
	r.DELETE("/shared/sessions/:id", h.leave)
}

// ListDriverSessions godoc
// @Summary      Another driver's sessions
// @Description  Those the caller can open, newest first. Empty for a private profile they do not
// @Description  follow, except for sessions shared with them by name.
// @Tags         Shared sessions
// @Produce      json
// @Security     OAuth2Password
// @Param        id  path  string  true  "Driver UUID"
// @Param        limit   query  int  false  "Page size, 50 by default and 100 at most"
// @Param        offset  query  int  false  "How many to skip"
// @Success      200  {object}  model.SharedSessionListResponse
// @Failure      400  {object}  model.ErrorResponse
// @Failure      401  {object}  model.ErrorResponse
// @Failure      404  {object}  model.ErrorResponse
// @Failure      500  {object}  model.ErrorResponse
// @Router       /api/v1/drivers/{id}/sessions [get]
func (h *SharedSessionHandler) driverSessions(c *gin.Context) {
	caller, ok := callerID(c)
	if !ok {
		return
	}
	driver, ok := pathUUID(c, "id")
	if !ok {
		return
	}
	var page model.PageParams
	if err := c.ShouldBindQuery(&page); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid query parameters"})
		return
	}
	out, err := h.service.DriverSessions(c.Request.Context(), caller, driver, page)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, out)
}

// ListSharedSessions godoc
// @Summary      Sessions from drivers the caller follows
// @Description  Also those shared with the caller by name. Newest first.
// @Tags         Shared sessions
// @Produce      json
// @Security     OAuth2Password
// @Param        limit   query  int  false  "Page size, 50 by default and 100 at most"
// @Param        offset  query  int  false  "How many to skip"
// @Success      200  {object}  model.SharedSessionListResponse
// @Failure      400  {object}  model.ErrorResponse
// @Failure      401  {object}  model.ErrorResponse
// @Failure      500  {object}  model.ErrorResponse
// @Router       /api/v1/shared/sessions [get]
func (h *SharedSessionHandler) feed(c *gin.Context) {
	caller, ok := callerID(c)
	if !ok {
		return
	}
	var page model.PageParams
	if err := c.ShouldBindQuery(&page); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid query parameters"})
		return
	}
	out, err := h.service.Feed(c.Request.Context(), caller, page)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, out)
}

// GetSharedSession godoc
// @Summary      Another driver's session
// @Description  With the layout it was driven on, which may be in nobody else's catalog.
// @Tags         Shared sessions
// @Produce      json
// @Security     OAuth2Password
// @Param        id  path  string  true  "Session UUID"
// @Success      200  {object}  model.SharedSessionResponse
// @Failure      400  {object}  model.ErrorResponse
// @Failure      401  {object}  model.ErrorResponse
// @Failure      404  {object}  model.ErrorResponse
// @Failure      500  {object}  model.ErrorResponse
// @Router       /api/v1/shared/sessions/{id} [get]
func (h *SharedSessionHandler) session(c *gin.Context) {
	caller, ok := callerID(c)
	if !ok {
		return
	}
	session, ok := pathUUID(c, "id")
	if !ok {
		return
	}
	out, err := h.service.Session(c.Request.Context(), caller, session)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, out)
}

// GetSharedSummary godoc
// @Summary      Summary of a shared session
// @Description  As for the driver, without the lap Pace was scored against: it can be from a
// @Description  session that isn't shared. 202 while the session is being analysed.
// @Tags         Shared sessions
// @Produce      json
// @Security     OAuth2Password
// @Param        id  path  string  true  "Session UUID"
// @Success      200  {object}  model.SessionSummary
// @Failure      400  {object}  model.ErrorResponse
// @Failure      401  {object}  model.ErrorResponse
// @Failure      404  {object}  model.ErrorResponse
// @Failure      500  {object}  model.ErrorResponse
// @Router       /api/v1/shared/sessions/{id}/summary [get]
func (h *SharedSessionHandler) summary(c *gin.Context) {
	caller, ok := callerID(c)
	if !ok {
		return
	}
	session, ok := pathUUID(c, "id")
	if !ok {
		return
	}
	out, err := h.service.Summary(c.Request.Context(), caller, session)
	if err != nil {
		h.fail(c, err)
		return
	}
	if out == nil {
		c.JSON(http.StatusAccepted, gin.H{"status": "computing"})
		return
	}
	c.JSON(http.StatusOK, out)
}

// ListSharedLaps godoc
// @Summary      Laps of a shared session
// @Description  In order.
// @Tags         Shared sessions
// @Produce      json
// @Security     OAuth2Password
// @Param        id  path  string  true  "Session UUID"
// @Success      200  {array}  model.Lap
// @Failure      400  {object}  model.ErrorResponse
// @Failure      401  {object}  model.ErrorResponse
// @Failure      404  {object}  model.ErrorResponse
// @Failure      500  {object}  model.ErrorResponse
// @Router       /api/v1/shared/sessions/{id}/laps [get]
func (h *SharedSessionHandler) laps(c *gin.Context) {
	caller, ok := callerID(c)
	if !ok {
		return
	}
	session, ok := pathUUID(c, "id")
	if !ok {
		return
	}
	out, err := h.service.Laps(c.Request.Context(), caller, session)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, out)
}

// GetSharedSamples godoc
// @Summary      Telemetry of a shared session
// @Description  Always as columns. Away from a track, the road near where the drive started and
// @Description  ended is left out.
// @Tags         Shared sessions
// @Produce      json
// @Security     OAuth2Password
// @Param        id  path  string  true  "Session UUID"
// @Param        hz  query  int  false  "Most samples a second"
// @Success      200  {object}  model.SampleColumnsResponse
// @Failure      400  {object}  model.ErrorResponse
// @Failure      401  {object}  model.ErrorResponse
// @Failure      404  {object}  model.ErrorResponse
// @Failure      500  {object}  model.ErrorResponse
// @Router       /api/v1/shared/sessions/{id}/samples [get]
func (h *SharedSessionHandler) samples(c *gin.Context) {
	caller, ok := callerID(c)
	if !ok {
		return
	}
	session, ok := pathUUID(c, "id")
	if !ok {
		return
	}
	var params model.TelemetryQueryParams
	if err := c.ShouldBindQuery(&params); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid query parameters"})
		return
	}
	out, err := h.service.Samples(c.Request.Context(), caller, session, params.Hz)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, out)
}

// GetSharedSegments godoc
// @Summary      Lap by segment times of a shared session
// @Description  As GET /api/v1/sessions/{id}/segments.
// @Tags         Shared sessions
// @Produce      json
// @Security     OAuth2Password
// @Param        id  path  string  true  "Session UUID"
// @Success      200  {object}  model.SessionSegmentsResponse
// @Failure      400  {object}  model.ErrorResponse
// @Failure      401  {object}  model.ErrorResponse
// @Failure      404  {object}  model.ErrorResponse
// @Failure      500  {object}  model.ErrorResponse
// @Router       /api/v1/shared/sessions/{id}/segments [get]
func (h *SharedSessionHandler) segments(c *gin.Context) {
	caller, ok := callerID(c)
	if !ok {
		return
	}
	session, ok := pathUUID(c, "id")
	if !ok {
		return
	}
	out, err := h.service.Segments(c.Request.Context(), caller, session)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, out)
}

// GetSharedOpportunities godoc
// @Summary      Where the time is in a shared session
// @Description  As GET /api/v1/sessions/{id}/opportunities.
// @Tags         Shared sessions
// @Produce      json
// @Security     OAuth2Password
// @Param        id  path  string  true  "Session UUID"
// @Success      200  {object}  model.SessionOpportunitiesResponse
// @Failure      400  {object}  model.ErrorResponse
// @Failure      401  {object}  model.ErrorResponse
// @Failure      404  {object}  model.ErrorResponse
// @Failure      500  {object}  model.ErrorResponse
// @Router       /api/v1/shared/sessions/{id}/opportunities [get]
func (h *SharedSessionHandler) opportunities(c *gin.Context) {
	caller, ok := callerID(c)
	if !ok {
		return
	}
	session, ok := pathUUID(c, "id")
	if !ok {
		return
	}
	out, err := h.service.Opportunities(c.Request.Context(), caller, session)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, out)
}

// GetSharedCorners godoc
// @Summary      Corner figures of a shared session
// @Description  As GET /api/v1/sessions/{id}/corners.
// @Tags         Shared sessions
// @Produce      json
// @Security     OAuth2Password
// @Param        id  path  string  true  "Session UUID"
// @Success      200  {object}  model.SessionCornersResponse
// @Failure      400  {object}  model.ErrorResponse
// @Failure      401  {object}  model.ErrorResponse
// @Failure      404  {object}  model.ErrorResponse
// @Failure      500  {object}  model.ErrorResponse
// @Router       /api/v1/shared/sessions/{id}/corners [get]
func (h *SharedSessionHandler) corners(c *gin.Context) {
	caller, ok := callerID(c)
	if !ok {
		return
	}
	session, ok := pathUUID(c, "id")
	if !ok {
		return
	}
	out, err := h.service.Corners(c.Request.Context(), caller, session)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, out)
}

// GetSharedDelta godoc
// @Summary      Two laps of a shared session compared
// @Description  As GET /api/v1/sessions/{id}/delta, within the session only: personal_best is
// @Description  refused, because that lap can be from a session that isn't shared.
// @Tags         Shared sessions
// @Produce      json
// @Security     OAuth2Password
// @Param        id  path  string  true  "Session UUID"
// @Param        lap        query  int     false  "Lap to examine"
// @Param        reference  query  string  false  "session_best or a lap number"
// @Param        points     query  int     false  "Points in the comparison"
// @Success      200  {object}  model.DeltaResponse
// @Failure      400  {object}  model.ErrorResponse
// @Failure      401  {object}  model.ErrorResponse
// @Failure      404  {object}  model.ErrorResponse
// @Failure      500  {object}  model.ErrorResponse
// @Router       /api/v1/shared/sessions/{id}/delta [get]
func (h *SharedSessionHandler) delta(c *gin.Context) {
	caller, ok := callerID(c)
	if !ok {
		return
	}
	session, ok := pathUUID(c, "id")
	if !ok {
		return
	}
	var params model.DeltaQueryParams
	if err := c.ShouldBindQuery(&params); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid query parameters"})
		return
	}
	out, err := h.service.Delta(c.Request.Context(), caller, session, params)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, out)
}

// GetSharedGG godoc
// @Summary      Friction circle of a shared session
// @Description  As GET /api/v1/sessions/{id}/analysis/gg.
// @Tags         Shared sessions
// @Produce      json
// @Security     OAuth2Password
// @Param        id  path  string  true  "Session UUID"
// @Success      200  {object}  model.GGResponse
// @Failure      400  {object}  model.ErrorResponse
// @Failure      401  {object}  model.ErrorResponse
// @Failure      404  {object}  model.ErrorResponse
// @Failure      500  {object}  model.ErrorResponse
// @Router       /api/v1/shared/sessions/{id}/analysis/gg [get]
func (h *SharedSessionHandler) gg(c *gin.Context) {
	caller, ok := callerID(c)
	if !ok {
		return
	}
	session, ok := pathUUID(c, "id")
	if !ok {
		return
	}
	out, err := h.service.GG(c.Request.Context(), caller, session)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, out)
}

// GetSharedTrace godoc
// @Summary      Route of a shared session
// @Description  As GET /api/v1/sessions/{id}/analysis/trace. Away from a track, the road near
// @Description  where the drive started and ended is left out.
// @Tags         Shared sessions
// @Produce      json
// @Security     OAuth2Password
// @Param        id  path  string  true  "Session UUID"
// @Param        channel   query  string  false  "speed, lat_g or long_g"
// @Param        channels  query  string  false  "Several channel ids, comma separated"
// @Param        lap       query  int     false  "One lap"
// @Param        points    query  int     false  "Points to return"
// @Success      200  {object}  model.TraceResponse
// @Failure      400  {object}  model.ErrorResponse
// @Failure      401  {object}  model.ErrorResponse
// @Failure      404  {object}  model.ErrorResponse
// @Failure      500  {object}  model.ErrorResponse
// @Router       /api/v1/shared/sessions/{id}/analysis/trace [get]
func (h *SharedSessionHandler) trace(c *gin.Context) {
	caller, ok := callerID(c)
	if !ok {
		return
	}
	session, ok := pathUUID(c, "id")
	if !ok {
		return
	}
	var params model.TraceQueryParams
	if err := c.ShouldBindQuery(&params); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid query parameters"})
		return
	}
	if params.Channels != "" {
		out, err := h.service.MultiTrace(c.Request.Context(), caller, session, params)
		if err != nil {
			h.fail(c, err)
			return
		}
		c.JSON(http.StatusOK, out)
		return
	}
	out, err := h.service.Trace(c.Request.Context(), caller, session, params)
	if err != nil {
		h.fail(c, err)
		return
	}
	c.JSON(http.StatusOK, out)
}

// LeaveSharedSession godoc
// @Summary      Take a shared session off the caller's list
// @Description  Ends the caller's own access to a session shared with them by name. The session
// @Description  is not changed. One seen through a follow stays.
// @Tags         Shared sessions
// @Produce      json
// @Security     OAuth2Password
// @Param        id  path  string  true  "Session UUID"
// @Success      204
// @Failure      400  {object}  model.ErrorResponse
// @Failure      401  {object}  model.ErrorResponse
// @Failure      500  {object}  model.ErrorResponse
// @Router       /api/v1/shared/sessions/{id} [delete]
func (h *SharedSessionHandler) leave(c *gin.Context) {
	caller, ok := callerID(c)
	if !ok {
		return
	}
	session, ok := pathUUID(c, "id")
	if !ok {
		return
	}
	if err := h.sharing.LeaveSession(c.Request.Context(), caller, session); err != nil {
		h.fail(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *SharedSessionHandler) fail(c *gin.Context, err error) { respondSharingError(c, h.log, err) }
