package service

import (
	"context"
	"fmt"
	"math"

	"github.com/google/uuid"
	"go.uber.org/zap"

	"perseus/internal/model"
	"perseus/internal/service/scoring"
)

// Bounds on the two visualisation endpoints' payload sizes.
//
// Server-side downsampling is the entire job here. A 20-minute session is
// roughly 12,000 samples and a map or a scatter plot needs a few hundred;
// returning the raw set would move both the bandwidth and the reduction onto
// the phone, where neither belongs.
const (
	defaultTracePoints = 600
	minTracePoints     = 50
	maxTracePoints     = 2000
	// maxGGPoints bounds the scatter drawn beneath the g-g envelope. Past a
	// couple of thousand points the plot is a solid blob and every extra point
	// is bandwidth spent making it darker.
	maxGGPoints = 1500
)

// AnalysisService serves the two visualisations that make the scores legible.
//
// The g-g scatter is the visual explanation of the Control score — the empty
// diagonal between braking and turning is the finding, and seeing it is what
// turns a number into coaching. The heatmap colours the GPS trace by speed or
// lateral load and is the cheapest high-perceived-value thing in the plan.
type AnalysisService interface {
	GetGG(ctx context.Context, sessionID uuid.UUID) (*model.GGResponse, error)
	GetTrace(ctx context.Context, sessionID uuid.UUID, params model.TraceQueryParams) (*model.TraceResponse, error)
}

// analysisRepository is the subset of TelemetryRepository these reads need.
type analysisRepository interface {
	GetSessionByID(ctx context.Context, id uuid.UUID) (*model.Session, error)
	GetAllSamplesForSession(ctx context.Context, sessionID uuid.UUID) ([]model.TelemetrySample, error)
}

type analysisService struct {
	repo   analysisRepository
	params AnalysisParams
	log    *zap.Logger
}

// NewAnalysisService constructs an AnalysisService.
func NewAnalysisService(repo analysisRepository, log *zap.Logger) AnalysisService {
	if log == nil {
		log = zap.NewNop()
	}
	return &analysisService{repo: repo, params: DefaultAnalysisParams(), log: log}
}

// GetGG returns the friction-circle envelope and a scatter to draw beneath it.
//
// The envelope is computed by exactly the function the Control score uses, so
// the picture and the number cannot disagree — a driver who sees a round plot
// and a low grip score would be right to distrust both.
//
// Whether the accelerometer frame was aligned is reported rather than assumed.
// On an unaligned session the axes are the device's own and the plot is a
// rotated blob; the client should say so, because a driver reading a mounting
// angle as a driving flaw is worse served than one shown nothing.
func (s *analysisService) GetGG(ctx context.Context, sessionID uuid.UUID) (*model.GGResponse, error) {
	samples, alignment, err := s.alignedSamples(ctx, sessionID)
	if err != nil {
		return nil, err
	}

	p := s.params.Scoring
	envelope := scoring.ComputeGripEnvelope(samples, p)

	out := &model.GGResponse{
		SessionID: sessionID,
		Aligned:   alignment.OK,
		PeakG:     envelope.PeakG,
		Roundness: envelope.Roundness,
		Sectors:   make([]model.GGSector, 0, len(envelope.SectorG)),
		Points:    ggPoints(samples, p),
	}
	if alignment.OK {
		rotation, confidence := alignment.ThetaRad, alignment.Confidence
		out.RotationRad, out.RotationConfidence = &rotation, &confidence
	}
	for k, limit := range envelope.SectorG {
		out.Sectors = append(out.Sectors, model.GGSector{
			AngleRad:    envelope.SectorAngleRad(k),
			EnvelopeG:   limit,
			SampleCount: envelope.SectorCounts[k],
		})
	}
	return out, nil
}

// ggPoints downsamples the scatter by taking every nth sample.
//
// Uniform stride rather than a random or extremal selection: the scatter's job
// is to show where the driver spent their time, and preferentially keeping
// extremes would draw a filled circle for a driver who touched each limit once.
// The envelope above already reports the limits.
func ggPoints(samples []model.TelemetrySample, p scoring.Params) []model.GGPoint {
	var loaded []model.TelemetrySample
	for _, s := range samples {
		if s.SpeedMPH >= p.ControlMinSpeedMPH {
			loaded = append(loaded, s)
		}
	}

	stride := 1
	if len(loaded) > maxGGPoints {
		stride = int(math.Ceil(float64(len(loaded)) / float64(maxGGPoints)))
	}

	out := make([]model.GGPoint, 0, min(len(loaded), maxGGPoints))
	for i := 0; i < len(loaded); i += stride {
		out = append(out, model.GGPoint{LongG: loaded[i].AccelX, LatG: loaded[i].AccelY})
	}
	return out
}

// GetTrace returns a downsampled GPS trace coloured by one channel.
func (s *analysisService) GetTrace(ctx context.Context, sessionID uuid.UUID, params model.TraceQueryParams) (*model.TraceResponse, error) {
	channel, err := traceChannel(params.Channel)
	if err != nil {
		return nil, err
	}

	samples, _, err := s.alignedSamples(ctx, sessionID)
	if err != nil {
		return nil, err
	}

	filtered := samples
	if params.Lap != nil {
		filtered = nil
		for _, sample := range samples {
			if sample.LapNumber != nil && *sample.LapNumber == *params.Lap {
				filtered = append(filtered, sample)
			}
		}
	}

	out := &model.TraceResponse{
		SessionID: sessionID,
		Channel:   channel,
		LapNumber: params.Lap,
		Points:    []model.TracePoint{},
	}
	if len(filtered) == 0 {
		return out, nil
	}

	first := true
	for _, i := range traceIndices(filtered, channel, tracePoints(params.Points)) {
		sample := filtered[i]
		value := channelValue(sample, channel)
		out.Points = append(out.Points, model.TracePoint{
			Lat:       sample.Lat,
			Lng:       sample.Lng,
			DistanceM: sample.DistanceM,
			ElapsedS:  sample.ElapsedS,
			LapNumber: sample.LapNumber,
			Value:     value,
		})
		if first || value < out.Min {
			out.Min = value
		}
		if first || value > out.Max {
			out.Max = value
		}
		first = false
	}
	return out, nil
}

// traceIndices picks at most limit sample indices, in time order. The first and
// last samples are always kept, and each bucket of the interior keeps its
// min and max value, so peaks and short stops survive downsampling.
func traceIndices(samples []model.TelemetrySample, channel string, limit int) []int {
	n := len(samples)
	if n <= limit {
		idx := make([]int, n)
		for i := range idx {
			idx[i] = i
		}
		return idx
	}
	interior := n - 2
	buckets := (limit - 2) / 2
	idx := make([]int, 0, 2*buckets+2)
	idx = append(idx, 0)
	for b := 0; b < buckets; b++ {
		lo, hi := 1+b*interior/buckets, 1+(b+1)*interior/buckets
		minI, maxI := lo, lo
		for i := lo; i < hi; i++ {
			v := channelValue(samples[i], channel)
			if v < channelValue(samples[minI], channel) {
				minI = i
			}
			if v > channelValue(samples[maxI], channel) {
				maxI = i
			}
		}
		if minI > maxI {
			minI, maxI = maxI, minI
		}
		idx = append(idx, minI)
		if maxI != minI {
			idx = append(idx, maxI)
		}
	}
	return append(idx, n-1)
}

// alignedSamples loads a session's samples and puts them in the vehicle frame.
//
// The stored samples are in the device's own frame — alignment is recorded on
// the session rather than baked into the rows — so every reader of acceleration
// has to apply the rotation itself. Doing it here means the g-g plot and the
// lateral-G heatmap show the same axes the Control score was computed from.
func (s *analysisService) alignedSamples(ctx context.Context, sessionID uuid.UUID) ([]model.TelemetrySample, FrameAlignment, error) {
	sess, err := s.repo.GetSessionByID(ctx, sessionID)
	if err != nil {
		return nil, FrameAlignment{}, fmt.Errorf("get session for analysis: %w", err)
	}
	samples, err := s.repo.GetAllSamplesForSession(ctx, sessionID)
	if err != nil {
		return nil, FrameAlignment{}, fmt.Errorf("get samples for analysis: %w", err)
	}

	alignment := AlignmentFromSession(sess)
	alignment.Apply(samples)
	return samples, alignment, nil
}

func traceChannel(requested string) (string, error) {
	switch requested {
	case "", model.TraceChannelSpeed:
		return model.TraceChannelSpeed, nil
	case model.TraceChannelLatG:
		return model.TraceChannelLatG, nil
	case model.TraceChannelLongG:
		return model.TraceChannelLongG, nil
	default:
		return "", fmt.Errorf("unknown channel %q: %w", requested, model.ErrBadRequest)
	}
}

func channelValue(s model.TelemetrySample, channel string) float64 {
	switch channel {
	case model.TraceChannelLatG:
		return math.Abs(s.AccelY)
	case model.TraceChannelLongG:
		return s.AccelX
	}
	return s.SpeedMPH
}

func tracePoints(requested int) int {
	if requested <= 0 {
		return defaultTracePoints
	}
	return int(math.Min(math.Max(float64(requested), minTracePoints), maxTracePoints))
}
