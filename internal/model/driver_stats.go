package model

import (
	"time"

	"github.com/google/uuid"
)

// DriverStats is a driver's all-time totals over their live, summarised
// sessions. It is saved, not worked out on read.
type DriverStats struct {
	UserID uuid.UUID `db:"user_id" json:"-"`
	// SessionCount is how many sessions the totals cover.
	SessionCount int `db:"session_count" json:"session_count"`
	// ScoredSessionCount is how many of them have an overall score. Free drives
	// and sessions with too little data have none.
	ScoredSessionCount int     `db:"scored_session_count" json:"scored_session_count"`
	DistanceM          float64 `db:"distance_m"           json:"distance_m"`
	// DrivingTimeMS is time spent moving, so a stop in the pits is not counted.
	DrivingTimeMS int64 `db:"driving_time_ms" json:"driving_time_ms"`
	// LapCount is laps finished at the line, clean or not, except the out-lap
	// and invalid laps.
	LapCount int `db:"lap_count" json:"lap_count"`
	// TrackCount and LayoutCount are different: two layouts at one circuit are
	// one track and two layouts.
	TrackCount  int `db:"track_count"  json:"track_count"`
	LayoutCount int `db:"layout_count" json:"layout_count"`
	// HighestScore and AverageScore are over scored sessions, 0-10. Absent when
	// there are none.
	HighestScore *float64  `db:"highest_score" json:"highest_score,omitempty"`
	AverageScore *float64  `db:"average_score" json:"average_score,omitempty"`
	UpdatedAt    time.Time `db:"updated_at"    json:"updated_at"`
	// Updating is true while a session is being processed or re-scored, so these
	// numbers are about to change and are worth asking for again.
	Updating bool `db:"updating" json:"updating"`
}
