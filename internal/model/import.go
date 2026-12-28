package model

import (
	"time"

	"github.com/google/uuid"
)

// Outcomes of resolving which track layout an imported recording belongs to.
const (
	// TrackOutcomeProvided: the caller named the layout; nothing was inferred.
	TrackOutcomeProvided = "provided"
	// TrackOutcomeMatched: an existing layout fits the recording's start line,
	// split lines and lap length.
	TrackOutcomeMatched = "matched"
	// TrackOutcomeNewLayout: the recording was driven at a track we know, on a
	// layout we do not carry. A private layout was created on that track.
	TrackOutcomeNewLayout = "new_layout"
	// TrackOutcomeNewTrack: nothing in the catalog covers the recording. A
	// private track and layout were created from the recording itself.
	TrackOutcomeNewTrack = "new_track"
	// TrackOutcomeNone: no layout could be matched or built — a session type
	// with no circuit, or a recording with no usable laps. The session was
	// stored without a layout.
	TrackOutcomeNone = "none"
)

// ImportTrackResolution says which track layout an import was filed under and
// why, so the app can show "matched High Plains Raceway — Full" or "created a
// new private track" instead of leaving the driver to guess.
type ImportTrackResolution struct {
	Outcome       string     `json:"outcome"`
	TrackID       *uuid.UUID `json:"track_id,omitempty"`
	TrackName     string     `json:"track_name,omitempty"`
	ConfigID      *uuid.UUID `json:"track_config_id,omitempty"`
	ConfigName    string     `json:"track_config_name,omitempty"`
	StartDistance *float64   `json:"start_line_distance_m,omitempty"`
	LengthErrPct  *float64   `json:"length_error_pct,omitempty"`
	// Candidates is how many catalog layouts were considered. Zero with the
	// outcome new_track means the recording is somewhere we have no data.
	Candidates int `json:"candidates"`
}

// ImportRecordingSummary describes what was read from the uploaded file.
type ImportRecordingSummary struct {
	Source     string    `json:"source,omitempty"`
	Vehicle    string    `json:"vehicle,omitempty"`
	Samples    int       `json:"samples"`
	Skipped    int       `json:"skipped_rows"`
	Laps       int       `json:"laps"`
	DurationS  float64   `json:"duration_s"`
	StartedAt  time.Time `json:"started_at"`
	EndedAt    time.Time `json:"ended_at"`
	TimeSource string    `json:"time_source"`
	SpeedUnit  string    `json:"speed_unit"`
	OBDColumns []string  `json:"obd_channels,omitempty"`
	SHA256     string    `json:"sha256"`
}

// ImportResult is the response to a telemetry file import.
type ImportResult struct {
	// Session is nil on a dry run.
	Session *Session `json:"session,omitempty"`
	// AlreadyImported is true when this exact file was uploaded before. The
	// existing session is returned instead of a second one being created; on a
	// dry run, it is what an import would return.
	AlreadyImported bool                   `json:"already_imported"`
	DryRun          bool                   `json:"dry_run"`
	Recording       ImportRecordingSummary `json:"recording"`
	Track           ImportTrackResolution  `json:"track"`
	Warnings        []string               `json:"warnings,omitempty"`
}

// ImportOptions are the caller's choices for an import.
type ImportOptions struct {
	// FileName is used only to recover a start time from names like
	// Log-20251102-144232 when the file has no UTC column.
	FileName    string
	SessionType SessionType
	// TrackConfigID skips track matching entirely.
	TrackConfigID *uuid.UUID
	VehicleID     OptionalUUID
	// TrackName and ConfigName label a track or layout created by the import.
	TrackName  string
	ConfigName string
	// DryRun parses and matches but writes nothing.
	DryRun bool
}
