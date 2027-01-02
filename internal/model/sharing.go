package model

import (
	"encoding/json"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
)

// Values for Profile.Visibility.
const (
	ProfilePrivate = "private"
	ProfilePublic  = "public"
)

// Values for Session.Visibility.
const (
	// SessionVisibleToProfile is whoever can see the driver's profile.
	SessionVisibleToProfile = "profile"
	SessionPrivate          = "private"
)

// DefaultSessionVisibility is what a new session starts as. A free drive is
// private: it is mostly public road, and it usually starts at home.
func DefaultSessionVisibility(t SessionType) string {
	if t == SessionTypeFreeDrive {
		return SessionPrivate
	}
	return SessionVisibleToProfile
}

// MaxSessionShares is how many drivers one session can be shared with by name.
const MaxSessionShares = 50

// Where one driver stands with another, for DriverCard.
const (
	FollowNone      = "none"
	FollowRequested = "requested"
	FollowAccepted  = "following"
)

// DriverCard is another driver as the caller may see them.
//
// The only model of another driver the API returns. Until the caller can see
// the profile it names them just enough to be recognised: a username, a first
// name and one letter of the last, and no photo.
type DriverCard struct {
	ID       uuid.UUID `json:"id"`
	Username string    `json:"username"`
	// DisplayName is the full name, or "Alex R." while CanView is false.
	DisplayName string `json:"display_name"`
	// PhotoURL is a path on this server. Absent with no photo, and while
	// CanView is false.
	PhotoURL  *string `json:"photo_url,omitempty"`
	IsPrivate bool    `json:"is_private"`
	// CanView is whether the caller can see the profile and its sessions.
	CanView bool `json:"can_view"`
	// Following is the caller's side: whether they follow this driver.
	Following string `json:"following" enums:"none,requested,following"`
	// FollowsYou is the other side, with "requested" for a request the caller
	// has yet to answer.
	FollowsYou string `json:"follows_you" enums:"none,requested,following"`
}

// DriverRow is a DriverCard as read, before anything is held back. It never
// leaves the service layer.
type DriverRow struct {
	ID         uuid.UUID `db:"id"`
	Username   string    `db:"username"`
	FirstName  string    `db:"first_name"`
	LastName   string    `db:"last_name"`
	HasPhoto   bool      `db:"has_photo"`
	PhotoTag   string    `db:"photo_tag"`
	Visibility string    `db:"visibility"`
	Outgoing   string    `db:"outgoing"`
	Incoming   string    `db:"incoming"`
}

// Card is what the caller may see of the row.
func (d DriverRow) Card() DriverCard {
	card := DriverCard{
		ID:         d.ID,
		Username:   d.Username,
		IsPrivate:  d.Visibility != ProfilePublic,
		Following:  followState(d.Outgoing),
		FollowsYou: followState(d.Incoming),
	}
	card.CanView = !card.IsPrivate || card.Following == FollowAccepted
	if !card.CanView {
		card.DisplayName = d.FirstName
		if initial, size := utf8.DecodeRuneInString(d.LastName); size > 0 {
			card.DisplayName += " " + string(initial) + "."
		}
		return card
	}
	card.DisplayName = d.FirstName + " " + d.LastName
	if d.HasPhoto {
		url := "/api/v1/drivers/" + d.ID.String() + "/photo" + d.PhotoTag
		card.PhotoURL = &url
	}
	return card
}

func followState(status string) string {
	switch status {
	case "accepted":
		return FollowAccepted
	case "pending":
		return FollowRequested
	}
	return FollowNone
}

// DriverProfile is a DriverCard with what the profile page adds.
type DriverProfile struct {
	DriverCard
	// Stats is absent while CanView is false.
	Stats *SharedStats `json:"stats,omitempty"`
}

// SharedStats adds up the sessions the caller can open and no others, so a
// total never gives away one they can't.
type SharedStats struct {
	Sessions  int     `db:"sessions"   json:"sessions"`
	Tracks    int     `db:"tracks"     json:"tracks"`
	Laps      int     `db:"laps"       json:"laps"`
	DistanceM float64 `db:"distance_m" json:"distance_m"`
	Followers int     `db:"followers"  json:"followers"`
	Following int     `db:"following"  json:"following"`
}

// DriverListResponse is one page of drivers.
type DriverListResponse struct {
	Drivers    []DriverCard `json:"drivers"`
	Limit      int          `json:"limit"`
	Offset     int          `json:"offset"`
	TotalCount int          `json:"total_count"`
}

// SocialCounts is what the caller's own profile page shows.
type SocialCounts struct {
	Followers int `db:"followers" json:"followers"`
	Following int `db:"following" json:"following"`
	// Requests are follow requests waiting for the caller's answer.
	Requests int `db:"requests" json:"requests"`
}

// SessionSharesResponse is who a session was shared with by name.
type SessionSharesResponse struct {
	Drivers []DriverCard `json:"drivers"`
}

// SetSessionVisibilityInput is the payload of PUT /sessions/:id/visibility.
type SetSessionVisibilityInput struct {
	Visibility string `json:"visibility" binding:"required,oneof=profile private"`
}

// SharedLayout is the layout a shared session was driven on. Sent with the
// session because a driver's own layout is in nobody else's catalog. It does
// not say who made it.
type SharedLayout struct {
	ID                uuid.UUID        `db:"id"                  json:"id"`
	TrackID           uuid.UUID        `db:"track_id"            json:"track_id"`
	TrackName         string           `db:"track_name"          json:"track_name"`
	Name              string           `db:"name"                json:"name"`
	LengthM           *float32         `db:"length_m"            json:"length_m,omitempty"`
	Direction         *string          `db:"direction"           json:"direction,omitempty"`
	StartLine         *json.RawMessage `db:"start_line"          json:"start_line,omitempty" swaggertype:"object"`
	SplitLines        *json.RawMessage `db:"split_lines"         json:"split_lines,omitempty" swaggertype:"object"`
	FinishLine        *json.RawMessage `db:"finish_line"         json:"finish_line,omitempty" swaggertype:"object"`
	Corners           *json.RawMessage `db:"corners"             json:"corners,omitempty" swaggertype:"object"`
	SampleDrivingLine *json.RawMessage `db:"sample_driving_line" json:"sample_driving_line,omitempty" swaggertype:"object"`
}

// SharedSession is another driver's session. It leaves out the car, the upload
// and the accelerometer fit, none of which a viewer needs, and the personal
// best flag, which compares it with sessions they may not be able to open.
type SharedSession struct {
	ID            uuid.UUID     `json:"id"`
	Driver        DriverCard    `json:"driver"`
	TrackConfigID *uuid.UUID    `json:"track_config_id,omitempty"`
	SessionType   SessionType   `json:"session_type"`
	Status        SessionStatus `json:"status"`
	StartedAt     time.Time     `json:"started_at"`
	EndedAt       *time.Time    `json:"ended_at,omitempty"`
	SummaryStatus string        `json:"summary_status"`
	// SharedWithYou is a session shared with the caller by name, which they can
	// take off their own list.
	SharedWithYou bool                 `json:"shared_with_you"`
	Summary       *SessionSummaryBrief `json:"summary,omitempty"`
}

// SharedSessionListResponse is one page of other drivers' sessions. Layouts
// holds each layout they were driven on once.
type SharedSessionListResponse struct {
	Sessions   []SharedSession `json:"sessions"`
	Layouts    []SharedLayout  `json:"layouts"`
	Limit      int             `json:"limit"`
	Offset     int             `json:"offset"`
	TotalCount int             `json:"total_count"`
}

// SharedSessionResponse is one of them, for opening it.
type SharedSessionResponse struct {
	Session SharedSession `json:"session"`
	Layout  *SharedLayout `json:"layout,omitempty"`
}

// PageParams are the query filters of a plain paged list.
type PageParams struct {
	Limit  int `form:"limit"  binding:"min=0"`
	Offset int `form:"offset" binding:"min=0"`
}

// Clamped is the page actually read: 50 unless asked, never more than 100.
func (p PageParams) Clamped() PageParams {
	if p.Limit <= 0 {
		p.Limit = 50
	}
	p.Limit = min(p.Limit, 100)
	p.Offset = max(p.Offset, 0)
	return p
}

// SessionLink is a link that opens one session for anyone who has it. Only the
// session's own driver is ever sent one.
type SessionLink struct {
	URL       string    `json:"url"`
	CreatedAt time.Time `json:"created_at"`
	// OpenedBy is how many drivers have opened the session with it.
	OpenedBy int `json:"opened_by"`
}

// SessionLinkRow is a SessionLink as read.
type SessionLinkRow struct {
	Token     string    `db:"token"`
	CreatedAt time.Time `db:"created_at"`
	OpenedBy  int       `db:"opened_by"`
}

// OpenedLink says which session a link leads to, and whether it is the
// caller's own.
type OpenedLink struct {
	SessionID uuid.UUID `db:"session_id" json:"session_id"`
	IsOwn     bool      `db:"is_own"     json:"is_own"`
}

// LinkPreview is what anyone at all can learn from a link: what its page and
// the preview in a chat say, and no more. It never names the driver.
type LinkPreview struct {
	SessionType SessionType `db:"session_type"`
	TrackName   *string     `db:"track_name"`
	BestLapMS   *int        `db:"best_lap_ms"`
	UpdatedAt   time.Time   `db:"updated_at"`
}
