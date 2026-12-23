package service

import (
	"encoding/json"
	"math"

	"perseus/internal/model"
)

// DistanceMapperParams bounds the projection search.
type DistanceMapperParams struct {
	// Resolution is how many points the driving line is resampled to. Higher
	// is more precise and slower; at a 4 km circuit, 2000 points is a segment
	// every 2 m, well below GPS noise.
	Resolution int

	// MaxOffLineM is how far a sample may sit from the line and still be
	// projected onto it. Beyond this the car was not on the racing line at
	// all — an off, a pit lane, a paddock crawl — and an arc length would be
	// fiction.
	MaxOffLineM float64

	// SearchBackM and SearchForwardM bound the window, relative to the
	// previous sample's distance, searched for the nearest point.
	//
	// This window is what stops the mapper jumping across the track. On any
	// circuit with adjacent straights or a crossover, the globally nearest
	// point to a sample can be on the far side of the lap, and a global
	// search would teleport the car there and back. Searching near where the
	// car just was resolves the ambiguity the same way a human would.
	//
	// These are the most the window may be; SearchBackLaps and
	// SearchForwardLaps shrink it on short tracks.
	SearchBackM    float64
	SearchForwardM float64

	// SearchBackLaps and SearchForwardLaps bound the same window as a fraction
	// of the lap. On a 170 m loop, 150 m ahead is the whole lap, so the window
	// would reach the far side a few metres away. The forward bound grows by how
	// far the car may have driven since the previous sample, so a dropout or a
	// 1 Hz receiver does not leave the car beyond it.
	SearchBackLaps    float64
	SearchForwardLaps float64

	// MaxBacktrackM is how far distance may decrease between consecutive
	// samples before the decrease is rejected as GPS scatter rather than
	// believed as reversing. Without this guard, noise at low speed walks the
	// distance backwards and every downstream delta trace inherits the wobble.
	MaxBacktrackM float64
}

// DefaultDistanceMapperParams is the Phase 1 parameter set.
func DefaultDistanceMapperParams() DistanceMapperParams {
	return DistanceMapperParams{
		Resolution:        2000,
		MaxOffLineM:       50.0,
		SearchBackM:       30.0,
		SearchForwardM:    150.0,
		SearchBackLaps:    1.0 / 20,
		SearchForwardLaps: 1.0 / 8,
		MaxBacktrackM:     5.0,
	}
}

// DistanceMapper projects GPS samples onto a config's racing line, yielding
// arc length from the start of the line.
//
// Distance is the axis every comparison feature needs. Two laps compared by
// time diverge and stop describing the same corner; compared by distance,
// index i means the same place on every lap, which is what makes delta traces,
// segment timing, and corner windows possible at all.
type DistanceMapper struct {
	line       []model.GeoPoint
	cumulative []float64 // arc length at each line point
	totalM     float64
	closed     bool // the line ends where it starts
	params     DistanceMapperParams
}

// NewDistanceMapper resamples a driving line and prepares it for projection.
// Returns nil when the line is too short to describe a lap, which is the
// signal to leave distance_m null rather than invent it.
func NewDistanceMapper(line []model.GeoPoint, p DistanceMapperParams) *DistanceMapper {
	if len(line) < 2 {
		return nil
	}

	// Resample to a uniform spacing so the nearest-point search has consistent
	// resolution everywhere: a raw line is dense in corners and sparse on
	// straights, exactly where the search window most needs the opposite.
	resampled := ResampleByDistance(line, p.Resolution)
	if len(resampled) < 2 {
		return nil
	}

	cumulative := make([]float64, len(resampled))
	for i := 1; i < len(resampled); i++ {
		cumulative[i] = cumulative[i-1] + HaversineM(resampled[i-1], resampled[i])
	}
	total := cumulative[len(cumulative)-1]
	if total <= 0 {
		return nil
	}

	return &DistanceMapper{
		line: resampled, cumulative: cumulative, totalM: total,
		closed: line[0] == line[len(line)-1], params: p,
	}
}

// LengthM is the mapped line's total arc length.
func (m *DistanceMapper) LengthM() float64 { return m.totalM }

// MapSession writes distance_m onto every sample it can place, in place.
//
// Samples are processed in the order given, restarting the search at each lap
// boundary: a lap begins at the start line, so carrying the previous lap's
// position across the boundary would fight the monotonicity guard for the
// whole first corner. Returns how many samples were placed.
func (m *DistanceMapper) MapSession(samples []model.TelemetrySample) int {
	placed := 0
	prevDistance := -1.0
	prevLap := math.MinInt32
	prev := 0 // the last sample placed

	for i := range samples {
		lap := math.MinInt32
		if samples[i].LapNumber != nil {
			lap = *samples[i].LapNumber
		}
		if lap != prevLap {
			prevDistance = -1.0
			prevLap = lap
		}

		// Either speed may be the higher one: the car can brake or accelerate
		// while its samples are missing.
		travelledM := math.Max(samples[prev].SpeedMPH, samples[i].SpeedMPH) * mphToMPS *
			(samples[i].ElapsedS - samples[prev].ElapsedS)
		d, ok := m.project(&samples[i], prevDistance, travelledM)
		if !ok {
			samples[i].DistanceM = nil
			continue
		}

		distance := d
		samples[i].DistanceM = &distance
		prevDistance = distance
		prev = i
		placed++
	}
	return placed
}

// project finds the arc length of the line point nearest a sample, searching a
// window around prevDistance when one is known. travelledM is about how far the
// car drove since then. Reports false when the sample is farther from the line
// than MaxOffLineM.
func (m *DistanceMapper) project(s *model.TelemetrySample, prevDistance, travelledM float64) (float64, bool) {
	p := model.GeoPoint{Lat: s.Lat, Lng: s.Lng}

	lo, hi := 0, len(m.line)-1
	if prevDistance >= 0 {
		back := math.Min(m.params.SearchBackM, m.totalM*m.params.SearchBackLaps)
		forward := math.Min(m.params.SearchForwardM, m.totalM*m.params.SearchForwardLaps+math.Max(0, travelledM))
		lo = m.indexAtDistance(prevDistance - back)
		hi = m.indexAtDistance(prevDistance + forward)
	}

	best, bestDistM := m.nearest(p, lo, hi)

	// A windowed search that found nothing close enough may simply have been
	// looking in the wrong place — a lap boundary missed, a long dropout. Fall
	// back to the whole line once before giving up.
	if bestDistM > m.params.MaxOffLineM && prevDistance >= 0 {
		best, bestDistM = m.nearest(p, 0, len(m.line)-1)
	}
	if best < 0 || bestDistM > m.params.MaxOffLineM {
		return 0, false
	}

	distance := m.cumulative[best]

	// On a closed line the start is also the end, and a lap's first samples can
	// sit a few metres before it. They begin this lap; placed at the end, they
	// would hold the whole lap there.
	if prevDistance < 0 && m.closed && m.totalM-distance <= m.params.SearchBackM {
		return 0, true
	}

	// Monotonicity guard. Small backwards steps are GPS scatter and are held
	// at the previous value; a large one is a genuine relocation — the fallback
	// search above, or a car that really did go backwards — and is believed.
	if prevDistance >= 0 {
		back := prevDistance - distance
		if back > 0 && back <= m.params.MaxBacktrackM {
			return prevDistance, true
		}
	}
	return distance, true
}

// DistanceAt is the arc length of the line point nearest an arbitrary point,
// searched globally. Reports false when the point is farther from the line than
// MaxOffLineM.
//
// Unlike project this takes no previous position, because its callers are
// fixed track features — split-line midpoints, corner apexes — rather than a
// moving car. There is no trajectory to disambiguate with, so a split line
// placed near a crossover can in principle bind to the wrong side of it; that
// is a property of the geometry, not of the search, and is why the derived
// boundaries are sorted and de-duplicated before use.
func (m *DistanceMapper) DistanceAt(p model.GeoPoint) (float64, bool) {
	best, bestDistM := m.nearest(p, 0, len(m.line)-1)
	if best < 0 || bestDistM > m.params.MaxOffLineM {
		return 0, false
	}
	return m.cumulative[best], true
}

// nearest returns the index of the line point in [lo, hi] closest to p and its
// haversine distance in metres, or -1 and MaxFloat64 for an empty range.
//
// Candidates are ranked by equirectangular squared distance, which orders
// points the same way as haversine over a track's few kilometres without trig
// per point; only the winner gets the exact distance.
// shortcut: ignores the antimeridian, fine while no track straddles ±180°.
func (m *DistanceMapper) nearest(p model.GeoPoint, lo, hi int) (int, float64) {
	if hi < lo {
		return -1, math.MaxFloat64
	}
	i, d := nearestIndex(m.line[lo:hi+1], p)
	return lo + i, d
}

// nearestIndex is the search behind nearest, over a non-empty line.
func nearestIndex(line []model.GeoPoint, p model.GeoPoint) (int, float64) {
	kx := math.Cos(p.Lat * math.Pi / 180)
	best, bestSq := 0, math.MaxFloat64
	for i := range line {
		dy := line[i].Lat - p.Lat
		dx := (line[i].Lng - p.Lng) * kx
		if d := dx*dx + dy*dy; d < bestSq {
			best, bestSq = i, d
		}
	}
	return best, HaversineM(p, line[best])
}

// indexAtDistance is the line index at or after an arc length, clamped to the
// line. Distances outside the line are clamped rather than wrapped: a lap that
// runs past the end of the line is better left unplaced than folded onto its
// own start.
func (m *DistanceMapper) indexAtDistance(target float64) int {
	if target <= 0 {
		return 0
	}
	if target >= m.totalM {
		return len(m.line) - 1
	}
	// Binary search over the cumulative arc lengths, which are sorted.
	lo, hi := 0, len(m.cumulative)-1
	for lo < hi {
		mid := (lo + hi) / 2
		if m.cumulative[mid] < target {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	return lo
}

// ParseDrivingLine decodes a track config's sample_driving_line JSONB.
//
// The stored shape is {"points": [{"lat": .., "lng": ..}, ...]} — a contract
// with the mobile client, not an implementation detail — but configs written
// by other paths carry a bare [[lat, lng], ...] array, so both are accepted.
func ParseDrivingLine(raw *json.RawMessage) []model.GeoPoint {
	if raw == nil || len(*raw) == 0 {
		return nil
	}

	var wrapper struct {
		Points []model.GeoPoint `json:"points"`
	}
	if err := json.Unmarshal(*raw, &wrapper); err == nil && len(wrapper.Points) > 0 {
		return wrapper.Points
	}

	var pairs [][]float64
	if err := json.Unmarshal(*raw, &pairs); err != nil {
		return nil
	}
	out := make([]model.GeoPoint, 0, len(pairs))
	for _, p := range pairs {
		if len(p) >= 2 {
			out = append(out, model.GeoPoint{Lat: p[0], Lng: p[1]})
		}
	}
	return out
}
