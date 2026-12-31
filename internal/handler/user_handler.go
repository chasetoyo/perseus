package handler

import (
	"errors"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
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

// RegisterRoutes binds user routes to the provided router group.
// adminMiddleware must be constructed from middleware.RequireAdmin.
func (h *UserHandler) RegisterRoutes(router *gin.RouterGroup, authMiddleware, adminMiddleware gin.HandlerFunc) {
	router.POST("/users", authMiddleware, adminMiddleware, h.createUser)
	router.GET("/users/me", authMiddleware, h.getMe)
	router.DELETE("/users/:id", authMiddleware, h.deleteUser)
}

// CreateUser godoc
// @Summary      Create a user record
// @Description  Admin-only. Accounts are normally created by GET /api/v1/users/me.
// @Tags         Users
// @Accept       json
// @Produce      json
// @Security     OAuth2Password
// @Param        user  body      model.CreateUserInput  true  "User payload"
// @Success      201   {object}  model.User
// @Failure      400   {object}  model.ErrorResponse
// @Failure      401   {object}  model.ErrorResponse
// @Failure      403   {object}  model.ErrorResponse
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

	user, err := h.service.CreateUser(c.Request.Context(), input)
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

// GetMe godoc
// @Summary      Get current user
// @Description  Returns the caller's user record, creating it on first request. 404 means the account was deleted and the caller has not signed in since.
// @Tags         Users
// @Produce      json
// @Security     OAuth2Password
// @Success      200  {object}  model.User
// @Failure      401  {object}  model.ErrorResponse
// @Failure      404  {object}  model.ErrorResponse
// @Failure      500  {object}  model.ErrorResponse
// @Router       /api/v1/users/me [get]
func (h *UserHandler) getMe(c *gin.Context) {
	token, ok := middleware.FirebaseTokenFromContext(c.Request.Context())
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
		return
	}

	user, err := h.service.EnsureUser(c.Request.Context(), token.UID, time.Unix(token.AuthTime, 0))
	if err != nil {
		switch {
		case errors.Is(err, model.ErrNotFound):
			c.JSON(http.StatusNotFound, gin.H{"error": "user not found"})
		default:
			h.log.Error("failed to ensure current user", zap.Error(err))
			c.JSON(http.StatusInternalServerError, gin.H{"error": "internal error"})
		}
		return
	}

	c.JSON(http.StatusOK, user)
}

// DeleteUser godoc
// @Summary      Delete a user
// @Description  Removes the sign-in and marks the user, their sessions and tracks as deleted. They are erased for good 28 days later. Caller must be the user themselves or an admin.
// @Tags         Users
// @Security     OAuth2Password
// @Param        id   path      string  true  "Internal user UUID"
// @Success      204
// @Failure      400  {object}  model.ErrorResponse
// @Failure      401  {object}  model.ErrorResponse
// @Failure      403  {object}  model.ErrorResponse
// @Failure      404  {object}  model.ErrorResponse
// @Failure      500  {object}  model.ErrorResponse
// @Router       /api/v1/users/{id} [delete]
func (h *UserHandler) deleteUser(c *gin.Context) {
	targetID, err := uuid.Parse(c.Param("id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid user id"})
		return
	}

	token, ok := middleware.FirebaseTokenFromContext(c.Request.Context())
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
		return
	}

	// Admins bypass the self-check — they may not have a DB row themselves.
	isAdmin, _ := token.Claims["admin"].(bool)
	if !isAdmin {
		caller, err := h.service.GetUserByFirebaseID(c.Request.Context(), token.UID)
		if err != nil {
			if errors.Is(err, model.ErrNotFound) {
				c.JSON(http.StatusForbidden, gin.H{"error": "forbidden"})
				return
			}
			h.log.Error("failed to resolve caller for delete", zap.Error(err))
			c.JSON(http.StatusInternalServerError, gin.H{"error": "internal error"})
			return
		}
		if caller.ID != targetID {
			c.JSON(http.StatusForbidden, gin.H{"error": "forbidden"})
			return
		}
	}

	if err := h.service.DeleteUser(c.Request.Context(), targetID); err != nil {
		switch {
		case errors.Is(err, model.ErrNotFound):
			c.JSON(http.StatusNotFound, gin.H{"error": "user not found"})
		default:
			h.log.Error("failed to delete user", zap.Error(err))
			c.JSON(http.StatusInternalServerError, gin.H{"error": "internal error"})
		}
		return
	}

	c.Status(http.StatusNoContent)
}
