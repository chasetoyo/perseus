package handler

import (
	"errors"
	"io"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"go.uber.org/zap"

	"perseus/internal/model"
	"perseus/internal/service"
)

// ProfileHandler exposes HTTP handlers for user profile endpoints.
type ProfileHandler struct {
	service service.ProfileService
	log     *zap.Logger
}

// NewProfileHandler constructs a new ProfileHandler instance.
func NewProfileHandler(service service.ProfileService, log *zap.Logger) *ProfileHandler {
	return &ProfileHandler{service: service, log: log}
}

// RegisterRoutes binds profile routes.
// authMiddleware validates the Firebase token.
// userUUIDMiddleware resolves the caller's internal UUID (stored as "user_uuid" in context).
func (h *ProfileHandler) RegisterRoutes(router *gin.RouterGroup, authMiddleware, userUUIDMiddleware gin.HandlerFunc) {
	router.POST("/profile", authMiddleware, userUUIDMiddleware, h.createProfile)
	router.GET("/profiles/:user_id", authMiddleware, userUUIDMiddleware, h.getProfile)
	router.PUT("/profile", authMiddleware, userUUIDMiddleware, h.updateProfile)
	router.PUT("/profile/photo", authMiddleware, userUUIDMiddleware, h.saveProfilePhoto)
	router.DELETE("/profile/photo", authMiddleware, userUUIDMiddleware, h.deleteProfilePhoto)
	router.GET("/profiles/:user_id/photo", authMiddleware, userUUIDMiddleware, h.getProfilePhoto)
}

// CreateProfile godoc
// @Summary      Create user profile
// @Description  Creates the profile for the authenticated user
// @Tags         Profiles
// @Accept       json
// @Produce      json
// @Security     OAuth2Password
// @Param        profile  body      model.CreateProfileInput  true  "Profile payload"
// @Success      201      {object}  model.Profile
// @Failure      400      {object}  model.ErrorResponse
// @Failure      401      {object}  model.ErrorResponse
// @Failure      409      {object}  model.ErrorResponse
// @Failure      500      {object}  model.ErrorResponse
// @Router       /api/v1/profile [post]
func (h *ProfileHandler) createProfile(c *gin.Context) {
	userID, ok := userUUIDFromContext(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
		return
	}

	var input model.CreateProfileInput
	if err := c.ShouldBindJSON(&input); err != nil {
		h.log.Warn("invalid profile payload", zap.Error(err))
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid payload"})
		return
	}

	profile, err := h.service.CreateProfile(c.Request.Context(), userID, input)
	if err != nil {
		h.respondProfileError(c, err, "failed to create profile")
		return
	}

	c.JSON(http.StatusCreated, profile)
}

// GetProfile godoc
// @Summary      Get user profile
// @Description  Returns the caller's own profile. Anyone else's answers 404: what they
// @Description  share is at GET /api/v1/drivers/{id}.
// @Tags         Profiles
// @Produce      json
// @Security     OAuth2Password
// @Param        user_id  path      string  true  "Internal user UUID"
// @Success      200      {object}  model.Profile
// @Failure      400      {object}  model.ErrorResponse
// @Failure      401      {object}  model.ErrorResponse
// @Failure      404      {object}  model.ErrorResponse
// @Failure      500      {object}  model.ErrorResponse
// @Router       /api/v1/profiles/{user_id} [get]
func (h *ProfileHandler) getProfile(c *gin.Context) {
	userID, err := uuid.Parse(c.Param("user_id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid user id"})
		return
	}
	if caller, ok := userUUIDFromContext(c); !ok || caller != userID {
		c.JSON(http.StatusNotFound, gin.H{"error": "profile not found"})
		return
	}

	profile, err := h.service.GetProfile(c.Request.Context(), userID)
	if err != nil {
		h.respondProfileError(c, err, "failed to get profile")
		return
	}

	c.JSON(http.StatusOK, profile)
}

// UpdateProfile godoc
// @Summary      Update user profile
// @Description  Partial update of the authenticated user's profile (photo excluded)
// @Tags         Profiles
// @Accept       json
// @Produce      json
// @Security     OAuth2Password
// @Param        profile  body      model.UpdateProfileInput  true  "Partial profile update"
// @Success      200      {object}  model.Profile
// @Failure      400      {object}  model.ErrorResponse
// @Failure      401      {object}  model.ErrorResponse
// @Failure      404      {object}  model.ErrorResponse
// @Failure      409      {object}  model.ErrorResponse
// @Failure      500      {object}  model.ErrorResponse
// @Router       /api/v1/profile [put]
func (h *ProfileHandler) updateProfile(c *gin.Context) {
	userID, ok := userUUIDFromContext(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
		return
	}

	var input model.UpdateProfileInput
	if err := c.ShouldBindJSON(&input); err != nil {
		h.log.Warn("invalid profile update payload", zap.Error(err))
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid payload"})
		return
	}

	profile, err := h.service.UpdateProfile(c.Request.Context(), userID, input)
	if err != nil {
		h.respondProfileError(c, err, "failed to update profile")
		return
	}

	c.JSON(http.StatusOK, profile)
}

// SaveProfilePhoto godoc
// @Summary      Upload profile photo
// @Description  Stores the request body, a JPEG or PNG of up to 5 MiB and 2048 pixels a
// @Description  side, as the authenticated user's photo, replacing any earlier one. It is
// @Description  kept as a JPEG without its metadata, location included. The profile must
// @Description  exist. profile_photo_url in the answer is the path to fetch it from.
// @Tags         Profiles
// @Accept       jpeg
// @Accept       png
// @Produce      json
// @Security     OAuth2Password
// @Param        photo  body      string  true  "The image file"  format(binary)
// @Success      200    {object}  model.Profile
// @Failure      400    {object}  model.ErrorResponse
// @Failure      401    {object}  model.ErrorResponse
// @Failure      404    {object}  model.ErrorResponse
// @Failure      413    {object}  model.ErrorResponse
// @Failure      500    {object}  model.ErrorResponse
// @Router       /api/v1/profile/photo [put]
func (h *ProfileHandler) saveProfilePhoto(c *gin.Context) {
	userID, ok := userUUIDFromContext(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
		return
	}

	// Bounded by the route's body limit.
	upload, err := io.ReadAll(c.Request.Body)
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			c.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": "photo too large"})
			return
		}
		c.JSON(http.StatusBadRequest, gin.H{"error": "could not read the photo"})
		return
	}

	profile, err := h.service.SavePhoto(c.Request.Context(), userID, upload)
	if err != nil {
		h.respondProfileError(c, err, "failed to save profile photo")
		return
	}

	c.JSON(http.StatusOK, profile)
}

// DeleteProfilePhoto godoc
// @Summary      Remove profile photo
// @Description  Deletes the authenticated user's photo. Succeeds when there is none.
// @Tags         Profiles
// @Produce      json
// @Security     OAuth2Password
// @Success      200  {object}  model.Profile
// @Failure      401  {object}  model.ErrorResponse
// @Failure      404  {object}  model.ErrorResponse
// @Failure      500  {object}  model.ErrorResponse
// @Router       /api/v1/profile/photo [delete]
func (h *ProfileHandler) deleteProfilePhoto(c *gin.Context) {
	userID, ok := userUUIDFromContext(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "unauthorized"})
		return
	}

	profile, err := h.service.DeletePhoto(c.Request.Context(), userID)
	if err != nil {
		h.respondProfileError(c, err, "failed to delete profile photo")
		return
	}

	c.JSON(http.StatusOK, profile)
}

// GetProfilePhoto godoc
// @Summary      Get profile photo
// @Description  Returns the caller's own photo as a JPEG. The path is given by
// @Description  profile_photo_url. Anyone else's is at GET /api/v1/drivers/{id}/photo.
// @Tags         Profiles
// @Produce      jpeg
// @Security     OAuth2Password
// @Param        user_id  path      string  true  "Internal user UUID"
// @Success      200      {file}    file
// @Failure      400      {object}  model.ErrorResponse
// @Failure      401      {object}  model.ErrorResponse
// @Failure      404      {object}  model.ErrorResponse
// @Failure      500      {object}  model.ErrorResponse
// @Router       /api/v1/profiles/{user_id}/photo [get]
func (h *ProfileHandler) getProfilePhoto(c *gin.Context) {
	userID, err := uuid.Parse(c.Param("user_id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid user id"})
		return
	}
	if caller, ok := userUUIDFromContext(c); !ok || caller != userID {
		c.JSON(http.StatusNotFound, gin.H{"error": "photo not found"})
		return
	}

	photo, err := h.service.GetPhoto(c.Request.Context(), userID)
	if errors.Is(err, model.ErrNotFound) {
		c.JSON(http.StatusNotFound, gin.H{"error": "photo not found"})
		return
	}
	if err != nil {
		h.respondProfileError(c, err, "failed to get profile photo")
		return
	}

	// The photo can be replaced or removed at any time, so nothing in between
	// may answer for it.
	c.Header("Cache-Control", "private, no-cache")
	c.Header("X-Content-Type-Options", "nosniff")
	c.Data(http.StatusOK, "image/jpeg", photo)
}

func (h *ProfileHandler) respondProfileError(c *gin.Context, err error, msg string) {
	switch {
	case errors.Is(err, model.ErrNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": "profile not found"})
	case errors.Is(err, model.ErrConflict):
		c.JSON(http.StatusConflict, gin.H{"error": "username already taken"})
	case errors.Is(err, model.ErrBadRequest):
		c.JSON(http.StatusBadRequest, gin.H{"error": badRequestMessage(err)})
	default:
		h.log.Error(msg, zap.Error(err))
		c.JSON(http.StatusInternalServerError, gin.H{"error": "internal error"})
	}
}

// userUUIDFromContext reads the internal user UUID set by UserUUIDMiddleware.
func userUUIDFromContext(c *gin.Context) (uuid.UUID, bool) {
	raw, exists := c.Get("user_uuid")
	if !exists {
		return uuid.Nil, false
	}
	rawStr, ok := raw.(string)
	if !ok {
		return uuid.Nil, false
	}
	id, err := uuid.Parse(rawStr)
	if err != nil {
		return uuid.Nil, false
	}
	return id, true
}
