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

// isValidUUID returns true when s is a well-formed UUID.
func isValidUUID(s string) bool {
	_, err := uuid.Parse(s)
	return err == nil
}

// TrackHandler bundles handlers for track and track configuration endpoints.
type TrackHandler struct {
	service service.TrackService
	log     *zap.Logger
}

// NewTrackHandler constructs a TrackHandler instance.
func NewTrackHandler(service service.TrackService, log *zap.Logger) *TrackHandler {
	return &TrackHandler{service: service, log: log}
}

// RegisterRoutes wires the HTTP routes for tracks and configs on the provided
// router group. userUUIDMiddleware is required on every route, including the
// GETs: listing and fetching are now caller-scoped, since a user-created
// track is visible only to its owner.
func (h *TrackHandler) RegisterRoutes(router *gin.RouterGroup, authMiddleware, userUUIDMiddleware gin.HandlerFunc) {
	router.GET("/tracks/:trackID", authMiddleware, userUUIDMiddleware, h.getTrack)
	router.GET("/tracks/ids", authMiddleware, userUUIDMiddleware, h.listTrackIDs)
	router.GET("/tracks", authMiddleware, userUUIDMiddleware, h.listTracks)
	router.POST("/tracks", authMiddleware, userUUIDMiddleware, h.createTrack)
	router.PUT("/tracks/:trackID", authMiddleware, userUUIDMiddleware, h.updateTrack)
	router.DELETE("/tracks/:trackID", authMiddleware, userUUIDMiddleware, h.deleteTrack)
	router.POST("/tracks/:trackID/configs", authMiddleware, userUUIDMiddleware, h.createTrackConfig)
	router.PUT("/tracks/:trackID/configs/:configID", authMiddleware, userUUIDMiddleware, h.updateTrackConfig)
	router.DELETE("/tracks/:trackID/configs/:configID", authMiddleware, userUUIDMiddleware, h.deleteTrackConfig)
}

// isAdminFromContext reports whether the caller's verified Firebase token
// carries the admin claim, reusing the exact check RequireAdmin uses rather
// than duplicating the type assertion here.
func isAdminFromContext(c *gin.Context) bool {
	token, ok := middleware.FirebaseTokenFromContext(c.Request.Context())
	if !ok {
		return false
	}
	return middleware.IsAdminToken(token)
}

// GetTrack godoc
// @Summary      Retrieve a track with configurations
// @Description  Returns a track and all associated configurations
// @Tags         Tracks
// @Security     OAuth2Password
// @Produce      json
// @Param        trackID  path      string  true  "Track ID"
// @Success      200      {object}  model.TrackWithConfigs
// @Failure      400      {object}  model.ErrorResponse
// @Failure      404      {object}  model.ErrorResponse
// @Failure      500      {object}  model.ErrorResponse
// @Router       /api/v1/tracks/{trackID} [get]
func (h *TrackHandler) getTrack(c *gin.Context) {
	trackID := c.Param("trackID")
	if !isValidUUID(trackID) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid track id"})
		return
	}

	userID, ok := userUUIDFromContext(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
		return
	}

	track, err := h.service.GetTrack(c.Request.Context(), userID, trackID)
	if err != nil {
		h.respondTrackError(c, err, "failed to get track")
		return
	}

	c.JSON(http.StatusOK, track)
}

// ListTracks godoc
// @Summary      List tracks with configurations
// @Description  Retrieves tracks with embedded configurations; supports filtering and pagination. Use updated_after for incremental sync. It never reports a removed track: compare catalog_count with the number held, and ask /api/v1/tracks/ids when they differ.
// @Tags         Tracks
// @Security     OAuth2Password
// @Produce      json
// @Param        country       query     string  false  "Country"
// @Param        track_type    query     string  false  "Track type"
// @Param        name          query     string  false  "Name"
// @Param        exclude_kart_only query bool    false  "Leave out tracks that take karts and nothing else"
// @Param        updated_after query     string  false  "Return tracks (and any whose configs changed) updated after this RFC3339 timestamp"
// @Param        limit         query     int     false  "Limit"  minimum(1) maximum(100)
// @Param        offset        query     int     false  "Offset" minimum(0)
// @Success      200        {object}  model.TrackListResponse
// @Failure      400        {object}  model.ErrorResponse
// @Failure      500        {object}  model.ErrorResponse
// @Router       /api/v1/tracks [get]
func (h *TrackHandler) listTracks(c *gin.Context) {
	var filters model.TrackQueryParams
	if err := c.ShouldBindQuery(&filters); err != nil {
		h.log.Warn("invalid track query params", zap.Error(err))
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid query parameters"})
		return
	}

	userID, ok := userUUIDFromContext(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
		return
	}

	// Clamp limit before passing to service so the response reflects the true limit.
	limit := filters.Limit
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
	filters.Limit = limit

	tracks, err := h.service.ListTracks(c.Request.Context(), userID, filters)
	if err != nil {
		h.log.Error("failed to list tracks", zap.Error(err))
		c.JSON(http.StatusInternalServerError, gin.H{"error": "internal error"})
		return
	}

	count, err := h.service.CountTracks(c.Request.Context(), userID, filters)
	if err != nil {
		h.log.Error("failed to count tracks", zap.Error(err))
		c.JSON(http.StatusInternalServerError, gin.H{"error": "internal error"})
		return
	}

	c.JSON(http.StatusOK, model.TrackListResponse{
		Tracks:       tracks,
		Limit:        filters.Limit,
		Offset:       filters.Offset,
		CatalogCount: count,
	})
}

// ListTrackIDs godoc
// @Summary      List the ids of every visible track
// @Description  The id of every track the caller can see, unpaginated, so a client can drop the ones it holds that are gone. Send the same filters as the track list.
// @Tags         Tracks
// @Security     OAuth2Password
// @Produce      json
// @Param        country       query     string  false  "Country"
// @Param        track_type    query     string  false  "Track type"
// @Param        name          query     string  false  "Name"
// @Param        exclude_kart_only query bool    false  "Leave out tracks that take karts and nothing else"
// @Success      200        {object}  model.TrackIDsResponse
// @Failure      400        {object}  model.ErrorResponse
// @Failure      500        {object}  model.ErrorResponse
// @Router       /api/v1/tracks/ids [get]
func (h *TrackHandler) listTrackIDs(c *gin.Context) {
	var filters model.TrackQueryParams
	if err := c.ShouldBindQuery(&filters); err != nil {
		h.log.Warn("invalid track query params", zap.Error(err))
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid query parameters"})
		return
	}

	userID, ok := userUUIDFromContext(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
		return
	}

	ids, err := h.service.ListTrackIDs(c.Request.Context(), userID, filters)
	if err != nil {
		h.log.Error("failed to list track ids", zap.Error(err))
		c.JSON(http.StatusInternalServerError, gin.H{"error": "internal error"})
		return
	}

	c.JSON(http.StatusOK, model.TrackIDsResponse{IDs: ids, Count: len(ids)})
}

// CreateTrack godoc
// @Summary      Create a new track
// @Description  Creates a track resource
// @Tags         Tracks
// @Accept       json
// @Produce      json
// @Security     OAuth2Password
// @Param        track  body      model.CreateTrackInput  true  "Track payload"
// @Success      201    {object}  model.Track
// @Failure      400    {object}  model.ErrorResponse
// @Failure      500    {object}  model.ErrorResponse
// @Router       /api/v1/tracks [post]
func (h *TrackHandler) createTrack(c *gin.Context) {
	userID, ok := userUUIDFromContext(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
		return
	}

	var input model.CreateTrackInput
	if err := c.ShouldBindJSON(&input); err != nil {
		h.log.Warn("invalid track payload", zap.Error(err))
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid payload"})
		return
	}

	track, err := h.service.CreateTrack(c.Request.Context(), userID, isAdminFromContext(c), input)
	if err != nil {
		h.respondTrackError(c, err, "failed to create track")
		return
	}

	c.JSON(http.StatusCreated, track)
}

// UpdateTrack godoc
// @Summary      Update a track
// @Description  Partially updates a track resource. Only a driver-created track with no sessions on any of its layouts can be edited; otherwise 409 {"error":"locked"}.
// @Tags         Tracks
// @Accept       json
// @Produce      json
// @Security     OAuth2Password
// @Param        trackID  path      string                true  "Track ID"
// @Param        track    body      model.UpdateTrackInput true "Track update payload"
// @Success      200      {object}  model.Track
// @Failure      400      {object}  model.ErrorResponse
// @Failure      403      {object}  model.ErrorResponse
// @Failure      404      {object}  model.ErrorResponse
// @Failure      409      {object}  model.ErrorResponse  "locked: the track has sessions"
// @Failure      500      {object}  model.ErrorResponse
// @Router       /api/v1/tracks/{trackID} [put]
func (h *TrackHandler) updateTrack(c *gin.Context) {
	trackID := c.Param("trackID")
	if !isValidUUID(trackID) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid track id"})
		return
	}

	userID, ok := userUUIDFromContext(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
		return
	}

	var input model.UpdateTrackInput
	if err := c.ShouldBindJSON(&input); err != nil {
		h.log.Warn("invalid track update payload", zap.Error(err))
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid payload"})
		return
	}

	track, err := h.service.UpdateTrack(c.Request.Context(), userID, isAdminFromContext(c), trackID, input)
	if err != nil {
		h.respondTrackError(c, err, "failed to update track")
		return
	}

	c.JSON(http.StatusOK, track)
}

// DeleteTrack godoc
// @Summary      Delete a track
// @Description  Deletes a track and associated configurations
// @Tags         Tracks
// @Security     OAuth2Password
// @Param        trackID  path     string  true  "Track ID"
// @Success      204      {string} string  ""
// @Failure      400      {object} model.ErrorResponse
// @Failure      403      {object} model.ErrorResponse
// @Failure      404      {object} model.ErrorResponse
// @Failure      500      {object} model.ErrorResponse
// @Router       /api/v1/tracks/{trackID} [delete]
func (h *TrackHandler) deleteTrack(c *gin.Context) {
	trackID := c.Param("trackID")
	if !isValidUUID(trackID) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid track id"})
		return
	}

	userID, ok := userUUIDFromContext(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
		return
	}

	if err := h.service.DeleteTrack(c.Request.Context(), userID, isAdminFromContext(c), trackID); err != nil {
		h.respondTrackError(c, err, "failed to delete track")
		return
	}

	c.Status(http.StatusNoContent)
}

// CreateTrackConfig godoc
// @Summary      Create a track configuration
// @Description  Creates a configuration for a given track
// @Tags         TrackConfigs
// @Accept       json
// @Produce      json
// @Security     OAuth2Password
// @Param        trackID  path      string                        true  "Track ID"
// @Param        config   body      model.CreateTrackConfigInput true  "Track configuration payload"
// @Success      201      {object}  model.TrackConfig
// @Failure      400      {object}  model.ErrorResponse
// @Failure      404      {object}  model.ErrorResponse
// @Failure      409      {object}  model.ErrorResponse
// @Failure      500      {object}  model.ErrorResponse
// @Router       /api/v1/tracks/{trackID}/configs [post]
func (h *TrackHandler) createTrackConfig(c *gin.Context) {
	trackID := c.Param("trackID")
	if !isValidUUID(trackID) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid track id"})
		return
	}

	userID, ok := userUUIDFromContext(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
		return
	}

	var input model.CreateTrackConfigInput
	if err := c.ShouldBindJSON(&input); err != nil {
		h.log.Warn("invalid track config payload", zap.Error(err))
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid payload"})
		return
	}

	config, err := h.service.CreateTrackConfig(c.Request.Context(), userID, isAdminFromContext(c), trackID, input)
	if err != nil {
		h.respondTrackError(c, err, "failed to create track config")
		return
	}

	c.JSON(http.StatusCreated, config)
}

// UpdateTrackConfig godoc
// @Summary      Update a track configuration
// @Description  Partially updates a configuration for a track. Only a driver-created layout with no sessions can be edited; otherwise 409 {"error":"locked"}. An update carrying only sample_driving_line and/or deleted is exempt.
// @Tags         TrackConfigs
// @Accept       json
// @Produce      json
// @Security     OAuth2Password
// @Param        trackID   path      string                         true  "Track ID"
// @Param        configID  path      string                         true  "Configuration ID"
// @Param        config    body      model.UpdateTrackConfigInput  true  "Track configuration update payload"
// @Success      200       {object}  model.TrackConfig
// @Failure      400       {object}  model.ErrorResponse
// @Failure      403       {object}  model.ErrorResponse
// @Failure      404       {object}  model.ErrorResponse
// @Failure      409       {object}  model.ErrorResponse  "locked: the layout has sessions"
// @Failure      500       {object}  model.ErrorResponse
// @Router       /api/v1/tracks/{trackID}/configs/{configID} [put]
func (h *TrackHandler) updateTrackConfig(c *gin.Context) {
	trackID := c.Param("trackID")
	configID := c.Param("configID")
	if !isValidUUID(trackID) || !isValidUUID(configID) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid id"})
		return
	}

	userID, ok := userUUIDFromContext(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
		return
	}

	var input model.UpdateTrackConfigInput
	if err := c.ShouldBindJSON(&input); err != nil {
		h.log.Warn("invalid track config update payload", zap.Error(err))
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid payload"})
		return
	}

	config, err := h.service.UpdateTrackConfig(c.Request.Context(), userID, isAdminFromContext(c), trackID, configID, input)
	if err != nil {
		h.respondTrackError(c, err, "failed to update track config")
		return
	}

	c.JSON(http.StatusOK, config)
}

// DeleteTrackConfig godoc
// @Summary      Delete a track configuration
// @Description  Removes a configuration from a track
// @Tags         TrackConfigs
// @Security     OAuth2Password
// @Param        trackID   path     string  true  "Track ID"
// @Param        configID  path     string  true  "Configuration ID"
// @Success      204       {string} string  ""
// @Failure      400       {object} model.ErrorResponse
// @Failure      403       {object} model.ErrorResponse
// @Failure      404       {object} model.ErrorResponse
// @Failure      500       {object} model.ErrorResponse
// @Router       /api/v1/tracks/{trackID}/configs/{configID} [delete]
func (h *TrackHandler) deleteTrackConfig(c *gin.Context) {
	trackID := c.Param("trackID")
	configID := c.Param("configID")
	if !isValidUUID(trackID) || !isValidUUID(configID) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid id"})
		return
	}

	userID, ok := userUUIDFromContext(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
		return
	}

	if err := h.service.DeleteTrackConfig(c.Request.Context(), userID, isAdminFromContext(c), trackID, configID); err != nil {
		h.respondTrackError(c, err, "failed to delete track config")
		return
	}

	c.Status(http.StatusNoContent)
}

// respondTrackError translates domain errors to HTTP responses using errors.Is so
// wrapped errors (fmt.Errorf("%w: ...", model.ErrXxx)) are handled correctly.
func (h *TrackHandler) respondTrackError(c *gin.Context, err error, logMsg string) {
	switch {
	case errors.Is(err, model.ErrBadRequest):
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request"})
	case errors.Is(err, model.ErrForbidden):
		c.JSON(http.StatusForbidden, gin.H{"error": "forbidden"})
	case errors.Is(err, model.ErrNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": "not found"})
	case errors.Is(err, model.ErrLocked):
		// Its own body, not "conflict": the app shows the layout as locked and
		// offers to copy it, which a generic clash would not justify.
		c.JSON(http.StatusConflict, gin.H{"error": "locked"})
	case errors.Is(err, model.ErrConflict):
		c.JSON(http.StatusConflict, gin.H{"error": "conflict"})
	default:
		h.log.Error(logMsg, zap.Error(err))
		c.JSON(http.StatusInternalServerError, gin.H{"error": "internal error"})
	}
}
