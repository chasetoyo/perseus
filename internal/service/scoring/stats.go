package scoring

import (
	"math"
	"sort"
)

// clamp bounds v to [lo, hi].
func clamp(v, lo, hi float64) float64 {
	return math.Max(lo, math.Min(hi, v))
}

// median is the middle value of an unsorted slice, averaging the two middle
// values for an even count. Returns 0 for an empty slice; callers guard on
// length before that can matter.
func median(values []float64) float64 {
	if len(values) == 0 {
		return 0
	}
	sorted := append([]float64(nil), values...)
	sort.Float64s(sorted)
	return medianSorted(sorted)
}

func medianSorted(sorted []float64) float64 {
	n := len(sorted)
	if n == 0 {
		return 0
	}
	if n%2 == 1 {
		return sorted[n/2]
	}
	return (sorted[n/2-1] + sorted[n/2]) / 2
}

// percentile is the linear-interpolated percentile of an unsorted slice.
func percentile(values []float64, q float64) float64 {
	if len(values) == 0 {
		return 0
	}
	sorted := append([]float64(nil), values...)
	sort.Float64s(sorted)
	return percentileSorted(sorted, q)
}

func percentileSorted(sorted []float64, q float64) float64 {
	n := len(sorted)
	if n == 0 {
		return 0
	}
	if n == 1 {
		return sorted[0]
	}
	pos := clamp(q, 0, 1) * float64(n-1)
	lo := int(math.Floor(pos))
	hi := int(math.Ceil(pos))
	if lo == hi {
		return sorted[lo]
	}
	return sorted[lo] + (sorted[hi]-sorted[lo])*(pos-float64(lo))
}

// relativeMAD is the median absolute deviation scaled to a standard-deviation
// equivalent and expressed as a fraction of the median.
//
// MAD rather than standard deviation because one surviving outlier — a traffic
// lap the classifier let through, a lap where the driver lifted for a flag —
// moves it far less. The 1.4826 factor makes it comparable to a standard
// deviation for normally distributed data, so the constants that consume it
// stay intuitive.
//
// Reports false when the median is not positive, which cannot describe a spread.
func relativeMAD(values []float64) (float64, bool) {
	if len(values) == 0 {
		return 0, false
	}
	m := median(values)
	if m <= 0 {
		return 0, false
	}
	deviations := make([]float64, len(values))
	for i, v := range values {
		deviations[i] = math.Abs(v - m)
	}
	return 1.4826 * median(deviations) / m, true
}

// theilSen is the median of the pairwise slopes through a set of points: a
// regression that ignores up to ~29% of the data being wrong.
//
// Least squares would let one traffic lap that slipped through classification
// flip the sign of a session's improvement, which is the one thing this score
// must not do — telling a driver who got faster that they got slower is worse
// than telling them nothing.
//
// Reports false when no two points have distinct x values.
func theilSen(x, y []float64) (float64, bool) {
	slopes := pairwiseSlopes(x, y)
	if len(slopes) == 0 {
		return 0, false
	}
	return median(slopes), true
}

// cautiousSlope is the end of Sen's confidence range for the Theil–Sen slope
// that lies nearest zero, or zero when the range includes it: the trend the
// data supports once ordinary scatter is allowed for. marginSD is the half-width
// of the range in standard deviations.
//
// Reports false when no two points have distinct x values.
func cautiousSlope(x, y []float64, marginSD float64) (float64, bool) {
	slopes := pairwiseSlopes(x, y)
	if len(slopes) == 0 {
		return 0, false
	}
	sort.Float64s(slopes)

	// The standard deviation of the Mann–Kendall count for n points says how
	// many ranks either side of the median slope chance alone can move it.
	n := float64(len(x))
	sd := math.Sqrt(n * (n - 1) * (2*n + 5) / 18)
	// Nearest rank: rounding outward lets one traffic lap in six cancel a steady gain.
	k := max(0, int(math.Round((float64(len(slopes))-marginSD*sd)/2)))
	lo, hi := slopes[k], slopes[len(slopes)-1-k]
	switch {
	case lo > 0:
		return lo, true
	case hi < 0:
		return hi, true
	default:
		return 0, true
	}
}

// pairwiseSlopes is the slope between every two points with distinct x values.
func pairwiseSlopes(x, y []float64) []float64 {
	if len(x) != len(y) || len(x) < 2 {
		return nil
	}
	slopes := make([]float64, 0, len(x)*(len(x)-1)/2)
	for i := 0; i < len(x); i++ {
		for j := i + 1; j < len(x); j++ {
			dx := x[j] - x[i]
			if dx == 0 {
				continue
			}
			slopes = append(slopes, (y[j]-y[i])/dx)
		}
	}
	return slopes
}

// span is the difference between the largest and smallest value.
func span(values []float64) float64 {
	if len(values) == 0 {
		return 0
	}
	lo, hi := values[0], values[0]
	for _, v := range values[1:] {
		lo = math.Min(lo, v)
		hi = math.Max(hi, v)
	}
	return hi - lo
}

// detrendedMAD is relativeMAD of the residuals around the Theil–Sen line, as a
// fraction of the median of y (the lap time, not the residual). Reports false
// when no trend can be fitted or the median is not positive.
func detrendedMAD(x, y []float64) (float64, bool) {
	slope, ok := theilSen(x, y)
	if !ok {
		return 0, false
	}
	m := median(y)
	if m <= 0 {
		return 0, false
	}
	residuals := make([]float64, len(y))
	for i := range y {
		residuals[i] = y[i] - slope*x[i]
	}
	rm := median(residuals)
	deviations := make([]float64, len(residuals))
	for i, r := range residuals {
		deviations[i] = math.Abs(r - rm)
	}
	return 1.4826 * median(deviations) / m, true
}
