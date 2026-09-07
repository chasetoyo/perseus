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

// ProgressHandler serves the driver's personal bests and their progression at
// a track configuration.
type ProgressHandler struct {
	service service.ProgressService
	log     *zap.Logger
}

// NewProgressHandler constructs a ProgressHandler.
func NewProgressHandler(svc service.ProgressService, log *zap.Logger) *ProgressHandler {
	if log == nil {
		log = zap.NewNop()
	}
	return &ProgressHandler{service: svc, log: log}
}

// RegisterRoutes wires progression routes into the router group.
// All routes require auth and are scoped to the authenticated driver.
func (h *ProgressHandler) RegisterRoutes(router *gin.RouterGroup, middlewares ...gin.HandlerFunc) {
	chain := func(handler gin.HandlerFunc) []gin.HandlerFunc {
		return append(append([]gin.HandlerFunc{}, middlewares...), handler)
	}
	router.GET("/me/bests", chain(h.listBests)...)
	router.GET("/me/progress", chain(h.getProgress)...)
}

// ListBests godoc
// @Summary      Personal bests
// @Description  The driver's quickest clean lap at every track configuration and
// @Description  vehicle they have recorded one for, newest first, with track,
// @Description  configuration and vehicle names joined in.
// @Description
// @Description  Clean laps only: a best set on a lap shortened by traffic or a
// @Description  timing glitch becomes a benchmark the driver can never legitimately
// @Description  beat, and one every future session at that configuration is scored
// @Description  against through the Pace reference.
// @Tags         Progress
// @Produce      json
// @Security     OAuth2Password
// @Success      200  {object}  model.PersonalBestListResponse
// @Failure      401  {object}  model.ErrorResponse
// @Failure      500  {object}  model.ErrorResponse
// @Router       /api/v1/me/bests [get]
func (h *ProgressHandler) listBests(c *gin.Context) {
	userID, ok := h.authenticatedUserUUID(c)
	if !ok {
		return
	}

	bests, err := h.service.ListBests(c.Request.Context(), userID)
	if err != nil {
		h.respondProgressError(c, err, "list personal bests")
		return
	}
	c.JSON(http.StatusOK, bests)
}

// GetProgress godoc
// @Summary      Progression at a track configuration
// @Description  One point per session at a configuration: that session's quickest
// @Description  clean lap, oldest first. This is the "1.2s faster at Laguna than in
// @Description  May" view.
// @Description
// @Description  Sessions with no clean lap are absent rather than zero — a session
// @Description  spent entirely in traffic is not evidence about pace, and plotting it
// @Description  would show a regression the driver did not have.
// @Description
// @Description  Omit vehicle_id to include every vehicle. Pass it to restrict the
// @Description  history to one car, which is the only comparison that is strictly
// @Description  like-for-like; pass it empty to select sessions recorded without a
// @Description  vehicle at all.
// @Description
// @Description  improvement_ms compares the first session to the last — positive
// @Description  means faster now — and is null for a single session, where there is
// @Description  no progression to report.
// @Tags         Progress
// @Produce      json
// @Security     OAuth2Password
// @Param        track_config_id  query     string  true   "Track configuration ID"
// @Param        vehicle_id       query     string  false  "Vehicle ID; empty selects sessions with no vehicle"
// @Success      200              {object}  model.ProgressResponse
// @Failure      400              {object}  model.ErrorResponse
// @Failure      401              {object}  model.ErrorResponse
// @Failure      500              {object}  model.ErrorResponse
// @Router       /api/v1/me/progress [get]
func (h *ProgressHandler) getProgress(c *gin.Context) {
	userID, ok := h.authenticatedUserUUID(c)
	if !ok {
		return
	}

	trackConfigID, err := uuid.Parse(c.Query("track_config_id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid track_config_id"})
		return
	}

	// Three cases, and the query string has to distinguish all of them: absent
	// means every vehicle, present-and-empty means sessions recorded without
	// one, and present-with-a-value means that car. A plain *uuid.UUID cannot
	// tell the first two apart, which is the same distinction OptionalUUID
	// exists for on the session payload.
	raw, present := c.GetQuery("vehicle_id")
	var vehicleID *uuid.UUID
	if present && raw != "" {
		parsed, err := uuid.Parse(raw)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid vehicle_id"})
			return
		}
		vehicleID = &parsed
	}

	progress, err := h.service.GetProgress(c.Request.Context(), userID, trackConfigID, vehicleID, present)
	if err != nil {
		h.respondProgressError(c, err, "get progress")
		return
	}
	c.JSON(http.StatusOK, progress)
}

// authenticatedUserUUID reads the internal user UUID from the Gin context key
// "user_uuid". This key must be set by UserUUIDMiddleware.
func (h *ProgressHandler) authenticatedUserUUID(c *gin.Context) (uuid.UUID, bool) {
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

func (h *ProgressHandler) respondProgressError(c *gin.Context, err error, logMsg string) {
	switch {
	case errors.Is(err, model.ErrBadRequest):
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request"})
	case errors.Is(err, model.ErrNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": "not found"})
	default:
		h.log.Error(logMsg, zap.Error(err))
		c.JSON(http.StatusInternalServerError, gin.H{"error": "internal error"})
	}
}
