package model

import (
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
)

// Common errors used across repository, service, and handler layers.
var (
	ErrNotFound   = errors.New("resource not found")
	ErrConflict   = errors.New("resource conflict")
	ErrBadRequest = errors.New("invalid request")
)

// User represents the users table.
type User struct {
	ID              uuid.UUID `db:"id" json:"id"`
	FirebaseAuthID  string    `db:"firebase_auth_id" json:"firebase_auth_id"`
	FirstName       string    `db:"first_name" json:"first_name"`
	LastName        string    `db:"last_name" json:"last_name"`
	Birthday        *time.Time `db:"birthday" json:"birthday,omitempty"`
	Gender          *string    `db:"gender" json:"gender,omitempty"`
	HeightCM        *float64   `db:"height_cm" json:"height_cm,omitempty"`
	WeightKG        *float64   `db:"weight_kg" json:"weight_kg,omitempty"`
	CreatedAt       time.Time  `db:"created_at" json:"created_at"`
	UpdatedAt       time.Time  `db:"updated_at" json:"updated_at"`
}

// CreateUserInput represents data required to create a user.
type CreateUserInput struct {
	FirebaseAuthID string  `json:"firebase_auth_id" binding:"required"`
	FirstName      string  `json:"first_name" binding:"required"`
	LastName       string  `json:"last_name" binding:"required"`
	Birthday       *string `json:"birthday"`
	Gender         *string `json:"gender"`
	HeightCM       *float64 `json:"height_cm"`
	WeightKG       *float64 `json:"weight_kg"`
}

// Track represents the tracks table.
type Track struct {
	ID        uuid.UUID       `db:"id" json:"id"`
	Name      string          `db:"name" json:"name"`
	LengthM   *int            `db:"length_m" json:"length_m,omitempty"`
	AltitudeM *int            `db:"altitude_m" json:"altitude_m,omitempty"`
	Country   *string         `db:"country" json:"country,omitempty"`
	Official  bool            `db:"official" json:"official"`
	TrackType *string         `db:"track_type" json:"track_type,omitempty"`
	Bounds    json.RawMessage `db:"bounds" json:"bounds,omitempty"`
	Center    json.RawMessage `db:"center" json:"center,omitempty"`
	Types     []string        `db:"types" json:"types,omitempty"`
	CreatedAt time.Time       `db:"created_at" json:"created_at"`
	UpdatedAt time.Time       `db:"updated_at" json:"updated_at"`
}

// TrackConfig represents the track_configs table.
type TrackConfig struct {
	ID                       uuid.UUID       `db:"id" json:"id"`
	TrackID                  uuid.UUID       `db:"track_id" json:"track_id"`
	Name                     string          `db:"name" json:"name"`
	IsDefault                bool            `db:"is_default" json:"is_default"`
	Official                 bool            `db:"official" json:"official"`
	Deleted                  bool            `db:"deleted" json:"deleted"`
	BridgeToGate             bool            `db:"bridge_to_gate" json:"bridge_to_gate"`
	HillClimb                bool            `db:"hill_climb" json:"hill_climb"`
	HillClimbWithoutStart    bool            `db:"hill_climb_without_start" json:"hill_climb_without_start"`
	LengthM                  *float32        `db:"length_m" json:"length_m,omitempty"`
	StartLine                json.RawMessage `db:"start_line" json:"start_line,omitempty"`
	SplitLines               json.RawMessage `db:"split_lines" json:"split_lines,omitempty"`
	FinishLine               json.RawMessage `db:"finish_line" json:"finish_line,omitempty"`
	Corners                  json.RawMessage `db:"corners" json:"corners,omitempty"`
	SampleDrivingLine        json.RawMessage `db:"sample_driving_line" json:"sample_driving_line,omitempty"`
	CreatedAt                time.Time       `db:"created_at" json:"created_at"`
	UpdatedAt                time.Time       `db:"updated_at" json:"updated_at"`
}

// TrackWithConfigs is an aggregate of track and its configurations.
type TrackWithConfigs struct {
	Track   Track         `json:"track"`
	Configs []TrackConfig `json:"configs"`
}

// CreateTrackInput represents the payload to create a track.
type CreateTrackInput struct {
	Name      string          `json:"name" binding:"required"`
	LengthM   *int            `json:"length_m"`
	AltitudeM *int            `json:"altitude_m"`
	Country   *string         `json:"country"`
	Official  *bool           `json:"official"`
	TrackType *string         `json:"track_type"`
	Bounds    json.RawMessage `json:"bounds"`
	Center    json.RawMessage `json:"center"`
	Types     []string        `json:"types"`
}

// UpdateTrackInput represents partial update payload.
type UpdateTrackInput struct {
	Name      *string         `json:"name"`
	LengthM   *int            `json:"length_m"`
	AltitudeM *int            `json:"altitude_m"`
	Country   *string         `json:"country"`
	Official  *bool           `json:"official"`
	TrackType *string         `json:"track_type"`
	Bounds    *json.RawMessage `json:"bounds"`
	Center    *json.RawMessage `json:"center"`
	Types     []string        `json:"types"`
}

// CreateTrackConfigInput represents track config creation payload.
type CreateTrackConfigInput struct {
	Name                  string          `json:"name" binding:"required"`
	IsDefault             *bool           `json:"is_default"`
	Official              *bool           `json:"official"`
	BridgeToGate          *bool           `json:"bridge_to_gate"`
	HillClimb             *bool           `json:"hill_climb"`
	HillClimbWithoutStart *bool           `json:"hill_climb_without_start"`
	LengthM               *float32        `json:"length_m"`
	StartLine             json.RawMessage `json:"start_line"`
	SplitLines            json.RawMessage `json:"split_lines"`
	FinishLine            json.RawMessage `json:"finish_line"`
	Corners               json.RawMessage `json:"corners"`
	SampleDrivingLine     json.RawMessage `json:"sample_driving_line"`
}

// UpdateTrackConfigInput represents partial update for a track config.
type UpdateTrackConfigInput struct {
	Name                  *string         `json:"name"`
	IsDefault             *bool           `json:"is_default"`
	Official              *bool           `json:"official"`
	Deleted               *bool           `json:"deleted"`
	BridgeToGate          *bool           `json:"bridge_to_gate"`
	HillClimb             *bool           `json:"hill_climb"`
	HillClimbWithoutStart *bool           `json:"hill_climb_without_start"`
	LengthM               *float32        `json:"length_m"`
	StartLine             *json.RawMessage `json:"start_line"`
	SplitLines            *json.RawMessage `json:"split_lines"`
	FinishLine            *json.RawMessage `json:"finish_line"`
	Corners               *json.RawMessage `json:"corners"`
	SampleDrivingLine     *json.RawMessage `json:"sample_driving_line"`
}

// TrackQueryParams represents filters for listing tracks.
type TrackQueryParams struct {
	Country   *string `form:"country"`
	State     *string `form:"state"`
	City      *string `form:"city"`
	TrackType *string `form:"track_type"`
	Limit     int     `form:"limit"`
	Offset    int     `form:"offset"`
}
