package models

import "github.com/google/uuid"

type Car struct {
	Base
	UserID       uuid.UUID `json:"user_id" gorm:"type:uuid;not null;index"`
	Make         string    `json:"make" gorm:"not null"`
	Model        string    `json:"model" gorm:"not null"`
	Year         int       `json:"year" gorm:"not null"`
	Color        string    `json:"color,omitempty"`
	LicensePlate string    `json:"license_plate,omitempty"`
	VIN          string    `json:"vin,omitempty" gorm:"uniqueIndex"`
	IsDefault    bool      `json:"is_default" gorm:"default:false"`
	// Add more car-specific fields as needed
}
