package model

import (
	"time"

	"github.com/google/uuid"
)

// AnalysisJobKind names a unit of background analysis work.
type AnalysisJobKind string

const (
	// JobSummarizeSession runs the full analysis pipeline for one session.
	JobSummarizeSession AnalysisJobKind = "summarize_session"
	// JobRescoreConfig rebuilds a driver's daily rollups and personal bests at
	// one layout from FromDay on, then re-scores Pace and the overall for every
	// session on or after that day.
	JobRescoreConfig AnalysisJobKind = "rescore_config"
)

// AnalysisJob is one claimed row of analysis_jobs.
//
// UpdatedAt is the row's version at claim time. Work requested for the same
// target while the job runs bumps it, and completing the job only deletes the
// row if it is unchanged — otherwise the job runs again with the merged request.
type AnalysisJob struct {
	ID            int64           `db:"id"`
	Kind          AnalysisJobKind `db:"kind"`
	UserID        uuid.UUID       `db:"user_id"`
	SessionID     *uuid.UUID      `db:"session_id"`
	TrackConfigID *uuid.UUID      `db:"track_config_id"`
	FromDay       *time.Time      `db:"from_day"`
	Attempts      int             `db:"attempts"`
	UpdatedAt     time.Time       `db:"updated_at"`
}

// Summary lifecycle values for sessions.summary_status.
const (
	SummaryStatusPending    = "pending"
	SummaryStatusProcessing = "processing"
	SummaryStatusReady      = "ready"
	SummaryStatusFailed     = "failed"
)

// SessionSummaryBrief is the slice of a summary a session list needs: enough
// for a row, plus ComputedAt so a client can tell its cached copy is stale.
type SessionSummaryBrief struct {
	SessionID       uuid.UUID  `db:"session_id"       json:"-"`
	BestLapMS       *int       `db:"best_lap_ms"      json:"best_lap_ms,omitempty"`
	LapCount        *int       `db:"lap_count"        json:"lap_count,omitempty"`
	TotalTimeMS     *int       `db:"total_time_ms"    json:"total_time_ms,omitempty"`
	TopSpeedMPH     *float64   `db:"top_speed_mph"    json:"top_speed_mph,omitempty"`
	ScoreOverall    *float64   `db:"score_overall"    json:"score_overall,omitempty"`
	ScoreConfidence *float64   `db:"score_confidence" json:"score_confidence,omitempty"`
	ComputedAt      *time.Time `db:"computed_at"      json:"computed_at,omitempty"`
}

// SessionTombstone tells a syncing client a session it may have cached is gone.
type SessionTombstone struct {
	ID        uuid.UUID  `json:"id"`
	DeletedAt *time.Time `json:"deleted_at,omitempty"`
}

// SessionChangesResponse is one page of GET /sessions/changes.
//
// Sessions are those created or changed since the cursor — including ones
// whose scores were recalculated — and Deleted those removed. A client applies
// both, then asks again with NextSince/NextAfterID until HasMore is false.
type SessionChangesResponse struct {
	Sessions    []Session          `json:"sessions"`
	Deleted     []SessionTombstone `json:"deleted"`
	NextSince   time.Time          `json:"next_since"`
	NextAfterID *uuid.UUID         `json:"next_after_id,omitempty"`
	HasMore     bool               `json:"has_more"`
}

// SessionChangesParams are the query parameters for GET /sessions/changes.
type SessionChangesParams struct {
	Since   *time.Time `form:"since"    time_format:"2006-01-02T15:04:05Z07:00"`
	AfterID string     `form:"after_id"`
	Limit   int        `form:"limit"    binding:"min=0"`
}

// RescoreTarget is a session due a Pace re-score, with the summary it holds.
type RescoreTarget struct {
	Session Session
	Summary SessionSummary
}
