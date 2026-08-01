package model

// Track geometry derived from uploaded telemetry.
//
// These live in model rather than service because both the computation and
// the repository that feeds and persists it need them, and service already
// depends on repository.

// GeoPoint is a position in degrees.
type GeoPoint struct {
	Lat float64 `json:"lat"`
	Lng float64 `json:"lng"`
}

// LapPath is one completed lap's positions, in the order they were recorded.
type LapPath struct {
	SessionID string
	LapNumber int
	Points    []GeoPoint
}

// DerivedGeometry is the product of one config's laps.
type DerivedGeometry struct {
	// LengthM is measured along DrivingLine, closed back to its start —
	// deliberately not the median of the raw lap distances, which GPS scatter
	// inflates by several percent. See service.ClosedPathLengthM.
	LengthM float64

	// DrivingLine is the median racing line, at equal distance around the lap.
	DrivingLine []GeoPoint

	// Corners are the apexes found on that line.
	Corners []GeoPoint

	// LapsUsed is how many laps survived filtering — the honest measure of
	// how much this result should be trusted.
	LapsUsed int

	// SpreadPct is the coefficient of variation of lap distance, as a
	// percentage. High means the laps disagree about the shape of the
	// circuit, which usually means they are not all the same layout.
	SpreadPct float64
}
