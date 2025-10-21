package handler

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"

	"track-manager-service/pkg/model"
	"track-manager-service/pkg/service"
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
	router.GET("/tracks/:id", h.getTrack)
	router.GET("/tracks", h.listTracks)
	router.POST("/tracks", authMiddleware, h.createTrack)
	router.PUT("/tracks/:id", authMiddleware, h.updateTrack)
	router.DELETE("/tracks/:id", authMiddleware, h.deleteTrack)
	router.POST("/tracks/:trackID/configs", authMiddleware, h.createTrackConfig)
	router.PUT("/tracks/:trackID/configs/:configID", authMiddleware, h.updateTrackConfig)
	router.DELETE("/tracks/:trackID/configs/:configID", authMiddleware, h.deleteTrackConfig)
}

func (h *TrackHandler) getTrack(c *gin.Context) {
	trackID := c.Param("id")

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

	c.JSON(http.StatusOK, gin.H{
		"tracks": tracks,
		"limit":  filters.Limit,
		"offset": filters.Offset,
	})
}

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

func (h *TrackHandler) updateTrack(c *gin.Context) {
	trackID := c.Param("id")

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

func (h *TrackHandler) deleteTrack(c *gin.Context) {
	trackID := c.Param("id")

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
