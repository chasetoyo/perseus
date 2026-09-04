package scoring

import (
	"math"

	"perseus/internal/model"
)

// Handling is the v1.5 handling score, kept so the deprecated
// session_summaries.score_handling column keeps being written for one release
// while the app migrates to Control.
//
// It measures mean lateral jerk over racing-lap samples: 0 G/s scores 10,
// HandlingZeroJerkGPerS or above scores 0. Control supersedes it on two counts
// — it reads the whole acceleration vector rather than the lateral axis alone,
// and it normalises by the car's own peak grip rather than by a fixed constant.
//
// Deprecated: write Control instead. This function is removed with the column.
func Handling(samples []model.TelemetrySample, p Params) (*float64, string) {
	var racing []model.TelemetrySample
	for _, s := range samples {
		if s.LapNumber != nil && *s.LapNumber > 0 {
			racing = append(racing, s)
		}
	}
	if len(racing) < p.MinSamplesForHandling {
		return nil, model.ReasonInsufficientSamples
	}

	sum := 0.0
	pairs := 0
	for i := 1; i < len(racing); i++ {
		prev, cur := racing[i-1], racing[i]
		if *prev.LapNumber != *cur.LapNumber {
			continue
		}
		dt := cur.ElapsedS - prev.ElapsedS
		if dt <= 0 || dt > p.MaxSampleGapS {
			continue
		}
		sum += math.Abs(cur.AccelY-prev.AccelY) / dt
		pairs++
	}
	if pairs == 0 {
		return nil, model.ReasonInsufficientSamples
	}

	meanJerk := sum / float64(pairs)
	score := clamp(10*(1-meanJerk/p.HandlingZeroJerkGPerS), 0, 10)
	return &score, ""
}
