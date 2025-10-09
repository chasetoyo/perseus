package dto

import (
	"perseus/internal/models"
	"time"

	"github.com/go-playground/validator/v10"
)

// CreateCarRequest represents the request body for creating a car
type CreateCarRequest struct {
	Make         string `json:"make" validate:"required,min=1,max=100"`
	Model        string `json:"model" validate:"required,min=1,max=100"`
	Year         int    `json:"year" validate:"required,gt=1900,lte=2099"`
	Color        string `json:"color,omitempty" validate:"omitempty,max=50"`
	LicensePlate string `json:"license_plate,omitempty" validate:"omitempty,max=20"`
	VIN          string `json:"vin,omitempty" validate:"omitempty,alphanum,min=17,max=17"`
	IsDefault    bool   `json:"is_default,omitempty"`
}

// UpdateCarRequest represents the request body for updating a car
type UpdateCarRequest struct {
	Make         *string `json:"make,omitempty" validate:"omitempty,min=1,max=100"`
	Model        *string `json:"model,omitempty" validate:"omitempty,min=1,max=100"`
	Year         *int    `json:"year,omitempty" validate:"omitempty,gt=1900,lte=2099"`
	Color        *string `json:"color,omitempty" validate:"omitempty,max=50"`
	LicensePlate *string `json:"license_plate,omitempty" validate:"omitempty,max=20"`
	VIN          *string `json:"vin,omitempty" validate:"omitempty,alphanum,min=17,max=17"`
	IsDefault    *bool   `json:"is_default,omitempty"`
}

// CarResponse represents the response for car-related endpoints
type CarResponse struct {
	ID           string    `json:"id"`
	UserID       string    `json:"user_id"`
	Make         string    `json:"make"`
	Model        string    `json:"model"`
	Year         int       `json:"year"`
	Color        string    `json:"color,omitempty"`
	LicensePlate string    `json:"license_plate,omitempty"`
	VIN          string    `json:"vin,omitempty"`
	IsDefault    bool      `json:"is_default"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

// Validate validates the CreateCarRequest
func (r *CreateCarRequest) Validate() error {
	validate := validator.New()
	return validate.Struct(r)
}

// Validate validates the UpdateCarRequest
func (r *UpdateCarRequest) Validate() error {
	validate := validator.New()
	return validate.Struct(r)
}

// ToCarModel converts a CreateCarRequest to a models.Car
func (r *CreateCarRequest) ToCarModel(userID string) map[string]interface{} {
	return map[string]interface{}{
		"make":          r.Make,
		"model":         r.Model,
		"year":          r.Year,
		"color":         r.Color,
		"license_plate": r.LicensePlate,
		"vin":           r.VIN,
		"is_default":    r.IsDefault,
	}
}

// ToCarModel converts an UpdateCarRequest to a map for selective updates
func (r *UpdateCarRequest) ToCarModel() map[string]interface{} {
	updates := make(map[string]interface{})

	if r.Make != nil {
		updates["make"] = *r.Make
	}
	if r.Model != nil {
		updates["model"] = *r.Model
	}
	if r.Year != nil {
		updates["year"] = *r.Year
	}
	if r.Color != nil {
		updates["color"] = *r.Color
	}
	if r.LicensePlate != nil {
		updates["license_plate"] = *r.LicensePlate
	}
	if r.VIN != nil {
		updates["vin"] = *r.VIN
	}
	if r.IsDefault != nil {
		updates["is_default"] = *r.IsDefault
	}

	return updates
}

// ToCarResponse converts a models.Car to a CarResponse
func ToCarResponse(car *models.Car) *CarResponse {
	return &CarResponse{
		ID:           car.ID.String(),
		UserID:       car.UserID.String(),
		Make:         car.Make,
		Model:        car.Model,
		Year:         car.Year,
		Color:        car.Color,
		LicensePlate: car.LicensePlate,
		VIN:          car.VIN,
		IsDefault:    car.IsDefault,
		CreatedAt:    car.CreatedAt,
		UpdatedAt:    car.UpdatedAt,
	}
}
