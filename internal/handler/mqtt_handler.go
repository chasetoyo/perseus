package handler

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"

	"perseus/internal/middleware"
	"perseus/internal/model"
	"perseus/internal/service"
)

// MQTTHandler manages MQTT credential endpoints.
type MQTTHandler struct {
	service service.MQTTService
	log     *zap.Logger
}

// NewMQTTHandler constructs a new MQTTHandler.
func NewMQTTHandler(service service.MQTTService, log *zap.Logger) *MQTTHandler {
	return &MQTTHandler{service: service, log: log}
}

// RegisterRoutes wires MQTT routes into the router group.
func (h *MQTTHandler) RegisterRoutes(router *gin.RouterGroup, authMiddleware gin.HandlerFunc) {
	router.GET("/mqtt/credentials", authMiddleware, h.getCredentials)
}

// GetCredentials godoc
// @Summary      Generate MQTT credentials
// @Description  Creates an MQTT-specific Firebase user and returns credentials
// @Tags         MQTT
// @Produce      json
// @Security     OAuth2Password
// @Success      200  {object}  model.CustomTokenExchangeResponse
// @Failure      400  {object}  model.ErrorResponse
// @Failure      401  {object}  model.ErrorResponse
// @Failure      500  {object}  model.ErrorResponse
// @Router       /api/v1/mqtt/credentials [get]
func (h *MQTTHandler) getCredentials(c *gin.Context) {
	uid, ok := middleware.FirebaseUIDFromContext(c.Request.Context())
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
		return
	}

	credentials, err := h.service.GenerateCredentials(c.Request.Context(), uid)
	if err != nil {
		switch {
		case errors.Is(err, model.ErrBadRequest):
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request"})
		default:
			h.log.Error("failed to generate mqtt credentials", zap.Error(err))
			c.JSON(http.StatusInternalServerError, gin.H{"error": "internal error"})
		}
		return
	}

	c.JSON(http.StatusOK, credentials)
}
