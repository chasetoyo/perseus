package handlers

import (
	"errors"
	"strconv"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"perseus/internal/api/dto"
	"perseus/internal/models"
	"perseus/internal/service"
	"perseus/pkg/logger"
)

var (
	ErrInvalidInput = errors.New("invalid input")
)

type UserHandler struct {
	*BaseHandler
	userService *service.UserService
}

func NewUserHandler(services *service.ServiceContainer, logger *logger.Logger) *UserHandler {
	return &UserHandler{
		BaseHandler: &BaseHandler{
			service: services,
			logger:  logger,
		},
		userService: services.UserService,
	}
}

// GetProfile handles getting the current user's profile
// @Summary Get current user profile
// @Description Get the profile of the currently authenticated user
// @Tags users
// @Security BearerAuth
// @Produce json
// @Success 200 {object} dto.Response{data=models.Profile}
// @Failure 401 {object} dto.Response
// @Failure 500 {object} dto.Response
// @Router /api/v1/users/me [get]
func (h *UserHandler) GetProfile(c *gin.Context) {
	userID, exists := c.Get("userID")
	if !exists {
		h.HandleError(c, service.ErrUnauthorized)
		return
	}

	profile, err := h.service.GetProfileByUserID(c.Request.Context(), userID.(string))
	if err != nil {
		h.HandleError(c, err)
		return
	}

	dto.SendSuccess(c, profile)
}

// UpdateProfile handles updating the current user's profile
// @Summary Update current user profile
// @Description Update the profile of the currently authenticated user
// @Tags users
// @Security BearerAuth
// @Accept json
// @Produce json
// @Param input body models.Profile true "Profile data to update"
// @Success 200 {object} dto.Response{data=models.Profile}
// @Failure 400 {object} dto.Response
// @Failure 401 {object} dto.Response
// @Failure 500 {object} dto.Response
// @Router /api/v1/users/me [put]
func (h *UserHandler) UpdateProfile(c *gin.Context) {
	userID, exists := c.Get("userID")
	if !exists {
		h.HandleError(c, service.ErrUnauthorized)
		return
	}

	var profile models.Profile
	if err := c.ShouldBindJSON(&profile); err != nil {
		h.HandleError(c, service.ErrInvalidInput)
		return
	}

	profile.UserID = userID.(uuid.UUID)

	if err := h.service.CreateOrUpdateProfile(c.Request.Context(), &profile); err != nil {
		h.HandleError(c, err)
		return
	}

	dto.SendSuccess(c, profile)
}

// ListUsers handles listing all users (admin only)
func (h *UserHandler) ListUsers(c *gin.Context) {
	roles, exists := c.Get("roles")
	if !exists || !containsRole(roles.([]string), "admin") {
		h.HandleError(c, service.ErrForbidden)
		return
	}

	page := 1
	limit := 10
	if p, err := strconv.Atoi(c.DefaultQuery("page", "1")); err == nil && p > 0 {
		page = p
	}
	if l, err := strconv.Atoi(c.DefaultQuery("limit", "10")); err == nil && l > 0 && l <= 100 {
		limit = l
	}

	users, err := h.userService.ListUsers(c.Request.Context(), page, limit)
	if err != nil {
		h.HandleError(c, err)
		return
	}

	dto.SendSuccess(c, users)
}

// CreateUser creates a new user (admin only)
// @Summary Create a new user (admin only)
// @Tags admin
// @Security BearerAuth
// @Accept json
// @Produce json
// @Param input body dto.CreateUserRequest true "User creation data"
// @Success 201 {object} dto.Response{data=dto.UserResponse}
// @Failure 400 {object} dto.Response
// @Failure 401 {object} dto.Response
// @Failure 403 {object} dto.Response
// @Failure 409 {object} dto.Response
// @Failure 500 {object} dto.Response
// @Router /api/v1/users [post]
func (h *UserHandler) CreateUser(c *gin.Context) {
	var req dto.CreateUserRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		h.HandleError(c, err)
		return
	}

	user := &models.User{
		Username:  req.Username,
		Email:     req.Email,
		FirstName: req.FirstName,
		LastName:  req.LastName,
		Role:      models.UserRole(req.Role),
		IsActive:  true,
	}

	if err := h.userService.CreateUser(c.Request.Context(), user); err != nil {
		h.HandleError(c, err)
		return
	}

	dto.SendCreated(c, dto.ToUserResponse(user))
}

// GetUserByID gets a user by ID (admin only)
// @Summary Get user by ID (admin only)
// @Tags admin
// @Security BearerAuth
// @Param id path string true "User ID"
// @Produce json
// @Success 200 {object} dto.Response{data=dto.UserResponse}
// @Failure 400 {object} dto.Response
// @Failure 401 {object} dto.Response
// @Failure 403 {object} dto.Response
// @Failure 404 {object} dto.Response
// @Failure 500 {object} dto.Response
// @Router /api/v1/users/{id} [get]
func (h *UserHandler) GetUserByID(c *gin.Context) {
	userID := c.Param("id")
	if userID == "" {
		h.HandleError(c, service.ErrInvalidInput)
		return
	}

	user, err := h.userService.GetUserByID(c.Request.Context(), userID)
	if err != nil {
		h.HandleError(c, err)
		return
	}

	dto.SendSuccess(c, dto.ToUserResponse(user))
}

// UpdateUser updates a user (admin only)
// @Summary Update a user (admin only)
// @Tags admin
// @Security BearerAuth
// @Accept json
// @Produce json
// @Param id path string true "User ID"
// @Param input body dto.UpdateUserRequest true "User update data"
// @Success 200 {object} dto.Response{data=dto.UserResponse}
// @Router /api/v1/users/{id} [put]
func (h *UserHandler) UpdateUser(c *gin.Context) {
	userID := c.Param("id")
	if userID == "" {
		h.HandleError(c, ErrInvalidInput)
		return
	}

	var req dto.UpdateUserRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		h.HandleError(c, err)
		return
	}

	user, err := h.userService.GetUserByID(c.Request.Context(), userID)
	if err != nil {
		h.HandleError(c, err)
		return
	}

	if req.Username != "" {
		user.Username = req.Username
	}
	if req.Email != "" {
		user.Email = req.Email
	}
	if req.FirstName != "" {
		user.FirstName = req.FirstName
	}
	if req.LastName != "" {
		user.LastName = req.LastName
	}
	if req.Role != "" {
		user.Role = models.UserRole(req.Role)
	}

	if err := h.userService.UpdateUser(c.Request.Context(), user); err != nil {
		h.HandleError(c, err)
		return
	}

	dto.SendSuccess(c, dto.ToUserResponse(user))
}

// DeleteUser deletes a user (admin only)
// @Summary Delete a user (admin only)
// @Tags admin
// @Security BearerAuth
// @Param id path string true "User ID"
// @Success 204
// @Router /api/v1/users/{id} [delete]
func (h *UserHandler) DeleteUser(c *gin.Context) {
	userID := c.Param("id")
	if userID == "" {
		h.HandleError(c, ErrInvalidInput)
		return
	}

	if err := h.userService.DeleteUser(c.Request.Context(), userID); err != nil {
		h.HandleError(c, err)
		return
	}

	c.Status(204)
}

// GetUserCars gets all cars for a user (admin only)
// @Summary Get user's cars (admin only)
// @Tags admin
// @Security BearerAuth
// @Param id path string true "User ID"
// @Produce json
// @Success 200 {object} dto.Response{data=[]dto.CarResponse}
// @Router /api/v1/users/{id}/cars [get]
func (h *UserHandler) GetUserCars(c *gin.Context) {
	userID := c.Param("id")
	if userID == "" {
		h.HandleError(c, service.ErrInvalidInput)
		return
	}
	dto.SendSuccess(c, []dto.CarResponse{})
}

// GetUserTracks gets all tracks for a user (admin only)
// @Summary Get user's tracks (admin only)
// @Tags admin
// @Security BearerAuth
// @Param id path string true "User ID"
// @Produce json
// @Success 200 {object} dto.Response{data=[]dto.TrackResponse}
// @Router /api/v1/users/{id}/tracks [get]
func (h *UserHandler) GetUserTracks(c *gin.Context) {
	userID := c.Param("id")
	if userID == "" {
		h.HandleError(c, service.ErrInvalidInput)
		return
	}
	dto.SendSuccess(c, []dto.TrackResponse{})
}

func containsRole(roles []string, target string) bool {
	for _, role := range roles {
		if role == target {
			return true
		}
	}
	return false
}
