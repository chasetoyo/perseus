package handler

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"go.uber.org/zap"

	"perseus/internal/model"
	"perseus/internal/service"
)

// DeviceHandler exposes HTTP handlers for paired-device endpoints.
type DeviceHandler struct {
	service service.DeviceService
	log     *zap.Logger
}

// NewDeviceHandler constructs a new DeviceHandler instance.
func NewDeviceHandler(service service.DeviceService, log *zap.Logger) *DeviceHandler {
	return &DeviceHandler{service: service, log: log}
}

// RegisterRoutes wires device routes into the router group. All routes
// require auth and the resolved internal user UUID. The client only ever
// calls Create, List and Delete; Get and Update exist for API completeness.
func (h *DeviceHandler) RegisterRoutes(router *gin.RouterGroup, middlewares ...gin.HandlerFunc) {
	chain := func(handler gin.HandlerFunc) []gin.HandlerFunc {
		return append(append([]gin.HandlerFunc{}, middlewares...), handler)
	}
	router.POST("/devices", chain(h.createDevice)...)
	router.GET("/devices", chain(h.listDevices)...)
	router.GET("/devices/:deviceID", chain(h.getDevice)...)
	router.PUT("/devices/:deviceID", chain(h.updateDevice)...)
	router.DELETE("/devices/:deviceID", chain(h.deleteDevice)...)
}

// deviceAndUser parses the :deviceID path param and resolves the caller's
// internal user UUID, writing the appropriate error response itself on
// failure. Mirrors TelemetryHandler.sessionAndUser.
func (h *DeviceHandler) deviceAndUser(c *gin.Context) (uuid.UUID, uuid.UUID, bool) {
	deviceIDStr := c.Param("deviceID")
	if !isValidUUID(deviceIDStr) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid device id"})
		return uuid.Nil, uuid.Nil, false
	}
	userID, ok := userUUIDFromContext(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
		return uuid.Nil, uuid.Nil, false
	}
	return uuid.MustParse(deviceIDStr), userID, true
}

// CreateDevice godoc
// @Summary      Pair a new device
// @Description  Pairs a supported device (1 = RaceBox Mini, 2 = VEEPEAK, 3 = Dragy) with the authenticated user's account. One device of each type per account, and only one GPS device (RaceBox or Dragy).
// @Tags         Devices
// @Accept       json
// @Produce      json
// @Security     OAuth2Password
// @Param        device  body      model.CreateDeviceInput  true  "Device payload"
// @Success      201     {object}  model.Device
// @Failure      400     {object}  model.ErrorResponse
// @Failure      401     {object}  model.ErrorResponse
// @Failure      409     {object}  model.ErrorResponse  "\"device already paired\" when the hardware belongs to some account, \"device type already paired\" when it is this one's own"
// @Failure      500     {object}  model.ErrorResponse
// @Router       /api/v1/devices [post]
func (h *DeviceHandler) createDevice(c *gin.Context) {
	userID, ok := userUUIDFromContext(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
		return
	}

	var input model.CreateDeviceInput
	if err := c.ShouldBindJSON(&input); err != nil {
		h.log.Warn("invalid device payload", zap.Error(err))
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid payload"})
		return
	}

	device, err := h.service.CreateDevice(c.Request.Context(), userID, input)
	if err != nil {
		h.respondDeviceError(c, err, "failed to create device")
		return
	}

	c.JSON(http.StatusCreated, device)
}

// GetDevice godoc
// @Summary      Get a paired device
// @Tags         Devices
// @Produce      json
// @Security     OAuth2Password
// @Param        deviceID  path      string  true  "Device ID"
// @Success      200       {object}  model.Device
// @Failure      400       {object}  model.ErrorResponse
// @Failure      401       {object}  model.ErrorResponse
// @Failure      404       {object}  model.ErrorResponse
// @Failure      500       {object}  model.ErrorResponse
// @Router       /api/v1/devices/{deviceID} [get]
func (h *DeviceHandler) getDevice(c *gin.Context) {
	deviceID, userID, ok := h.deviceAndUser(c)
	if !ok {
		return
	}

	device, err := h.service.GetDevice(c.Request.Context(), userID, deviceID)
	if err != nil {
		h.respondDeviceError(c, err, "failed to get device")
		return
	}

	c.JSON(http.StatusOK, device)
}

// ListDevices godoc
// @Summary      List paired devices
// @Description  Returns every device the authenticated user has paired
// @Tags         Devices
// @Produce      json
// @Security     OAuth2Password
// @Success      200  {array}   model.Device
// @Failure      401  {object}  model.ErrorResponse
// @Failure      500  {object}  model.ErrorResponse
// @Router       /api/v1/devices [get]
func (h *DeviceHandler) listDevices(c *gin.Context) {
	userID, ok := userUUIDFromContext(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
		return
	}

	devices, err := h.service.ListDevices(c.Request.Context(), userID)
	if err != nil {
		h.respondDeviceError(c, err, "failed to list devices")
		return
	}

	c.JSON(http.StatusOK, devices)
}

// UpdateDevice godoc
// @Summary      Update a paired device
// @Description  Partial update. Not called by the app itself — present for API completeness.
// @Tags         Devices
// @Accept       json
// @Produce      json
// @Security     OAuth2Password
// @Param        deviceID  path      string                    true  "Device ID"
// @Param        device    body      model.UpdateDeviceInput  true  "Partial device update"
// @Success      200       {object}  model.Device
// @Failure      400       {object}  model.ErrorResponse
// @Failure      401       {object}  model.ErrorResponse
// @Failure      404       {object}  model.ErrorResponse
// @Failure      409       {object}  model.ErrorResponse
// @Failure      500       {object}  model.ErrorResponse
// @Router       /api/v1/devices/{deviceID} [put]
func (h *DeviceHandler) updateDevice(c *gin.Context) {
	deviceID, userID, ok := h.deviceAndUser(c)
	if !ok {
		return
	}

	var input model.UpdateDeviceInput
	if err := c.ShouldBindJSON(&input); err != nil {
		h.log.Warn("invalid device update payload", zap.Error(err))
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid payload"})
		return
	}

	device, err := h.service.UpdateDevice(c.Request.Context(), userID, deviceID, input)
	if err != nil {
		h.respondDeviceError(c, err, "failed to update device")
		return
	}

	c.JSON(http.StatusOK, device)
}

// DeleteDevice godoc
// @Summary      Unpair a device
// @Tags         Devices
// @Security     OAuth2Password
// @Param        deviceID  path  string  true  "Device ID"
// @Success      204       "No Content"
// @Failure      400       {object}  model.ErrorResponse
// @Failure      401       {object}  model.ErrorResponse
// @Failure      404       {object}  model.ErrorResponse
// @Failure      500       {object}  model.ErrorResponse
// @Router       /api/v1/devices/{deviceID} [delete]
func (h *DeviceHandler) deleteDevice(c *gin.Context) {
	deviceID, userID, ok := h.deviceAndUser(c)
	if !ok {
		return
	}

	if err := h.service.DeleteDevice(c.Request.Context(), userID, deviceID); err != nil {
		h.respondDeviceError(c, err, "failed to delete device")
		return
	}

	c.Status(http.StatusNoContent)
}

func (h *DeviceHandler) respondDeviceError(c *gin.Context, err error, logMsg string) {
	switch {
	case errors.Is(err, model.ErrBadRequest):
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request"})
	case errors.Is(err, model.ErrNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": "device not found"})
	// Ordered before ErrConflict, and a separate case rather than a wrapped
	// one: the client shows different copy for "unpair the one you have" than
	// for "that hardware belongs to someone else".
	case errors.Is(err, model.ErrDeviceTypeConflict):
		c.JSON(http.StatusConflict, gin.H{"error": "device type already paired"})
	case errors.Is(err, model.ErrConflict):
		c.JSON(http.StatusConflict, gin.H{"error": "device already paired"})
	default:
		h.log.Error(logMsg, zap.Error(err))
		c.JSON(http.StatusInternalServerError, gin.H{"error": "internal error"})
	}
}
