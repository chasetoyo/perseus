package service

import (
	"math"
	"sort"

	"perseus/internal/model"
)

// Geometry derived from uploaded telemetry.
//
// The catalog's seeded driving lines average ~110m between points, which is
// enough to draw a track and not enough to measure one — summing their chords
// under-reports length by a median 4.8% (see docs/track-data.md). Session
// samples arrive at roughly 10Hz, a few metres apart at racing speed, so the
// same arithmetic on real laps is accurate. This file turns laps into the
// geometry the catalog is missing.
//
// Everything here is pure: no database, no clock, no logger. The caller loads
// laps and persists the result.

const (
	// MinLapsForGeometry is the fewest laps worth deriving from. Below this a
	// single unusual lap dominates the median and the result is a guess with
	// a confident shape.
	MinLapsForGeometry = 5

	// DrivingLineResolution is how many points the derived line carries. At a
	// 3km circuit that is a point every 15m — dense enough to measure and to
	// find corners, and small enough to ship to a phone in a catalog sync.
	DrivingLineResolution = 200

	// MaxLapSpread is how much lap distances may disagree, as a coefficient
	// of variation, before the set is rejected. Laps of the same layout vary
	// by the width of the racing line; 5% is far more than that and means
	// something else is in the set — a different config, an off, a lap the
	// timer mis-split.
	MaxLapSpread = 0.05

	// CornerMaxRadiusM is the tightest radius still counted as a straight. A
	// racetrack apex runs 20–150m; anything flatter than this is a kink or
	// GPS noise, not a corner worth naming.
	CornerMaxRadiusM = 250

	// CornerMinSeparationM keeps a single long corner from being reported as
	// several apexes, by suppressing lesser peaks within this distance of a
	// stronger one.
	CornerMinSeparationM = 60

	// MaxCorners caps the output. Nothing in the catalog needs more, and a
	// line noisy enough to produce this many has failed some other way.
	MaxCorners = 40

	earthRadiusM = 6371008.8
)

// DeriveGeometry computes a config's geometry from its laps, or returns nil
// when the laps do not support a trustworthy answer.
//
// Returning nil is the common and correct outcome for a thin set. A catalog
// row that stays empty costs a driver a map; one filled from four ragged laps
// costs them a wrong measurement they have no way to question.
func DeriveGeometry(laps []model.LapPath) *model.DerivedGeometry {
	usable := make([][]model.GeoPoint, 0, len(laps))
	distances := make([]float64, 0, len(laps))

	for _, lap := range laps {
		// Two points describe a line segment, not a lap. The resampler needs
		// real distance to divide.
		if len(lap.Points) < 3 {
			continue
		}
		d := PathLengthM(lap.Points)
		if d <= 0 {
			continue
		}
		usable = append(usable, lap.Points)
		distances = append(distances, d)
	}

	if len(usable) < MinLapsForGeometry {
		return nil
	}

	spread := coefficientOfVariation(distances)
	if medianOf(distances) <= 0 || spread > MaxLapSpread {
		return nil
	}

	resampled := make([][]model.GeoPoint, 0, len(usable))
	for _, points := range usable {
		// Smooth before resampling, not after. Per-sample scatter inflates a
		// lap's cumulative distance, and telemetry is sampled by time, so a
		// slow corner accumulates that inflation faster per metre than a fast
		// straight. Resampling an unsmoothed lap therefore puts "60% around
		// the lap" in a different physical place on every lap, and the median
		// across them smears into wiggles the corner detector reads as
		// apexes. Measured on seeded 10Hz laps of a 1303m oval: 1324m and
		// five corners before, 1303m and two after.
		resampled = append(resampled, ResampleByDistance(SmoothPath(points), DrivingLineResolution))
	}

	line := MedianLine(resampled)
	if len(line) == 0 {
		return nil
	}

	return &model.DerivedGeometry{
		LengthM:     ClosedPathLengthM(line),
		DrivingLine: line,
		Corners:     DetectCorners(line),
		LapsUsed:    len(usable),
		SpreadPct:   spread * 100,
	}
}

// ClosedPathLengthM is the length of a loop: the path plus the segment from
// its last point back to its first.
//
// Measured on the *median* line rather than by taking the median of the raw
// lap distances, which is the mistake this replaces. Summing a raw lap
// inflates it: GPS scatter is independent per sample, samples sit a few
// metres apart at racing speed, and every wobble adds length that the car
// never travelled. On eight laps of a 1302m synthetic oval with ±3m of noise
// that came out 1403m — 7.7% long, worse than the sparse-polyline error this
// whole exercise exists to avoid.
//
// The median line has that noise suppressed twice over: across laps by the
// median, and along the lap by resampling to points far enough apart that
// scatter no longer dominates the spacing. What is left is the chord-cutting
// error of a 200-point polygon, which on a 250m-radius bend is under a
// hundredth of a percent.
func ClosedPathLengthM(loop []model.GeoPoint) float64 {
	if len(loop) < 2 {
		return 0
	}
	return PathLengthM(loop) + HaversineM(loop[len(loop)-1], loop[0])
}

// SmoothRadiusM is how far either side of a point its neighbours are averaged
// in. Six metres is a couple of samples at racing speed — enough to cancel
// scatter, and far too short to round off a corner: on an 80m-radius apex the
// averaging pulls the line in by under a tenth of a metre.
const SmoothRadiusM = 6.0

// SmoothPath replaces each point with the mean of its neighbours within
// SmoothRadiusM along the path.
//
// By distance rather than by a fixed number of neighbours, because the sample
// rate is fixed in *time*: a count-based window spans a few metres in a hairpin
// and tens of metres on a straight, and the wide version is what cuts corners.
func SmoothPath(points []model.GeoPoint) []model.GeoPoint {
	if len(points) < 3 {
		return points
	}

	cumulative := make([]float64, len(points))
	for i := 1; i < len(points); i++ {
		cumulative[i] = cumulative[i-1] + HaversineM(points[i-1], points[i])
	}

	out := make([]model.GeoPoint, len(points))
	lo, hi := 0, 0
	for i := range points {
		for cumulative[i]-cumulative[lo] > SmoothRadiusM {
			lo++
		}
		if hi < i {
			hi = i
		}
		for hi+1 < len(points) && cumulative[hi+1]-cumulative[i] <= SmoothRadiusM {
			hi++
		}

		var sumLat, sumLng float64
		for j := lo; j <= hi; j++ {
			sumLat += points[j].Lat
			sumLng += points[j].Lng
		}
		n := float64(hi - lo + 1)
		out[i] = model.GeoPoint{Lat: sumLat / n, Lng: sumLng / n}
	}
	return out
}

// PathLengthM sums the great-circle distance along a path.
func PathLengthM(points []model.GeoPoint) float64 {
	total := 0.0
	for i := 1; i < len(points); i++ {
		total += HaversineM(points[i-1], points[i])
	}
	return total
}

// HaversineM is the great-circle distance between two points, in metres.
func HaversineM(a, b model.GeoPoint) float64 {
	lat1 := a.Lat * math.Pi / 180
	lat2 := b.Lat * math.Pi / 180
	dLat := (b.Lat - a.Lat) * math.Pi / 180
	dLng := (b.Lng - a.Lng) * math.Pi / 180

	h := math.Sin(dLat/2)*math.Sin(dLat/2) +
		math.Cos(lat1)*math.Cos(lat2)*math.Sin(dLng/2)*math.Sin(dLng/2)
	return 2 * earthRadiusM * math.Asin(math.Min(1, math.Sqrt(h)))
}

// ResampleByDistance returns exactly n points spaced evenly by distance along
// the path.
//
// Distance, not time or sample index: laps are recorded at a fixed rate, so a
// slow corner carries far more samples than a fast straight, and averaging by
// index would weight the corner as though it were most of the lap. Spacing by
// distance makes index i mean the same place on every lap, which is what lets
// the median below compare like with like.
func ResampleByDistance(points []model.GeoPoint, n int) []model.GeoPoint {
	if n < 2 || len(points) < 2 {
		return nil
	}

	cumulative := make([]float64, len(points))
	for i := 1; i < len(points); i++ {
		cumulative[i] = cumulative[i-1] + HaversineM(points[i-1], points[i])
	}
	total := cumulative[len(cumulative)-1]
	if total <= 0 {
		return nil
	}

	out := make([]model.GeoPoint, n)
	for i := 0; i < n; i++ {
		out[i] = pointAtDistance(points, cumulative, total*float64(i)/float64(n))
	}
	return out
}

func pointAtDistance(points []model.GeoPoint, cumulative []float64, target float64) model.GeoPoint {
	for i := 1; i < len(cumulative); i++ {
		if cumulative[i] < target {
			continue
		}
		span := cumulative[i] - cumulative[i-1]
		f := 0.0
		if span > 0 {
			f = (target - cumulative[i-1]) / span
		}
		return model.GeoPoint{
			Lat: points[i-1].Lat + (points[i].Lat-points[i-1].Lat)*f,
			Lng: points[i-1].Lng + (points[i].Lng-points[i-1].Lng)*f,
		}
	}
	return points[len(points)-1]
}

// MedianLine takes the component-wise median across laps at each index.
//
// Median rather than mean, and that is the whole point: one lap with a wide
// entry, a spin, or a burst of GPS drift moves a mean and cannot move a
// median past the middle of the pack. The output is the line most laps
// actually took.
func MedianLine(laps [][]model.GeoPoint) []model.GeoPoint {
	if len(laps) == 0 {
		return nil
	}
	n := len(laps[0])
	if n == 0 {
		return nil
	}

	lats := make([]float64, 0, len(laps))
	lngs := make([]float64, 0, len(laps))
	out := make([]model.GeoPoint, n)

	for i := 0; i < n; i++ {
		lats = lats[:0]
		lngs = lngs[:0]
		for _, lap := range laps {
			if len(lap) != n {
				continue
			}
			lats = append(lats, lap[i].Lat)
			lngs = append(lngs, lap[i].Lng)
		}
		if len(lats) == 0 {
			return nil
		}
		out[i] = model.GeoPoint{Lat: medianOf(lats), Lng: medianOf(lngs)}
	}
	return out
}

// DetectCorners finds apexes on a closed line.
//
// A corner is a *run* of sustained curvature, not a spike. A constant-radius
// arc — most of any oval, and the whole of a long sweeper — has no single
// point of maximum curvature, so peak-picking fragments it into several false
// apexes. Instead the line is cut into stretches where curvature stays above
// the threshold with a constant hand of turn, and each stretch yields one
// apex: its tightest point.
//
// Curvature is the reciprocal of the radius of the circle through three
// points, a property of the shape alone — it does not care how fast the car
// went or which way round the track runs. The three points span roughly 25m
// so the measurement is a real arc rather than the wobble between adjacent
// samples, where curvature is mostly noise.
func DetectCorners(line []model.GeoPoint) []model.GeoPoint {
	n := len(line)
	if n < 8 {
		return nil
	}

	spacing := PathLengthM(line) / float64(n)
	if spacing <= 0 {
		return nil
	}

	// A stencil arm of roughly 25m: long enough that GPS scatter averages
	// out, short enough not to smooth a hairpin into a curve.
	arm := int(math.Round(25 / spacing))
	if arm < 1 {
		arm = 1
	}
	if arm > n/8 {
		arm = n / 8
	}

	curvature := make([]float64, n) // signed: the sign is the hand of turn
	for i := 0; i < n; i++ {
		curvature[i] = signedCurvature(line[(i-arm+n)%n], line[i], line[(i+arm)%n])
	}

	threshold := 1.0 / CornerMaxRadiusM

	// Start the walk somewhere that is definitely not mid-corner, so a corner
	// straddling index 0 is not cut in half. A line that never drops below
	// the threshold — a tight enough circle — starts at its flattest point
	// and reads as a single corner, which is what it is.
	startAt := -1
	flattest := 0
	for i := 0; i < n; i++ {
		if math.Abs(curvature[i]) < math.Abs(curvature[flattest]) {
			flattest = i
		}
		if math.Abs(curvature[i]) < threshold {
			startAt = i
		}
	}
	if startAt < 0 {
		startAt = flattest
	}

	// The shortest stretch worth calling a corner. Below this it is a kink or
	// a run of noise that happened to clear the threshold.
	minRun := int(math.Round(CornerMinSeparationM / 3 / spacing))
	if minRun < 2 {
		minRun = 2
	}

	type apex struct {
		index int
		value float64
	}
	found := make([]apex, 0, 16)

	runStart, runSign := -1, 0.0
	closeRun := func(endExclusive int) {
		if runStart < 0 {
			return
		}
		length := endExclusive - runStart
		if length >= minRun {
			best := runStart
			for j := runStart; j < endExclusive; j++ {
				idx := (startAt + j) % n
				if math.Abs(curvature[idx]) > math.Abs(curvature[(startAt+best)%n]) {
					best = j
				}
			}
			// A constant-radius arc has no tightest point, so the scan above
			// settles on its first. Its middle is the apex a driver would
			// recognise.
			apexAt := best
			if math.Abs(curvature[(startAt+best)%n])-math.Abs(curvature[(startAt+runStart)%n]) < threshold*0.05 {
				apexAt = runStart + length/2
			}
			idx := (startAt + apexAt) % n
			found = append(found, apex{index: idx, value: math.Abs(curvature[idx])})
		}
		runStart, runSign = -1, 0
	}

	for offset := 0; offset < n; offset++ {
		c := curvature[(startAt+offset)%n]
		sign := 0.0
		if c > 0 {
			sign = 1
		} else if c < 0 {
			sign = -1
		}

		if math.Abs(c) < threshold {
			closeRun(offset)
			continue
		}
		// A change of hand ends one corner and begins the next, even with no
		// straight between them — that is an esse, not one long bend.
		if runStart >= 0 && sign != runSign {
			closeRun(offset)
		}
		if runStart < 0 {
			runStart, runSign = offset, sign
		}
	}
	closeRun(n)

	if len(found) > MaxCorners {
		sort.SliceStable(found, func(a, b int) bool { return found[a].value > found[b].value })
		found = found[:MaxCorners]
	}

	sort.Slice(found, func(a, b int) bool { return found[a].index < found[b].index })
	corners := make([]model.GeoPoint, 0, len(found))
	for _, f := range found {
		corners = append(corners, line[f.index])
	}
	return corners
}

// signedCurvature is 1/R for the circle through three points, computed on a
// local flat projection, with the sign giving the hand of turn. Zero when
// they are collinear.
func signedCurvature(a, b, c model.GeoPoint) float64 {
	// Equirectangular around b. Over the tens of metres involved the error is
	// far below GPS noise, and it keeps the arithmetic in metres.
	cosLat := math.Cos(b.Lat * math.Pi / 180)
	toXY := func(p model.GeoPoint) (float64, float64) {
		return earthRadiusM * (p.Lng - b.Lng) * math.Pi / 180 * cosLat,
			earthRadiusM * (p.Lat - b.Lat) * math.Pi / 180
	}
	ax, ay := toXY(a)
	bx, by := toXY(b)
	cx, cy := toXY(c)

	// Twice the signed triangle area: its sign is the direction of turn.
	area2 := (bx-ax)*(cy-ay) - (by-ay)*(cx-ax)
	ab := math.Hypot(bx-ax, by-ay)
	bc := math.Hypot(cx-bx, cy-by)
	ca := math.Hypot(ax-cx, ay-cy)
	denom := ab * bc * ca
	if denom == 0 {
		return 0
	}
	return 2 * area2 / denom
}

func medianOf(values []float64) float64 {
	if len(values) == 0 {
		return 0
	}
	sorted := append([]float64(nil), values...)
	sort.Float64s(sorted)
	mid := len(sorted) / 2
	if len(sorted)%2 == 1 {
		return sorted[mid]
	}
	return (sorted[mid-1] + sorted[mid]) / 2
}

func coefficientOfVariation(values []float64) float64 {
	if len(values) < 2 {
		return 0
	}
	mean := 0.0
	for _, v := range values {
		mean += v
	}
	mean /= float64(len(values))
	if mean == 0 {
		return 0
	}
	variance := 0.0
	for _, v := range values {
		variance += (v - mean) * (v - mean)
	}
	return math.Sqrt(variance/float64(len(values))) / mean
}

func abs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}
