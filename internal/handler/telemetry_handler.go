package handler

import (
	"errors"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"go.uber.org/zap"

	"perseus/internal/middleware"
	"perseus/internal/model"
	"perseus/internal/service"
)

// TelemetryHandler serves REST endpoints for sessions, laps, samples, and the
// analysis derived from them.
type TelemetryHandler struct {
	service  service.TelemetryService
	queue    service.AnalysisQueue
	delta    service.DeltaService
	analysis service.AnalysisService
	log      *zap.Logger
}

// TelemetryHandlerDeps are the collaborators a TelemetryHandler is built from.
type TelemetryHandlerDeps struct {
	// Service is the only required field.
	Service service.TelemetryService
	// Queue nil leaves a missing summary unrequested; the endpoint still
	// reports it as computing.
	Queue service.AnalysisQueue
	// Delta and Analysis nil make their endpoints report 501, which is what a
	// deployment that has not wired them should say rather than 500.
	Delta    service.DeltaService
	Analysis service.AnalysisService
	Log      *zap.Logger
}

// NewTelemetryHandler constructs a TelemetryHandler.
func NewTelemetryHandler(deps TelemetryHandlerDeps) *TelemetryHandler {
	return &TelemetryHandler{
		service:  deps.Service,
		queue:    deps.Queue,
		delta:    deps.Delta,
		analysis: deps.Analysis,
		log:      deps.Log,
	}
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
	router.GET("/sessions/changes", chain(h.listSessionChanges)...)
	router.GET("/sessions/:sessionID", chain(h.getSession)...)
	router.DELETE("/sessions/:sessionID", chain(h.deleteSession)...)
	router.GET("/sessions/:sessionID/laps", chain(h.listLaps)...)
	router.GET("/sessions/:sessionID/samples", chain(h.listSamples)...)
	router.GET("/sessions/:sessionID/summary", chain(h.getSummary)...)
	router.POST("/sessions/:sessionID/summary/retry", chain(h.retrySummary)...)
	router.GET("/sessions/:sessionID/segments", chain(h.getSegments)...)
	router.GET("/sessions/:sessionID/opportunities", chain(h.getOpportunities)...)
	router.GET("/sessions/:sessionID/corners", chain(h.getCorners)...)
	router.GET("/sessions/:sessionID/delta", chain(h.getDelta)...)
	router.GET("/sessions/:sessionID/analysis/gg", chain(h.getGG)...)
	router.GET("/sessions/:sessionID/analysis/trace", chain(h.getTrace)...)
}

// GetCorners godoc
// @Summary      Corner metrics for a session
// @Description  Per corner, per lap: minimum apex speed, entry and exit speed,
// @Description  where the driver actually apexed, the brake point as a distance
// @Description  before the apex, and time on the power out of it.
// @Description
// @Description  summaries ranks the corners by how much apex speed the driver is
// @Description  leaving — their best there against their median, over clean laps
// @Description  only. Minimum corner speed is the most predictive single input to
// @Description  lap time and the most directly coachable: "your apex speed in T3 is
// @Description  4 mph below your best lap of the day" is an instruction, where a
// @Description  sector time is only a diagnosis.
// @Description
// @Description  Brake points and exit acceleration read the longitudinal axis and
// @Description  are only meaningful once the accelerometer frame has been aligned;
// @Description  apex speeds need no accelerometer at all.
// @Description
// @Description  A config with no corners yields an empty matrix and a corner_count
// @Description  of 0 rather than an error.
// @Tags         Telemetry
// @Produce      json
// @Security     OAuth2Password
// @Param        sessionID  path      string  true  "Session ID"
// @Success      200        {object}  model.SessionCornersResponse
// @Failure      400        {object}  model.ErrorResponse
// @Failure      401        {object}  model.ErrorResponse
// @Failure      404        {object}  model.ErrorResponse
// @Failure      500        {object}  model.ErrorResponse
// @Router       /api/v1/sessions/{sessionID}/corners [get]
func (h *TelemetryHandler) getCorners(c *gin.Context) {
	sessionID, userID, ok := h.sessionAndUser(c)
	if !ok {
		return
	}
	if _, err := h.service.GetSessionByID(c.Request.Context(), sessionID, userID); err != nil {
		h.respondTelemetryError(c, err, "get session for corners")
		return
	}

	corners, err := h.service.GetCorners(c.Request.Context(), sessionID)
	if err != nil {
		h.respondTelemetryError(c, err, "get corners")
		return
	}
	c.JSON(http.StatusOK, corners)
}

// GetDelta godoc
// @Summary      Lap-versus-reference delta trace
// @Description  Cumulative time gained or lost against a reference lap, sampled on
// @Description  a shared distance grid. Negative delta_ms means faster than the
// @Description  reference.
// @Description
// @Description  Distance, not time, is the x-axis: two laps compared by elapsed
// @Description  time stop describing the same corner the moment they diverge, so
// @Description  every array in the response is indexed by distance_m and index i is
// @Description  the same place on the track in both laps.
// @Description
// @Description  lap defaults to the session's last clean lap — the driving that just
// @Description  happened — and reference to session_best. Set reference to
// @Description  personal_best to compare against the driver's record at this
// @Description  configuration, which may live in an earlier session, or to a lap
// @Description  number to name one outright.
// @Description
// @Description  Requires the track configuration to carry a racing line: without one
// @Description  the samples have no distance and the laps cannot be aligned.
// @Tags         Telemetry
// @Produce      json
// @Security     OAuth2Password
// @Param        sessionID  path      string  true   "Session ID"
// @Param        lap        query     int     false  "Lap number to examine"
// @Param        reference  query     string  false  "session_best (default), personal_best, or a lap number"
// @Param        points     query     int     false  "Grid size (50-2000, default 750)"
// @Success      200        {object}  model.DeltaResponse
// @Failure      400        {object}  model.ErrorResponse
// @Failure      401        {object}  model.ErrorResponse
// @Failure      404        {object}  model.ErrorResponse
// @Failure      500        {object}  model.ErrorResponse
// @Failure      501        {object}  model.ErrorResponse
// @Router       /api/v1/sessions/{sessionID}/delta [get]
func (h *TelemetryHandler) getDelta(c *gin.Context) {
	sessionID, userID, ok := h.sessionAndUser(c)
	if !ok {
		return
	}
	if _, err := h.service.GetSessionByID(c.Request.Context(), sessionID, userID); err != nil {
		h.respondTelemetryError(c, err, "get session for delta")
		return
	}
	if h.delta == nil {
		c.JSON(http.StatusNotImplemented, gin.H{"error": "not implemented"})
		return
	}

	var params model.DeltaQueryParams
	if err := c.ShouldBindQuery(&params); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid query parameters"})
		return
	}

	delta, err := h.delta.GetDelta(c.Request.Context(), sessionID, params)
	if err != nil {
		h.respondTelemetryError(c, err, "get delta")
		return
	}
	c.JSON(http.StatusOK, delta)
}

// GetGG godoc
// @Summary      g-g diagram for a session
// @Description  The friction circle the driver actually used: a per-direction
// @Description  envelope.
// @Description
// @Description  This is the visual explanation of the Control score — the envelope
// @Description  returned here is computed by the same function the score reads, so
// @Description  the picture and the number cannot disagree. An X-shaped plot with
// @Description  empty diagonals is the classic finding: the driver brakes hard and
// @Description  corners hard but never both at once.
// @Description
// @Description  aligned reports whether the accelerometer frame was rotated into the
// @Description  vehicle's. When false the axes are the device's own and the plot is
// @Description  a rotated blob; say so rather than let a driver read a mounting
// @Description  angle as a driving flaw.
// @Tags         Telemetry
// @Produce      json
// @Security     OAuth2Password
// @Param        sessionID  path      string  true  "Session ID"
// @Success      200        {object}  model.GGResponse
// @Failure      400        {object}  model.ErrorResponse
// @Failure      401        {object}  model.ErrorResponse
// @Failure      404        {object}  model.ErrorResponse
// @Failure      500        {object}  model.ErrorResponse
// @Failure      501        {object}  model.ErrorResponse
// @Router       /api/v1/sessions/{sessionID}/analysis/gg [get]
func (h *TelemetryHandler) getGG(c *gin.Context) {
	sessionID, userID, ok := h.sessionAndUser(c)
	if !ok {
		return
	}
	if _, err := h.service.GetSessionByID(c.Request.Context(), sessionID, userID); err != nil {
		h.respondTelemetryError(c, err, "get session for gg")
		return
	}
	if h.analysis == nil {
		c.JSON(http.StatusNotImplemented, gin.H{"error": "not implemented"})
		return
	}

	gg, err := h.analysis.GetGG(c.Request.Context(), sessionID)
	if err != nil {
		h.respondTelemetryError(c, err, "get gg")
		return
	}
	c.JSON(http.StatusOK, gg)
}

// GetTrace godoc
// @Summary      Track heatmap trace
// @Description  A downsampled GPS trace coloured by one channel, for drawing the
// @Description  session on a map. min and max are returned so the client can build a
// @Description  colour scale without a second pass over the points.
// @Description
// @Description  channel is speed (default), lat_g or long_g; the G channels need the accelerometer
// @Description  frame to have been aligned to mean anything. Pass lap to restrict the
// @Description  trace to one lap.
// @Description
// @Description  Points carry no gap marker: a time gap of more than 5 s between
// @Description  consecutive points (elapsed_s) is a GPS dropout, so split the line there.
// @Description
// @Description  channels switches to the multi-channel response, model.MultiTraceResponse:
// @Description  up to 4 comma separated ids from speed, lat_g, long_g, altitude, accel_z and
// @Description  obd:<key> (an OBD key as the session recorded it, e.g. obd:Engine RPM).
// @Description  Positions are sent once per point and values[i] is channels[i]'s reading,
// @Description  null where there is none: an OBD channel before its first update or more
// @Description  than 5 s after its last. The session summary's trace_channels lists the ids
// @Description  a session has. An unknown id, one the session did not record, a repeated
// @Description  id or a 5th channel is a 400. Without channels the response is model.TraceResponse.
// @Tags         Telemetry
// @Produce      json
// @Security     OAuth2Password
// @Param        sessionID  path      string  true   "Session ID"
// @Param        channel    query     string  false  "speed (default), lat_g or long_g"
// @Param        channels   query     string  false  "Up to 4 comma separated channel ids; selects model.MultiTraceResponse"
// @Param        lap        query     int     false  "Lap number filter"
// @Param        points     query     int     false  "Point budget (50-2000, default 600)"
// @Success      200        {object}  model.MultiTraceResponse "channels="
// @Success      200        {object}  model.TraceResponse "Single-channel trace; with channels= the body is model.MultiTraceResponse"
// @Failure      400        {object}  model.ErrorResponse
// @Failure      401        {object}  model.ErrorResponse
// @Failure      404        {object}  model.ErrorResponse
// @Failure      500        {object}  model.ErrorResponse
// @Failure      501        {object}  model.ErrorResponse
// @Router       /api/v1/sessions/{sessionID}/analysis/trace [get]
func (h *TelemetryHandler) getTrace(c *gin.Context) {
	sessionID, userID, ok := h.sessionAndUser(c)
	if !ok {
		return
	}
	if _, err := h.service.GetSessionByID(c.Request.Context(), sessionID, userID); err != nil {
		h.respondTelemetryError(c, err, "get session for trace")
		return
	}
	if h.analysis == nil {
		c.JSON(http.StatusNotImplemented, gin.H{"error": "not implemented"})
		return
	}

	var params model.TraceQueryParams
	if err := c.ShouldBindQuery(&params); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid query parameters"})
		return
	}

	if params.Channels != "" {
		trace, err := h.analysis.GetMultiTrace(c.Request.Context(), sessionID, params)
		if err != nil {
			h.respondTelemetryError(c, err, "get multi-channel trace")
			return
		}
		c.JSON(http.StatusOK, trace)
		return
	}

	trace, err := h.analysis.GetTrace(c.Request.Context(), sessionID, params)
	if err != nil {
		h.respondTelemetryError(c, err, "get trace")
		return
	}
	c.JSON(http.StatusOK, trace)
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
// @Description  The body may be gzipped, with Content-Encoding: gzip. The size limit
// @Description  applies to what it unpacks to.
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
// @Failure      413      {object}  model.ErrorResponse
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
		// A gzipped body's real size only shows as it is unpacked.
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			c.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": "request body too large"})
			return
		}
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

// ListSessionChanges godoc
// @Summary      Session changes since the last sync
// @Description  The authenticated user's sessions created or changed since since — a session's scores being recalculated counts as a change — and the ids of those deleted, which arrive on the first page only. since is the server_time of the previous sync; the server keeps no record of past syncs. A walk is paged: while next_cursor is set, ask again with the same since and that cursor. server_time is the same on every page; keep it and send it as since next time. When the server cannot vouch for a delta — since is missing, older than 30 days, in the future, or more than 10000 sessions were deleted — resync_required is true and nothing else is returned: rebuild from GET /sessions and keep server_time for next time.
// @Tags         Telemetry
// @Produce      json
// @Security     OAuth2Password
// @Param        since   query     string  false  "RFC3339 server_time from the previous sync"
// @Param        cursor  query     string  false  "next_cursor from the previous page of this walk"
// @Success      200     {object}  model.SessionChangesResponse
// @Failure      400     {object}  model.ErrorResponse
// @Failure      401     {object}  model.ErrorResponse
// @Failure      500     {object}  model.ErrorResponse
// @Router       /api/v1/sessions/changes [get]
func (h *TelemetryHandler) listSessionChanges(c *gin.Context) {
	userID, ok := h.authenticatedUserUUID(c)
	if !ok {
		return
	}
	var params model.SessionChangesParams
	if err := c.ShouldBindQuery(&params); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid query parameters"})
		return
	}
	resp, err := h.service.ListSessionChanges(c.Request.Context(), userID, params.Since, params.Cursor)
	if err != nil {
		h.respondTelemetryError(c, err, "failed to list session changes")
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
	sessionID, userID, ok := h.sessionAndUser(c)
	if !ok {
		return
	}
	if _, err := h.service.GetSessionByID(c.Request.Context(), sessionID, userID); err != nil {
		h.respondTelemetryError(c, err, "get session for laps")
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
// @Description  Paginated sample list for a session; filter by lap with ?lap=N.
// @Description  With ?format=columns the whole session comes back in one
// @Description  model.SampleColumnsResponse instead: one array per field, thinned to
// @Description  about hz samples a second. lap, limit and offset are ignored.
// @Tags         Telemetry
// @Produce      json
// @Security     OAuth2Password
// @Param        sessionID  path      string  true   "Session ID"
// @Param        lap        query     int     false  "Lap number filter"
// @Param        limit      query     int     false  "Limit (max 1000)"
// @Param        offset     query     int     false  "Offset"
// @Param        format     query     string  false  "Response format"  Enums(columns)
// @Param        hz         query     int     false  "Samples a second for format=columns (default 10, max 100)"
// @Success      200        {object}  model.SampleListResponse
// @Failure      400        {object}  model.ErrorResponse
// @Failure      404        {object}  model.ErrorResponse
// @Failure      500        {object}  model.ErrorResponse
// @Router       /api/v1/sessions/{sessionID}/samples [get]
func (h *TelemetryHandler) listSamples(c *gin.Context) {
	sessionID, userID, ok := h.sessionAndUser(c)
	if !ok {
		return
	}
	if _, err := h.service.GetSessionByID(c.Request.Context(), sessionID, userID); err != nil {
		h.respondTelemetryError(c, err, "get session for samples")
		return
	}

	var params model.TelemetryQueryParams
	if err := c.ShouldBindQuery(&params); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid query parameters"})
		return
	}

	if params.Format == "columns" {
		if h.analysis == nil {
			c.JSON(http.StatusNotImplemented, gin.H{"error": "not implemented"})
			return
		}
		columns, err := h.analysis.GetSampleColumns(c.Request.Context(), sessionID, params.Hz)
		if err != nil {
			h.respondTelemetryError(c, err, "get sample columns")
			return
		}
		c.JSON(http.StatusOK, columns)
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

	// A failed session stays failed until something new arrives for it; asking
	// again would only loop it through the same failure. Otherwise make sure a
	// job exists — enqueuing is idempotent — so a summary lost to an older
	// build, or never requested, is picked up by the first read.
	status := sess.SummaryStatus
	if status == "" {
		status = model.SummaryStatusPending
	}
	if status != model.SummaryStatusFailed && h.queue != nil {
		if err := h.queue.EnqueueSummary(c.Request.Context(), sess.UserID, sessionID); err != nil {
			h.log.Error("enqueue summary failed", zap.String("session_id", sessionID.String()), zap.Error(err))
		}
	}
	maxAttempts := 0
	if h.queue != nil {
		maxAttempts = h.queue.MaxAttempts()
	}
	c.JSON(http.StatusAccepted, gin.H{
		"status":         "computing",
		"summary_status": status,
		"attempts":       sess.SummaryAttempts,
		"max_attempts":   maxAttempts,
	})
}

// RetrySummary godoc
// @Summary      Score a session again after scoring failed
// @Description  Asks for another run of a session whose summary_status is failed. A session in any other state is left alone, so a repeat is harmless. Read the summary to see how it went.
// @Tags         Telemetry
// @Produce      json
// @Security     OAuth2Password
// @Param        sessionID  path      string  true  "Session ID"
// @Success      202        {object}  map[string]string
// @Failure      400        {object}  model.ErrorResponse
// @Failure      404        {object}  model.ErrorResponse
// @Failure      500        {object}  model.ErrorResponse
// @Router       /api/v1/sessions/{sessionID}/summary/retry [post]
func (h *TelemetryHandler) retrySummary(c *gin.Context) {
	sessionID, userID, ok := h.sessionAndUser(c)
	if !ok {
		return
	}

	sess, err := h.service.GetSessionByID(c.Request.Context(), sessionID, userID)
	if err != nil {
		h.respondTelemetryError(c, err, "get session for summary retry")
		return
	}

	status := sess.SummaryStatus
	if status == model.SummaryStatusFailed {
		if h.queue == nil {
			h.respondTelemetryError(c, model.ErrNotImplemented, "retry summary")
			return
		}
		// A new job with a full set of attempts. It also puts the session back
		// to pending, which the change feed carries to every device.
		if err := h.queue.EnqueueSummary(c.Request.Context(), sess.UserID, sessionID); err != nil {
			h.respondTelemetryError(c, err, "retry summary")
			return
		}
		status = model.SummaryStatusPending
	}
	c.JSON(http.StatusAccepted, gin.H{"summary_status": status})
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

// badRequestMessage unwraps the context a service attached to model.ErrBadRequest
// so the client can tell "this config has no racing line" from "these laps share
// no common distance range". Services phrase these for a human, and none of them
// carry internal detail. An error with no context of its own falls back to the
// sentinel's own text.
func badRequestMessage(err error) string {
	sentinel := model.ErrBadRequest.Error()
	msg := strings.TrimSuffix(err.Error(), ": "+sentinel)
	msg = strings.TrimPrefix(msg, sentinel+": ")
	if msg == "" || msg == sentinel {
		return sentinel
	}
	return msg
}

func (h *TelemetryHandler) respondTelemetryError(c *gin.Context, err error, logMsg string) {
	switch {
	case errors.Is(err, model.ErrBadRequest):
		c.JSON(http.StatusBadRequest, gin.H{"error": badRequestMessage(err)})
	case errors.Is(err, model.ErrNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": "not found"})
	case errors.Is(err, model.ErrNotImplemented):
		c.JSON(http.StatusNotImplemented, gin.H{"error": "not implemented"})
	default:
		h.log.Error(logMsg, zap.Error(err))
		c.JSON(http.StatusInternalServerError, gin.H{"error": "internal error"})
	}
}
