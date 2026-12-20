package model

import (
	"time"

	"github.com/google/uuid"
)

// ── F8: personal bests & progression ─────────────────────────────────────────

// PersonalBest is a driver's quickest clean lap at one track configuration in
// one vehicle.
//
// Clean only, deliberately: a best set on a lap that cut a corner or was
// shortened by a timing glitch is worse than no best at all, because it becomes
// a benchmark the driver can never legitimately beat — and, through the Pace
// ladder, a reference every future session at that configuration is scored
// against.
type PersonalBest struct {
	ID            uuid.UUID `db:"id"              json:"id"`
	UserID        uuid.UUID `db:"user_id"         json:"user_id"`
	TrackConfigID uuid.UUID `db:"track_config_id" json:"track_config_id"`

	// VehicleID nil means the lap was recorded without a vehicle. That is a
	// category of its own rather than missing data — a lap in an unknown car
	// is not comparable to one in a known car — and the unique constraint
	// treats it as a distinct value so a driver holds at most one such best.
	VehicleID *uuid.UUID `db:"vehicle_id" json:"vehicle_id,omitempty"`

	LapID      uuid.UUID `db:"lap_id"      json:"lap_id"`
	SessionID  uuid.UUID `db:"session_id"  json:"session_id"`
	DurationMS int       `db:"duration_ms" json:"duration_ms"`
	AchievedAt time.Time `db:"achieved_at" json:"achieved_at"`

	CreatedAt time.Time `db:"created_at" json:"created_at"`
	UpdatedAt time.Time `db:"updated_at" json:"updated_at"`
}

// ConfigBest is a driver's quickest clean lap at one track configuration in one
// vehicle, derived from the laps table rather than read from personal_bests.
//
// The Pace reference ladder reads this rather than the stored personal best for
// one reason: it must be able to exclude the session being scored. A session
// that has already written its own best would otherwise be compared against
// itself and score exactly 5.0 forever, and a recompute of an older session
// would silently benchmark it against a lap driven months later.
//
// Horsepower and WeightLbs come from the vehicle that set it, because rung 2 of
// the ladder can only use a best from another car once it has been adjusted for
// the difference between that car and this one.
type ConfigBest struct {
	VehicleID  *uuid.UUID `db:"vehicle_id"  json:"vehicle_id,omitempty"`
	LapID      uuid.UUID  `db:"lap_id"      json:"lap_id"`
	SessionID  uuid.UUID  `db:"session_id"  json:"session_id"`
	DurationMS int        `db:"duration_ms" json:"duration_ms"`
	AchievedAt time.Time  `db:"achieved_at" json:"achieved_at"`
	Horsepower *int       `db:"horsepower"  json:"horsepower,omitempty"`
	WeightLbs  *int       `db:"weight_lbs"  json:"weight_lbs,omitempty"`
}

// PersonalBestDetail is a personal best with enough context to render a row
// without the client making four more requests for names.
type PersonalBestDetail struct {
	PersonalBest
	TrackID     uuid.UUID `db:"track_id"     json:"track_id"`
	TrackName   string    `db:"track_name"   json:"track_name"`
	ConfigName  string    `db:"config_name"  json:"config_name"`
	VehicleName *string   `db:"vehicle_name" json:"vehicle_name,omitempty"`
	LapNumber   int       `db:"lap_number"   json:"lap_number"`
}

// PersonalBestListResponse is the driver's whole shelf, newest first.
type PersonalBestListResponse struct {
	Bests []PersonalBestDetail `json:"bests"`
}

// ProgressPoint is one session's best clean lap at a configuration: a single
// dot on the "am I getting faster" chart.
type ProgressPoint struct {
	SessionID     uuid.UUID `db:"session_id"      json:"session_id"`
	SessionDate   time.Time `db:"session_date"    json:"session_date"`
	BestLapMS     int       `db:"best_lap_ms"     json:"best_lap_ms"`
	LapID         uuid.UUID `db:"lap_id"          json:"lap_id"`
	CleanLapCount int       `db:"clean_lap_count" json:"clean_lap_count"`
}

// ProgressResponse is a driver's history at one track configuration.
//
// Only sessions with at least one clean lap appear. A session spent entirely in
// traffic is not evidence about pace, and plotting it would show a regression
// the driver did not have.
type ProgressResponse struct {
	TrackConfigID uuid.UUID  `json:"track_config_id"`
	VehicleID     *uuid.UUID `json:"vehicle_id,omitempty"`

	// PersonalBestMS is the quickest of the points below, and
	// ImprovementMS how much quicker the last session is than the first —
	// positive means faster now. Both null when there is only one session,
	// where "improvement" has no meaning.
	PersonalBestMS *int `json:"personal_best_ms,omitempty"`
	ImprovementMS  *int `json:"improvement_ms,omitempty"`

	Points []ProgressPoint `json:"points"`
}

// ── F6: corner metrics ───────────────────────────────────────────────────────

// LapCorner is what one lap did through one corner.
//
// Minimum apex speed is the most predictive single input to lap time and the
// most directly coachable number here. The rest exist to explain it: a low apex
// speed with an early brake point is a different mistake from a low apex speed
// with a late one, and only the second is fixed by braking later.
type LapCorner struct {
	ID          uuid.UUID `db:"id"           json:"id"`
	LapID       uuid.UUID `db:"lap_id"       json:"lap_id"`
	SessionID   uuid.UUID `db:"session_id"   json:"session_id"`
	CornerIndex int       `db:"corner_index" json:"corner_index"`

	// ApexDistanceM is where the driver actually reached minimum speed, in
	// metres along the racing line — not where the config says the apex is.
	// The gap between the two is itself coaching.
	ApexDistanceM *float64 `db:"apex_distance_m" json:"apex_distance_m,omitempty"`

	MinSpeedMPH   *float64 `db:"min_speed_mph"   json:"min_speed_mph,omitempty"`
	EntrySpeedMPH *float64 `db:"entry_speed_mph" json:"entry_speed_mph,omitempty"`
	ExitSpeedMPH  *float64 `db:"exit_speed_mph"  json:"exit_speed_mph,omitempty"`

	// BrakePointM is metres before the apex at which sustained braking began;
	// larger means an earlier brake point. Null when no braking was detected,
	// which is the honest answer for a flat-out kink.
	BrakePointM *float64 `db:"brake_point_m" json:"brake_point_m,omitempty"`

	MaxBrakeG *float64 `db:"max_brake_g" json:"max_brake_g,omitempty"`
	MaxLatG   *float64 `db:"max_lat_g"   json:"max_lat_g,omitempty"`

	// ExitAccelTimeMS is time from the apex to the end of the corner spent
	// accelerating. A proxy for time at full throttle until OBD supplies a
	// real throttle channel.
	ExitAccelTimeMS *int `db:"exit_accel_time_ms" json:"exit_accel_time_ms,omitempty"`

	CreatedAt time.Time `db:"created_at" json:"created_at"`

	// LapNumber is joined from laps for read endpoints; it is not stored on
	// this table. Zero when the row was not read through a joining query.
	LapNumber int `db:"lap_number" json:"lap_number,omitempty"`
}

// CornerSummary is one corner across every clean lap of the session: the
// driver's best there, their typical, and the gap between them.
//
// Apex speed rather than time, because apex speed is what a driver can act on
// in the car. "You are 4 mph down in T3" changes the next lap; "you are 0.2s
// down in T3" does not say what to do about it.
type CornerSummary struct {
	CornerIndex int `json:"corner_index"`

	// BestMinSpeedMPH is the highest minimum speed the driver carried through
	// this corner on a clean lap, and BestLapID and BestLapNumber the lap that
	// did it. MedianMinSpeedMPH is what they do most laps.
	BestMinSpeedMPH   float64   `json:"best_min_speed_mph"`
	BestLapID         uuid.UUID `json:"best_lap_id"`
	BestLapNumber     int       `json:"best_lap_number"`
	MedianMinSpeedMPH float64   `json:"median_min_speed_mph"`

	// DeficitMPH is BestMinSpeedMPH - MedianMinSpeedMPH: the speed the driver
	// has already proved they can carry here and usually does not.
	DeficitMPH float64 `json:"deficit_mph"`

	// MedianBrakePointM and BestBrakePointM are the typical and best-lap brake
	// points, in metres before the apex. Null when braking was not detected on
	// enough laps to compare.
	MedianBrakePointM *float64 `json:"median_brake_point_m,omitempty"`
	BestBrakePointM   *float64 `json:"best_brake_point_m,omitempty"`

	// LapCount is how many clean laps this corner was measured on.
	LapCount int `json:"lap_count"`
}

// SessionCornersResponse is the lap x corner matrix plus the per-corner
// ranking that makes it actionable.
type SessionCornersResponse struct {
	SessionID uuid.UUID `json:"session_id"`
	// CornerCount is how many corners the config offered. Zero when it carries
	// none, which is the common case and not an error.
	CornerCount int         `json:"corner_count"`
	Corners     []LapCorner `json:"corners"`
	// Summaries is ordered by DeficitMPH descending: the corner where the
	// driver is leaving the most speed comes first.
	Summaries []CornerSummary `json:"summaries"`
}

// ── F7: reference lap & delta trace ──────────────────────────────────────────

// DeltaReference identifies which lap a delta trace was measured against.
type DeltaReference struct {
	LapID      uuid.UUID `json:"lap_id"`
	LapNumber  int       `json:"lap_number"`
	SessionID  uuid.UUID `json:"session_id"`
	DurationMS int       `json:"duration_ms"`
	// Source is one of the DeltaSource constants.
	Source string `json:"source"`
}

// Sources a delta reference lap can come from.
const (
	// DeltaSourceSessionBest is the quickest clean lap of this session.
	DeltaSourceSessionBest = "session_best"
	// DeltaSourcePersonalBest is the driver's stored personal best at this
	// configuration and vehicle, which may live in an earlier session.
	DeltaSourcePersonalBest = "personal_best"
	// DeltaSourceExplicit is a lap the client named outright.
	DeltaSourceExplicit = "explicit"
)

// DeltaResponse is the cumulative time delta between one lap and a reference,
// sampled on a shared distance grid.
//
// Distance, not time, is the x-axis. Two laps compared by elapsed time stop
// describing the same corner the moment they diverge; compared by distance,
// index i is the same place on the track in both, which is the whole reason
// this view exists.
//
// Every array below has the same length and is indexed by that grid.
type DeltaResponse struct {
	SessionID uuid.UUID `json:"session_id"`
	LapID     uuid.UUID `json:"lap_id"`
	LapNumber int       `json:"lap_number"`
	// DurationMS is the lap being examined; compare it to Reference.DurationMS.
	DurationMS int `json:"duration_ms"`

	DistanceM []float64 `json:"distance_m"`
	// DeltaMS is cumulative time gained or lost against the reference at each
	// point. Negative means faster than the reference.
	DeltaMS           []float64 `json:"delta_ms"`
	SpeedMPH          []float64 `json:"speed_mph"`
	ReferenceSpeedMPH []float64 `json:"reference_speed_mph"`
	// Path is the examined lap's ground track at each grid point, so the client
	// can draw both driving lines on the map.
	Path          [][2]float64   `json:"path"`
	ReferencePath [][2]float64   `json:"reference_path"`
	Reference     DeltaReference `json:"reference"`
}

// DeltaQueryParams are the query filters for GET /sessions/:id/delta.
type DeltaQueryParams struct {
	// Lap is the lap to examine. Defaults to the session's last clean lap —
	// the most recent driving, and the one a driver leaving the track wants to
	// look at — rather than to the best lap, which would default to comparing
	// the reference against itself.
	Lap *int `form:"lap"`
	// Reference is "session_best" (the default), "personal_best", or a lap
	// number in this session.
	Reference string `form:"reference"`
	// Points is how many points the shared distance grid carries.
	Points int `form:"points"`
}

// TraceQueryParams are the query filters for
// GET /sessions/:id/analysis/trace.
type TraceQueryParams struct {
	// Channel is "speed" (the default), "lat_g" or "long_g".
	Channel string `form:"channel"`
	// Channels is a comma separated list of up to MaxTraceChannels channel
	// ids. Set, it selects the multi-channel response and Channel is ignored.
	Channels string `form:"channels"`
	// Lap restricts the trace to one lap. Omitted, the whole session is
	// returned.
	Lap *int `form:"lap"`
	// Points is how many points to downsample to.
	Points int `form:"points"`
}

// ── F9: g-g diagram & track heatmap ──────────────────────────────────────────

// GGSector is one angular slice of the friction circle: how much acceleration
// the car actually reached in that direction.
//
// The envelope, not the raw scatter, is what makes the g-g plot readable and
// what the Control score is computed from — so the picture and the number
// cannot disagree.
type GGSector struct {
	// AngleRad is the sector's centre, measured from pure acceleration
	// (positive longitudinal) toward pure right-hand cornering.
	AngleRad float64 `json:"angle_rad"`
	// EnvelopeG is the 95th-percentile magnitude reached in this direction.
	// Zero means the driver never loaded the car this way — which, between
	// braking and cornering, is exactly the coaching moment.
	EnvelopeG float64 `json:"envelope_g"`
	// SampleCount is how many samples fell in this sector.
	SampleCount int `json:"sample_count"`
}

// GGPoint is one downsampled accelerometer reading, in G.
type GGPoint struct {
	LongG float64 `json:"long_g"`
	LatG  float64 `json:"lat_g"`
}

// GGResponse is the g-g diagram: the envelope the Control score reads, plus a
// downsampled scatter to draw underneath it.
type GGResponse struct {
	SessionID uuid.UUID `json:"session_id"`
	// Aligned reports whether the accelerometer frame was successfully rotated
	// into the vehicle's. False means the axes are the device's own and the
	// plot is a rotated blob — the client should say so rather than let a
	// driver read a mounting angle as a driving flaw.
	Aligned bool `json:"aligned"`
	// RotationRad is the applied rotation and RotationConfidence its fit
	// quality, both null when alignment failed.
	RotationRad        *float64 `json:"rotation_rad,omitempty"`
	RotationConfidence *float64 `json:"rotation_confidence,omitempty"`

	// PeakG is the 95th-percentile total acceleration, the scale the envelope
	// should be drawn against. Roundness is the same 0–1 figure Control uses:
	// 1.0 is a fully exploited friction circle, low values an X-shaped plot
	// where the driver brakes and turns but never both.
	PeakG     float64 `json:"peak_g"`
	Roundness float64 `json:"roundness"`

	Sectors []GGSector `json:"sectors"`
	Points  []GGPoint  `json:"points"`
}

// TracePoint is one point of a map trace: where the car was and what the
// requested channel read there.
type TracePoint struct {
	Lat       float64  `json:"lat"`
	Lng       float64  `json:"lng"`
	// DistanceM is distance along the config's racing line, so it is absent
	// for a free drive.
	DistanceM *float64 `json:"distance_m,omitempty"`
	ElapsedS  float64  `json:"elapsed_s"`
	LapNumber *int     `json:"lap_number,omitempty"`
	Value     float64  `json:"value"`
}

// Channels a track heatmap can be coloured by.
const (
	// TraceChannelSpeed is speed in mph.
	TraceChannelSpeed = "speed"
	// TraceChannelLatG is absolute lateral acceleration in G, which needs
	// accelerometer frame alignment to mean anything.
	TraceChannelLatG = "lat_g"
	// TraceChannelLongG is signed longitudinal acceleration in G (braking
	// negative), with the same alignment caveat as lat_g.
	TraceChannelLongG = "long_g"
	// TraceChannelAltitude is altitude in metres.
	TraceChannelAltitude = "altitude"
	// TraceChannelAccelZ is vertical acceleration in G.
	TraceChannelAccelZ = "accel_z"
	// TraceChannelOBDPrefix prefixes an OBD channel: "obd:Engine RPM" reads
	// the "Engine RPM" key of the sample's obd object.
	TraceChannelOBDPrefix = "obd:"

	// MaxTraceChannels caps one multi-channel request: three graphs plus the
	// map's colour channel.
	MaxTraceChannels = 4
)

// TraceResponse is a downsampled GPS trace coloured by one channel.
//
// Downsampling server-side is the entire job: a 20-minute session is roughly
// 12,000 samples and a map needs a few hundred. Min and Max are returned so the
// client can build a colour scale without a second pass over the points.
type TraceResponse struct {
	SessionID uuid.UUID `json:"session_id"`
	Channel   string    `json:"channel"`
	// LapNumber is set when the trace was filtered to one lap.
	LapNumber *int         `json:"lap_number,omitempty"`
	Min       float64      `json:"min"`
	Max       float64      `json:"max"`
	Points    []TracePoint `json:"points"`
}

// TraceChannel describes one channel of a MultiTraceResponse. Min and Max are
// over the returned points, and null when the channel has no reading in any.
type TraceChannel struct {
	ID   string   `json:"id"`
	Unit string   `json:"unit"`
	Min  *float64 `json:"min"`
	Max  *float64 `json:"max"`
}

// MultiTracePoint is one point of a multi-channel trace. Values[i] is
// Channels[i]'s reading here, or null where the channel had none (an OBD
// channel before its first update or across a dropout), so the client can
// break the line rather than draw a drop to zero.
type MultiTracePoint struct {
	Lat       float64    `json:"lat"`
	Lng       float64    `json:"lng"`
	DistanceM *float64   `json:"distance_m,omitempty"`
	ElapsedS  float64    `json:"elapsed_s"`
	LapNumber *int       `json:"lap_number,omitempty"`
	Values    []*float64 `json:"values"`
}

// MultiTraceResponse is a downsampled GPS trace carrying several channels,
// with each position sent once rather than once per channel.
type MultiTraceResponse struct {
	SessionID uuid.UUID         `json:"session_id"`
	LapNumber *int              `json:"lap_number,omitempty"`
	Channels  []TraceChannel    `json:"channels"`
	Points    []MultiTracePoint `json:"points"`
}
