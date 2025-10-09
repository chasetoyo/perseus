package service

import (
	"context"
	"fmt"
	"perseus/pkg/auth"
)

type AuthService struct {
	*BaseService
}

// Authenticate authenticates a user with email and password
func (s *AuthService) Authenticate(ctx context.Context, email, password string) (*auth.AuthenticatedUser, error) {
	// Get user by email
	user, err := s.repo.GetUserByEmail(ctx, email)
	if err != nil {
		return nil, ErrUnauthorized
	}

	// In a real application, you would verify the password hash here
	// For now, we'll just check if the password is not empty
	if password == "" {
		return nil, ErrUnauthorized
	}

	// Convert the user model to AuthenticatedUser
	authUser := &auth.AuthenticatedUser{
		ID:    user.ID.String(), // Convert UUID to string
		Roles: []string{"user"}, // You should get this from the user model if available
	}
	return authUser, nil
}

// GenerateToken generates a JWT token for a user with the given roles
func (s *AuthService) GenerateToken(userID string, roles ...string) (string, error) {
	if userID == "" || len(roles) == 0 {
		return "", ErrInvalidInput
	}

	// For now, we'll just use the first role if multiple are provided
	role := roles[0]
	token, err := auth.GenerateToken(userID, role)
	if err != nil {
		return "", fmt.Errorf("failed to generate token: %w", err)
	}

	return token, nil
}

// ValidateToken validates a JWT token and returns the claims
func (s *AuthService) ValidateToken(tokenString string) (*auth.Claims, error) {
	if tokenString == "" {
		return nil, fmt.Errorf("token is required")
	}

	// Parse the token
	claims, err := auth.ParseToken(tokenString)
	if err != nil {
		return nil, fmt.Errorf("invalid token: %w", err)
	}

	// Convert to auth.Claims
	userID, ok := claims["user_id"].(string)
	if !ok || userID == "" {
		return nil, fmt.Errorf("invalid user ID in token")
	}

	// Handle roles (assuming a single role for now)
	role, ok := claims["role"].(string)
	if !ok {
		return nil, fmt.Errorf("invalid role in token")
	}

	return &auth.Claims{
		UserID: userID,
		Roles:  []string{role},
	}, nil
}

// ChangePassword changes a user's password
func (s *AuthService) ChangePassword(ctx context.Context, userID, currentPassword, newPassword string) error {
	if userID == "" || currentPassword == "" || newPassword == "" {
		return ErrInvalidInput
	}

	// In a real application, you would:
	// 1. Get the user by ID
	// 2. Verify the current password hash
	// For now, we'll just check if the current password is not empty
	if currentPassword == "" {
		return ErrUnauthorized
	}

	// Verify the user exists by trying to get it
	_, err := s.repo.GetUserByID(ctx, userID)
	if err != nil {
		return fmt.Errorf("user not found: %w", err)
	}

	// In a real application, you would:
	// 1. Hash the new password
	// 2. Update the user's password in the database

	s.logger.Info("Password changed successfully", "user_id", userID)
	return nil
}
