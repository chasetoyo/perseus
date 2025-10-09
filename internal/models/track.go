package models

import "github.com/google/uuid"

type Track struct {
	Base
	Name        string     `json:"name" gorm:"not null"`
	Description string     `json:"description,omitempty" gorm:"type:text"`
	Location    string     `json:"location,omitempty"`
	Country     string     `json:"country,omitempty"`
	Length      float64    `json:"length"` // in meters
	Turns       int        `json:"turns,omitempty"`
	IsActive    bool       `json:"is_active" gorm:"default:true"`
	Outlines    []Outline  `json:"outlines,omitempty" gorm:"foreignKey:TrackID"`
}

type TrackType string

const (
	TrackTypeRoadCourse  TrackType = "road_course"
	TrackTypeOval        TrackType = "oval"
	TrackTypeStreet      TrackType = "street"
	TrackTypeRally       TrackType = "rally"
	TrackTypeDrift       TrackType = "drift"
)

type SurfaceType string

const (
	SurfaceTypeAsphalt  SurfaceType = "asphalt"
	SurfaceTypeConcrete SurfaceType = "concrete"
	SurfaceTypeDirt     SurfaceType = "dirt"
	SurfaceTypeGravel   SurfaceType = "gravel"
)

type Direction string

const (
	DirectionClockwise        Direction = "clockwise"
	DirectionCounterClockwise Direction = "counter_clockwise"
)

type Outline struct {
	Base
	TrackID     uuid.UUID  `json:"track_id" gorm:"type:uuid;not null;index"`
	Name        string     `json:"name" gorm:"not null"`
	Description string     `json:"description,omitempty" gorm:"type:text"`
	TrackType   TrackType  `json:"track_type" gorm:"type:track_type;default:'road_course'"`
	SurfaceType SurfaceType `json:"surface_type" gorm:"type:surface_type;default:'asphalt'"`
	Direction   Direction  `json:"direction" gorm:"type:direction;default:'clockwise'"`
	Length      float64    `json:"length"` // in meters
	IsDefault   bool       `json:"is_default" gorm:"default:false"`
	GeoJSON     string     `json:"geojson,omitempty" gorm:"type:jsonb"`
}
