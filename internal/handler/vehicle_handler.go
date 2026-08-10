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

// VehicleHandler exposes HTTP handlers for a driver's cars.
type VehicleHandler struct {
	service service.VehicleService
	log     *zap.Logger
}

// NewVehicleHandler constructs a new VehicleHandler instance.
func NewVehicleHandler(service service.VehicleService, log *zap.Logger) *VehicleHandler {
	return &VehicleHandler{service: service, log: log}
}

// RegisterRoutes wires vehicle routes into the router group. All routes
// require auth and the resolved internal user UUID, since every vehicle
// belongs to exactly one driver.
func (h *VehicleHandler) RegisterRoutes(router *gin.RouterGroup, middlewares ...gin.HandlerFunc) {
	chain := func(handler gin.HandlerFunc) []gin.HandlerFunc {
		return append(append([]gin.HandlerFunc{}, middlewares...), handler)
	}
	router.POST("/vehicles", chain(h.createVehicle)...)
	router.GET("/vehicles", chain(h.listVehicles)...)
	router.GET("/vehicles/:vehicleID", chain(h.getVehicle)...)
	router.PUT("/vehicles/:vehicleID", chain(h.updateVehicle)...)
	router.DELETE("/vehicles/:vehicleID", chain(h.deleteVehicle)...)
}

// vehicleAndUser parses the :vehicleID path param and resolves the caller's
// internal user UUID, writing the error response itself on failure.
func (h *VehicleHandler) vehicleAndUser(c *gin.Context) (uuid.UUID, uuid.UUID, bool) {
	vehicleIDStr := c.Param("vehicleID")
	if !isValidUUID(vehicleIDStr) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid vehicle id"})
		return uuid.Nil, uuid.Nil, false
	}
	userID, ok := userUUIDFromContext(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
		return uuid.Nil, uuid.Nil, false
	}
	return uuid.MustParse(vehicleIDStr), userID, true
}

// CreateVehicle godoc
// @Summary      Add a vehicle
// @Description  Adds a car to the authenticated driver's garage. Only name is required.
// @Description
// @Description  Names are unique per driver, not globally: two drivers may both have a
// @Description  "Miata", one driver may not have two.
// @Description
// @Description  is_default: omit it and the first vehicle in an empty garage becomes the
// @Description  default while later ones do not. Send true to promote this vehicle,
// @Description  demoting whichever held it. Exactly one vehicle is the default while the
// @Description  driver has any.
// @Tags         Vehicles
// @Accept       json
// @Produce      json
// @Security     OAuth2Password
// @Param        vehicle  body      model.CreateVehicleInput  true  "Vehicle payload"
// @Success      201      {object}  model.Vehicle
// @Failure      400      {object}  model.ErrorResponse
// @Failure      401      {object}  model.ErrorResponse
// @Failure      409      {object}  model.ErrorResponse  "a vehicle with that name already exists"
// @Failure      500      {object}  model.ErrorResponse
// @Router       /api/v1/vehicles [post]
func (h *VehicleHandler) createVehicle(c *gin.Context) {
	userID, ok := userUUIDFromContext(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
		return
	}

	var input model.CreateVehicleInput
	if err := c.ShouldBindJSON(&input); err != nil {
		h.log.Warn("invalid vehicle payload", zap.Error(err))
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid payload"})
		return
	}

	vehicle, err := h.service.CreateVehicle(c.Request.Context(), userID, input)
	if err != nil {
		h.respondVehicleError(c, err, "failed to create vehicle")
		return
	}

	c.JSON(http.StatusCreated, vehicle)
}

// GetVehicle godoc
// @Summary      Get a vehicle
// @Tags         Vehicles
// @Produce      json
// @Security     OAuth2Password
// @Param        vehicleID  path      string  true  "Vehicle ID"
// @Success      200        {object}  model.Vehicle
// @Failure      400        {object}  model.ErrorResponse
// @Failure      401        {object}  model.ErrorResponse
// @Failure      404        {object}  model.ErrorResponse
// @Failure      500        {object}  model.ErrorResponse
// @Router       /api/v1/vehicles/{vehicleID} [get]
func (h *VehicleHandler) getVehicle(c *gin.Context) {
	vehicleID, userID, ok := h.vehicleAndUser(c)
	if !ok {
		return
	}

	vehicle, err := h.service.GetVehicle(c.Request.Context(), userID, vehicleID)
	if err != nil {
		h.respondVehicleError(c, err, "failed to get vehicle")
		return
	}

	c.JSON(http.StatusOK, vehicle)
}

// ListVehicles godoc
// @Summary      List vehicles
// @Description  Returns every vehicle in the authenticated driver's garage, default first.
// @Tags         Vehicles
// @Produce      json
// @Security     OAuth2Password
// @Success      200  {array}   model.Vehicle
// @Failure      401  {object}  model.ErrorResponse
// @Failure      500  {object}  model.ErrorResponse
// @Router       /api/v1/vehicles [get]
func (h *VehicleHandler) listVehicles(c *gin.Context) {
	userID, ok := userUUIDFromContext(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
		return
	}

	vehicles, err := h.service.ListVehicles(c.Request.Context(), userID)
	if err != nil {
		h.respondVehicleError(c, err, "failed to list vehicles")
		return
	}

	c.JSON(http.StatusOK, vehicles)
}

// UpdateVehicle godoc
// @Summary      Update a vehicle
// @Description  Partial update; only the fields present are changed.
// @Description
// @Description  is_default accepts true, which promotes this vehicle and demotes whichever
// @Description  held it. false is rejected: a garage with vehicles always has exactly one
// @Description  default, so a vehicle is demoted by promoting another, not on its own.
// @Tags         Vehicles
// @Accept       json
// @Produce      json
// @Security     OAuth2Password
// @Param        vehicleID  path      string                    true  "Vehicle ID"
// @Param        vehicle    body      model.UpdateVehicleInput  true  "Partial vehicle update"
// @Success      200        {object}  model.Vehicle
// @Failure      400        {object}  model.ErrorResponse
// @Failure      401        {object}  model.ErrorResponse
// @Failure      404        {object}  model.ErrorResponse
// @Failure      409        {object}  model.ErrorResponse
// @Failure      500        {object}  model.ErrorResponse
// @Router       /api/v1/vehicles/{vehicleID} [put]
func (h *VehicleHandler) updateVehicle(c *gin.Context) {
	vehicleID, userID, ok := h.vehicleAndUser(c)
	if !ok {
		return
	}

	var input model.UpdateVehicleInput
	if err := c.ShouldBindJSON(&input); err != nil {
		h.log.Warn("invalid vehicle update payload", zap.Error(err))
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid payload"})
		return
	}

	vehicle, err := h.service.UpdateVehicle(c.Request.Context(), userID, vehicleID, input)
	if err != nil {
		h.respondVehicleError(c, err, "failed to update vehicle")
		return
	}

	c.JSON(http.StatusOK, vehicle)
}

// DeleteVehicle godoc
// @Summary      Delete a vehicle
// @Description  Removes a car from the driver's garage. Sessions already recorded keep the
// @Description  association, so past lap history still shows the car it was run in, and the
// @Description  name becomes available again immediately. If this vehicle was the default,
// @Description  the driver's oldest remaining vehicle takes it.
// @Tags         Vehicles
// @Security     OAuth2Password
// @Param        vehicleID  path  string  true  "Vehicle ID"
// @Success      204        "No Content"
// @Failure      400        {object}  model.ErrorResponse
// @Failure      401        {object}  model.ErrorResponse
// @Failure      404        {object}  model.ErrorResponse
// @Failure      500        {object}  model.ErrorResponse
// @Router       /api/v1/vehicles/{vehicleID} [delete]
func (h *VehicleHandler) deleteVehicle(c *gin.Context) {
	vehicleID, userID, ok := h.vehicleAndUser(c)
	if !ok {
		return
	}

	if err := h.service.DeleteVehicle(c.Request.Context(), userID, vehicleID); err != nil {
		h.respondVehicleError(c, err, "failed to delete vehicle")
		return
	}

	c.Status(http.StatusNoContent)
}

func (h *VehicleHandler) respondVehicleError(c *gin.Context, err error, logMsg string) {
	switch {
	case errors.Is(err, model.ErrBadRequest):
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request"})
	case errors.Is(err, model.ErrNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": "vehicle not found"})
	case errors.Is(err, model.ErrConflict):
		c.JSON(http.StatusConflict, gin.H{"error": "vehicle name already used"})
	default:
		h.log.Error(logMsg, zap.Error(err))
		c.JSON(http.StatusInternalServerError, gin.H{"error": "internal error"})
	}
}
