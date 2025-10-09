package dto

import (
	"fmt"
	"strings"

	"github.com/go-playground/validator/v10"
	"perseus/internal/models"
)

// RegisterRequest represents the request body for user registration
type RegisterRequest struct {
	Email     string `json:"email" validate:"required,email"`
	Username  string `json:"username" validate:"required,min=3,max=50,alphanum"`
	Password  string `json:"password" validate:"required,min=8"`
	FirstName string `json:"first_name" validate:"omitempty,max=100"`
	LastName  string `json:"last_name" validate:"omitempty,max=100"`
}

// LoginRequest represents the request body for user login
type LoginRequest struct {
	Email    string `json:"email" validate:"required,email"`
	Password string `json:"password" validate:"required"`
}

// UpdateProfileRequest represents the request body for updating a user profile
type UpdateProfileRequest struct {
	FirstName   string `json:"first_name" validate:"omitempty,max=100"`
	LastName    string `json:"last_name" validate:"omitempty,max=100"`
	Bio         string `json:"bio"`
	DateOfBirth string `json:"date_of_birth" validate:"omitempty,datetime=2006-01-02"`
	PhoneNumber string `json:"phone_number" validate:"omitempty,e164"`
	Address     string `json:"address"`
	City        string `json:"city"`
	Country     string `json:"country"`
	PostalCode  string `json:"postal_code"`
}

// ChangePasswordRequest represents the request body for changing a user's password
type ChangePasswordRequest struct {
	CurrentPassword string `json:"current_password" validate:"required"`
	NewPassword     string `json:"new_password" validate:"required,min=8,nefield=CurrentPassword"`
}

// Validate validates the RegisterRequest
func (r *RegisterRequest) Validate() error {
	validate := validator.New()
	r.Email = strings.TrimSpace(strings.ToLower(r.Email))
	r.Username = strings.TrimSpace(r.Username)
	return validate.Struct(r)
}

// Validate validates the LoginRequest
func (r *LoginRequest) Validate() error {
	validate := validator.New()
	r.Email = strings.TrimSpace(strings.ToLower(r.Email))
	return validate.Struct(r)
}

// Validate validates the UpdateProfileRequest
func (r *UpdateProfileRequest) Validate() error {
	validate := validator.New()
	return validate.Struct(r)
}

// Validate validates the ChangePasswordRequest
func (r *ChangePasswordRequest) Validate() error {
	validate := validator.New()
	err := validate.Struct(r)
	if err != nil {
		return err
	}

	// Custom validation: new password must be different from current password
	if r.NewPassword == r.CurrentPassword {
		return fmt.Errorf("new password must be different from current password")
	}

	return nil
}

// CreateUserRequest represents the request body for creating a new user (admin only)
type CreateUserRequest struct {
	Username  string `json:"username" validate:"required,min=3,max=50,alphanum"`
	Email     string `json:"email" validate:"required,email"`
	Password  string `json:"password" validate:"required,min=8"`
	FirstName string `json:"first_name" validate:"omitempty,max=100"`
	LastName  string `json:"last_name" validate:"omitempty,max=100"`
	Role      string `json:"role" validate:"required,oneof=user admin"`
}

// UpdateUserRequest represents the request body for updating a user (admin only)
type UpdateUserRequest struct {
	Username  string `json:"username" validate:"omitempty,min=3,max=50,alphanum"`
	Email     string `json:"email" validate:"omitempty,email"`
	FirstName string `json:"first_name" validate:"omitempty,max=100"`
	LastName  string `json:"last_name" validate:"omitempty,max=100"`
	Role      string `json:"role" validate:"omitempty,oneof=user admin"`
}

// UserResponse represents the user data in the API response
type UserResponse struct {
	ID        string   `json:"id"`
	Username  string   `json:"username,omitempty"`
	Email     string   `json:"email,omitempty"`
	FirstName string   `json:"first_name,omitempty"`
	LastName  string   `json:"last_name,omitempty"`
	Roles     []string `json:"roles,omitempty"`
}

// AuthResponse represents the authentication response
// containing the user data and JWT token
type AuthResponse struct {
	User  UserResponse `json:"user"`
	Token string       `json:"token"`
}

// ToUserResponse converts a user model to a UserResponse DTO
func ToUserResponse(user *models.User) UserResponse {
	return UserResponse{
		ID:    user.ID.String(),
		Email: user.Email,
		Roles: []string{string(user.Role)},
	}
}
