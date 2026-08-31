package handler

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"go.uber.org/zap"

	"perseus/internal/middleware"
	"perseus/internal/model"
	"perseus/internal/service"
)

// TelemetryHandler serves REST endpoints for sessions, laps, and samples.
type TelemetryHandler struct {
	service  service.TelemetryService
	computer service.SummaryComputer
	log      *zap.Logger
}

// NewTelemetryHandler constructs a TelemetryHandler.
// computer may be nil — summary dispatch is skipped when nil.
func NewTelemetryHandler(svc service.TelemetryService, computer service.SummaryComputer, log *zap.Logger) *TelemetryHandler {
	return &TelemetryHandler{service: svc, computer: computer, log: log}
}

// RegisterRoutes wires telemetry routes into the router group.
// All routes require auth. Pass middlewares (e.g. authMiddleware, userUUIDMiddleware)
// as separate arguments so gin chains them in order before the handler.
func (h *TelemetryHandler) RegisterRoutes(router *gin.RouterGroup, middlewares ...gin.HandlerFunc) {
	chain := func(handler gin.HandlerFunc) []gin.HandlerFunc {
		return append(append([]gin.HandlerFunc{}, middlewares...), handler)
	}
	router.POST("/sessions/backfill", chain(h.backfill)...)
	router.GET("/sessions", chain(h.listSessions)...)
	router.GET("/sessions/:sessionID", chain(h.getSession)...)
	router.DELETE("/sessions/:sessionID", chain(h.deleteSession)...)
	router.GET("/sessions/:sessionID/laps", chain(h.listLaps)...)
	router.GET("/sessions/:sessionID/samples", chain(h.listSamples)...)
	router.GET("/sessions/:sessionID/summary", chain(h.getSummary)...)
	router.GET("/sessions/:sessionID/segments", chain(h.getSegments)...)
	router.GET("/sessions/:sessionID/opportunities", chain(h.getOpportunities)...)
}

// GetSegments godoc
// @Summary      Segment times for a session
// @Description  Returns the lap x segment matrix: one row per segment per lap,
// @Description  with the time through it and what the car did inside it.
// @Description
// @Description  The lap is divided at the config's split lines, or — for configs
// @Description  without them — at the midpoints between detected corners, so each
// @Description  segment holds one corner. segment_source says which was used.
// @Description
// @Description  A config with neither yields an empty matrix and a segment_count
// @Description  of 0 rather than an error: most track configs carry no geometry,
// @Description  and lap-level analysis still works for them.
// @Tags         Telemetry
// @Produce      json
// @Security     OAuth2Password
// @Param        sessionID  path      string  true  "Session ID"
// @Success      200        {object}  model.SessionSegmentsResponse
// @Failure      400        {object}  model.ErrorResponse
// @Failure      401        {object}  model.ErrorResponse
// @Failure      404        {object}  model.ErrorResponse
// @Failure      500        {object}  model.ErrorResponse
// @Router       /api/v1/sessions/{sessionID}/segments [get]
func (h *TelemetryHandler) getSegments(c *gin.Context) {
	sessionID, userID, ok := h.sessionAndUser(c)
	if !ok {
		return
	}
	if _, err := h.service.GetSessionByID(c.Request.Context(), sessionID, userID); err != nil {
		h.respondTelemetryError(c, err, "get session for segments")
		return
	}

	segments, err := h.service.GetSegments(c.Request.Context(), sessionID)
	if err != nil {
		h.respondTelemetryError(c, err, "get segments")
		return
	}
	c.JSON(http.StatusOK, segments)
}

// GetOpportunities godoc
// @Summary      Ranked time loss for a session
// @Description  Where the driver is losing the most time, largest gap first.
// @Description
// @Description  For each segment the response gives the driver's best clean-lap
// @Description  time there, their median, and the difference — time they have
// @Description  already proved they can find, since both numbers are their own.
// @Description
// @Description  theoretical_best_ms is the sum of the best time in every segment:
// @Description  the lap they had in them today. Compare it to best_lap_ms.
// @Description
// @Description  Returns an empty ranking when the session has too few clean laps
// @Description  to distinguish a mistake from an ordinary lap, or when the config
// @Description  carries no geometry to segment on.
// @Tags         Telemetry
// @Produce      json
// @Security     OAuth2Password
// @Param        sessionID  path      string  true  "Session ID"
// @Success      200        {object}  model.SessionOpportunitiesResponse
// @Failure      400        {object}  model.ErrorResponse
// @Failure      401        {object}  model.ErrorResponse
// @Failure      404        {object}  model.ErrorResponse
// @Failure      500        {object}  model.ErrorResponse
// @Router       /api/v1/sessions/{sessionID}/opportunities [get]
func (h *TelemetryHandler) getOpportunities(c *gin.Context) {
	sessionID, userID, ok := h.sessionAndUser(c)
	if !ok {
		return
	}
	if _, err := h.service.GetSessionByID(c.Request.Context(), sessionID, userID); err != nil {
		h.respondTelemetryError(c, err, "get session for opportunities")
		return
	}

	opportunities, err := h.service.GetOpportunities(c.Request.Context(), sessionID)
	if err != nil {
		h.respondTelemetryError(c, err, "get opportunities")
		return
	}
	c.JSON(http.StatusOK, opportunities)
}

// Backfill godoc
// @Summary      Backfill an offline session
// @Description  Upload a completed session recorded while the device was offline.
// @Description
// @Description  Send upload_id to make the request retryable: it identifies one
// @Description  recording, so a repeat after a timeout returns the session already
// @Description  created rather than creating a second one. A large session may be
// @Description  split across requests sharing that upload_id, numbered with
// @Description  chunk_index and with final=true on the last; laps are closed and the
// @Description  summary dispatched only once that arrives. Omitting all three keeps
// @Description  the original single-request behaviour.
// @Description
// @Description  The summary is computed in the background, so the returned session
// @Description  usually has none yet — poll the session until it appears.
// @Tags         Telemetry
// @Accept       json
// @Produce      json
// @Security     OAuth2Password
// @Param        session  body      model.BackfillSessionInput  true  "Backfill payload"
// @Success      201      {object}  model.Session
// @Success      200      {object}  model.Session
// @Failure      400      {object}  model.ErrorResponse
// @Failure      401      {object}  model.ErrorResponse
// @Failure      500      {object}  model.ErrorResponse
// @Router       /api/v1/sessions/backfill [post]
func (h *TelemetryHandler) backfill(c *gin.Context) {
	userID, ok := h.authenticatedUserUUID(c)
	if !ok {
		return
	}

	var input model.BackfillSessionInput
	if err := c.ShouldBindJSON(&input); err != nil {
		h.log.Warn("invalid backfill payload", zap.Error(err))
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid payload"})
		return
	}

	sess, err := h.service.Backfill(c.Request.Context(), userID, input)
	if err != nil {
		h.respondTelemetryError(c, err, "failed to backfill session")
		return
	}

	status := http.StatusCreated
	if sess.Status != model.SessionStatusHistorical {
		status = http.StatusOK
	}
	c.JSON(status, sess)
}

// ListSessions godoc
// @Summary      List sessions
// @Description  Returns the authenticated user's sessions, paginated
// @Tags         Telemetry
// @Produce      json
// @Security     OAuth2Password
// @Param        status  query     string  false  "Filter by status"
// @Param        limit   query     int     false  "Limit"  minimum(1) maximum(100)
// @Param        offset  query     int     false  "Offset" minimum(0)
// @Success      200     {object}  model.SessionListResponse
// @Failure      401     {object}  model.ErrorResponse
// @Failure      500     {object}  model.ErrorResponse
// @Router       /api/v1/sessions [get]
func (h *TelemetryHandler) listSessions(c *gin.Context) {
	userID, ok := h.authenticatedUserUUID(c)
	if !ok {
		return
	}

	var params model.SessionQueryParams
	if err := c.ShouldBindQuery(&params); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid query parameters"})
		return
	}

	resp, err := h.service.ListSessions(c.Request.Context(), userID, params)
	if err != nil {
		h.log.Error("failed to list sessions", zap.Error(err))
		c.JSON(http.StatusInternalServerError, gin.H{"error": "internal error"})
		return
	}
	c.JSON(http.StatusOK, resp)
}

// GetSession godoc
// @Summary      Get session detail
// @Tags         Telemetry
// @Produce      json
// @Security     OAuth2Password
// @Param        sessionID  path      string  true  "Session ID"
// @Success      200        {object}  model.Session
// @Failure      400        {object}  model.ErrorResponse
// @Failure      404        {object}  model.ErrorResponse
// @Failure      500        {object}  model.ErrorResponse
// @Router       /api/v1/sessions/{sessionID} [get]
func (h *TelemetryHandler) getSession(c *gin.Context) {
	sessionID, userID, ok := h.sessionAndUser(c)
	if !ok {
		return
	}

	sess, err := h.service.GetSessionByID(c.Request.Context(), sessionID, userID)
	if err != nil {
		h.respondTelemetryError(c, err, "failed to get session")
		return
	}
	c.JSON(http.StatusOK, sess)
}

// DeleteSession godoc
// @Summary      Delete session
// @Tags         Telemetry
// @Security     OAuth2Password
// @Param        sessionID  path      string  true  "Session ID"
// @Success      204        "No Content"
// @Failure      400        {object}  model.ErrorResponse
// @Failure      404        {object}  model.ErrorResponse
// @Failure      500        {object}  model.ErrorResponse
// @Router       /api/v1/sessions/{sessionID} [delete]
func (h *TelemetryHandler) deleteSession(c *gin.Context) {
	sessionID, userID, ok := h.sessionAndUser(c)
	if !ok {
		return
	}

	err := h.service.DeleteSession(c.Request.Context(), sessionID, userID)
	if err != nil {
		h.respondTelemetryError(c, err, "failed to delete session")
		return
	}
	c.Status(http.StatusNoContent)
}

// ListLaps godoc
// @Summary      List laps for a session
// @Tags         Telemetry
// @Produce      json
// @Security     OAuth2Password
// @Param        sessionID  path      string  true  "Session ID"
// @Success      200        {array}   model.Lap
// @Failure      400        {object}  model.ErrorResponse
// @Failure      404        {object}  model.ErrorResponse
// @Failure      500        {object}  model.ErrorResponse
// @Router       /api/v1/sessions/{sessionID}/laps [get]
func (h *TelemetryHandler) listLaps(c *gin.Context) {
	sessionID, _, ok := h.sessionAndUser(c)
	if !ok {
		return
	}

	laps, err := h.service.ListLaps(c.Request.Context(), sessionID)
	if err != nil {
		h.respondTelemetryError(c, err, "failed to list laps")
		return
	}
	c.JSON(http.StatusOK, laps)
}

// ListSamples godoc
// @Summary      List telemetry samples
// @Description  Paginated sample list for a session; filter by lap with ?lap=N
// @Tags         Telemetry
// @Produce      json
// @Security     OAuth2Password
// @Param        sessionID  path      string  true   "Session ID"
// @Param        lap        query     int     false  "Lap number filter"
// @Param        limit      query     int     false  "Limit (max 1000)"
// @Param        offset     query     int     false  "Offset"
// @Success      200        {object}  model.SampleListResponse
// @Failure      400        {object}  model.ErrorResponse
// @Failure      404        {object}  model.ErrorResponse
// @Failure      500        {object}  model.ErrorResponse
// @Router       /api/v1/sessions/{sessionID}/samples [get]
func (h *TelemetryHandler) listSamples(c *gin.Context) {
	sessionID, _, ok := h.sessionAndUser(c)
	if !ok {
		return
	}

	var params model.TelemetryQueryParams
	if err := c.ShouldBindQuery(&params); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid query parameters"})
		return
	}

	resp, err := h.service.ListSamples(c.Request.Context(), sessionID, params)
	if err != nil {
		h.respondTelemetryError(c, err, "failed to list samples")
		return
	}
	c.JSON(http.StatusOK, resp)
}

// GetSummary godoc
// @Summary      Get session summary
// @Description  Returns computed stats and scores for a closed session. Returns 202 if computation is in progress.
// @Tags         Telemetry
// @Produce      json
// @Security     OAuth2Password
// @Param        sessionID  path      string  true  "Session ID"
// @Success      200        {object}  model.SessionSummary
// @Success      202        {object}  map[string]string
// @Failure      400        {object}  model.ErrorResponse
// @Failure      404        {object}  model.ErrorResponse
// @Failure      500        {object}  model.ErrorResponse
// @Router       /api/v1/sessions/{sessionID}/summary [get]
func (h *TelemetryHandler) getSummary(c *gin.Context) {
	sessionID, userID, ok := h.sessionAndUser(c)
	if !ok {
		return
	}

	sess, err := h.service.GetSessionByID(c.Request.Context(), sessionID, userID)
	if err != nil {
		h.respondTelemetryError(c, err, "get session for summary")
		return
	}

	summary, err := h.service.GetSummary(c.Request.Context(), sessionID)
	if err == nil {
		c.JSON(http.StatusOK, summary)
		return
	}
	if !errors.Is(err, model.ErrNotFound) {
		h.log.Error("get summary failed", zap.Error(err))
		c.JSON(http.StatusInternalServerError, gin.H{"error": "internal error"})
		return
	}

	if sess.Status == model.SessionStatusActive || sess.Status == model.SessionStatusStaging {
		c.JSON(http.StatusNotFound, gin.H{"error": "session not yet closed"})
		return
	}

	if h.computer != nil {
		if err := h.computer.DispatchIfAbsent(c.Request.Context(), sessionID); err != nil {
			h.log.Error("dispatch summary failed", zap.String("session_id", sessionID.String()), zap.Error(err))
		}
	}
	c.JSON(http.StatusAccepted, gin.H{"status": "computing"})
}

// authenticatedUserUUID reads the internal user UUID from the Gin context key "user_uuid".
// This key must be set by UserUUIDMiddleware (see internal/middleware/auth.go).
func (h *TelemetryHandler) authenticatedUserUUID(c *gin.Context) (uuid.UUID, bool) {
	firebaseUID, ok := middleware.FirebaseUIDFromContext(c.Request.Context())
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
		return uuid.Nil, false
	}
	userUUIDStr, exists := c.Get("user_uuid")
	if !exists {
		h.log.Error("user_uuid not set in gin context", zap.String("firebase_uid", firebaseUID))
		c.JSON(http.StatusInternalServerError, gin.H{"error": "internal error"})
		return uuid.Nil, false
	}
	userUUID, err := uuid.Parse(userUUIDStr.(string))
	if err != nil {
		h.log.Error("invalid user_uuid in gin context", zap.Error(err))
		c.JSON(http.StatusInternalServerError, gin.H{"error": "internal error"})
		return uuid.Nil, false
	}
	return userUUID, true
}

func (h *TelemetryHandler) sessionAndUser(c *gin.Context) (uuid.UUID, uuid.UUID, bool) {
	sessionIDStr := c.Param("sessionID")
	if !isValidUUID(sessionIDStr) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid session id"})
		return uuid.Nil, uuid.Nil, false
	}
	userID, ok := h.authenticatedUserUUID(c)
	if !ok {
		return uuid.Nil, uuid.Nil, false
	}
	return uuid.MustParse(sessionIDStr), userID, true
}

func (h *TelemetryHandler) respondTelemetryError(c *gin.Context, err error, logMsg string) {
	switch {
	case errors.Is(err, model.ErrBadRequest):
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request"})
	case errors.Is(err, model.ErrNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": "not found"})
	case errors.Is(err, model.ErrNotImplemented):
		c.JSON(http.StatusNotImplemented, gin.H{"error": "not implemented"})
	default:
		h.log.Error(logMsg, zap.Error(err))
		c.JSON(http.StatusInternalServerError, gin.H{"error": "internal error"})
	}
}
