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

// UserHandler exposes HTTP handlers for user-related endpoints.
type UserHandler struct {
	service service.UserService
	log     *zap.Logger
}

// NewUserHandler constructs a new UserHandler instance.
func NewUserHandler(service service.UserService, log *zap.Logger) *UserHandler {
	return &UserHandler{service: service, log: log}
}

// RegisterRoutes binds the user routes to the provided router group.
func (h *UserHandler) RegisterRoutes(router *gin.RouterGroup, authMiddleware gin.HandlerFunc) {
	router.POST("/users", authMiddleware, h.createUser)
}

// CreateUser godoc
// @Summary      Create or link a user
// @Description  Verifies Firebase token and creates a local user record
// @Tags         Users
// @Accept       json
// @Produce      json
// @Security     OAuth2Password
// @Param        user  body      model.CreateUserInput  true  "User payload"
// @Success      201   {object}  model.User
// @Failure      400   {object}  model.ErrorResponse
// @Failure      401   {object}  model.ErrorResponse
// @Failure      409   {object}  model.ErrorResponse
// @Failure      500   {object}  model.ErrorResponse
// @Router       /api/v1/users [post]
func (h *UserHandler) createUser(c *gin.Context) {
	var input model.CreateUserInput
	if err := c.ShouldBindJSON(&input); err != nil {
		h.log.Warn("invalid user payload", zap.Error(err))
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid payload"})
		return
	}

	uID, ok := middleware.FirebaseUIDFromContext(c.Request.Context())
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
		return
	}

	user, err := h.service.CreateUser(c.Request.Context(), input, uID)
	if err != nil {
		switch {
		case errors.Is(err, model.ErrConflict):
			c.JSON(http.StatusConflict, gin.H{"error": "user already exists"})
		case errors.Is(err, model.ErrBadRequest):
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request"})
		default:
			h.log.Error("failed to create user", zap.Error(err))
			c.JSON(http.StatusInternalServerError, gin.H{"error": "internal error"})
		}
		return
	}

	c.JSON(http.StatusCreated, user)
}
