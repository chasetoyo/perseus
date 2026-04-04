package model

import (
	"database/sql/driver"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"
)

// Common errors used across repository, service, and handler layers.
var (
	ErrNotFound   = errors.New("resource not found")
	ErrConflict   = errors.New("resource conflict")
	ErrBadRequest = errors.New("invalid request")
)

// ErrorResponse represents a standard error payload.
type ErrorResponse struct {
	Error string `json:"error"`
}

type TrackType string

const (
	TrackTypeCar  TrackType = "car"
	TrackTypeKart TrackType = "kart"
	TrackTypeRC   TrackType = "rc"
)

// TrackTypeList represents a slice of TrackType values with DB serialization helpers.
type TrackTypeList []TrackType

// Scan implements sql.Scanner to decode PostgreSQL track_type[] columns.
func (t *TrackTypeList) Scan(src interface{}) error {
	var sa pq.StringArray
	if err := sa.Scan(src); err != nil {
		return err
	}
	result := make(TrackTypeList, len(sa))
	for i, v := range sa {
		result[i] = TrackType(v)
	}
	*t = result
	return nil
}

// Value implements driver.Valuer to encode TrackTypeList into PostgreSQL arrays.
func (t TrackTypeList) Value() (driver.Value, error) {
	if t == nil {
		return nil, nil
	}
	values := make([]string, len(t))
	for i, v := range t {
		values[i] = string(v)
	}
	return pq.StringArray(values).Value()
}

// TrackBounds holds the geographic bounding box of a track.
// Stored as four separate float8 columns for efficient viewport queries.
// Format: the NE and SW corners — north > south, east > west.
type TrackBounds struct {
	North float64 `json:"north"`
	East  float64 `json:"east"`
	South float64 `json:"south"`
	West  float64 `json:"west"`
}

// TrackCenter holds the geographic center point of a track.
type TrackCenter struct {
	Lat float64 `json:"lat"`
	Lng float64 `json:"lng"`
}

// User represents the users table.
type User struct {
	ID             uuid.UUID  `db:"id" json:"id"`
	FirebaseAuthID string     `db:"firebase_auth_id" json:"firebase_auth_id"`
	FirstName      string     `db:"first_name" json:"first_name"`
	LastName       string     `db:"last_name" json:"last_name"`
	Birthday       *time.Time `db:"birthday" json:"birthday,omitempty"`
	Gender         *string    `db:"gender" json:"gender,omitempty"`
	HeightCM       *float64   `db:"height_cm" json:"height_cm,omitempty"`
	WeightKG       *float64   `db:"weight_kg" json:"weight_kg,omitempty"`
	CreatedAt      time.Time  `db:"created_at" json:"created_at"`
	UpdatedAt      time.Time  `db:"updated_at" json:"updated_at"`
}

// CreateUserInput represents data required to create a user.
type CreateUserInput struct {
	FirebaseAuthID string   `json:"firebase_auth_id" binding:"required"`
	FirstName      string   `json:"first_name" binding:"required"`
	LastName       string   `json:"last_name" binding:"required"`
	Birthday       *string  `json:"birthday"`
	Gender         *string  `json:"gender"`
	HeightCM       *float64 `json:"height_cm"`
	WeightKG       *float64 `json:"weight_kg"`
}

// Track represents the tracks table.
// BoundsNorth/East/South/West and CenterLat/Lng are scanned from DB columns.
// Bounds and Center are derived fields populated after scanning.
type Track struct {
	ID          uuid.UUID     `db:"id" json:"id"`
	Name        string        `db:"name" json:"name"`
	LengthM     *int          `db:"length_m" json:"length_m,omitempty"`
	AltitudeM   *int          `db:"altitude_m" json:"altitude_m,omitempty"`
	Country     *string       `db:"country" json:"country,omitempty"`
	Official    bool          `db:"official" json:"official"`
	TrackType   *TrackType    `db:"track_type" json:"track_type,omitempty"`
	Types       TrackTypeList `db:"types" json:"types,omitempty"`
	UserID      *uuid.UUID    `db:"user_id" json:"user_id,omitempty"`
	BoundsNorth *float64      `db:"bounds_north" json:"-"`
	BoundsEast  *float64      `db:"bounds_east" json:"-"`
	BoundsSouth *float64      `db:"bounds_south" json:"-"`
	BoundsWest  *float64      `db:"bounds_west" json:"-"`
	CenterLat   *float64      `db:"center_lat" json:"-"`
	CenterLng   *float64      `db:"center_lng" json:"-"`
	Bounds      *TrackBounds  `db:"-" json:"bounds,omitempty"`
	Center      *TrackCenter  `db:"-" json:"center,omitempty"`
	CreatedAt   time.Time     `db:"created_at" json:"created_at"`
	UpdatedAt   time.Time     `db:"updated_at" json:"updated_at"`
}

// PopulateComputed builds the Bounds and Center response fields from flat DB columns.
// Call this after every sqlx scan.
func (t *Track) PopulateComputed() {
	if t.BoundsNorth != nil && t.BoundsEast != nil && t.BoundsSouth != nil && t.BoundsWest != nil {
		t.Bounds = &TrackBounds{
			North: *t.BoundsNorth,
			East:  *t.BoundsEast,
			South: *t.BoundsSouth,
			West:  *t.BoundsWest,
		}
	}
	if t.CenterLat != nil && t.CenterLng != nil {
		t.Center = &TrackCenter{Lat: *t.CenterLat, Lng: *t.CenterLng}
	}
}

// TrackConfig represents the track_configs table.
type TrackConfig struct {
	ID                    uuid.UUID        `db:"id" json:"id"`
	TrackID               uuid.UUID        `db:"track_id" json:"track_id"`
	Name                  string           `db:"name" json:"name"`
	IsDefault             bool             `db:"is_default" json:"is_default"`
	Official              bool             `db:"official" json:"official"`
	Deleted               bool             `db:"deleted" json:"deleted"`
	BridgeToGate          bool             `db:"bridge_to_gate" json:"bridge_to_gate"`
	HillClimb             bool             `db:"hill_climb" json:"hill_climb"`
	HillClimbWithoutStart bool             `db:"hill_climb_without_start" json:"hill_climb_without_start"`
	LengthM               *float32         `db:"length_m" json:"length_m,omitempty"`
	StartLine             *json.RawMessage `db:"start_line" json:"start_line,omitempty" swaggertype:"object"`
	SplitLines            *json.RawMessage `db:"split_lines" json:"split_lines,omitempty" swaggertype:"object"`
	FinishLine            *json.RawMessage `db:"finish_line" json:"finish_line,omitempty" swaggertype:"object"`
	Corners               *json.RawMessage `db:"corners" json:"corners,omitempty" swaggertype:"object"`
	SampleDrivingLine     *json.RawMessage `db:"sample_driving_line" json:"sample_driving_line,omitempty" swaggertype:"object"`
	CreatedBy             *uuid.UUID       `db:"created_by" json:"created_by,omitempty"`
	CreatedAt             time.Time        `db:"created_at" json:"created_at"`
	UpdatedAt             time.Time        `db:"updated_at" json:"updated_at"`
}

// TrackWithConfigs is an aggregate of a track and its configurations.
type TrackWithConfigs struct {
	Track   Track         `json:"track"`
	Configs []TrackConfig `json:"configs"`
}

// TrackListResponse wraps paginated track results.
type TrackListResponse struct {
	Tracks []Track `json:"tracks"`
	Limit  int     `json:"limit"`
	Offset int     `json:"offset"`
}

// CustomTokenExchangeResponse contains issued MQTT authentication tokens.
type CustomTokenExchangeResponse struct {
	LocalID   string `json:"localId"`
	IDToken   string `json:"idToken"`
	ExpiresIn string `json:"expiresIn"`
}

// CreateTrackInput is the payload to create a track.
// Only Name is required. Coordinates must be geographically valid if provided.
type CreateTrackInput struct {
	Name      string        `json:"name" binding:"required,max=255"`
	LengthM   *int          `json:"length_m"`
	AltitudeM *int          `json:"altitude_m"`
	Country   *string       `json:"country"`
	Official  *bool         `json:"official"`
	TrackType *TrackType    `json:"track_type"`
	Bounds    *TrackBounds  `json:"bounds"`
	Center    *TrackCenter  `json:"center"`
	Types     TrackTypeList `json:"types"`
}

// Sanitize trims whitespace on string fields.
func (i *CreateTrackInput) Sanitize() {
	i.Name = strings.TrimSpace(i.Name)
	if i.Country != nil {
		trimmed := strings.TrimSpace(*i.Country)
		i.Country = &trimmed
	}
}

// UpdateTrackInput is the partial-update payload for a track.
type UpdateTrackInput struct {
	Name      *string       `json:"name"`
	LengthM   *int          `json:"length_m"`
	AltitudeM *int          `json:"altitude_m"`
	Country   *string       `json:"country"`
	Official  *bool         `json:"official"`
	TrackType *TrackType    `json:"track_type"`
	Bounds    *TrackBounds  `json:"bounds"`
	Center    *TrackCenter  `json:"center"`
	Types     TrackTypeList `json:"types"`
}

// CreateTrackConfigInput is the payload to create a track configuration.
// Only Name is required; all geometry fields are optional.
type CreateTrackConfigInput struct {
	Name                  string           `json:"name" binding:"required,max=255"`
	IsDefault             *bool            `json:"is_default"`
	Official              *bool            `json:"official"`
	BridgeToGate          *bool            `json:"bridge_to_gate"`
	HillClimb             *bool            `json:"hill_climb"`
	HillClimbWithoutStart *bool            `json:"hill_climb_without_start"`
	LengthM               *float32         `json:"length_m"`
	StartLine             *json.RawMessage `json:"start_line" swaggertype:"object"`
	SplitLines            *json.RawMessage `json:"split_lines" swaggertype:"object"`
	FinishLine            *json.RawMessage `json:"finish_line" swaggertype:"object"`
	Corners               *json.RawMessage `json:"corners" swaggertype:"object"`
	SampleDrivingLine     *json.RawMessage `json:"sample_driving_line" swaggertype:"object"`
}

// Sanitize trims whitespace on string fields.
func (i *CreateTrackConfigInput) Sanitize() {
	i.Name = strings.TrimSpace(i.Name)
}

// UpdateTrackConfigInput is the partial-update payload for a track configuration.
type UpdateTrackConfigInput struct {
	Name                  *string          `json:"name"`
	IsDefault             *bool            `json:"is_default"`
	Official              *bool            `json:"official"`
	Deleted               *bool            `json:"deleted"`
	BridgeToGate          *bool            `json:"bridge_to_gate"`
	HillClimb             *bool            `json:"hill_climb"`
	HillClimbWithoutStart *bool            `json:"hill_climb_without_start"`
	LengthM               *float32         `json:"length_m"`
	StartLine             *json.RawMessage `json:"start_line" swaggertype:"object"`
	SplitLines            *json.RawMessage `json:"split_lines" swaggertype:"object"`
	FinishLine            *json.RawMessage `json:"finish_line" swaggertype:"object"`
	Corners               *json.RawMessage `json:"corners" swaggertype:"object"`
	SampleDrivingLine     *json.RawMessage `json:"sample_driving_line" swaggertype:"object"`
}

// TrackQueryParams represents filters for listing tracks.
type TrackQueryParams struct {
	Country     *string    `form:"country"`
	TrackType   *TrackType `form:"track_type"`
	Search      *string    `form:"search"`
	BoundsNorth *float64   `form:"bounds_north"`
	BoundsEast  *float64   `form:"bounds_east"`
	BoundsSouth *float64   `form:"bounds_south"`
	BoundsWest  *float64   `form:"bounds_west"`
	Limit       int        `form:"limit"`
	Offset      int        `form:"offset"`
}
