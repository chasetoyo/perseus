package handler

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"

	"perseus/internal/service"
)

// DriverStatsHandler serves the signed-in driver's all-time totals.
type DriverStatsHandler struct {
	service service.DriverStatsService
	log     *zap.Logger
}

// NewDriverStatsHandler constructs a DriverStatsHandler.
func NewDriverStatsHandler(svc service.DriverStatsService, log *zap.Logger) *DriverStatsHandler {
	return &DriverStatsHandler{service: svc, log: log}
}

// RegisterRoutes wires the stats route. The middlewares must authenticate the
// caller and resolve their internal UUID.
func (h *DriverStatsHandler) RegisterRoutes(router *gin.RouterGroup, middlewares ...gin.HandlerFunc) {
	router.GET("/me/stats", append(append([]gin.HandlerFunc{}, middlewares...), h.getStats)...)
}

// GetStats godoc
// @Summary      All-time driver stats
// @Description  The driver's totals over every session that has been processed:
// @Description  distance, time spent moving, laps, tracks, layouts, and the highest
// @Description  and average overall score.
// @Description
// @Description  The totals are saved and brought up to date after a session is
// @Description  processed, re-scored or deleted. updating is true while that is
// @Description  still to come, so ask again shortly.
// @Description
// @Description  lap_count is laps finished at the line, clean or not, except the
// @Description  out-lap and invalid laps. The scores are absent when no session has
// @Description  one; free drives are never scored.
// @Description
// @Description  tracks splits the distance, time, laps and sessions by track, furthest
// @Description  driven first. The entry with no track_id is sessions with no track, such
// @Description  as free drives.
// @Tags         Profiles
// @Produce      json
// @Security     OAuth2Password
// @Success      200  {object}  model.DriverStats
// @Failure      401  {object}  model.ErrorResponse
// @Failure      500  {object}  model.ErrorResponse
// @Router       /api/v1/me/stats [get]
func (h *DriverStatsHandler) getStats(c *gin.Context) {
	userID, ok := userUUIDFromContext(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
		return
	}
	stats, err := h.service.GetStats(c.Request.Context(), userID)
	if err != nil {
		h.log.Error("get driver stats", zap.Error(err))
		c.JSON(http.StatusInternalServerError, gin.H{"error": "internal error"})
		return
	}
	c.JSON(http.StatusOK, stats)
}
