package model

import (
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"
)

// Common errors used across repository, service, and handler layers.
var (
	ErrNotFound       = errors.New("resource not found")
	ErrConflict       = errors.New("resource conflict")
	ErrBadRequest     = errors.New("invalid request")
	ErrNotImplemented = errors.New("not implemented")
	ErrForbidden      = errors.New("forbidden")
	ErrBusy           = errors.New("server busy")
	ErrDeleted        = errors.New("resource deleted")
	// ErrLocked rejects an edit to a track or layout that sessions have been
	// timed against. Its timing lines are what those laps were measured
	// with, so changing them would silently change what every lap time on
	// it means. Distinct from ErrConflict so a client can say "this layout is
	// locked" rather than a generic clash.
	ErrLocked = errors.New("resource locked")

	// ErrDeviceTypeConflict is the account already holding a device of this
	// type, or another GPS device when this is one, as opposed to ErrConflict, which for devices means the hardware
	// itself is paired somewhere — possibly to someone else.
	//
	// Two different problems with two different fixes: one is solved by
	// unpairing your own device, the other cannot be solved by this user at
	// all. Collapsing them into one 409 leaves the app unable to say which.
	ErrDeviceTypeConflict = errors.New("device type already paired")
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

// User represents the users table — a pure Firebase ↔ internal UUID identity mapping.
type User struct {
	ID             uuid.UUID  `db:"id"               json:"id"`
	FirebaseAuthID string     `db:"firebase_auth_id" json:"firebase_auth_id"`
	Deleted        bool       `db:"deleted"          json:"deleted"`
	DeletedAt      *time.Time `db:"deleted_at"       json:"deleted_at,omitempty"`
	CreatedAt      time.Time  `db:"created_at"       json:"created_at"`
	UpdatedAt      time.Time  `db:"updated_at"       json:"updated_at"`
}

// CreateUserInput is the payload sent by the GCF on user creation.
type CreateUserInput struct {
	FirebaseAuthID string `json:"firebase_auth_id" binding:"required"`
}

// Profile represents the profiles table — user-supplied personal data.
type Profile struct {
	ID              uuid.UUID  `db:"id"                json:"id"`
	UserID          uuid.UUID  `db:"user_id"           json:"user_id"`
	FirstName       string     `db:"first_name"        json:"first_name"`
	LastName        string     `db:"last_name"         json:"last_name"`
	Username        string     `db:"username"          json:"username"`
	Birthday        *time.Time `db:"birthday"          json:"birthday,omitempty"`
	Gender          *string    `db:"gender"            json:"gender,omitempty"`
	HeightCM        *float64   `db:"height_cm"         json:"height_cm,omitempty"`
	WeightKG        *float64   `db:"weight_kg"         json:"weight_kg,omitempty"`
	ProfilePhotoURL *string    `db:"profile_photo_url" json:"profile_photo_url,omitempty"`
	CreatedAt       time.Time  `db:"created_at"        json:"created_at"`
	UpdatedAt       time.Time  `db:"updated_at"        json:"updated_at"`
}

// CreateProfileInput is the payload to create a user profile.
type CreateProfileInput struct {
	FirstName string   `json:"first_name" binding:"required,max=100"`
	LastName  string   `json:"last_name"  binding:"required,max=100"`
	Username  string   `json:"username"   binding:"required,min=3,max=30"`
	Birthday  *string  `json:"birthday"   binding:"omitempty,max=10"`
	Gender    *string  `json:"gender"     binding:"omitempty,max=10"` // gender column is varchar(10)
	HeightCM  *float64 `json:"height_cm"  binding:"omitempty,gte=0,lte=300"`
	WeightKG  *float64 `json:"weight_kg"  binding:"omitempty,gte=0,lte=700"`
}

// UpdateProfileInput is a partial-update payload for a profile (photo excluded).
type UpdateProfileInput struct {
	FirstName *string  `json:"first_name" binding:"omitempty,max=100"`
	LastName  *string  `json:"last_name"  binding:"omitempty,max=100"`
	Username  *string  `json:"username"   binding:"omitempty,min=3,max=30"`
	Birthday  *string  `json:"birthday"   binding:"omitempty,max=10"`
	Gender    *string  `json:"gender"     binding:"omitempty,max=10"` // gender column is varchar(10)
	HeightCM  *float64 `json:"height_cm"  binding:"omitempty,gte=0,lte=300"`
	WeightKG  *float64 `json:"weight_kg"  binding:"omitempty,gte=0,lte=700"`
}

// UpdateProfilePhotoInput carries the new profile photo URL. The handler also
// restricts the scheme to http or https, which the "url" tag does not.
type UpdateProfilePhotoInput struct {
	ProfilePhotoURL string `json:"profile_photo_url" binding:"required,url,max=2048"`
}

// ── Devices ───────────────────────────────────────────────────────────────────

// DeviceType identifies a supported piece of hardware a user can pair.
//
// Int-coded starting from 1, not a native Postgres ENUM: an ENUM only gives
// ordered labels, and the client needs stable integers to send over the wire.
// The valid set is enforced again by a CHECK constraint on the devices table —
// this is the client-side half of that same contract.
type DeviceType int16

const (
	DeviceTypeRaceBoxMini DeviceType = 1
	DeviceTypeVeepeak     DeviceType = 2
	DeviceTypeDragy       DeviceType = 3
)

// IsValid reports whether t is one of the supported device types.
func (t DeviceType) IsValid() bool {
	switch t {
	case DeviceTypeRaceBoxMini, DeviceTypeVeepeak, DeviceTypeDragy:
		return true
	default:
		return false
	}
}

// Device represents the devices table: hardware a user has paired with the app.
//
// MacAddress is the stable identifier the client could observe for the
// hardware, and is globally unique because it names a physical device rather
// than a per-user label. It holds a real MAC where the client can obtain one,
// which is not everywhere: iOS does not expose a peripheral's MAC, so it may
// instead hold a device-published serial or a CoreBluetooth UUID. See
// normalizeMacAddress in internal/service/device_service.go for the full
// resolution order.
type Device struct {
	ID         uuid.UUID  `db:"id"          json:"id"`
	UserID     uuid.UUID  `db:"user_id"     json:"user_id"`
	DeviceType DeviceType `db:"device_type" json:"device_type"`
	DeviceName string     `db:"device_name" json:"device_name"`
	MacAddress string     `db:"mac_address" json:"mac_address"`
	CreatedAt  time.Time  `db:"created_at"  json:"created_at"`
	UpdatedAt  time.Time  `db:"updated_at"  json:"updated_at"`
}

// CreateDeviceInput is the REST payload for pairing a new device.
//
// DeviceType has binding:"required" safely: unlike a field such as
// elapsed_s where zero is a legitimate value, no device type is ever 0, so
// rejecting an absent/zero value here is correct rather than the Go
// zero-value-as-absent trap.
type CreateDeviceInput struct {
	DeviceType DeviceType `json:"device_type" binding:"required"`
	DeviceName string     `json:"device_name" binding:"required,max=100"`
	MacAddress string     `json:"mac_address" binding:"required,max=64"`
}

// UpdateDeviceInput is a partial update. Every field optional; only the ones
// present are changed. Not called by the app itself — see device_handler.go.
type UpdateDeviceInput struct {
	DeviceType *DeviceType `json:"device_type"`
	DeviceName *string     `json:"device_name" binding:"omitempty,max=100"`
	MacAddress *string     `json:"mac_address" binding:"omitempty,max=64"`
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
	Deleted     bool          `db:"deleted"    json:"deleted"`
	DeletedAt   *time.Time    `db:"deleted_at" json:"deleted_at,omitempty"`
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

	// Direction is which way the layout is driven: "cw" or "ccw". Derived by the
	// database (a generated column) from the order of Corners or, on a user-made
	// layout without them, of sample_driving_line, so it cannot be set or drift.
	// Absent when neither says, as on an open road: unknown is not the same as
	// either direction. A curated sample_driving_line is never read for this: its
	// point order does not follow the lap.
	Direction *string `db:"direction" json:"direction,omitempty" enums:"cw,ccw"`

	// GeometrySource is where the geometry came from: seed, osm, derived or
	// user. Server-assigned — a client cannot claim its submission is curated
	// data, which is the whole point of recording it.
	GeometrySource     string     `db:"geometry_source" json:"geometry_source"`
	GeometryVerifiedAt *time.Time `db:"geometry_verified_at" json:"geometry_verified_at,omitempty"`
	GeometryVerifiedBy *uuid.UUID `db:"geometry_verified_by" json:"geometry_verified_by,omitempty"`

	CreatedBy *uuid.UUID `db:"created_by" json:"created_by,omitempty"`
	CreatedAt time.Time  `db:"created_at" json:"created_at"`
	UpdatedAt time.Time  `db:"updated_at" json:"updated_at"`

	// HasSessions reports whether any (non-deleted) session has been timed
	// on this layout. Computed, not stored. A layout with sessions is locked
	// against edits — see trackService.UpdateTrackConfig — and the app reads
	// this to show the lock before a driver tries. Never omitted: Go drops a
	// false bool under omitempty, and "absent" must not read as "unknown".
	HasSessions bool `db:"has_sessions" json:"has_sessions"`
}

// Values for TrackConfig.Direction.
const (
	DirectionClockwise        = "cw"
	DirectionCounterClockwise = "ccw"
)

// Geometry provenance values for TrackConfig.GeometrySource.
const (
	GeometrySourceSeed    = "seed"
	GeometrySourceOSM     = "osm"
	GeometrySourceDerived = "derived"
	GeometrySourceUser    = "user"
)

// TrackWithConfigs is an aggregate of a track and its configurations.
type TrackWithConfigs struct {
	Track   Track         `json:"track"`
	Configs []TrackConfig `json:"configs"`
}

// TrackListResponse wraps paginated track results with embedded configurations.
type TrackListResponse struct {
	Tracks []TrackWithConfigs `json:"tracks"`
	Limit  int                `json:"limit"`
	Offset int                `json:"offset"`
}

// CustomTokenExchangeResponse contains issued MQTT authentication tokens.
type CustomTokenExchangeResponse struct {
	UserID      string `json:"user_id"`
	AccessToken string `json:"access_token"`
	ExpiresIn   string `json:"expires_in"`
	TokenType   string `json:"token_type"`
}

// CreateTrackInput is the payload to create a track.
// Only Name is required. Coordinates must be geographically valid if provided.
type CreateTrackInput struct {
	Name      string        `json:"name" binding:"required,max=255"`
	LengthM   *int          `json:"length_m"`
	AltitudeM *int          `json:"altitude_m"`
	Country   *string       `json:"country" binding:"omitempty,max=100"`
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
	Name      *string       `json:"name" binding:"omitempty,max=255"`
	LengthM   *int          `json:"length_m"`
	AltitudeM *int          `json:"altitude_m"`
	Country   *string       `json:"country" binding:"omitempty,max=100"`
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
	Name                  *string          `json:"name" binding:"omitempty,max=255"`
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
	Country      *string    `form:"country" binding:"omitempty,max=100"`
	TrackType    *TrackType `form:"track_type"`
	Name         *string    `form:"name" binding:"omitempty,max=100"`
	UpdatedAfter *time.Time `form:"updated_after"`
	Limit        int        `form:"limit" binding:"min=0"`
	Offset       int        `form:"offset" binding:"min=0"`
}

// ── Auth input DTOs ────────────────────────────────────────────────────────────────

// LoginRequest represents a login request with either email/password or custom token.
type LoginRequest struct {
	Username string `json:"username,omitempty" form:"username" binding:"omitempty,email"`
	Password string `json:"password,omitempty" form:"password" binding:"omitempty,min=6"`
	Token    string `json:"token,omitempty" form:"token" binding:"omitempty,min=1"`
}

// FirebaseSignInRequest is the payload sent to Firebase Identity Toolkit.
type FirebaseSignInRequest struct {
	Email             string `json:"email"`
	Password          string `json:"password,omitempty"`
	Token             string `json:"token,omitempty"`
	ReturnSecureToken bool   `json:"returnSecureToken"`
}

// FirebaseSignInResponse is the response from Firebase Identity Toolkit.
type FirebaseSignInResponse struct {
	LocalID      string `json:"localId"`
	Email        string `json:"email"`
	IDToken      string `json:"idToken"`
	RefreshToken string `json:"refreshToken"`
	ExpiresIn    string `json:"expiresIn"`
	Registered   bool   `json:"registered"`
}

// ── Telemetry domain ────────────────────────────────────────────────────────

// SessionStatus represents the lifecycle state of a session.
type SessionStatus string

const (
	SessionStatusStaging    SessionStatus = "staging"
	SessionStatusActive     SessionStatus = "active"
	SessionStatusClosed     SessionStatus = "closed"
	SessionStatusHistorical SessionStatus = "historical"
)

// SessionType categorizes the kind of driving a session records. The driver
// chooses it up front, before the session starts — it is not inferred from
// whether a track config is attached, because hill_climb and drag are
// point-to-point disciplines that may never reference the track catalogue at
// all, and free_drive is defined by carrying no lap-timing expectations even
// when it happens to have a track_config_id.
type SessionType string

const (
	SessionTypeCircuit   SessionType = "circuit"
	SessionTypeHillClimb SessionType = "hill_climb"
	SessionTypeFreeDrive SessionType = "free_drive"
	SessionTypeDrag      SessionType = "drag"
)

// IsValid reports whether t is one of the known session types.
func (t SessionType) IsValid() bool {
	switch t {
	case SessionTypeCircuit, SessionTypeHillClimb, SessionTypeFreeDrive, SessionTypeDrag:
		return true
	default:
		return false
	}
}

// Session represents a single track-visit recording.
type Session struct {
	ID            uuid.UUID  `db:"id"              json:"id"`
	UserID        uuid.UUID  `db:"user_id"         json:"user_id"`
	TrackConfigID *uuid.UUID `db:"track_config_id" json:"track_config_id,omitempty"`
	// VehicleID is the car this session was run in, or nil for a session
	// recorded without one.
	VehicleID   *uuid.UUID    `db:"vehicle_id"      json:"vehicle_id,omitempty"`
	SessionType SessionType   `db:"session_type"    json:"session_type"`
	Status      SessionStatus `db:"status"          json:"status"`
	StartedAt   time.Time     `db:"started_at"      json:"started_at"`
	EndedAt     *time.Time    `db:"ended_at"        json:"ended_at,omitempty"`
	UploadID    *string       `db:"upload_id"       json:"upload_id,omitempty"`

	// AccelRotationRad is the rotation, in radians, that takes the device's
	// accelerometer frame to the vehicle's: applying it makes accel_x
	// longitudinal and accel_y lateral. Derived per session by correlating
	// the accelerometer against GPS-derived acceleration, and stored rather
	// than applied silently so a low-confidence fit stays auditable.
	// AccelRotationConfidence is the Pearson correlation of the fit, 0–1.
	// Both nil when no fit was possible.
	AccelRotationRad        *float64 `db:"accel_rotation_rad"        json:"accel_rotation_rad,omitempty"`
	AccelRotationConfidence *float64 `db:"accel_rotation_confidence" json:"accel_rotation_confidence,omitempty"`

	// SummaryStatus is where the session's analysis job stands: pending,
	// processing, ready or failed. SummaryAttempts counts failed runs.
	SummaryStatus   string `db:"summary_status"   json:"summary_status"`
	SummaryAttempts int    `db:"summary_attempts" json:"summary_attempts"`

	// IsPersonalBest marks the driver's best session at its layout, in any
	// vehicle: the one with the quickest clean lap, or the earliest session
	// when none has a clean lap. Every layout with a session has exactly one;
	// a session with no layout is never one.
	IsPersonalBest bool `db:"is_personal_best" json:"is_personal_best"`

	// Summary is the brief a list row needs, joined in by the list and change
	// feed endpoints; nil until the session has been summarised.
	Summary *SessionSummaryBrief `db:"-" json:"summary,omitempty"`

	CreatedAt time.Time  `db:"created_at" json:"created_at"`
	UpdatedAt time.Time  `db:"updated_at"      json:"updated_at"`
	Deleted   bool       `db:"deleted"         json:"deleted"`
	DeletedAt *time.Time `db:"deleted_at"      json:"deleted_at,omitempty"`
}

// LapBounds is the first and last sample timestamp recorded for one lap.
type LapBounds struct {
	StartedAt time.Time
	EndedAt   time.Time
}

// LapQuality labels how representative a lap is of the driver's actual pace.
// Analysis that compares laps to each other — consistency, pace, theoretical
// best — must look only at LapQualityClean.
const (
	// LapQualityUnclassified is a lap the classifier has not seen. It is
	// deliberately distinct from "clean": not yet judged is not the same as
	// judged good.
	LapQualityUnclassified = "unclassified"
	// LapQualityClean is a representative flying lap.
	LapQualityClean = "clean"
	// LapQualityOut is an out-lap — lap 0, or one starting from rest.
	LapQualityOut = "out"
	// LapQualityIn is a lap never closed by a finish-line crossing, i.e.
	// whatever happened between the last crossing and the timer stopping.
	LapQualityIn = "in"
	// LapQualityTraffic is a lap lost to something other than the driver.
	LapQualityTraffic = "traffic"
	// LapQualityIncident is a spin, an off, or a similar sudden loss.
	LapQualityIncident = "incident"
	// LapQualityInvalid is a lap whose telemetry cannot be trusted.
	LapQualityInvalid = "invalid"
)

// Why a lap is invalid. Clients pick their own wording from these, so a value
// is never renamed or reused.
const (
	LapReasonTooFewSamples   = "too_few_samples"
	LapReasonPoorGPSAccuracy = "poor_gps_accuracy"
	LapReasonLowSampleRate   = "low_sample_rate"
	LapReasonShortDistance   = "short_distance"
	LapReasonGPSLostAtLine   = "gps_lost_at_line"
)

// Lap represents one lap within a session.
type Lap struct {
	ID         uuid.UUID  `db:"id"          json:"id"`
	SessionID  uuid.UUID  `db:"session_id"  json:"session_id"`
	LapNumber  int        `db:"lap_number"  json:"lap_number"`
	StartedAt  time.Time  `db:"started_at"  json:"started_at"`
	EndedAt    *time.Time `db:"ended_at"    json:"ended_at,omitempty"`
	DurationMS *int       `db:"duration_ms" json:"duration_ms,omitempty"`

	// Quality is one of the LapQuality constants; QualityReason is a short
	// human-readable explanation of how the classifier reached it.
	Quality       string  `db:"quality"        json:"quality"`
	QualityReason *string `db:"quality_reason" json:"quality_reason,omitempty"`
	// QualityReasonCode is a LapReason constant, set on invalid laps only.
	QualityReasonCode *string `db:"quality_reason_code" json:"quality_reason_code,omitempty"`

	CreatedAt time.Time `db:"created_at" json:"created_at"`
}

// IsClean reports whether the lap is safe to compare against other laps.
func (l Lap) IsClean() bool { return l.Quality == LapQualityClean }

// TelemetrySample is one device data point within a session.
type TelemetrySample struct {
	ID        uuid.UUID        `db:"id"          json:"id"`
	SessionID uuid.UUID        `db:"session_id"  json:"session_id"`
	LapID     *uuid.UUID       `db:"lap_id"      json:"lap_id,omitempty"`
	ElapsedS  float64          `db:"elapsed_s"   json:"elapsed_s"`
	LapNumber *int             `db:"lap_number"  json:"lap_number,omitempty"`
	GPSUpdate bool             `db:"gps_update"  json:"gps_update"`
	GPSDelayS float64          `db:"gps_delay_s" json:"gps_delay_s"`
	AccuracyM float64          `db:"accuracy_m"  json:"accuracy_m"`
	Lat       float64          `db:"lat"         json:"lat"`
	Lng       float64          `db:"lng"         json:"lng"`
	AltitudeM float64          `db:"altitude_m"  json:"altitude_m"`
	SpeedMPH  float64          `db:"speed_mph"   json:"speed_mph"`
	Heading   float64          `db:"heading"     json:"heading"`
	AccelX    float64          `db:"accel_x"     json:"accel_x"`
	AccelY    float64          `db:"accel_y"     json:"accel_y"`
	AccelZ    float64          `db:"accel_z"     json:"accel_z"`
	OBDUpdate bool             `db:"obd_update"  json:"obd_update"`
	OBD       *json.RawMessage `db:"obd"         json:"obd,omitempty"  swaggertype:"object"`

	// DistanceM is how far along the config's racing line this sample sits,
	// in metres from the start line. Nil when the config has no driving line
	// to project onto. Comparing two laps by time is meaningless once they
	// diverge; comparing them by distance is what every overlay is made of.
	DistanceM *float64 `db:"distance_m" json:"distance_m,omitempty"`

	RecordedAt time.Time `db:"recorded_at" json:"recorded_at"`
}

// ConfigGeometry is the geometry a track config offers the analysis layer.
// Every field is independently optional: most seeded configs have none of it,
// and each analysis stage degrades on its own rather than the set failing
// together.
type ConfigGeometry struct {
	DrivingLine *json.RawMessage `db:"sample_driving_line"`
	SplitLines  *json.RawMessage `db:"split_lines"`
	Corners     *json.RawMessage `db:"corners"`
	StartLine   *json.RawMessage `db:"start_line"`
}

// Sources a segmentation can be derived from, recorded so a client can tell an
// authored split from an inferred one.
const (
	// SegmentSourceSplitLines is the config's authored split_lines — the
	// driver's or the track's own sector boundaries.
	SegmentSourceSplitLines = "split_lines"
	// SegmentSourceCorners is derived: boundaries placed at the midpoints
	// between detected corners, so each segment holds exactly one corner.
	SegmentSourceCorners = "corners"
)

// LapSegment is one lap's time and behaviour through one segment of the lap.
//
// EntryOffsetMS and DurationMS are measured from boundary crossings
// interpolated between samples, not from the samples themselves, so a segment
// time does not quantise to the device's sample interval.
type LapSegment struct {
	ID            uuid.UUID `db:"id"            json:"id"`
	LapID         uuid.UUID `db:"lap_id"        json:"lap_id"`
	SessionID     uuid.UUID `db:"session_id"    json:"session_id"`
	SegmentIndex  int       `db:"segment_index" json:"segment_index"`
	EntryOffsetMS int       `db:"entry_offset_ms" json:"entry_offset_ms"`
	DurationMS    int       `db:"duration_ms"     json:"duration_ms"`

	EntrySpeedMPH *float64 `db:"entry_speed_mph" json:"entry_speed_mph,omitempty"`
	MinSpeedMPH   *float64 `db:"min_speed_mph"   json:"min_speed_mph,omitempty"`
	ExitSpeedMPH  *float64 `db:"exit_speed_mph"  json:"exit_speed_mph,omitempty"`
	MaxLatG       *float64 `db:"max_lat_g"       json:"max_lat_g,omitempty"`
	MaxBrakeG     *float64 `db:"max_brake_g"     json:"max_brake_g,omitempty"`

	CreatedAt time.Time `db:"created_at" json:"created_at"`

	// LapNumber is joined from laps for read endpoints; it is not stored on
	// this table. Zero when the row was not read through a joining query.
	LapNumber int `db:"lap_number" json:"lap_number,omitempty"`
}

// SegmentOpportunity ranks how much time a driver is leaving in one segment,
// measured against their own best there rather than against anyone else.
//
// The gap is median-minus-best, not mean-minus-best: the median is what the
// driver actually does most laps, so the gap is the time they would recover by
// repeating a lap they have already driven.
type SegmentOpportunity struct {
	SegmentIndex int `json:"segment_index"`
	// BestMS is the quickest clean-lap time through this segment, and
	// BestLapID and BestLapNumber identify the lap that set it.
	BestMS        int       `json:"best_ms"`
	BestLapID     uuid.UUID `json:"best_lap_id"`
	BestLapNumber int       `json:"best_lap_number"`
	MedianMS      int       `json:"median_ms"`
	// LossMS is MedianMS - BestMS: the time available in this segment.
	LossMS int `json:"loss_ms"`
	// LapCount is how many clean laps this segment was timed on. A ranking
	// built on two laps deserves less trust than one built on twelve.
	LapCount int `json:"lap_count"`
}

// SessionSegmentsResponse is the lap x segment matrix for one session.
type SessionSegmentsResponse struct {
	SessionID uuid.UUID `json:"session_id"`
	// SegmentCount is the number of segments the lap was divided into;
	// SegmentSource is one of the SegmentSource constants. Empty and zero
	// when the config carried no geometry to segment on.
	SegmentCount  int          `json:"segment_count"`
	SegmentSource string       `json:"segment_source,omitempty"`
	Segments      []LapSegment `json:"segments"`
}

// SessionOpportunitiesResponse is the ranked time-loss list for one session.
type SessionOpportunitiesResponse struct {
	SessionID uuid.UUID `json:"session_id"`
	// CleanLapCount is how many laps the ranking was computed over, and
	// TheoreticalBestMS the sum of the best segment times across them.
	CleanLapCount     int                  `json:"clean_lap_count"`
	TheoreticalBestMS *int                 `json:"theoretical_best_ms,omitempty"`
	BestLapMS         *int                 `json:"best_lap_ms,omitempty"`
	SegmentSource     string               `json:"segment_source,omitempty"`
	Opportunities     []SegmentOpportunity `json:"opportunities"`
}

// Score version identifiers. A row records which scorer produced it so that
// clients and recalibration work can tell generations of scores apart.
const (
	// ScoreVersionLegacy is the pre-v1.5 scorer: fixed 85 mph performance
	// reference, sample-rate-dependent handling, and 5.0 defaults.
	ScoreVersionLegacy = 1
	// ScoreVersionV15 is the v1.5 scorer: no fabricated defaults, jerk
	// normalised by elapsed time, no absolute speed reference.
	ScoreVersionV15 = 2
	// ScoreVersionV2 is the v2 scorer: Pace against the driver's own
	// benchmark, Consistency on rMAD, Control on the friction circle,
	// Improvement on a robust trend, and confidence as a first-class output.
	ScoreVersionV2 = 3
	// ScoreVersionV3 is the v3 scorer: Consistency measured around the lap-time
	// trend, Control on clean-lap samples, Execution (best lap vs theoretical
	// best) added, and Improvement reported but unweighted.
	ScoreVersionV3 = 4
	// ScoreVersionV4 is the v4 scorer: Improvement counts only the part of the
	// lap-time trend that stands out from lap-to-lap variation.
	ScoreVersionV4 = 5
	// ScoreVersionV5 is the v5 scorer: no score at all below three clean laps,
	// where Pace and Control used to be computed from one or two.
	ScoreVersionV5 = 6
)

// Rungs of the Pace reference ladder, recorded on the summary so a client can
// say what the score was measured against rather than showing a bare number.
const (
	// PaceReferencePersonalBestVehicle is the driver's own best clean lap at
	// this track configuration in this same vehicle. The only comparison with
	// no assumptions in it at all.
	PaceReferencePersonalBestVehicle = "personal_best_vehicle"
	// PaceReferencePersonalBestScaled is their best at this configuration in a
	// different vehicle, adjusted for the power-to-weight difference between
	// the two. An estimate, and labelled as one.
	PaceReferencePersonalBestScaled = "personal_best_scaled"
)

// Reasons a sub-score could not be computed. Stored in
// SessionSummary.ScoreReasons keyed by the score's JSON field name.
const (
	// ReasonInsufficientLaps means too few scorable laps to say anything.
	ReasonInsufficientLaps = "insufficient_laps"
	// ReasonInsufficientSamples means too few usable telemetry samples.
	ReasonInsufficientSamples = "insufficient_samples"
	// ReasonNoReference means no benchmark exists to score against. Pace
	// gains one when personal bests land (plan F8); until then performance
	// has nothing honest to compare against.
	ReasonNoReference = "no_reference"
	// ReasonNoSegments means the layout has no segments, so no theoretical
	// best exists for Execution to compare the best lap against.
	ReasonNoSegments = "no_segments"
	// ReasonNoSubscores means every sub-score was null, so the weighted
	// overall has no inputs.
	ReasonNoSubscores = "no_subscores"
	// ReasonNotScoredFreeDrive means the session is a free drive, which is
	// measured but never scored: there is no lap or benchmark to judge it by.
	ReasonNotScoredFreeDrive = "not_scored_free_drive"
	// ReasonNoLaps means the session recorded no laps at all, which is the
	// defining shape of a free drive rather than a defect. Pace, Consistency
	// and Improvement are all undefined without laps; Control is not.
	ReasonNoLaps = "no_laps"
	// ReasonLowConfidence means sub-scores were computed but the inputs
	// underneath them — too few clean laps, poor GPS, a slow sample rate —
	// cannot support an overall figure. Reporting one anyway would dress up a
	// guess as a measurement.
	ReasonLowConfidence = "low_confidence"
	// ReasonNoGripEnvelope means the accelerometer data does not describe a
	// usable friction circle: too few samples, or every one of them at rest.
	ReasonNoGripEnvelope = "no_grip_envelope"
)

// ScoreReasons explains, per sub-score, why it is null. Keys are the score's
// JSON field name (e.g. "score_consistency"); values are one of the Reason
// constants above. Stored as JSONB.
type ScoreReasons map[string]string

// Value implements driver.Valuer, encoding the map as JSONB. A nil or empty
// map stores SQL NULL rather than an empty object.
func (r ScoreReasons) Value() (driver.Value, error) {
	if len(r) == 0 {
		return nil, nil
	}
	b, err := json.Marshal(map[string]string(r))
	if err != nil {
		return nil, fmt.Errorf("marshal score reasons: %w", err)
	}
	return b, nil
}

// Scan implements sql.Scanner for JSONB (and SQL NULL) input.
func (r *ScoreReasons) Scan(src any) error {
	if src == nil {
		*r = nil
		return nil
	}
	var b []byte
	switch v := src.(type) {
	case []byte:
		b = v
	case string:
		b = []byte(v)
	default:
		return fmt.Errorf("scan score reasons: unsupported type %T", src)
	}
	m := make(map[string]string)
	if err := json.Unmarshal(b, &m); err != nil {
		return fmt.Errorf("unmarshal score reasons: %w", err)
	}
	*r = m
	return nil
}

// SessionSummary holds computed stats for a closed session.
//
// Every score field is nullable and genuinely null when it could not be
// computed — never a neutral placeholder. ScoreReasons carries the reason for
// each null, and ScoreVersion pins the scorer that produced the row.
type SessionSummary struct {
	ID               uuid.UUID        `db:"id"                json:"id"`
	SessionID        uuid.UUID        `db:"session_id"        json:"session_id"`
	BestLapMS        *int             `db:"best_lap_ms"       json:"best_lap_ms,omitempty"`
	AvgLapMS         *int             `db:"avg_lap_ms"        json:"avg_lap_ms,omitempty"`
	TopSpeedMPH      *float64         `db:"top_speed_mph"     json:"top_speed_mph,omitempty"`
	LapCount         *int             `db:"lap_count"         json:"lap_count,omitempty"`
	TotalTimeMS      *int             `db:"total_time_ms"     json:"total_time_ms,omitempty"`
	TopAccelG        *float64         `db:"top_accel_g"       json:"top_accel_g,omitempty"`
	SectorTimesMS    *json.RawMessage `db:"sector_times_ms"   json:"sector_times_ms,omitempty" swaggertype:"object"`
	ScoreConsistency *float64         `db:"score_consistency" json:"score_consistency,omitempty"`
	// ScoreExecution is how near the best clean lap came to the theoretical
	// best (the sum of best segment times), 0-10.
	ScoreExecution *float64     `db:"score_execution" json:"score_execution,omitempty"`
	ScoreOverall   *float64     `db:"score_overall"     json:"score_overall,omitempty"`
	ScoreVersion   int          `db:"score_version"     json:"score_version"`
	ScoreReasons   ScoreReasons `db:"score_reasons"     json:"score_reasons,omitempty" swaggertype:"object"`

	// ScoreHandling is the last deprecated v1.5 field. ScoreControl supersedes
	// it and is what a client should read; it keeps being written for one
	// release so the app can migrate without a flag day, and is dropped once it
	// has. Its counterpart ScorePerformance is already gone — it had held a
	// literal null since Phase 0, so there was nothing for a client to migrate
	// off, and ScorePace is its honest replacement.
	//
	// Deprecated: read ScoreControl instead.
	ScoreHandling *float64 `db:"score_handling"    json:"score_handling,omitempty"`

	// ScorePace measures the session's best clean lap against the driver's own
	// benchmark at this configuration; ScoreControl how much of the available
	// grip was used and how smoothly; ScoreImprovement whether the driver got
	// faster across the session. All null when their inputs are missing, with
	// the reason in ScoreReasons.
	ScorePace        *float64 `db:"score_pace"        json:"score_pace,omitempty"`
	ScoreControl     *float64 `db:"score_control"     json:"score_control,omitempty"`
	ScoreImprovement *float64 `db:"score_improvement" json:"score_improvement,omitempty"`

	// ControlGripScore and ControlSmoothScore are the two halves of
	// ScoreControl, each 0–10: how much of the friction circle was used (10 ×
	// its roundness) and how gently load went on. ScoreControl is their
	// weighted sum. Sent so a client can show the split without a copy of the
	// scorer's weights; both null whenever ScoreControl is, and on rows scored
	// before they existed.
	ControlGripScore   *float64 `db:"control_grip_score"   json:"control_grip_score,omitempty"`
	ControlSmoothScore *float64 `db:"control_smooth_score" json:"control_smooth_score,omitempty"`

	// ScoreConfidence is 0–1 and says how much the rest of the scores should
	// be trusted, from clean lap count, GPS accuracy and sample rate. Below
	// the floor ScoreOverall is null however many sub-scores survived.
	ScoreConfidence *float64 `db:"score_confidence" json:"score_confidence,omitempty"`

	// PaceReferenceMS is the lap time Pace was measured against and
	// PaceReferenceSource which rung of the ladder produced it. Carried so the
	// app can say "2.1s off your Laguna PB in the Miata" rather than showing a
	// bare score.
	PaceReferenceMS     *int    `db:"pace_reference_ms"     json:"pace_reference_ms,omitempty"`
	PaceReferenceSource *string `db:"pace_reference_source" json:"pace_reference_source,omitempty"`

	// TotalDistanceM is ground covered, summed over consecutive GPS fixes.
	// The headline number for a free drive, which has no lap times to report.
	TotalDistanceM *float64 `db:"total_distance_m" json:"total_distance_m,omitempty"`

	// DurationMS is the session's elapsed time from its first sample to its
	// last. Unlike TotalTimeMS, which sums clean laps, it exists for a free
	// drive too.
	DurationMS *int `db:"duration_ms" json:"duration_ms,omitempty"`

	// AvgSpeedMPH is distance over time spent moving, so a red light does not
	// drag it down. Null when the car never moved.
	AvgSpeedMPH *float64 `db:"avg_speed_mph" json:"avg_speed_mph,omitempty"`

	// MaxLatG and MaxLongG are the hardest the car was loaded sideways and
	// fore-and-aft while moving, as magnitudes in G over every sample. Unlike
	// TopAccelG they exclude gravity. Both null when the accelerometer frame
	// could not be aligned to the car, since the axes are then the device's;
	// one alone is null when the recording had no data on that axis.
	MaxLatG  *float64 `db:"max_lat_g"  json:"max_lat_g,omitempty"`
	MaxLongG *float64 `db:"max_long_g" json:"max_long_g,omitempty"`

	// PeakG is the 95th-percentile combined lateral and longitudinal load in G
	// while moving, over every sample: the same number the g-g endpoint returns
	// as peak_g. It excludes gravity, unlike TopAccelG, which is the single
	// largest reading with gravity included. A measurement, not a score, so it is
	// set for free drives and when Control is withheld. Null, never 0, when there
	// was too little acceleration data to describe a grip envelope, and on rows
	// computed before it existed.
	PeakG *float64 `db:"peak_g" json:"peak_g,omitempty"`

	// CornerCount is how many corners the config offered this session, or null
	// when it carried none.
	CornerCount *int `db:"corner_count" json:"corner_count,omitempty"`

	// TheoreticalBestMS is the sum of the driver's best time in each segment
	// — the lap they demonstrably had in them. Null when the config has no
	// segment geometry, or when no segment was timed on a clean lap.
	// CleanLapCount is how many clean laps the session produced.
	TheoreticalBestMS *int `db:"theoretical_best_ms" json:"theoretical_best_ms,omitempty"`
	CleanLapCount     *int `db:"clean_lap_count"     json:"clean_lap_count,omitempty"`

	// SegmentCount is how many segments the lap was divided into and
	// SegmentSource one of the SegmentSource constants. Both null when the
	// config carried no geometry to segment on, which is the common case.
	SegmentCount  *int    `db:"segment_count"  json:"segment_count,omitempty"`
	SegmentSource *string `db:"segment_source" json:"segment_source,omitempty"`

	// TraceChannels lists the channel ids GET /analysis/trace can serve for
	// this session: the built-ins that were recorded, then "obd:<key>" for
	// each OBD key, sorted. Null on rows computed before it existed.
	TraceChannels pq.StringArray `db:"trace_channels" json:"trace_channels,omitempty" swaggertype:"array,string"`

	ComputedAt *time.Time `db:"computed_at" json:"computed_at,omitempty"`
}

// ── Telemetry input DTOs ─────────────────────────────────────────────────────

// IngestSampleInput is one telemetry row from the device (MQTT or REST backfill).
//
// ElapsedS deliberately carries no binding:"required" tag. Go's validator
// treats the zero value of any type as absent, so a session's first sample —
// genuinely zero seconds in — would fail validation and reject the whole
// request with an opaque 400 naming neither the field nor the sample.
type IngestSampleInput struct {
	ElapsedS   float64            `json:"elapsed_s"`
	LapNumber  int                `json:"lap_number"`
	GPSUpdate  bool               `json:"gps_update"`
	GPSDelayS  float64            `json:"gps_delay_s"`
	AccuracyM  float64            `json:"accuracy_m"`
	Lat        float64            `json:"lat"`
	Lng        float64            `json:"lng"`
	AltitudeM  float64            `json:"altitude_m"`
	SpeedMPH   float64            `json:"speed_mph"`
	Heading    float64            `json:"heading"`
	AccelX     float64            `json:"accel_x"`
	AccelY     float64            `json:"accel_y"`
	AccelZ     float64            `json:"accel_z"`
	OBDUpdate  bool               `json:"obd_update"`
	OBD        map[string]float64 `json:"obd,omitempty"`
	RecordedAt time.Time          `json:"recorded_at" binding:"required"`
}

// BackfillLapInput is one lap's timing as the device measured it.
//
// The recorder detects finish-line crossings on-device, from raw GPS, at a
// resolution the uploaded samples cannot reproduce. Lap bounds derived from
// sample timestamps are truncated at both ends by the sample interval — up to
// 100ms per lap at 10Hz, always in the same direction — so the API would
// otherwise disagree with the lap time the driver watched at the track.
//
// EndedAt nil is the lap that never crossed the line: the drive back to the
// pits. Nothing else can express it. A lap closed from its own samples always
// looks complete, and a partial lap is *shorter* than a real one, so it clears
// every outlier check and becomes the session's best lap.
type BackfillLapInput struct {
	LapNumber int       `json:"lap_number"`
	StartedAt time.Time `json:"started_at" binding:"required"`

	// EndedAt and DurationMS are absent together for an unclosed lap.
	// DurationMS is the authority on how long the lap took: measured on-device
	// as an interval, it survives a device clock the absolute timestamps do
	// not.
	EndedAt    *time.Time `json:"ended_at,omitempty"`
	DurationMS *int       `json:"duration_ms,omitempty"`
}

// Timing returns the lap's end and duration as they should be stored. Both are
// nil for a lap that never crossed the line, including one that ends where it
// starts. A duration the device did not send
// is derived from the timestamps, which is right for a recorder that reports
// bounds but not the interval between them.
func (b BackfillLapInput) Timing() (endedAt *time.Time, durationMS *int) {
	if b.EndedAt == nil {
		return nil, nil
	}
	if b.DurationMS != nil {
		return b.EndedAt, b.DurationMS
	}
	ms := int(b.EndedAt.Sub(b.StartedAt).Milliseconds())
	if ms <= 0 {
		return nil, nil
	}
	return b.EndedAt, &ms
}

// BackfillSessionInput is the REST payload for uploading a completed offline session.
//
// The upload may arrive as one request or several. All three of the fields
// below are optional, and omitting them all gives the original single-request
// behaviour, so an older client keeps working unchanged.
type BackfillSessionInput struct {
	// SessionType is chosen by the driver before the session starts, not
	// inferred from TrackConfigID — a hill climb or drag run may carry no
	// track config at all, and a free drive can still name one. Resolved only
	// on the path that creates the session, same as TrackConfigID and
	// VehicleID below: a later chunk of an upload already under way must not
	// re-decide what kind of session it was.
	SessionType SessionType `json:"session_type" binding:"required"`

	TrackConfigID *uuid.UUID `json:"track_config_id"`

	// VehicleID names the car this session was run in. Omit it and the
	// driver's default vehicle is used; send null to record a session
	// against no vehicle at all. See OptionalUUID for why the difference
	// has to survive decoding.
	VehicleID OptionalUUID `json:"vehicle_id" swaggertype:"string" format:"uuid"`

	StartedAt time.Time `json:"started_at" binding:"required"`
	EndedAt   time.Time `json:"ended_at"   binding:"required"`

	// UploadID identifies one recorded session across retries and chunks. Supply
	// it and a repeated request returns the session already created rather than
	// creating a second one; omit it and the server falls back to matching on
	// overlapping time ranges, which cannot see historical sessions.
	UploadID *string `json:"upload_id,omitempty" binding:"omitempty,max=128"`

	// ChunkIndex is this request's position in the upload, zero-based. Ignored
	// unless UploadID is set, since without one there is nothing to group
	// chunks by. Re-sending a chunk already accepted is a no-op.
	ChunkIndex *int `json:"chunk_index,omitempty" binding:"omitempty,min=0,max=100000"`

	// Final marks the last chunk. Laps are closed and the summary dispatched
	// only once it arrives, so a lap spanning a chunk boundary gets its true
	// duration instead of freezing at the first chunk's edge. Defaults to true,
	// which is what makes a single-request upload complete on arrival.
	Final *bool `json:"final,omitempty"`

	// Laps is the device's own lap timing, and it is what the laps table is
	// built from when present. Send it on the final chunk: it is read only
	// once the upload completes, and a chunk that carries it without being
	// final has no effect.
	//
	// Omit it entirely and lap bounds are derived from sample timestamps
	// instead, which is what an older client gets. That fallback cannot see an
	// unclosed lap and is short by up to one sample interval per lap, so it is
	// a compatibility path rather than an equivalent one. A lap number here
	// that no sample carries is simply ignored.
	Laps []BackfillLapInput `json:"laps,omitempty"`

	// At most 50,000 samples per request (about 17.5 MB). A longer recording is
	// uploaded as several chunks; see ChunkIndex.
	Samples []IngestSampleInput `json:"samples" binding:"required,min=1,max=50000"`
}

// IsFinal reports whether this request completes the upload.
func (b BackfillSessionInput) IsFinal() bool {
	return b.Final == nil || *b.Final
}

// Chunk returns the zero-based chunk index, defaulting to 0.
func (b BackfillSessionInput) Chunk() int {
	if b.ChunkIndex == nil {
		return 0
	}
	return *b.ChunkIndex
}

// ── Telemetry response DTOs ──────────────────────────────────────────────────

// SampleListResponse wraps paginated telemetry sample results.
type SampleListResponse struct {
	Samples   []TelemetrySample `json:"samples"`
	SessionID uuid.UUID         `json:"session_id"`
	Limit     int               `json:"limit"`
	Offset    int               `json:"offset"`
	// TotalCount is set on the first page and on the last; a page between
	// omits it rather than count the whole session again.
	TotalCount *int `json:"total_count,omitempty"`
}

// SampleColumnsResponse is a whole session's samples, thinned, as one array
// per field: every array is as long as elapsed_s and index i of each is the
// same sample. A phone keeps this for offline use, and columns compress to a
// fraction of the row form.
//
// The accelerometer axes are the vehicle's when the session's frame was
// aligned, as in the trace endpoint.
type SampleColumnsResponse struct {
	SessionID uuid.UUID `json:"session_id"`
	ElapsedS  []float64 `json:"elapsed_s"`
	LapNumber []*int    `json:"lap_number"`
	GPSUpdate []bool    `json:"gps_update"`
	AccuracyM []float64 `json:"accuracy_m"`
	Lat       []float64 `json:"lat"`
	Lng       []float64 `json:"lng"`
	AltitudeM []float64 `json:"altitude_m"`
	SpeedMPH  []float64 `json:"speed_mph"`
	Heading   []float64 `json:"heading"`
	AccelX    []float64 `json:"accel_x"`
	AccelY    []float64 `json:"accel_y"`
	AccelZ    []float64 `json:"accel_z"`
	// OBD is keyed by channel, null at samples that carried no reading of it.
	OBD map[string][]*float64 `json:"obd"`
}

// SessionListResponse wraps paginated session results.
type SessionListResponse struct {
	Sessions   []Session `json:"sessions"`
	Limit      int       `json:"limit"`
	Offset     int       `json:"offset"`
	TotalCount int       `json:"total_count"`
}

// TelemetryQueryParams are query filters for GET /sessions/:id/samples.
type TelemetryQueryParams struct {
	Lap    *int `form:"lap"`
	Limit  int  `form:"limit" binding:"min=0"`
	Offset int  `form:"offset" binding:"min=0"`
	// Format "columns" returns the whole session as one SampleColumnsResponse;
	// Lap, Limit and Offset do not apply to it.
	Format string `form:"format" binding:"omitempty,oneof=columns"`
	// Hz is the most samples a second the columns format returns.
	Hz int `form:"hz" binding:"min=0,max=100"`
}

// SessionQueryParams are query filters for GET /sessions.
type SessionQueryParams struct {
	Status      SessionStatus `form:"status"`
	SessionType SessionType   `form:"session_type"`
	Limit       int           `form:"limit" binding:"min=0"`
	Offset      int           `form:"offset" binding:"min=0"`
}
