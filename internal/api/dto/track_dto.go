package dto

import (
	"time"

	"perseus/internal/models"

	"github.com/go-playground/validator/v10"
	"github.com/google/uuid"
)

// CreateTrackRequest represents the request body for creating a track
type CreateTrackRequest struct {
	Name        string  `json:"name" validate:"required,min=1,max=255"`
	Description string  `json:"description,omitempty"`
	Location    string  `json:"location,omitempty" validate:"max=255"`
	Country     string  `json:"country,omitempty" validate:"omitempty,iso3166_1_alpha2"`
	Length      float64 `json:"length" validate:"required,gt=0"`
	Turns       int     `json:"turns,omitempty" validate:"omitempty,min=0"`
}

// UpdateTrackRequest represents the request body for updating a track
type UpdateTrackRequest struct {
	Name        *string  `json:"name,omitempty" validate:"omitempty,min=1,max=255"`
	Description *string  `json:"description,omitempty"`
	Location    *string  `json:"location,omitempty" validate:"omitempty,max=255"`
	Country     *string  `json:"country,omitempty" validate:"omitempty,iso3166_1_alpha2"`
	Length      *float64 `json:"length,omitempty" validate:"omitempty,gt=0"`
	Turns       *int     `json:"turns,omitempty" validate:"omitempty,min=0"`
	IsActive    *bool    `json:"is_active,omitempty"`
}

// CreateOutlineRequest represents the request body for creating a track outline
type CreateOutlineRequest struct {
	Name        string      `json:"name" validate:"required,min=1,max=255"`
	Description string      `json:"description,omitempty"`
	TrackType   string      `json:"track_type" validate:"required,oneof=road_course oval street rally drift"`
	SurfaceType string      `json:"surface_type" validate:"required,oneof=asphalt concrete dirt gravel"`
	Direction   string      `json:"direction" validate:"required,oneof=clockwise counter_clockwise"`
	Length      float64     `json:"length" validate:"required,gt=0"`
	IsDefault   bool        `json:"is_default,omitempty"`
	GeoJSON     interface{} `json:"geojson,omitempty"`
}

// UpdateOutlineRequest represents the request body for updating a track outline
type UpdateOutlineRequest struct {
	Name        *string      `json:"name,omitempty" validate:"omitempty,min=1,max=255"`
	Description *string      `json:"description,omitempty"`
	TrackType   *string      `json:"track_type,omitempty" validate:"omitempty,oneof=road_course oval street rally drift"`
	SurfaceType *string      `json:"surface_type,omitempty" validate:"omitempty,oneof=asphalt concrete dirt gravel"`
	Direction   *string      `json:"direction,omitempty" validate:"omitempty,oneof=clockwise counter_clockwise"`
	Length      *float64     `json:"length,omitempty" validate:"omitempty,gt=0"`
	IsDefault   *bool        `json:"is_default,omitempty"`
	GeoJSON     *interface{} `json:"geojson,omitempty"`
}

// TrackResponse represents the response for track-related endpoints
type TrackResponse struct {
	ID          string             `json:"id"`
	Name        string             `json:"name"`
	Description string             `json:"description,omitempty"`
	Location    string             `json:"location,omitempty"`
	Country     string             `json:"country,omitempty"`
	Length      float64            `json:"length"`
	Turns       int                `json:"turns,omitempty"`
	IsActive    bool               `json:"is_active"`
	CreatedAt   time.Time          `json:"created_at"`
	UpdatedAt   time.Time          `json:"updated_at"`
	Outlines    []*OutlineResponse `json:"outlines,omitempty"`
}

// OutlineResponse represents the response for track outline-related endpoints
type OutlineResponse struct {
	ID          string      `json:"id"`
	TrackID     string      `json:"track_id"`
	Name        string      `json:"name"`
	Description string      `json:"description,omitempty"`
	TrackType   string      `json:"track_type"`
	SurfaceType string      `json:"surface_type"`
	Direction   string      `json:"direction"`
	Length      float64     `json:"length"`
	IsDefault   bool        `json:"is_default"`
	GeoJSON     interface{} `json:"geojson,omitempty"`
	CreatedAt   time.Time   `json:"created_at"`
	UpdatedAt   time.Time   `json:"updated_at"`
}

// Validate validates the CreateTrackRequest
func (r *CreateTrackRequest) Validate() error {
	validate := validator.New()
	return validate.Struct(r)
}

// Validate validates the UpdateTrackRequest
func (r *UpdateTrackRequest) Validate() error {
	validate := validator.New()
	return validate.Struct(r)
}

// Validate validates the CreateOutlineRequest
func (r *CreateOutlineRequest) Validate() error {
	validate := validator.New()
	return validate.Struct(r)
}

// Validate validates the UpdateOutlineRequest
func (r *UpdateOutlineRequest) Validate() error {
	validate := validator.New()
	return validate.Struct(r)
}

// ToTrackModel converts a CreateTrackRequest to a models.Track
func (r *CreateTrackRequest) ToTrackModel() *models.Track {
	return &models.Track{
		Name:        r.Name,
		Description: r.Description,
		Location:    r.Location,
		Country:     r.Country,
		Length:      r.Length,
		Turns:       r.Turns,
		IsActive:    true,
	}
}

// ToTrackModel converts an UpdateTrackRequest to a map for selective updates
func (r *UpdateTrackRequest) ToTrackModel() map[string]interface{} {
	updates := make(map[string]interface{})

	if r.Name != nil {
		updates["name"] = *r.Name
	}
	if r.Description != nil {
		updates["description"] = *r.Description
	}
	if r.Location != nil {
		updates["location"] = *r.Location
	}
	if r.Country != nil {
		updates["country"] = *r.Country
	}
	if r.Length != nil {
		updates["length"] = *r.Length
	}
	if r.Turns != nil {
		updates["turns"] = *r.Turns
	}
	if r.IsActive != nil {
		updates["is_active"] = *r.IsActive
	}

	return updates
}

// ToOutlineModel converts a CreateOutlineRequest to a models.Outline
func (r *CreateOutlineRequest) ToOutlineModel(trackID string) *models.Outline {
	return &models.Outline{
		TrackID:     uuid.MustParse(trackID),
		Name:        r.Name,
		Description: r.Description,
		TrackType:   models.TrackType(r.TrackType),
		SurfaceType: models.SurfaceType(r.SurfaceType),
		Direction:   models.Direction(r.Direction),
		Length:      r.Length,
		IsDefault:   r.IsDefault,
		GeoJSON:     r.GeoJSON.(string),
	}
}

// ToOutlineModel converts an UpdateOutlineRequest to a map for selective updates
func (r *UpdateOutlineRequest) ToOutlineModel() map[string]interface{} {
	updates := make(map[string]interface{})

	if r.Name != nil {
		updates["name"] = *r.Name
	}
	if r.Description != nil {
		updates["description"] = *r.Description
	}
	if r.TrackType != nil {
		updates["track_type"] = models.TrackType(*r.TrackType)
	}
	if r.SurfaceType != nil {
		updates["surface_type"] = models.SurfaceType(*r.SurfaceType)
	}
	if r.Direction != nil {
		updates["direction"] = models.Direction(*r.Direction)
	}
	if r.Length != nil {
		updates["length"] = *r.Length
	}
	if r.IsDefault != nil {
		updates["is_default"] = *r.IsDefault
	}
	if r.GeoJSON != nil {
		updates["geojson"] = *r.GeoJSON
	}

	return updates
}

// ToTrackResponse converts a models.Track to a TrackResponse
func ToTrackResponse(track *models.Track, includeOutlines bool) *TrackResponse {
	resp := &TrackResponse{
		ID:          track.ID.String(),
		Name:        track.Name,
		Description: track.Description,
		Location:    track.Location,
		Country:     track.Country,
		Length:      track.Length,
		Turns:       track.Turns,
		IsActive:    track.IsActive,
		CreatedAt:   track.CreatedAt,
		UpdatedAt:   track.UpdatedAt,
	}

	if includeOutlines && len(track.Outlines) > 0 {
		resp.Outlines = make([]*OutlineResponse, len(track.Outlines))
		for i, outline := range track.Outlines {
			resp.Outlines[i] = ToOutlineResponse(&outline)
		}
	}

	return resp
}

// ToOutlineResponse converts a models.Outline to an OutlineResponse
func ToOutlineResponse(outline *models.Outline) *OutlineResponse {
	return &OutlineResponse{
		ID:          outline.ID.String(),
		TrackID:     outline.TrackID.String(),
		Name:        outline.Name,
		Description: outline.Description,
		TrackType:   string(outline.TrackType),
		SurfaceType: string(outline.SurfaceType),
		Direction:   string(outline.Direction),
		Length:      outline.Length,
		IsDefault:   outline.IsDefault,
		GeoJSON:     outline.GeoJSON,
		CreatedAt:   outline.CreatedAt,
		UpdatedAt:   outline.UpdatedAt,
	}
}
