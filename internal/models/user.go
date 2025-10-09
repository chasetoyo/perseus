package models

import (
	"time"

	"github.com/google/uuid"
)

type UserRole string

const (
	RoleAdmin UserRole = "admin"
	RoleUser  UserRole = "user"
)

type User struct {
	Base
	KeycloakID  *string   `json:"keycloak_id,omitempty" gorm:"uniqueIndex;size:255"`
	Email       string    `json:"email" gorm:"uniqueIndex;not null"`
	Username    string    `json:"username" gorm:"uniqueIndex;not null"`
	FirstName   string    `json:"first_name"`
	LastName    string    `json:"last_name"`
	IsActive    bool      `json:"is_active" gorm:"default:true"`
	LastLoginAt time.Time `json:"last_login_at,omitempty"`
	Role        UserRole  `json:"role" gorm:"type:user_role;default:'user'"`
	Profile     *Profile  `json:"profile,omitempty" gorm:"foreignKey:UserID"`
}

type Profile struct {
	Base
	UserID      uuid.UUID `json:"user_id" gorm:"type:uuid;not null;uniqueIndex"`
	Bio         string    `json:"bio,omitempty" gorm:"type:text"`
	AvatarURL   string    `json:"avatar_url,omitempty"`
	DateOfBirth time.Time `json:"date_of_birth,omitempty"`
	PhoneNumber string    `json:"phone_number,omitempty"`
	Address     string    `json:"address,omitempty"`
	City        string    `json:"city,omitempty"`
	Country     string    `json:"country,omitempty"`
	PostalCode  string    `json:"postal_code,omitempty"`
}
