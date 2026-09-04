package service

import "perseus/internal/service/scoring"

// AnalysisParams is every tunable constant the session-analysis pipeline uses,
// gathered into one value.
//
// Each stage still owns its own params struct — that is where the constants are
// documented and where a reader looks for them. This type exists so the
// pipeline has a single thing to be configured with, rather than six
// independent Default…() calls scattered across its stages where one could
// quietly diverge from another. It is also what a calibration harness varies:
// re-scoring a corpus of sessions under a different parameter set is a change
// to one value here, which is the whole reason the constants were isolated.
//
// None of these values is measured. They are defensible starting points that
// must be validated against real session distributions before the scores they
// produce are trusted.
type AnalysisParams struct {
	Frame      FrameAlignmentParams
	Distance   DistanceMapperParams
	Classifier LapClassifierParams
	Segment    SegmentComputerParams
	Corner     CornerComputerParams
	Scoring    scoring.Params
}

// DefaultAnalysisParams is the parameter set the pipeline runs with.
func DefaultAnalysisParams() AnalysisParams {
	return AnalysisParams{
		Frame:      DefaultFrameAlignmentParams(),
		Distance:   DefaultDistanceMapperParams(),
		Classifier: DefaultLapClassifierParams(),
		Segment:    DefaultSegmentComputerParams(),
		Corner:     DefaultCornerComputerParams(),
		Scoring:    scoring.DefaultParams(),
	}
}
