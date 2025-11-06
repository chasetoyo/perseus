package handler

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"

	"perseus/model"
	"perseus/service"
)

// TrackHandler bundles handlers for track and track configuration endpoints.
type TrackHandler struct {
	service service.TrackService
	log     *zap.Logger
}

// NewTrackHandler constructs a TrackHandler instance.
func NewTrackHandler(service service.TrackService, log *zap.Logger) *TrackHandler {
	return &TrackHandler{service: service, log: log}
}

// RegisterRoutes wires the HTTP routes for tracks and configs on the provided router group.
func (h *TrackHandler) RegisterRoutes(router *gin.RouterGroup, authMiddleware gin.HandlerFunc) {
	router.GET("/tracks/:trackID", h.getTrack)
	router.GET("/tracks", h.listTracks)
	router.POST("/tracks", authMiddleware, h.createTrack)
	router.PUT("/tracks/:trackID", authMiddleware, h.updateTrack)
	router.DELETE("/tracks/:trackID", authMiddleware, h.deleteTrack)
	router.GET("/tracks/:trackID/configs", authMiddleware, h.getTrackConfigs)
	router.POST("/tracks/:trackID/configs", authMiddleware, h.createTrackConfig)
	router.PUT("/tracks/:trackID/configs/:configID", authMiddleware, h.updateTrackConfig)
	router.DELETE("/tracks/:trackID/configs/:configID", authMiddleware, h.deleteTrackConfig)
}

// GetTrack godoc
// @Summary      Retrieve a track with configurations
// @Description  Returns a track and all associated configurations
// @Tags         Tracks
// @Security     FirebaseAuth
// @Produce      json
// @Param        trackID  path      string  true  "Track ID"
// @Success      200      {object}  model.TrackWithConfigs
// @Failure      400      {object}  model.ErrorResponse
// @Failure      404      {object}  model.ErrorResponse
// @Failure      500      {object}  model.ErrorResponse
// @Router       /tracks/{trackID} [get]
func (h *TrackHandler) getTrack(c *gin.Context) {
	trackID := c.Param("trackID")

	track, err := h.service.GetTrack(c.Request.Context(), trackID)
	if err != nil {
		switch err {
		case model.ErrNotFound:
			c.JSON(http.StatusNotFound, gin.H{"error": "track not found"})
		case model.ErrBadRequest:
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid track id"})
		default:
			h.log.Error("failed to get track", zap.Error(err))
			c.JSON(http.StatusInternalServerError, gin.H{"error": "internal error"})
		}
		return
	}

	c.JSON(http.StatusOK, track)
}

// ListTracks godoc
// @Summary      List tracks
// @Description  Retrieves tracks with optional filters and pagination
// @Tags         Tracks
// @Security     FirebaseAuth
// @Produce      json
// @Param        country    query     string  false  "Country"
// @Param        track_type query     string  false  "Track type"
// @Param        limit      query     int     false  "Limit"  minimum(1) maximum(100)
// @Param        offset     query     int     false  "Offset" minimum(0)
// @Success      200        {object}  model.TrackListResponse
// @Failure      400        {object}  model.ErrorResponse
// @Failure      500        {object}  model.ErrorResponse
// @Router       /tracks [get]
func (h *TrackHandler) listTracks(c *gin.Context) {
	var filters model.TrackQueryParams
	if err := c.ShouldBindQuery(&filters); err != nil {
		h.log.Warn("invalid track query params", zap.Error(err))
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid query parameters"})
		return
	}

	tracks, err := h.service.ListTracks(c.Request.Context(), filters)
	if err != nil {
		h.log.Error("failed to list tracks", zap.Error(err))
		c.JSON(http.StatusInternalServerError, gin.H{"error": "internal error"})
		return
	}

	response := model.TrackListResponse{
		Tracks: tracks,
		Limit:  filters.Limit,
		Offset: filters.Offset,
	}

	c.JSON(http.StatusOK, response)
}

// CreateTrack godoc
// @Summary      Create a new track
// @Description  Creates a track resource
// @Tags         Tracks
// @Accept       json
// @Produce      json
// @Security     FirebaseAuth
// @Param        track  body      model.CreateTrackInput  true  "Track payload"
// @Success      201    {object}  model.Track
// @Failure      400    {object}  model.ErrorResponse
// @Failure      500    {object}  model.ErrorResponse
// @Router       /tracks [post]
func (h *TrackHandler) createTrack(c *gin.Context) {
	var input model.CreateTrackInput
	if err := c.ShouldBindJSON(&input); err != nil {
		h.log.Warn("invalid track payload", zap.Error(err))
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid payload"})
		return
	}

	track, err := h.service.CreateTrack(c.Request.Context(), input)
	if err != nil {
		switch err {
		case model.ErrBadRequest:
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request"})
		default:
			h.log.Error("failed to create track", zap.Error(err))
			c.JSON(http.StatusInternalServerError, gin.H{"error": "internal error"})
		}
		return
	}

	c.JSON(http.StatusCreated, track)
}

// UpdateTrack godoc
// @Summary      Update a track
// @Description  Partially updates a track resource
// @Tags         Tracks
// @Accept       json
// @Produce      json
// @Security     FirebaseAuth
// @Param        trackID  path      string                true  "Track ID"
// @Param        track    body      model.UpdateTrackInput true "Track update payload"
// @Success      200      {object}  model.Track
// @Failure      400      {object}  model.ErrorResponse
// @Failure      404      {object}  model.ErrorResponse
// @Failure      500      {object}  model.ErrorResponse
// @Router       /tracks/{trackID} [put]
func (h *TrackHandler) updateTrack(c *gin.Context) {
	trackID := c.Param("trackID")

	var input model.UpdateTrackInput
	if err := c.ShouldBindJSON(&input); err != nil {
		h.log.Warn("invalid track update payload", zap.Error(err))
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid payload"})
		return
	}

	track, err := h.service.UpdateTrack(c.Request.Context(), trackID, input)
	if err != nil {
		switch err {
		case model.ErrBadRequest:
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request"})
		case model.ErrNotFound:
			c.JSON(http.StatusNotFound, gin.H{"error": "track not found"})
		default:
			h.log.Error("failed to update track", zap.Error(err))
			c.JSON(http.StatusInternalServerError, gin.H{"error": "internal error"})
		}
		return
	}

	c.JSON(http.StatusOK, track)
}

// DeleteTrack godoc
// @Summary      Delete a track
// @Description  Deletes a track and associated configurations
// @Tags         Tracks
// @Security     FirebaseAuth
// @Param        trackID  path     string  true  "Track ID"
// @Success      204      {string} string  ""
// @Failure      400      {object} model.ErrorResponse
// @Failure      404      {object} model.ErrorResponse
// @Failure      500      {object} model.ErrorResponse
// @Router       /tracks/{trackID} [delete]
func (h *TrackHandler) deleteTrack(c *gin.Context) {
	trackID := c.Param("trackID")

	if err := h.service.DeleteTrack(c.Request.Context(), trackID); err != nil {
		switch err {
		case model.ErrBadRequest:
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request"})
		case model.ErrNotFound:
			c.JSON(http.StatusNotFound, gin.H{"error": "track not found"})
		default:
			h.log.Error("failed to delete track", zap.Error(err))
			c.JSON(http.StatusInternalServerError, gin.H{"error": "internal error"})
		}
		return
	}

	c.Status(http.StatusNoContent)
}

// GetTrackConfigs godoc
// @Summary      Get track configurations
// @Description  Retrieves all configurations for a given track
// @Tags         TrackConfigs
// @Security     FirebaseAuth
// @Param        trackID  path     string  true  "Track ID"
// @Success      200      {object}  []model.TrackConfig
// @Failure      400      {object}  model.ErrorResponse
// @Failure      404      {object}  model.ErrorResponse
// @Failure      500      {object}  model.ErrorResponse
// @Router       /tracks/{trackID}/configs [get]
func (h *TrackHandler) getTrackConfigs(c *gin.Context) {
	trackID := c.Param("trackID")

	configs, err := h.service.GetTrackConfigs(c.Request.Context(), trackID)
	if err != nil {
		switch err {
		case model.ErrBadRequest:
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request"})
		case model.ErrNotFound:
			c.JSON(http.StatusNotFound, gin.H{"error": "track not found"})
		default:
			h.log.Error("failed to get track configs", zap.Error(err))
			c.JSON(http.StatusInternalServerError, gin.H{"error": "internal error"})
		}
		return
	}

	c.JSON(http.StatusOK, configs)
}

// CreateTrackConfig godoc
// @Summary      Create a track configuration
// @Description  Creates a configuration for a given track
// @Tags         TrackConfigs
// @Accept       json
// @Produce      json
// @Security     FirebaseAuth
// @Param        trackID  path      string                        true  "Track ID"
// @Param        config   body      model.CreateTrackConfigInput true  "Track configuration payload"
// @Success      201      {object}  model.TrackConfig
// @Failure      400      {object}  model.ErrorResponse
// @Failure      404      {object}  model.ErrorResponse
// @Failure      409      {object}  model.ErrorResponse
// @Failure      500      {object}  model.ErrorResponse
// @Router       /tracks/{trackID}/configs [post]
func (h *TrackHandler) createTrackConfig(c *gin.Context) {
	trackID := c.Param("trackID")

	var input model.CreateTrackConfigInput
	if err := c.ShouldBindJSON(&input); err != nil {
		h.log.Warn("invalid track config payload", zap.Error(err))
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid payload"})
		return
	}

	config, err := h.service.CreateTrackConfig(c.Request.Context(), trackID, input)
	if err != nil {
		switch err {
		case model.ErrBadRequest:
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request"})
		case model.ErrConflict:
			c.JSON(http.StatusConflict, gin.H{"error": "config conflict"})
		case model.ErrNotFound:
			c.JSON(http.StatusNotFound, gin.H{"error": "track not found"})
		default:
			h.log.Error("failed to create track config", zap.Error(err))
			c.JSON(http.StatusInternalServerError, gin.H{"error": "internal error"})
		}
		return
	}

	c.JSON(http.StatusCreated, config)
}

// UpdateTrackConfig godoc
// @Summary      Update a track configuration
// @Description  Partially updates a configuration for a track
// @Tags         TrackConfigs
// @Accept       json
// @Produce      json
// @Security     FirebaseAuth
// @Param        trackID   path      string                         true  "Track ID"
// @Param        configID  path      string                         true  "Configuration ID"
// @Param        config    body      model.UpdateTrackConfigInput  true  "Track configuration update payload"
// @Success      200       {object}  model.TrackConfig
// @Failure      400       {object}  model.ErrorResponse
// @Failure      404       {object}  model.ErrorResponse
// @Failure      500       {object}  model.ErrorResponse
// @Router       /tracks/{trackID}/configs/{configID} [put]
func (h *TrackHandler) updateTrackConfig(c *gin.Context) {
	trackID := c.Param("trackID")
	configID := c.Param("configID")

	var input model.UpdateTrackConfigInput
	if err := c.ShouldBindJSON(&input); err != nil {
		h.log.Warn("invalid track config update payload", zap.Error(err))
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid payload"})
		return
	}

	config, err := h.service.UpdateTrackConfig(c.Request.Context(), trackID, configID, input)
	if err != nil {
		switch err {
		case model.ErrBadRequest:
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request"})
		case model.ErrNotFound:
			c.JSON(http.StatusNotFound, gin.H{"error": "config not found"})
		default:
			h.log.Error("failed to update track config", zap.Error(err))
			c.JSON(http.StatusInternalServerError, gin.H{"error": "internal error"})
		}
		return
	}

	c.JSON(http.StatusOK, config)
}

// DeleteTrackConfig godoc
// @Summary      Delete a track configuration
// @Description  Removes a configuration from a track
// @Tags         TrackConfigs
// @Security     FirebaseAuth
// @Param        trackID   path     string  true  "Track ID"
// @Param        configID  path     string  true  "Configuration ID"
// @Success      204       {string} string  ""
// @Failure      400       {object} model.ErrorResponse
// @Failure      404       {object} model.ErrorResponse
// @Failure      500       {object} model.ErrorResponse
// @Router       /tracks/{trackID}/configs/{configID} [delete]
func (h *TrackHandler) deleteTrackConfig(c *gin.Context) {
	trackID := c.Param("trackID")
	configID := c.Param("configID")

	if err := h.service.DeleteTrackConfig(c.Request.Context(), trackID, configID); err != nil {
		switch err {
		case model.ErrBadRequest:
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request"})
		case model.ErrNotFound:
			c.JSON(http.StatusNotFound, gin.H{"error": "config not found"})
		default:
			h.log.Error("failed to delete track config", zap.Error(err))
			c.JSON(http.StatusInternalServerError, gin.H{"error": "internal error"})
		}
		return
	}

	c.Status(http.StatusNoContent)
}
