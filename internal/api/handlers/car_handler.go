package handlers

import (
	"perseus/internal/api/dto"
	"perseus/internal/models"
	"perseus/internal/service"
	"perseus/pkg/logger"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

type CarHandler struct {
	*BaseHandler
	service *service.ServiceContainer
}

func NewCarHandler(services *service.ServiceContainer, logger *logger.Logger) *CarHandler {
	return &CarHandler{
		BaseHandler: NewBaseHandler(services, logger),
		service:     services,
	}
}

// CreateCar handles creating a new car
// @Summary Create a new car
// @Description Create a new car for the current user
// @Tags cars
// @Security BearerAuth
// @Accept json
// @Produce json
// @Param input body dto.CreateCarRequest true "Car data"
// @Success 201 {object} dto.Response{data=dto.CarResponse}
// @Failure 400 {object} dto.Response
// @Failure 401 {object} dto.Response
// @Failure 500 {object} dto.Response
// @Router /api/v1/cars [post]
func (h *CarHandler) CreateCar(c *gin.Context) {
	userID, exists := h.GetUserIDFromContext(c)
	if !exists {
		h.HandleError(c, service.ErrUnauthorized)
		return
	}

	var req dto.CreateCarRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		h.HandleError(c, service.ErrInvalidInput)
		return
	}

	// Validate request
	if err := req.Validate(); err != nil {
		h.HandleError(c, service.ErrInvalidInput)
		return
	}

	// Create car model
	car := &models.Car{
		UserID:       uuid.MustParse(userID),
		Make:         req.Make,
		Model:        req.Model,
		Year:         req.Year,
		Color:        req.Color,
		LicensePlate: req.LicensePlate,
		VIN:          req.VIN,
		IsDefault:    req.IsDefault,
	}

	// Create car
	if err := h.service.CreateCar(c.Request.Context(), car); err != nil {
		h.HandleError(c, err)
		return
	}

	dto.SendCreated(c, dto.ToCarResponse(car))
}

// GetCar gets a car by ID
// @Summary Get a car
// @Description Get a car by ID
// @Tags cars
// @Security BearerAuth
// @Produce json
// @Param id path string true "Car ID"
// @Success 200 {object} dto.Response{data=dto.CarResponse}
// @Failure 400 {object} dto.Response
// @Failure 401 {object} dto.Response
// @Failure 403 {object} dto.Response
// @Failure 404 {object} dto.Response
// @Failure 500 {object} dto.Response
// @Router /api/v1/cars/{id} [get]
func (h *CarHandler) GetCar(c *gin.Context) {
	userID, exists := h.GetUserIDFromContext(c)
	if !exists {
		h.HandleError(c, service.ErrUnauthorized)
		return
	}

	id := c.Param("id")
	if id == "" {
		h.HandleError(c, service.ErrInvalidInput)
		return
	}

	// Get car
	car, err := h.service.GetCarByID(c.Request.Context(), id)
	if err != nil {
		h.HandleError(c, err)
		return
	}

	// Check ownership
	if car.UserID.String() != userID {
		h.HandleError(c, service.ErrForbidden)
		return
	}

	dto.SendSuccess(c, dto.ToCarResponse(car))
}

// ListCars lists all cars for the current user
// @Summary List cars
// @Description List all cars for the current user
// @Tags cars
// @Security BearerAuth
// @Produce json
// @Success 200 {object} dto.Response{data=[]dto.CarResponse}
// @Failure 401 {object} dto.Response
// @Failure 500 {object} dto.Response
// @Router /api/v1/cars [get]
func (h *CarHandler) ListCars(c *gin.Context) {
	userID, exists := h.GetUserIDFromContext(c)
	if !exists {
		h.HandleError(c, service.ErrUnauthorized)
		return
	}

	// Get cars for user
	cars, err := h.service.GetCarsByUserID(c.Request.Context(), userID)
	if err != nil {
		h.HandleError(c, err)
		return
	}

	// Convert to response DTOs
	responses := make([]*dto.CarResponse, len(cars))
	for i, car := range cars {
		responses[i] = dto.ToCarResponse(car)
	}

	dto.SendSuccess(c, responses)
}

// UpdateCar updates a car
// @Summary Update a car
// @Description Update a car by ID
// @Tags cars
// @Security BearerAuth
// @Accept json
// @Produce json
// @Param id path string true "Car ID"
// @Param input body dto.UpdateCarRequest true "Car update data"
// @Success 200 {object} dto.Response{data=dto.CarResponse}
// @Failure 400 {object} dto.Response
// @Failure 401 {object} dto.Response
// @Failure 403 {object} dto.Response
// @Failure 404 {object} dto.Response
// @Failure 500 {object} dto.Response
// @Router /api/v1/cars/{id} [put]
func (h *CarHandler) UpdateCar(c *gin.Context) {
	userID, exists := h.GetUserIDFromContext(c)
	if !exists {
		h.HandleError(c, service.ErrUnauthorized)
		return
	}

	id := c.Param("id")
	if id == "" {
		h.HandleError(c, service.ErrInvalidInput)
		return
	}

	// Get existing car
	car, err := h.service.GetCarByID(c.Request.Context(), id)
	if err != nil {
		h.HandleError(c, err)
		return
	}

	// Check ownership
	if car.UserID.String() != userID {
		h.HandleError(c, service.ErrForbidden)
		return
	}

	var req dto.UpdateCarRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		h.HandleError(c, service.ErrInvalidInput)
		return
	}

	// Apply updates to the existing car
	updates := req.ToCarModel()
	
	// Create a copy of the existing car with updated fields
	updatedCar := *car
	
	// Apply updates from the request
	if make, ok := updates["make"].(string); ok && make != "" {
		updatedCar.Make = make
	}
	if model, ok := updates["model"].(string); ok && model != "" {
		updatedCar.Model = model
	}
	if year, ok := updates["year"].(int); ok && year > 0 {
		updatedCar.Year = year
	}
	if color, ok := updates["color"].(string); ok {
		updatedCar.Color = color
	}
	if licensePlate, ok := updates["license_plate"].(string); ok {
		updatedCar.LicensePlate = licensePlate
	}
	if vin, ok := updates["vin"].(string); ok {
		updatedCar.VIN = vin
	}
	if isDefault, ok := updates["is_default"].(bool); ok {
		updatedCar.IsDefault = isDefault
	}
	
	// Update the car in the database
	if err := h.service.UpdateCar(c.Request.Context(), &updatedCar); err != nil {
		h.HandleError(c, err)
		return
	}
	
	// Get the fully updated car from the database
	updatedCarFromDB, err := h.service.GetCarByID(c.Request.Context(), id)
	if err != nil {
		h.HandleError(c, err)
		return
	}

	dto.SendSuccess(c, dto.ToCarResponse(updatedCarFromDB))
}

// DeleteCar deletes a car
// @Summary Delete a car
// @Description Delete a car by ID
// @Tags cars
// @Security BearerAuth
// @Param id path string true "Car ID"
// @Success 204
// @Failure 400 {object} dto.Response
// @Failure 401 {object} dto.Response
// @Failure 403 {object} dto.Response
// @Failure 404 {object} dto.Response
// @Failure 500 {object} dto.Response
// @Router /api/v1/cars/{id} [delete]
func (h *CarHandler) DeleteCar(c *gin.Context) {
	userID, exists := h.GetUserIDFromContext(c)
	if !exists {
		h.HandleError(c, service.ErrUnauthorized)
		return
	}

	id := c.Param("id")
	if id == "" {
		h.HandleError(c, service.ErrInvalidInput)
		return
	}

	// Get existing car
	car, err := h.service.GetCarByID(c.Request.Context(), id)
	if err != nil {
		h.HandleError(c, err)
		return
	}

	// Check ownership
	if car.UserID.String() != userID {
		h.HandleError(c, service.ErrForbidden)
		return
	}

	// Delete car
	if err := h.service.DeleteCar(c.Request.Context(), id); err != nil {
		h.HandleError(c, err)
		return
	}

	dto.SendNoContent(c)
}
