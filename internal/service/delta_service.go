package service

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strconv"

	"github.com/google/uuid"
	"go.uber.org/zap"

	"perseus/internal/model"
)

// Bounds on the shared distance grid a delta trace is returned on.
//
// The grid is the whole point of returning a fixed number of points rather than
// raw samples: the response stays small however long the lap, and the client
// can plot two laps against each other without resampling anything itself.
const (
	defaultDeltaPoints = 750
	minDeltaPoints     = 50
	maxDeltaPoints     = 2000
)

// DeltaService compares one lap against a reference, point by point along the
// track.
//
// This is Porsche Track Precision's signature view, and it is the payoff for
// distance mapping. Two laps compared by elapsed time stop describing the same
// corner the moment they diverge; compared by distance, the same index is the
// same place on the track in both, so the driver sees continuously where they
// gained and lost rather than a per-sector verdict after the fact.
type DeltaService interface {
	GetDelta(ctx context.Context, sessionID uuid.UUID, params model.DeltaQueryParams) (*model.DeltaResponse, error)
}

// deltaRepository is the subset of TelemetryRepository the comparison needs.
type deltaRepository interface {
	GetSessionByID(ctx context.Context, id uuid.UUID) (*model.Session, error)
	ListLapsBySessionID(ctx context.Context, sessionID uuid.UUID) ([]model.Lap, error)
	GetLapByID(ctx context.Context, lapID uuid.UUID) (*model.Lap, error)
	GetSamplesForLap(ctx context.Context, lapID uuid.UUID) ([]model.TelemetrySample, error)
}

// deltaProgressRepository supplies the personal-best reference, which is
// usually a lap in an entirely different session.
type deltaProgressRepository interface {
	GetPersonalBest(ctx context.Context, userID, trackConfigID uuid.UUID, vehicleID *uuid.UUID) (*model.PersonalBest, error)
}

type deltaService struct {
	repo     deltaRepository
	progress deltaProgressRepository
	log      *zap.Logger
}

// NewDeltaService constructs a DeltaService.
// progress may be nil, in which case the personal-best reference is
// unavailable and a request for it falls back to the session's best lap.
func NewDeltaService(repo deltaRepository, progress deltaProgressRepository, log *zap.Logger) DeltaService {
	if log == nil {
		log = zap.NewNop()
	}
	return &deltaService{repo: repo, progress: progress, log: log}
}

func (s *deltaService) GetDelta(ctx context.Context, sessionID uuid.UUID, params model.DeltaQueryParams) (*model.DeltaResponse, error) {
	sess, err := s.repo.GetSessionByID(ctx, sessionID)
	if err != nil {
		return nil, fmt.Errorf("get session for delta: %w", err)
	}
	laps, err := s.repo.ListLapsBySessionID(ctx, sessionID)
	if err != nil {
		return nil, fmt.Errorf("list laps for delta: %w", err)
	}

	target, err := resolveTargetLap(laps, params.Lap)
	if err != nil {
		return nil, err
	}
	reference, source, err := s.resolveReferenceLap(ctx, sess, laps, params.Reference)
	if err != nil {
		return nil, err
	}

	targetTrace, err := s.lapTrace(ctx, target)
	if err != nil {
		return nil, err
	}
	referenceTrace, err := s.lapTrace(ctx, reference)
	if err != nil {
		return nil, err
	}

	out, err := buildDelta(targetTrace, referenceTrace, points(params.Points))
	if err != nil {
		return nil, err
	}

	out.SessionID = sessionID
	out.LapID = target.ID
	out.LapNumber = target.LapNumber
	if target.DurationMS != nil {
		out.DurationMS = *target.DurationMS
	}
	out.Reference = model.DeltaReference{
		LapID:     reference.ID,
		LapNumber: reference.LapNumber,
		SessionID: reference.SessionID,
		Source:    source,
	}
	if reference.DurationMS != nil {
		out.Reference.DurationMS = *reference.DurationMS
	}
	return out, nil
}

// resolveTargetLap picks the lap to examine.
//
// Defaulting to the last clean lap rather than the best is deliberate: a driver
// coming off track wants to see the lap they just drove, and defaulting to the
// best would compare the session's reference against itself and return a flat
// line. An explicitly named lap is honoured whatever its quality — a driver
// asking about the lap they spun on is asking a legitimate question.
func resolveTargetLap(laps []model.Lap, requested *int) (*model.Lap, error) {
	if requested != nil {
		for i := range laps {
			if laps[i].LapNumber == *requested {
				if !hasDuration(&laps[i]) {
					return nil, fmt.Errorf("lap %d was never completed: %w", *requested, model.ErrBadRequest)
				}
				return &laps[i], nil
			}
		}
		return nil, fmt.Errorf("lap %d not found in session: %w", *requested, model.ErrNotFound)
	}

	var last *model.Lap
	for i := range laps {
		if laps[i].IsClean() && hasDuration(&laps[i]) {
			last = &laps[i]
		}
	}
	if last == nil {
		return nil, fmt.Errorf("session has no clean lap to examine: %w", model.ErrNotFound)
	}
	return last, nil
}

// resolveReferenceLap walks the requested reference to an actual lap.
//
// A personal best that resolves to a lap outside this session is the point of
// supporting it at all: comparing today's lap against the one the driver set in
// May is the comparison the OEM tools structurally cannot make, because they
// are single-session file browsers.
func (s *deltaService) resolveReferenceLap(ctx context.Context, sess *model.Session, laps []model.Lap, requested string) (*model.Lap, string, error) {
	switch requested {
	case "", model.DeltaSourceSessionBest:
		best := bestCleanLap(laps)
		if best == nil {
			return nil, "", fmt.Errorf("session has no clean lap to compare against: %w", model.ErrNotFound)
		}
		return best, model.DeltaSourceSessionBest, nil

	case model.DeltaSourcePersonalBest:
		lap, err := s.personalBestLap(ctx, sess)
		if err != nil {
			return nil, "", err
		}
		return lap, model.DeltaSourcePersonalBest, nil
	}

	number, err := strconv.Atoi(requested)
	if err != nil {
		return nil, "", fmt.Errorf("unknown reference %q: %w", requested, model.ErrBadRequest)
	}
	for i := range laps {
		if laps[i].LapNumber == number {
			if !hasDuration(&laps[i]) {
				return nil, "", fmt.Errorf("reference lap %d was never completed: %w", number, model.ErrBadRequest)
			}
			return &laps[i], model.DeltaSourceExplicit, nil
		}
	}
	return nil, "", fmt.Errorf("reference lap %d not found in session: %w", number, model.ErrNotFound)
}

func (s *deltaService) personalBestLap(ctx context.Context, sess *model.Session) (*model.Lap, error) {
	if s.progress == nil || sess.TrackConfigID == nil {
		return nil, fmt.Errorf("no personal best available: %w", model.ErrNotFound)
	}
	pb, err := s.progress.GetPersonalBest(ctx, sess.UserID, *sess.TrackConfigID, sess.VehicleID)
	if err != nil {
		if errors.Is(err, model.ErrNotFound) {
			return nil, fmt.Errorf("no personal best at this configuration: %w", model.ErrNotFound)
		}
		return nil, fmt.Errorf("get personal best for delta: %w", err)
	}
	lap, err := s.repo.GetLapByID(ctx, pb.LapID)
	if err != nil {
		return nil, fmt.Errorf("get personal best lap: %w", err)
	}
	return lap, nil
}

func bestCleanLap(laps []model.Lap) *model.Lap {
	var best *model.Lap
	for i := range laps {
		l := &laps[i]
		if !l.IsClean() || !hasDuration(l) {
			continue
		}
		if best == nil || *l.DurationMS < *best.DurationMS {
			best = l
		}
	}
	return best
}

func hasDuration(l *model.Lap) bool {
	return l.DurationMS != nil && *l.DurationMS > 0
}

// lapTrace loads one lap and reduces it to the four series the comparison
// needs, indexed by distance along the racing line.
func (s *deltaService) lapTrace(ctx context.Context, lap *model.Lap) (*lapTrace, error) {
	samples, err := s.repo.GetSamplesForLap(ctx, lap.ID)
	if err != nil {
		return nil, fmt.Errorf("get samples for lap %d: %w", lap.LapNumber, err)
	}
	trace := buildLapTrace(samples)
	if trace == nil {
		return nil, fmt.Errorf(
			"lap %d has no distance-mapped samples; the track configuration needs a racing line: %w",
			lap.LapNumber, model.ErrBadRequest)
	}
	return trace, nil
}

// lapTrace is one lap expressed as parallel series over distance along the
// racing line. Distance is strictly increasing, which is what lets every lookup
// be a single monotone walk.
type lapTrace struct {
	distanceM []float64
	elapsedS  []float64
	speedMPH  []float64
	lat       []float64
	lng       []float64
}

// buildLapTrace reduces a lap's samples to distance-indexed series, dropping
// anything that would break the monotone assumption.
//
// Samples with no distance are unplaceable and are dropped. Samples at a
// distance already seen are dropped too: the mapper's monotonicity guard holds
// a stalled position rather than letting GPS scatter walk backwards, which
// leaves repeated distances at low speed, and a zero-width interval is not
// something to interpolate across.
//
// Returns nil when fewer than two points survive, which is the signal that this
// lap cannot be compared at all.
func buildLapTrace(samples []model.TelemetrySample) *lapTrace {
	t := &lapTrace{}
	var startS float64
	started := false

	for _, s := range samples {
		if s.DistanceM == nil {
			continue
		}
		if !started {
			startS, started = s.ElapsedS, true
		}
		if len(t.distanceM) > 0 && *s.DistanceM <= t.distanceM[len(t.distanceM)-1] {
			continue
		}
		t.distanceM = append(t.distanceM, *s.DistanceM)
		t.elapsedS = append(t.elapsedS, s.ElapsedS-startS)
		t.speedMPH = append(t.speedMPH, s.SpeedMPH)
		t.lat = append(t.lat, s.Lat)
		t.lng = append(t.lng, s.Lng)
	}

	if len(t.distanceM) < 2 {
		return nil
	}
	return t
}

// at interpolates every series at one distance, given a cursor into the trace.
// The cursor is carried by the caller and only ever moves forward, so a whole
// grid costs one pass over the lap rather than a binary search per point.
func (t *lapTrace) at(distance float64, cursor *int) (elapsedS, speedMPH, lat, lng float64) {
	for *cursor < len(t.distanceM)-1 && t.distanceM[*cursor+1] < distance {
		*cursor++
	}
	i := *cursor
	j := min(i+1, len(t.distanceM)-1)

	f := 0.0
	if spanM := t.distanceM[j] - t.distanceM[i]; spanM > 0 {
		f = clamp01((distance - t.distanceM[i]) / spanM)
	}
	lerp := func(v []float64) float64 { return v[i] + f*(v[j]-v[i]) }
	return lerp(t.elapsedS), lerp(t.speedMPH), lerp(t.lat), lerp(t.lng)
}

func (t *lapTrace) first() float64 { return t.distanceM[0] }
func (t *lapTrace) last() float64  { return t.distanceM[len(t.distanceM)-1] }

// buildDelta walks both laps along a shared distance grid and accumulates the
// time difference.
//
// The grid spans only the distance both laps actually covered. Extrapolating
// past either lap's data would invent a delta out of the fact that one
// recording started a few metres later than the other, and that invented delta
// would sit at exactly the start of the trace where a driver looks first.
//
// Both laps are anchored to the grid's start, so the trace opens at zero and
// every later value is time gained or lost since then rather than an offset
// inherited from where the recordings happened to begin.
func buildDelta(target, reference *lapTrace, count int) (*model.DeltaResponse, error) {
	start := math.Max(target.first(), reference.first())
	end := math.Min(target.last(), reference.last())
	if end <= start {
		return nil, fmt.Errorf("laps share no common distance range: %w", model.ErrBadRequest)
	}

	out := &model.DeltaResponse{
		DistanceM:         make([]float64, count),
		DeltaMS:           make([]float64, count),
		SpeedMPH:          make([]float64, count),
		ReferenceSpeedMPH: make([]float64, count),
		Path:              make([][2]float64, count),
		ReferencePath:     make([][2]float64, count),
	}

	targetCursor, referenceCursor := 0, 0
	targetStartS, _, _, _ := target.at(start, new(int))
	referenceStartS, _, _, _ := reference.at(start, new(int))

	step := (end - start) / float64(count-1)
	for i := 0; i < count; i++ {
		distance := start + step*float64(i)

		tS, tSpeed, tLat, tLng := target.at(distance, &targetCursor)
		rS, rSpeed, rLat, rLng := reference.at(distance, &referenceCursor)

		out.DistanceM[i] = distance
		out.DeltaMS[i] = ((tS - targetStartS) - (rS - referenceStartS)) * 1000
		out.SpeedMPH[i] = tSpeed
		out.ReferenceSpeedMPH[i] = rSpeed
		out.Path[i] = [2]float64{tLat, tLng}
		out.ReferencePath[i] = [2]float64{rLat, rLng}
	}
	return out, nil
}

// points clamps the requested grid size. The cap keeps a response plottable
// without paging; the floor stops a one-point "trace" that says nothing.
func points(requested int) int {
	if requested <= 0 {
		return defaultDeltaPoints
	}
	return int(math.Min(math.Max(float64(requested), minDeltaPoints), maxDeltaPoints))
}

func clamp01(v float64) float64 { return math.Max(0, math.Min(1, v)) }
