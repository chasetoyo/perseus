package scoring

import (
	"math"

	"perseus/internal/model"
)

// Execution scores how close the driver's best lap came to the best they showed
// in every segment: the gap between the best clean lap and the theoretical best.
// A small gap means they can already put the whole lap together; a large one
// means speed is there but not assembled.
//
// Below MinLapsForConsistency clean laps the theoretical best is close to the
// best lap by construction, so there is nothing honest to say.
func Execution(bestCleanMS int, theoreticalBestMS *int, cleanLaps int, p Params) (*float64, string) {
	if cleanLaps < p.MinLapsForConsistency {
		return nil, model.ReasonInsufficientLaps
	}
	if theoreticalBestMS == nil || *theoreticalBestMS <= 0 {
		return nil, model.ReasonNoSegments
	}
	if bestCleanMS <= 0 {
		return nil, model.ReasonInsufficientLaps
	}
	theoretical := float64(*theoreticalBestMS)
	// Clamped at zero: segment sums and lap timing can differ by a few ms.
	gapPct := math.Max(0, (float64(bestCleanMS)-theoretical)/theoretical*100)
	score := clamp(10*math.Pow(0.5, gapPct/p.ExecutionHalvingPct), 0, 10)
	return &score, ""
}
