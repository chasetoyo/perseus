package handlers

import (
	"errors"
	"net/http"

	"perseus/internal/api/dto"
	"perseus/internal/service"
	"perseus/pkg/logger"

	"github.com/gin-gonic/gin"
)

// BaseHandler provides base functionality for all handlers
type BaseHandler struct {
	service *service.ServiceContainer
	logger  *logger.Logger
}

// NewBaseHandler creates a new BaseHandler
func NewBaseHandler(services *service.ServiceContainer, logger *logger.Logger) *BaseHandler {
	return &BaseHandler{
		service: services,
		logger:  logger,
	}
}

// GetUserIDFromContext retrieves the user ID from the Gin context
func (h *BaseHandler) GetUserIDFromContext(c *gin.Context) (string, bool) {
	userID, exists := c.Get("userID")
	if !exists {
		return "", false
	}

	userIDStr, ok := userID.(string)
	if !ok {
		return "", false
	}

	return userIDStr, true
}

// HandleError handles errors and sends appropriate HTTP responses
func (h *BaseHandler) HandleError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, service.ErrNotFound):
		dto.SendNotFound(c, "")
	case errors.Is(err, service.ErrInvalidInput):
		dto.SendBadRequest(c, "invalid_input", "Invalid input provided", err.Error())
	case errors.Is(err, service.ErrAlreadyExists):
		dto.SendError(c, http.StatusConflict, "already_exists", "Resource already exists", nil)
	case errors.Is(err, service.ErrUnauthorized):
		dto.SendUnauthorized(c, "Unauthorized")
	case errors.Is(err, service.ErrForbidden):
		dto.SendForbidden(c, "Forbidden")
	default:
		h.logger.WithError(err).Error("Unexpected error occurred")
		dto.SendInternalServerError(c, err)
	}
}
