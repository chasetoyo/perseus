package model

import (
	"errors"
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
	// LockedUntil is the lease this claim took. Completing or failing the job
	// is conditional on the row still carrying exactly this value, which is how
	// a runner whose lease ran out and was re-taken finds out it no longer owns
	// the job instead of overwriting the new owner's work.
	LockedUntil   *time.Time      `db:"locked_until"`
	ID            int64           `db:"id"`
	Kind          AnalysisJobKind `db:"kind"`
	UserID        uuid.UUID       `db:"user_id"`
	SessionID     *uuid.UUID      `db:"session_id"`
	TrackConfigID *uuid.UUID      `db:"track_config_id"`
	FromDay       *time.Time      `db:"from_day"`
	Attempts      int             `db:"attempts"`
	UpdatedAt     time.Time       `db:"updated_at"`
}

// ErrLeaseLost is returned when a runner tries to complete or fail a job whose
// lease it no longer holds: it ran past its lease and another runner claimed
// the job. The new owner's run is the one that counts, so the stale runner
// must leave the row, and the session's status, alone.
var ErrLeaseLost = errors.New("job lease lost")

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
	// ScoreOverallReason says why ScoreOverall is absent: one of the Reason
	// constants. Absent when there is an overall score.
	ScoreOverallReason *string `db:"score_overall_reason" json:"score_overall_reason,omitempty"`
}

// SessionDeletionRetention is how long a device can be told a session was
// deleted. A device that last synced longer ago is sent for a full resync
// instead, so nothing about a deleted session outlives this on the server.
const SessionDeletionRetention = 30 * 24 * time.Hour

// SessionChangesResponse is one page of GET /sessions/changes.
//
// Sessions are those created or changed since the client's last sync —
// including ones whose scores were recalculated. DeletedIDs are those removed,
// as ids and nothing else, and arrive on the first page only. ServerTime is
// what the client sends back as since next time; it is the server's clock,
// never the phone's, and stays the same on every page of one walk.
//
// NextCursor is set while more pages remain: send it back, with the same since,
// for the next one. It is opaque to the client.
//
// ResyncRequired means the server cannot vouch for a delta: the client has no
// since, it is older than SessionDeletionRetention, or more were deleted than
// one response carries. Sessions and DeletedIDs are empty then, and the client
// rebuilds from the full list.
type SessionChangesResponse struct {
	ResyncRequired bool        `json:"resync_required"`
	ServerTime     time.Time   `json:"server_time"`
	Sessions       []Session   `json:"sessions"`
	DeletedIDs     []uuid.UUID `json:"deleted_ids"`
	NextCursor     string      `json:"next_cursor,omitempty"`
}

// SessionChangesParams are the query parameters for GET /sessions/changes.
type SessionChangesParams struct {
	Since  *time.Time `form:"since" time_format:"2006-01-02T15:04:05Z07:00"`
	Cursor string     `form:"cursor"`
}

// RescoreTarget is a session due a Pace re-score, with the summary it holds.
type RescoreTarget struct {
	Session Session
	Summary SessionSummary
}
