package middleware

import (
	"net/http"
	"strings"

	firebaseauth "firebase.google.com/go/v4/auth"
	"github.com/gin-gonic/gin"
	"github.com/sirupsen/logrus"

	"perseus/internal/service"
	"perseus/pkg/logger"
)

// AuthMiddleware verifies Firebase ID tokens on every non-public request.
// On success it sets "userID" (internal UUID string) and "userRoles" ([]string) in the Gin context.
func AuthMiddleware(firebaseClient *firebaseauth.Client, userService *service.UserService, log *logger.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		if isPublicRoute(c) {
			c.Next()
			return
		}

		authHeader := c.GetHeader("Authorization")
		if authHeader == "" {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "Authorization header is required"})
			return
		}

		parts := strings.SplitN(authHeader, " ", 2)
		if len(parts) != 2 || parts[0] != "Bearer" || parts[1] == "" {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "Invalid authorization header format"})
			return
		}

		token, err := firebaseClient.VerifyIDToken(c.Request.Context(), parts[1])
		if err != nil {
			log.WithFields(logrus.Fields{"error": err.Error()}).Warn("Firebase token verification failed")
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "Invalid or expired token"})
			return
		}

		email, _ := token.Claims["email"].(string)
		user, err := userService.UpsertByFirebaseUID(c.Request.Context(), token.UID, email)
		if err != nil {
			log.WithFields(logrus.Fields{"error": err.Error(), "firebase_uid": token.UID}).Error("Failed to upsert user from Firebase token")
			c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"error": "Internal server error"})
			return
		}

		c.Set("userID", user.ID.String())
		c.Set("userRoles", []string{string(user.Role)})
		c.Next()
	}
}

// isPublicRoute checks if the current request is for a public route
func isPublicRoute(c *gin.Context) bool {
	publicPrefixes := []string{
		"/api/v1/health",
		"/swagger/",
		"/api/v1/docs/",
	}
	for _, prefix := range publicPrefixes {
		if strings.HasPrefix(c.Request.URL.Path, prefix) {
			return true
		}
	}

	publicExact := map[string]bool{
		"/api/v1/health": true,
	}
	return publicExact[c.Request.URL.Path]
}

// GetUserIDFromContext retrieves the internal user ID string from the Gin context.
func GetUserIDFromContext(c *gin.Context) (string, bool) {
	userID, exists := c.Get("userID")
	if !exists {
		return "", false
	}
	userIDStr, ok := userID.(string)
	return userIDStr, ok && userIDStr != ""
}
