package handlers

import (
	"errors"
	"strconv"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"perseus/internal/api/dto"
	"perseus/internal/models"
	"perseus/internal/service"
	"perseus/pkg/auth"
	"perseus/pkg/logger"
)

var (
	ErrInvalidInput = errors.New("invalid input")
)

type UserHandler struct {
	*BaseHandler
	userService *service.UserService
	authService auth.Service
}

func NewUserHandler(services *service.ServiceContainer, authSvc auth.Service, logger *logger.Logger) *UserHandler {
	return &UserHandler{
		BaseHandler: &BaseHandler{
			service: services,
			logger:  logger,
		},
		userService: services.UserService,
		authService: authSvc,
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

	// Get user profile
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

	// Ensure the profile belongs to the authenticated user
	profile.UserID = userID.(uuid.UUID)

	// Update profile
	if err := h.service.CreateOrUpdateProfile(c.Request.Context(), &profile); err != nil {
		h.HandleError(c, err)
		return
	}

	dto.SendSuccess(c, profile)
}

// ListUsers handles listing all users (admin only)
// @Summary List all users (admin only)
// @Description Get a paginated list of all users
// @Tags admin
// @Security BearerAuth
// @Produce json
// @Param page query int false "Page number" default(1)
// @Param limit query int false "Items per page" default(10)
// @Success 200 {object} dto.Response{data=[]models.User}
// @Failure 401 {object} dto.Response
// @Failure 403 {object} dto.Response
// @Failure 500 {object} dto.Response
// @Router /api/v1/admin/users [get]
func (h *UserHandler) ListUsers(c *gin.Context) {
	// Check if user is admin
	roles, exists := c.Get("roles")
	if !exists || !containsRole(roles.([]string), "admin") {
		h.HandleError(c, service.ErrForbidden)
		return
	}

	// Parse pagination parameters
	page := 1
	limit := 10
	if p, err := strconv.Atoi(c.DefaultQuery("page", "1")); err == nil && p > 0 {
		page = p
	}
	if l, err := strconv.Atoi(c.DefaultQuery("limit", "10")); err == nil && l > 0 && l <= 100 {
		limit = l
	}

	// Get users
	users, err := h.userService.ListUsers(c.Request.Context(), page, limit)
	if err != nil {
		h.HandleError(c, err)
		return
	}

	dto.SendSuccess(c, users)
}

// Helper function to check if a role exists in the roles slice
func containsRole(roles []string, target string) bool {
	for _, role := range roles {
		if role == target {
			return true
		}
	}
	return false
}

// Register handles user registration
// @Summary Register a new user
// @Description Register a new user with the provided information
// @Tags users
// @Accept json
// @Produce json
// @Param input body dto.RegisterRequest true "User registration data"
// @Success 201 {object} dto.Response{data=dto.UserResponse}
// @Failure 400 {object} dto.Response
// @Failure 409 {object} dto.Response
// @Failure 500 {object} dto.Response
// @Router /api/v1/auth/register [post]
func (h *UserHandler) Register(c *gin.Context) {
	var req dto.RegisterRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		h.HandleError(c, service.ErrInvalidInput)
		return
	}

	if err := req.Validate(); err != nil {
		h.HandleError(c, service.ErrInvalidInput)
		return
	}

	// Create user
	user := &models.User{
		Email:     req.Email,
		Username:  req.Username,
		FirstName: req.FirstName,
		LastName:  req.LastName,
		Role:      models.RoleUser,
	}

	if err := h.userService.CreateUser(c.Request.Context(), user); err != nil {
		h.HandleError(c, err)
		return
	}

	// Generate JWT token
	token, err := h.authService.GenerateToken(user.ID.String(), string(user.Role))
	if err != nil {
		h.HandleError(c, err)
		return
	}

	// Prepare response
	userResponse := dto.ToUserResponse(user)
	resp := dto.AuthResponse{
		User:  userResponse,
		Token: token,
	}

	dto.SendSuccess(c, resp)
}

// Login handles user login
// @Summary User login
// @Description Authenticate user and return JWT token
// @Tags auth
// @Accept json
// @Produce json
// @Param input body dto.LoginRequest true "Login credentials"
// @Success 200 {object} dto.Response{data=dto.AuthResponse}
// @Failure 400 {object} dto.Response
// @Failure 401 {object} dto.Response
// @Failure 500 {object} dto.Response
// @Router /api/v1/auth/login [post]
func (h *UserHandler) Login(c *gin.Context) {
	var req dto.LoginRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		h.HandleError(c, service.ErrInvalidInput)
		return
	}

	// Authenticate user
	authUser, err := h.authService.Authenticate(c.Request.Context(), req.Email, req.Password)
	if err != nil {
		h.HandleError(c, service.ErrUnauthorized)
		return
	}

	// Generate JWT token
	token, err := h.authService.GenerateToken(authUser.ID, authUser.Roles...)
	if err != nil {
		h.HandleError(c, err)
		return
	}

	// Prepare response
	resp := dto.AuthResponse{
		User: dto.UserResponse{
			ID:    authUser.ID,
			Roles: authUser.Roles,
		},
		Token: token,
	}

	dto.SendSuccess(c, resp)
}

// CreateUser creates a new user (admin only)
// @Summary Create a new user (admin only)
// @Description Create a new user with the provided information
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

	// Map DTO to model
	user := &models.User{
		Username:  req.Username,
		Email:     req.Email,
		FirstName: req.FirstName,
		LastName:  req.LastName,
		Role:      models.UserRole(req.Role),
		IsActive:  true,
	}

	// Set password if provided
	if req.Password != "" {
		// In a real application, you would hash the password here
		// user.Password = hashPassword(req.Password)
	}

	// Create user
	if err := h.userService.CreateUser(c.Request.Context(), user); err != nil {
		h.HandleError(c, err)
		return
	}

	dto.SendCreated(c, dto.ToUserResponse(user))
}

// GetUserByID gets a user by ID (admin only)
// @Summary Get user by ID (admin only)
// @Description Get a user by their ID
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
// @Description Update a user's information
// @Tags admin
// @Security BearerAuth
// @Accept json
// @Produce json
// @Param id path string true "User ID"
// @Param input body dto.UpdateUserRequest true "User update data"
// @Success 200 {object} dto.Response{data=dto.UserResponse}
// @Failure 400 {object} dto.Response
// @Failure 401 {object} dto.Response
// @Failure 403 {object} dto.Response
// @Failure 404 {object} dto.Response
// @Failure 500 {object} dto.Response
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

	// Get existing user
	user, err := h.userService.GetUserByID(c.Request.Context(), userID)
	if err != nil {
		h.HandleError(c, err)
		return
	}

	// Update fields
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

	// Save changes
	if err := h.userService.UpdateUser(c.Request.Context(), user); err != nil {
		h.HandleError(c, err)
		return
	}

	dto.SendSuccess(c, dto.ToUserResponse(user))
}

// DeleteUser deletes a user (admin only)
// @Summary Delete a user (admin only)
// @Description Delete a user by their ID
// @Tags admin
// @Security BearerAuth
// @Param id path string true "User ID"
// @Success 204
// @Failure 400 {object} dto.Response
// @Failure 401 {object} dto.Response
// @Failure 403 {object} dto.Response
// @Failure 404 {object} dto.Response
// @Failure 500 {object} dto.Response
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
// @Description Get all cars associated with a user
// @Tags admin
// @Security BearerAuth
// @Param id path string true "User ID"
// @Produce json
// @Success 200 {object} dto.Response{data=[]dto.CarResponse}
// @Failure 400 {object} dto.Response
// @Failure 401 {object} dto.Response
// @Failure 403 {object} dto.Response
// @Failure 500 {object} dto.Response
// @Router /api/v1/users/{id}/cars [get]
func (h *UserHandler) GetUserCars(c *gin.Context) {
	userID := c.Param("id")
	if userID == "" {
		h.HandleError(c, service.ErrInvalidInput)
		return
	}

	// In a real application, you would get the cars for the user
	// cars, err := h.service.CarService.GetCarsByUserID(c.Request.Context(), userID)
	// if err != nil {
	// 	h.HandleError(c, err)
	// 	return
	// }

	// For now, return an empty array
	dto.SendSuccess(c, []dto.CarResponse{})
}

// GetUserTracks gets all tracks for a user (admin only)
// @Summary Get user's tracks (admin only)
// @Description Get all tracks associated with a user
// @Tags admin
// @Security BearerAuth
// @Param id path string true "User ID"
// @Produce json
// @Success 200 {object} dto.Response{data=[]dto.TrackResponse}
// @Failure 400 {object} dto.Response
// @Failure 401 {object} dto.Response
// @Failure 403 {object} dto.Response
// @Failure 500 {object} dto.Response
// @Router /api/v1/users/{id}/tracks [get]
func (h *UserHandler) GetUserTracks(c *gin.Context) {
	userID := c.Param("id")
	if userID == "" {
		h.HandleError(c, service.ErrInvalidInput)
		return
	}

	// In a real application, you would get the tracks for the user
	// tracks, err := h.service.TrackService.GetTracksByUserID(c.Request.Context(), userID)
	// if err != nil {
	// 	h.HandleError(c, err)
	// 	return
	// }

	// For now, return an empty array
	dto.SendSuccess(c, []dto.TrackResponse{})
}

// ChangePassword changes the current user's password
// @Summary Change password
// @Description Change the password of the currently authenticated user
// @Tags users
// @Security BearerAuth
// @Accept json
// @Produce json
// @Param input body dto.ChangePasswordRequest true "Password change data"
// @Success 204
// @Failure 400 {object} dto.Response
// @Failure 401 {object} dto.Response
// @Failure 500 {object} dto.Response
// @Router /api/v1/users/me/password [put]
func (h *UserHandler) ChangePassword(c *gin.Context) {
	var req dto.ChangePasswordRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		h.HandleError(c, service.ErrInvalidInput)
		return
	}

	// Get the current user ID from the context
	userID, exists := c.Get("userID")
	if !exists {
		h.HandleError(c, service.ErrUnauthorized)
		return
	}

	// Call the auth service to change the password
	err := h.authService.ChangePassword(c.Request.Context(), userID.(string), req.CurrentPassword, req.NewPassword)
	if err != nil {
		h.HandleError(c, err)
		return
	}

	c.Status(204)

	// Validate request
	if err := req.Validate(); err != nil {
		h.HandleError(c, service.ErrInvalidInput)
		return
	}

	// Change password
	if err := h.authService.ChangePassword(c.Request.Context(), userID.(string), req.CurrentPassword, req.NewPassword); err != nil {
		h.HandleError(c, err)
		return
	}

	dto.SendNoContent(c)
}
