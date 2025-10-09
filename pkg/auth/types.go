package auth

import "context"

// Claims represents the JWT claims
type Claims struct {
	UserID string   `json:"user_id"`
	Roles  []string `json:"roles"`
}

// Service defines the interface for authentication operations
type Service interface {
	// ValidateToken validates a JWT token and returns the claims
	ValidateToken(tokenString string) (*Claims, error)
	// Authenticate verifies user credentials and returns the user if valid
	Authenticate(ctx context.Context, email, password string) (*AuthenticatedUser, error)
	// GenerateToken generates a new JWT token for the given user ID and roles
	GenerateToken(userID string, roles ...string) (string, error)
	// ChangePassword changes a user's password
	ChangePassword(ctx context.Context, userID string, currentPassword string, newPassword string) error
}

// AuthenticatedUser represents the authenticated user information
// that can be used to generate a token
type AuthenticatedUser struct {
	ID    string
	Roles []string
}
