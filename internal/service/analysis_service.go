package service

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"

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
	// obdHoldS is how long an OBD reading is carried forward. Past it the
	// adapter dropped out, the same 5 s rule as a GPS gap, and the channel
	// reads null rather than a stale value.
	obdHoldS = 5.0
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
	GetMultiTrace(ctx context.Context, sessionID uuid.UUID, params model.TraceQueryParams) (*model.MultiTraceResponse, error)
	// GetSampleColumns returns the whole session thinned to about hz samples a
	// second (0 for the default).
	GetSampleColumns(ctx context.Context, sessionID uuid.UUID, hz int) (*model.SampleColumnsResponse, error)
}

// analysisRepository is the subset of TelemetryRepository these reads need.
type analysisRepository interface {
	GetSessionByID(ctx context.Context, id uuid.UUID) (*model.Session, error)
	GetAllSamplesForSession(ctx context.Context, sessionID uuid.UUID) ([]model.TelemetrySample, error)
	GetMotionSamples(ctx context.Context, sessionID uuid.UUID, lap *int) ([]model.TelemetrySample, error)
}

type analysisService struct {
	repo   analysisRepository
	params AnalysisParams
	cache  *resultCache
	log    *zap.Logger
}

// NewAnalysisService constructs an AnalysisService.
func NewAnalysisService(repo analysisRepository, log *zap.Logger) AnalysisService {
	if log == nil {
		log = zap.NewNop()
	}
	return &analysisService{repo: repo, params: DefaultAnalysisParams(), cache: newResultCache(analysisCacheEntries), log: log}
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
	sess, err := s.session(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	return cached(s, sess, "gg", func() (*model.GGResponse, error) { return s.gg(ctx, sess) })
}

func (s *analysisService) gg(ctx context.Context, sess *model.Session) (*model.GGResponse, error) {
	sessionID := sess.ID
	samples, alignment, err := s.alignedSamples(ctx, sess, nil, false)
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
	var loaded []int
	for i := range samples {
		if samples[i].SpeedMPH >= p.ControlMinSpeedMPH {
			loaded = append(loaded, i)
		}
	}

	stride := 1
	if len(loaded) > maxGGPoints {
		stride = int(math.Ceil(float64(len(loaded)) / float64(maxGGPoints)))
	}

	out := make([]model.GGPoint, 0, min(len(loaded), maxGGPoints))
	for i := 0; i < len(loaded); i += stride {
		s := &samples[loaded[i]]
		out = append(out, model.GGPoint{LongG: s.AccelX, LatG: s.AccelY})
	}
	return out
}

// GetTrace returns a downsampled GPS trace coloured by one channel.
func (s *analysisService) GetTrace(ctx context.Context, sessionID uuid.UUID, params model.TraceQueryParams) (*model.TraceResponse, error) {
	channel, err := traceChannel(params.Channel)
	if err != nil {
		return nil, err
	}
	sess, err := s.session(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	key := fmt.Sprintf("trace|%s|%s|%d", channel, lapKey(params.Lap), tracePoints(params.Points))
	return cached(s, sess, key, func() (*model.TraceResponse, error) { return s.trace(ctx, sess, channel, params) })
}

func (s *analysisService) trace(ctx context.Context, sess *model.Session, channel string, params model.TraceQueryParams) (*model.TraceResponse, error) {
	sessionID := sess.ID
	filtered, _, err := s.alignedSamples(ctx, sess, params.Lap, false)
	if err != nil {
		return nil, err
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

	values := make([]float64, len(filtered))
	for i, sample := range filtered {
		values[i] = channelValue(sample, channel)
	}
	first := true
	for _, i := range traceIndices(values, tracePoints(params.Points)) {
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

// traceIndices picks at most limit indices into values, in time order. The
// first and last are always kept, and each bucket of the interior keeps its
// min and max value, so peaks and short stops survive downsampling. NaN marks
// a missing reading and is never chosen as a bucket's extreme.
func traceIndices(values []float64, limit int) []int {
	n := len(values)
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
		minI, maxI := -1, -1
		for i := lo; i < hi; i++ {
			v := values[i]
			if math.IsNaN(v) {
				continue
			}
			if minI < 0 || v < values[minI] {
				minI = i
			}
			if maxI < 0 || v > values[maxI] {
				maxI = i
			}
		}
		if minI < 0 {
			// No reading in this bucket: keep one sample so positions stay
			// continuous on the map.
			minI, maxI = lo, lo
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

// GetMultiTrace returns one downsampled GPS trace carrying several channels.
//
// The point budget is split across the channels, each keeps its own extremes
// by the same bucketing as GetTrace, and the result is the sorted union. That
// can exceed Points a little; dropping a channel's peak to fit would be worse.
func (s *analysisService) GetMultiTrace(ctx context.Context, sessionID uuid.UUID, params model.TraceQueryParams) (*model.MultiTraceResponse, error) {
	ids, err := parseTraceChannels(params.Channels)
	if err != nil {
		return nil, err
	}
	sess, err := s.session(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	key := fmt.Sprintf("multi|%s|%s|%d", strings.Join(ids, ","), lapKey(params.Lap), tracePoints(params.Points))
	return cached(s, sess, key, func() (*model.MultiTraceResponse, error) { return s.multiTrace(ctx, sess, ids, params) })
}

func (s *analysisService) multiTrace(ctx context.Context, sess *model.Session, ids []string, params model.TraceQueryParams) (*model.MultiTraceResponse, error) {
	sessionID := sess.ID

	// Series are built over the whole session before the lap filter, so an
	// OBD reading from the end of the previous lap carries into this one.
	// Without an OBD channel nothing carries, so the lap is filtered in SQL
	// and the obd column is not read.
	withOBD := false
	for _, id := range ids {
		withOBD = withOBD || strings.HasPrefix(id, model.TraceChannelOBDPrefix)
	}
	lap := params.Lap
	if withOBD {
		lap = nil
	}
	samples, _, err := s.alignedSamples(ctx, sess, lap, withOBD)
	if err != nil {
		return nil, err
	}
	readings := obdReadings(samples)
	// An empty lap says nothing about what the session recorded.
	if len(samples) > 0 || lap == nil {
		if err := requireRecorded(ids, samples, readings); err != nil {
			return nil, err
		}
	}
	series := make([][]float64, len(ids))
	for c, id := range ids {
		series[c] = channelSeries(samples, readings, id)
	}

	keep := lapIndices(samples, params.Lap)
	out := &model.MultiTraceResponse{
		SessionID: sessionID,
		LapNumber: params.Lap,
		Channels:  make([]model.TraceChannel, len(ids)),
		Points:    []model.MultiTracePoint{},
	}
	for c, id := range ids {
		out.Channels[c] = model.TraceChannel{ID: id, Unit: channelUnit(id)}
	}
	if len(keep) == 0 {
		return out, nil
	}

	perChannel := tracePoints(params.Points) / len(ids)
	chosen := make([]bool, len(keep))
	values := make([]float64, len(keep))
	for c := range ids {
		for j, i := range keep {
			values[j] = series[c][i]
		}
		for _, j := range traceIndices(values, perChannel) {
			chosen[j] = true
		}
	}
	var order []int
	for j, ok := range chosen {
		if ok {
			order = append(order, j)
		}
	}

	for _, j := range order {
		i := keep[j]
		sample := samples[i]
		point := model.MultiTracePoint{
			Lat:       sample.Lat,
			Lng:       sample.Lng,
			DistanceM: sample.DistanceM,
			ElapsedS:  sample.ElapsedS,
			LapNumber: sample.LapNumber,
			Values:    make([]*float64, len(ids)),
		}
		for c := range ids {
			v := series[c][i]
			if math.IsNaN(v) {
				continue
			}
			point.Values[c] = &v
			ch := &out.Channels[c]
			if ch.Min == nil || v < *ch.Min {
				ch.Min = &v
			}
			if ch.Max == nil || v > *ch.Max {
				ch.Max = &v
			}
		}
		out.Points = append(out.Points, point)
	}
	return out, nil
}

// lapIndices returns the indices of samples on lap, or every index when lap
// is nil.
func lapIndices(samples []model.TelemetrySample, lap *int) []int {
	idx := make([]int, 0, len(samples))
	for i, sample := range samples {
		if lap == nil || (sample.LapNumber != nil && *sample.LapNumber == *lap) {
			idx = append(idx, i)
		}
	}
	return idx
}

// parseTraceChannels splits and checks a channels= list. It knows the ids
// but not the session, so whether a channel was recorded is checked later.
func parseTraceChannels(raw string) ([]string, error) {
	ids := strings.Split(raw, ",")
	if len(ids) > model.MaxTraceChannels {
		return nil, fmt.Errorf("%d channels requested, the limit is %d: %w", len(ids), model.MaxTraceChannels, model.ErrBadRequest)
	}
	seen := map[string]bool{}
	for _, id := range ids {
		switch {
		case id == model.TraceChannelSpeed, id == model.TraceChannelLatG, id == model.TraceChannelLongG,
			id == model.TraceChannelAltitude, id == model.TraceChannelAccelZ:
		case strings.HasPrefix(id, model.TraceChannelOBDPrefix) && len(id) > len(model.TraceChannelOBDPrefix):
		default:
			return nil, fmt.Errorf("unknown channel %q: %w", id, model.ErrBadRequest)
		}
		if seen[id] {
			return nil, fmt.Errorf("channel %q requested twice: %w", id, model.ErrBadRequest)
		}
		seen[id] = true
	}
	return ids, nil
}

// requireRecorded fails on a channel the session does not have, so a stale
// selection in the app fails loudly instead of drawing a flat line.
func requireRecorded(ids []string, samples []model.TelemetrySample, readings []map[string]float64) error {
	recorded := map[string]bool{}
	for _, id := range traceChannels(samples, readings) {
		recorded[id] = true
	}
	for _, id := range ids {
		if !recorded[id] {
			return fmt.Errorf("channel %q was not recorded in this session: %w", id, model.ErrBadRequest)
		}
	}
	return nil
}

// TraceChannels lists the trace channel ids worth offering for a session:
// every one its samples can serve, less a vertical G that never changes. Phone
// GPS has no accelerometer, so the app fills accel_z with a constant 1 g.
func TraceChannels(samples []model.TelemetrySample) []string {
	ids := traceChannels(samples, obdReadings(samples))
	for _, s := range samples {
		if s.AccelZ != samples[0].AccelZ {
			return ids
		}
	}
	return slices.DeleteFunc(ids, func(id string) bool { return id == model.TraceChannelAccelZ })
}

// traceChannels lists the trace channel ids a session's samples can serve:
// speed, then the accelerometer channels when it reported anything, altitude
// when it is not zero throughout (the column's default, from a phone that
// never reported it), then each OBD key, sorted. It keeps a constant vertical
// G, because summaries stored before TraceChannels dropped it still list it.
func traceChannels(samples []model.TelemetrySample, readings []map[string]float64) []string {
	if len(samples) == 0 {
		return []string{}
	}
	var accel, altitude bool
	keys := map[string]bool{}
	for _, s := range samples {
		accel = accel || s.AccelX != 0 || s.AccelY != 0 || s.AccelZ != 0
		altitude = altitude || s.AltitudeM != 0
	}
	for _, reading := range readings {
		for k := range reading {
			keys[k] = true
		}
	}

	out := []string{model.TraceChannelSpeed}
	if accel {
		out = append(out, model.TraceChannelLatG, model.TraceChannelLongG)
	}
	if altitude {
		out = append(out, model.TraceChannelAltitude)
	}
	if accel {
		out = append(out, model.TraceChannelAccelZ)
	}
	obd := make([]string, 0, len(keys))
	for k := range keys {
		obd = append(obd, model.TraceChannelOBDPrefix+k)
	}
	sort.Strings(obd)
	return append(out, obd...)
}

// obdReadings decodes each sample's obd object, nil where it has none. A
// malformed object counts as no reading rather than failing the request.
func obdReadings(samples []model.TelemetrySample) []map[string]float64 {
	out := make([]map[string]float64, len(samples))
	for i, s := range samples {
		if s.OBD == nil {
			continue
		}
		var reading map[string]float64
		if json.Unmarshal(*s.OBD, &reading) == nil {
			out[i] = reading
		}
	}
	return out
}

// channelSeries is one channel's value at every sample, NaN where it has none.
//
// An OBD channel carries its last fresh reading (a sample with obd_update set)
// forward, as the phone does in lap playback, for up to obdHoldS. Before the
// first reading and past the hold it is NaN.
func channelSeries(samples []model.TelemetrySample, readings []map[string]float64, id string) []float64 {
	out := make([]float64, len(samples))
	key, isOBD := strings.CutPrefix(id, model.TraceChannelOBDPrefix)
	if !isOBD {
		for i, s := range samples {
			out[i] = channelValue(s, id)
		}
		return out
	}

	last, lastAt, have := 0.0, 0.0, false
	for i, s := range samples {
		if v, ok := readings[i][key]; ok && s.OBDUpdate {
			last, lastAt, have = v, s.ElapsedS, true
		}
		if have && s.ElapsedS-lastAt <= obdHoldS {
			out[i] = last
		} else {
			out[i] = math.NaN()
		}
	}
	return out
}

func channelUnit(id string) string {
	switch id {
	case model.TraceChannelSpeed:
		return "mph"
	case model.TraceChannelLatG, model.TraceChannelLongG, model.TraceChannelAccelZ:
		return "g"
	case model.TraceChannelAltitude:
		return "m"
	}
	return ""
}

// alignedSamples loads a session's samples, only lap's when lap is set, and
// puts them in the vehicle frame. withOBD loads the obd column, which only the
// OBD trace channels read.
//
// The stored samples are in the device's own frame — alignment is recorded on
// the session rather than baked into the rows — so every reader of acceleration
// has to apply the rotation itself. Doing it here means the g-g plot and the
// lateral-G heatmap show the same axes the Control score was computed from.
func (s *analysisService) alignedSamples(ctx context.Context, sess *model.Session, lap *int, withOBD bool) ([]model.TelemetrySample, FrameAlignment, error) {
	var (
		samples []model.TelemetrySample
		err     error
	)
	if withOBD {
		samples, err = s.repo.GetAllSamplesForSession(ctx, sess.ID)
	} else {
		samples, err = s.repo.GetMotionSamples(ctx, sess.ID, lap)
	}
	if err != nil {
		return nil, FrameAlignment{}, fmt.Errorf("get samples for analysis: %w", err)
	}

	alignment := AlignmentFromSession(sess)
	alignment.Apply(samples)
	return samples, alignment, nil
}

func (s *analysisService) session(ctx context.Context, sessionID uuid.UUID) (*model.Session, error) {
	sess, err := s.repo.GetSessionByID(ctx, sessionID)
	if err != nil {
		return nil, fmt.Errorf("get session for analysis: %w", err)
	}
	return sess, nil
}

func lapKey(lap *int) string {
	if lap == nil {
		return "all"
	}
	return strconv.Itoa(*lap)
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
	case model.TraceChannelAltitude:
		return s.AltitudeM
	case model.TraceChannelAccelZ:
		return s.AccelZ
	}
	return s.SpeedMPH
}

func tracePoints(requested int) int {
	if requested <= 0 {
		return defaultTracePoints
	}
	return int(math.Min(math.Max(float64(requested), minTracePoints), maxTracePoints))
}
