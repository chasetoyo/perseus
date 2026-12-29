package model

import (
	"encoding/json"
	"fmt"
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
	HighestScore *float64 `db:"highest_score" json:"highest_score,omitempty"`
	AverageScore *float64 `db:"average_score" json:"average_score,omitempty"`
	// Tracks is the same totals split by track, furthest driven first. The parts
	// add up to the totals above.
	Tracks    DriverTrackTotalsList `db:"tracks"     json:"tracks"`
	UpdatedAt time.Time             `db:"updated_at" json:"updated_at"`
	// Updating is true while a session is being processed or re-scored, so these
	// numbers are about to change and are worth asking for again.
	Updating bool `db:"updating" json:"updating"`
}

// DriverTrackTotals is one track's share of a driver's all-time totals.
type DriverTrackTotals struct {
	// TrackID is absent for sessions with no track, such as free drives.
	TrackID       *uuid.UUID `json:"track_id,omitempty"`
	SessionCount  int        `json:"session_count"`
	DistanceM     float64    `json:"distance_m"`
	DrivingTimeMS int64      `json:"driving_time_ms"`
	LapCount      int        `json:"lap_count"`
}

// DriverTrackTotalsList reads the saved split from its jsonb column.
type DriverTrackTotalsList []DriverTrackTotals

// Scan implements sql.Scanner.
func (l *DriverTrackTotalsList) Scan(src any) error {
	switch v := src.(type) {
	case []byte:
		return json.Unmarshal(v, l)
	case string:
		return json.Unmarshal([]byte(v), l)
	default:
		return fmt.Errorf("driver track totals: cannot read %T", src)
	}
}
