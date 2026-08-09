package model

import (
	"encoding/json"
	"time"

	"github.com/google/uuid"
)

// Vehicle represents the vehicles table: a car a driver runs at track days.
//
// Name is the only required field. Everything else is optional because a
// driver names their car long before they know its corrected weight, and a
// guessed number is worse data than NULL.
//
// IsDefault marks the one vehicle the app pre-selects and that a session
// falls back to when it does not name one. Exactly one per driver holds it
// while they have any vehicle at all; the first vehicle created takes it
// automatically.
type Vehicle struct {
	ID                 uuid.UUID  `db:"id"                  json:"id"`
	UserID             uuid.UUID  `db:"user_id"             json:"user_id"`
	Name               string     `db:"name"                json:"name"`
	Make               *string    `db:"make"                json:"make,omitempty"`
	Model              *string    `db:"model"               json:"model,omitempty"`
	Year               *int       `db:"year"                json:"year,omitempty"`
	Horsepower         *int       `db:"horsepower"          json:"horsepower,omitempty"`
	WeightLbs          *int       `db:"weight_lbs"          json:"weight_lbs,omitempty"`
	OtherModifications *string    `db:"other_modifications" json:"other_modifications,omitempty"`
	IsDefault          bool       `db:"is_default"          json:"is_default"`
	Deleted            bool       `db:"deleted"             json:"deleted"`
	DeletedAt          *time.Time `db:"deleted_at"          json:"deleted_at,omitempty"`
	CreatedAt          time.Time  `db:"created_at"          json:"created_at"`
	UpdatedAt          time.Time  `db:"updated_at"          json:"updated_at"`
}

// CreateVehicleInput is the REST payload for adding a vehicle.
//
// IsDefault is a pointer so an absent field can mean "decide for me" — the
// first vehicle in an empty garage becomes the default on its own, and later
// ones do not. Sending true explicitly promotes this vehicle and demotes
// whichever held it.
type CreateVehicleInput struct {
	Name               string  `json:"name" binding:"required,max=100"`
	Make               *string `json:"make"                binding:"omitempty,max=100"`
	Model              *string `json:"model"               binding:"omitempty,max=100"`
	Year               *int    `json:"year"`
	Horsepower         *int    `json:"horsepower"`
	WeightLbs          *int    `json:"weight_lbs"`
	OtherModifications *string `json:"other_modifications" binding:"omitempty,max=5000"`
	IsDefault          *bool   `json:"is_default"`
}

// UpdateVehicleInput is a partial update: every field is optional and only
// those present are changed.
//
// IsDefault accepts true to promote this vehicle. It does not accept false —
// see VehicleService.UpdateVehicle — because demoting the only default would
// leave a garage with none, and there is no second vehicle named in the
// request to promote instead.
type UpdateVehicleInput struct {
	Name               *string `json:"name"                binding:"omitempty,max=100"`
	Make               *string `json:"make"                binding:"omitempty,max=100"`
	Model              *string `json:"model"               binding:"omitempty,max=100"`
	Year               *int    `json:"year"`
	Horsepower         *int    `json:"horsepower"`
	WeightLbs          *int    `json:"weight_lbs"`
	OtherModifications *string `json:"other_modifications" binding:"omitempty,max=5000"`
	IsDefault          *bool   `json:"is_default"`
}

// OptionalUUID is a JSON UUID field that can tell "absent" from "explicitly
// null". A plain *uuid.UUID cannot: both decode to nil.
//
// Sessions need the distinction. Omitting vehicle_id means "use my default
// car", which is the common case and what makes is_default worth having;
// sending null means "no car this time", which a driver must be able to say
// even while holding a default. With one nil for both, a driver with a
// default vehicle could never record a session without one.
type OptionalUUID struct {
	// Present is true when the key appeared in the JSON object at all,
	// including when its value was null.
	Present bool
	// Value is the parsed UUID, or nil when the field was null or absent.
	Value *uuid.UUID
}

// UnmarshalJSON records that the field was present and parses its value.
// An empty string is accepted as null: clients that bind an unset picker to
// "" should get "no vehicle" rather than a parse error.
func (o *OptionalUUID) UnmarshalJSON(data []byte) error {
	o.Present = true
	if s := string(data); s == "null" || s == `""` {
		o.Value = nil
		return nil
	}
	var id uuid.UUID
	if err := json.Unmarshal(data, &id); err != nil {
		return err
	}
	o.Value = &id
	return nil
}

// MarshalJSON emits the UUID, or null when there is none.
func (o OptionalUUID) MarshalJSON() ([]byte, error) {
	if o.Value == nil {
		return []byte("null"), nil
	}
	return json.Marshal(*o.Value)
}
