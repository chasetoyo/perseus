package handler

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"

	"track-manager-service/pkg/middleware"
	"track-manager-service/pkg/model"
	"track-manager-service/pkg/service"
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
		switch err {
		case model.ErrConflict:
			c.JSON(http.StatusConflict, gin.H{"error": "user already exists"})
		case model.ErrBadRequest:
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request"})
		default:
			h.log.Error("failed to create user", zap.Error(err))
			c.JSON(http.StatusInternalServerError, gin.H{"error": "internal error"})
		}
		return
	}

	c.JSON(http.StatusCreated, user)
}
