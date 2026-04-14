package handler

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"

	"perseus/internal/model"
	"perseus/internal/service"
)

// AuthHandler exposes HTTP handlers for authentication endpoints.
type AuthHandler struct {
	userService  service.UserService
	firebaseAuth service.FirebaseAuthService
	log          *zap.Logger
}

// NewAuthHandler constructs a new AuthHandler instance.
func NewAuthHandler(userService service.UserService, firebaseAuth service.FirebaseAuthService, log *zap.Logger) *AuthHandler {
	return &AuthHandler{
		userService:  userService,
		firebaseAuth: firebaseAuth,
		log:          log,
	}
}

// RegisterRoutes binds the user routes to the provided router group.
func (h *AuthHandler) RegisterRoutes(router *gin.RouterGroup) {
	router.POST("/auth/login", h.login)
}

// Login godoc
// @Summary      Login a user
// @Description  Logs in a user with email/password or custom token
// @Tags         Auth
// @Accept       json
// @Produce      json
// @Security     OAuth2Password
// @Param        user  body      model.LoginRequest  true  "Login payload"
// @Success      200   {object}  model.CustomTokenExchangeResponse
// @Failure      400   {object}  model.ErrorResponse
// @Failure      401   {object}  model.ErrorResponse
// @Failure      500   {object}  model.ErrorResponse
// @Router       /api/v1/auth/login [post]
func (h *AuthHandler) login(c *gin.Context) {
	var input model.LoginRequest
	if err := c.ShouldBind(&input); err != nil {
		h.log.Warn("invalid login payload", zap.Error(err))
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid payload"})
		return
	}

	// Validate that either password or custom token is provided
	if input.Password == "" && input.Token == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "either password or token must be provided"})
		return
	}

	var response *model.CustomTokenExchangeResponse
	var err error

	if input.Password != "" && input.Username != "" {
		// Password-based sign in
		response, err = h.firebaseAuth.SignInWithPassword(c.Request.Context(), input.Username, input.Password)
	} else if input.Token != "" {
		// Custom token sign in
		response, err = h.firebaseAuth.SignInWithCustomToken(c.Request.Context(), input.Token)
	} else {
		c.JSON(http.StatusBadRequest, gin.H{"error": "username is required for password sign in"})
		return
	}

	if err != nil {
		h.log.Error("firebase sign in failed", zap.Error(err))
		c.JSON(http.StatusInternalServerError, gin.H{"error": "authentication failed"})
		return
	}

	c.JSON(http.StatusOK, response)
}
