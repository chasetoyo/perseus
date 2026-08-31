package service

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"go.uber.org/zap"

	"perseus/internal/model"
)

const (
	summaryLockPrefix = "summary:lock:"
	summaryLockTTL    = 5 * time.Minute
)

// SummaryComputer handles distributed async dispatch and synchronous
// computation of session summaries.
type SummaryComputer interface {
	Compute(ctx context.Context, sessionID uuid.UUID) error
	DispatchIfAbsent(ctx context.Context, sessionID uuid.UUID) error
}

// summaryRepository is the subset of TelemetryRepository needed here.
type summaryRepository interface {
	GetSummaryBySessionID(ctx context.Context, sessionID uuid.UUID) (*model.SessionSummary, error)
	UpsertSummary(ctx context.Context, summary *model.SessionSummary) error
	GetAllSamplesForSession(ctx context.Context, sessionID uuid.UUID) ([]model.TelemetrySample, error)
	ListLapsBySessionID(ctx context.Context, sessionID uuid.UUID) ([]model.Lap, error)
	UpdateLapQualities(ctx context.Context, laps []model.Lap) error
	UpdateSampleDistances(ctx context.Context, samples []model.TelemetrySample) error
	UpdateSessionFrameAlignment(ctx context.Context, sessionID uuid.UUID, rotationRad, confidence *float64) error
	GetConfigGeometryForSession(ctx context.Context, sessionID uuid.UUID) (*model.ConfigGeometry, error)
}

// summarySegmentRepository is the subset of SegmentRepository needed here.
type summarySegmentRepository interface {
	ReplaceSegmentsForSession(ctx context.Context, sessionID uuid.UUID, segments []model.LapSegment) error
}

// summaryRedisClient is the subset of go-redis needed here.
type summaryRedisClient interface {
	SetNX(ctx context.Context, key string, value interface{}, expiration time.Duration) *redis.BoolCmd
	Del(ctx context.Context, keys ...string) *redis.IntCmd
}

type summaryComputer struct {
	repo     summaryRepository
	segments summarySegmentRepository
	rdb      summaryRedisClient
	log      *zap.Logger
}

// NewSummaryComputer constructs a SummaryComputer.
//
// segments may be nil, in which case segment timing is skipped and the summary
// carries no theoretical best — the same degradation a session with no track
// geometry gets, and the reason the pipeline treats a missing segment store as
// ordinary rather than fatal.
func NewSummaryComputer(repo summaryRepository, segments summarySegmentRepository, rdb summaryRedisClient, log *zap.Logger) SummaryComputer {
	if log == nil {
		log = zap.NewNop()
	}
	return &summaryComputer{repo: repo, segments: segments, rdb: rdb, log: log}
}

func summaryLockKey(sessionID uuid.UUID) string {
	return summaryLockPrefix + sessionID.String()
}

func (c *summaryComputer) DispatchIfAbsent(ctx context.Context, sessionID uuid.UUID) error {
	_, err := c.repo.GetSummaryBySessionID(ctx, sessionID)
	if err == nil {
		return nil
	}
	if !errors.Is(err, model.ErrNotFound) {
		return fmt.Errorf("check existing summary: %w", err)
	}

	key := summaryLockKey(sessionID)
	acquired, err := c.rdb.SetNX(ctx, key, "1", summaryLockTTL).Result()
	if err != nil {
		return fmt.Errorf("acquire summary lock: %w", err)
	}
	if !acquired {
		return nil
	}

	go func() {
		computeCtx, cancel := context.WithTimeout(context.Background(), summaryLockTTL)
		defer cancel()
		defer c.rdb.Del(context.Background(), key) //nolint:errcheck
		if err := c.Compute(computeCtx, sessionID); err != nil {
			c.log.Error("summary compute failed",
				zap.String("session_id", sessionID.String()), zap.Error(err))
		}
	}()

	return nil
}

// Compute runs the full analysis pipeline for one session and persists it.
//
// The order is a dependency chain, not a preference. Frame alignment must come
// first because everything derived from acceleration is wrong in a rotated
// frame. Distance mapping is independent but must precede anything positional.
// Classification uses the mapped, aligned samples, and scoring consumes only
// the laps classification kept.
//
// Segment timing comes after classification because the time-loss ranking and
// the theoretical best are defined over clean laps only, and before scoring
// because the summary reports the theoretical best alongside the scores.
//
// Each stage degrades rather than fails: a session with no driving line still
// gets classified and scored, one with no split lines or corners is scored
// without segments, and one whose frame cannot be fitted is scored on the raw
// axes with the failure recorded. Never fail the summary — a session with
// partial analysis is far better than a session with none.
func (c *summaryComputer) Compute(ctx context.Context, sessionID uuid.UUID) error {
	laps, err := c.repo.ListLapsBySessionID(ctx, sessionID)
	if err != nil {
		return fmt.Errorf("list laps: %w", err)
	}
	samples, err := c.repo.GetAllSamplesForSession(ctx, sessionID)
	if err != nil {
		return fmt.Errorf("get samples: %w", err)
	}

	geom := c.loadGeometry(ctx, sessionID)

	c.alignFrame(ctx, sessionID, samples)
	mapper := c.mapDistances(ctx, sessionID, samples, geom)
	laps = c.classifyLaps(ctx, sessionID, laps, samples)
	plan, segments := c.computeSegments(ctx, sessionID, laps, samples, geom, mapper)

	summary := computeSessionSummary(sessionID, laps, samples, segments, plan,
		DefaultScoringParams(), DefaultSegmentComputerParams())
	if err := c.repo.UpsertSummary(ctx, summary); err != nil {
		return fmt.Errorf("upsert summary: %w", err)
	}
	return nil
}

// loadGeometry fetches the config's geometry once for the stages that need it.
// A failure is logged and treated as "no geometry", which costs distance
// mapping and segments but still yields a summary.
func (c *summaryComputer) loadGeometry(ctx context.Context, sessionID uuid.UUID) model.ConfigGeometry {
	geom, err := c.repo.GetConfigGeometryForSession(ctx, sessionID)
	if err != nil {
		c.log.Warn("load config geometry failed",
			zap.String("session_id", sessionID.String()), zap.Error(err))
		return model.ConfigGeometry{}
	}
	if geom == nil {
		return model.ConfigGeometry{}
	}
	return *geom
}

// alignFrame derives the accelerometer rotation, applies it to samples in
// memory, and records it on the session. A failed fit leaves the samples in
// the device frame and stores nulls, which is the honest record.
func (c *summaryComputer) alignFrame(ctx context.Context, sessionID uuid.UUID, samples []model.TelemetrySample) {
	alignment := AlignFrame(samples, DefaultFrameAlignmentParams())

	var rotation, confidence *float64
	if alignment.OK {
		alignment.Apply(samples)
		rotation, confidence = &alignment.ThetaRad, &alignment.Confidence
		c.log.Debug("frame alignment applied",
			zap.String("session_id", sessionID.String()),
			zap.Float64("rotation_rad", alignment.ThetaRad),
			zap.Float64("confidence", alignment.Confidence))
	} else {
		c.log.Debug("frame alignment skipped",
			zap.String("session_id", sessionID.String()),
			zap.String("reason", alignment.Reason),
			zap.Int("samples", alignment.SampleCount))
	}

	if err := c.repo.UpdateSessionFrameAlignment(ctx, sessionID, rotation, confidence); err != nil {
		c.log.Warn("persist frame alignment failed",
			zap.String("session_id", sessionID.String()), zap.Error(err))
	}
}

// mapDistances projects samples onto the config's racing line and persists the
// arc lengths. A session with no config, no driving line, or a line too short
// to describe a lap simply keeps null distances.
//
// Returns the mapper so segmentation can reuse it: the same resampled line that
// places samples along the lap is what places the segment boundaries, and
// building it twice would be both wasteful and a way for the two to disagree.
// Returns nil when there is no usable line.
func (c *summaryComputer) mapDistances(ctx context.Context, sessionID uuid.UUID, samples []model.TelemetrySample, geom model.ConfigGeometry) *DistanceMapper {
	line := ParseDrivingLine(geom.DrivingLine)
	mapper := NewDistanceMapper(line, DefaultDistanceMapperParams())
	if mapper == nil {
		c.log.Debug("distance mapping skipped: no usable driving line",
			zap.String("session_id", sessionID.String()))
		return nil
	}

	placed := mapper.MapSession(samples)
	if err := c.repo.UpdateSampleDistances(ctx, samples); err != nil {
		c.log.Warn("persist sample distances failed",
			zap.String("session_id", sessionID.String()), zap.Error(err))
		return mapper
	}
	c.log.Debug("distance mapping complete",
		zap.String("session_id", sessionID.String()),
		zap.Int("placed", placed), zap.Int("total", len(samples)))
	return mapper
}

// computeSegments divides the lap and times every lap through it, persisting
// the result. Returns the plan and the segments so the summary can derive the
// theoretical best from them without a round trip.
//
// A session with no segment geometry returns nothing and still clears any
// previously stored segments: recomputing against a config that lost its splits
// must not leave the old segmentation behind claiming to describe this session.
func (c *summaryComputer) computeSegments(ctx context.Context, sessionID uuid.UUID, laps []model.Lap, samples []model.TelemetrySample, geom model.ConfigGeometry, mapper *DistanceMapper) (*SegmentPlan, []model.LapSegment) {
	if c.segments == nil {
		return nil, nil
	}

	params := DefaultSegmentComputerParams()
	plan := DeriveSegmentPlan(geom, mapper, params)
	if plan == nil {
		c.log.Debug("segmentation skipped: no split lines or corners",
			zap.String("session_id", sessionID.String()))
	}

	segments := ComputeSessionSegments(sessionID, laps, GroupSamplesByLap(samples), plan, params)
	if err := c.segments.ReplaceSegmentsForSession(ctx, sessionID, segments); err != nil {
		c.log.Warn("persist lap segments failed",
			zap.String("session_id", sessionID.String()), zap.Error(err))
	}
	if plan != nil {
		c.log.Debug("segment timing complete",
			zap.String("session_id", sessionID.String()),
			zap.Int("segments_per_lap", plan.Count()),
			zap.String("source", plan.Source),
			zap.Int("rows", len(segments)))
	}
	return plan, segments
}

// classifyLaps labels every lap and persists the labels, returning the
// classified laps for scoring. On a persistence failure the in-memory labels
// are still returned: this summary should reflect the classification even if
// the laps table could not be updated.
func (c *summaryComputer) classifyLaps(ctx context.Context, sessionID uuid.UUID, laps []model.Lap, samples []model.TelemetrySample) []model.Lap {
	classified := ClassifyLaps(laps, GroupSamplesByLap(samples), DefaultLapClassifierParams())
	if err := c.repo.UpdateLapQualities(ctx, classified); err != nil {
		c.log.Warn("persist lap qualities failed",
			zap.String("session_id", sessionID.String()), zap.Error(err))
	}
	return classified
}

func computeSessionSummary(sessionID uuid.UUID, laps []model.Lap, samples []model.TelemetrySample, segments []model.LapSegment, plan *SegmentPlan, p ScoringParams, sp SegmentComputerParams) *model.SessionSummary {
	racingLaps := scorableLaps(laps)

	s := &model.SessionSummary{
		ID:           uuid.New(),
		SessionID:    sessionID,
		ScoreVersion: model.ScoreVersionV15,
		ScoreReasons: make(model.ScoreReasons),
	}

	// F4. Reported whenever segments exist, independently of the scores: the
	// theoretical best is a measurement, not a judgement, and is the single
	// most motivating number the summary carries.
	cleanCount := 0
	for _, l := range laps {
		if l.IsClean() {
			cleanCount++
		}
	}
	s.CleanLapCount = &cleanCount
	s.TheoreticalBestMS = TheoreticalBestMS(segments, laps, plan, sp)
	if plan.Count() > 0 {
		count, source := plan.Count(), plan.Source
		s.SegmentCount, s.SegmentSource = &count, &source
	}

	if len(racingLaps) > 0 {
		best, avg, total, count := lapStats(racingLaps)
		s.BestLapMS = &best
		s.AvgLapMS = &avg
		s.TotalTimeMS = &total
		s.LapCount = &count
	}

	if len(samples) > 0 {
		topSpeed, topAccel := sampleExtremes(samples)
		s.TopSpeedMPH = &topSpeed
		s.TopAccelG = &topAccel
	}

	consistency, consistencyReason := scoreConsistency(racingLaps, p)
	handling, handlingReason := scoreHandling(samples, p)
	// Performance has no honest reference in v1.5: the old fixed 85 mph
	// constant measured track length, not driving. It stays null until the
	// Pace reference ladder replaces it.
	performance, performanceReason := (*float64)(nil), model.ReasonNoReference

	s.ScoreConsistency = consistency
	s.ScoreHandling = handling
	s.ScorePerformance = performance
	recordReason(s, "score_consistency", consistency, consistencyReason)
	recordReason(s, "score_handling", handling, handlingReason)
	recordReason(s, "score_performance", performance, performanceReason)

	overall, overallReason := scoreOverall([]weightedScore{
		{score: performance, weight: p.WeightPerformance},
		{score: consistency, weight: p.WeightConsistency},
		{score: handling, weight: p.WeightHandling},
	})
	s.ScoreOverall = overall
	recordReason(s, "score_overall", overall, overallReason)

	if len(s.ScoreReasons) == 0 {
		s.ScoreReasons = nil
	}

	now := time.Now()
	s.ComputedAt = &now
	return s
}

// recordReason notes why a sub-score is null. A computed score records nothing.
func recordReason(s *model.SessionSummary, field string, score *float64, reason string) {
	if score == nil && reason != "" {
		s.ScoreReasons[field] = reason
	}
}

// scorableLaps returns the laps that represent actual driving.
//
// Since Phase 1 this is the classifier's verdict rather than an inline rule:
// a lap is scorable when ClassifyLaps called it clean. Laps that predate the
// classifier, or that a persistence failure left unclassified, fall back to
// the original crude test so an old session still produces a summary rather
// than an empty one.
func scorableLaps(laps []model.Lap) []model.Lap {
	var out []model.Lap
	for _, l := range laps {
		switch l.Quality {
		case model.LapQualityClean:
			out = append(out, l)
		case model.LapQualityUnclassified, "":
			if l.LapNumber > 0 && l.EndedAt != nil && l.DurationMS != nil && *l.DurationMS > 0 {
				out = append(out, l)
			}
		}
	}
	return out
}

// weightedScore pairs a possibly-null sub-score with its weight in the overall.
type weightedScore struct {
	score  *float64
	weight float64
}

// scoreOverall is the weighted mean of the non-null sub-scores, with the
// weights of the null ones redistributed across the survivors. A session
// missing a sub-score is scored on what it has rather than penalised for what
// it lacks. Returns nil when nothing could be computed.
func scoreOverall(parts []weightedScore) (*float64, string) {
	var weighted, totalWeight float64
	for _, p := range parts {
		if p.score == nil || p.weight <= 0 {
			continue
		}
		weighted += *p.score * p.weight
		totalWeight += p.weight
	}
	if totalWeight == 0 {
		return nil, model.ReasonNoSubscores
	}
	overall := weighted / totalWeight
	return &overall, ""
}

func lapStats(laps []model.Lap) (best, avg, total, count int) {
	count = len(laps)
	best = *laps[0].DurationMS
	sum := 0
	for _, l := range laps {
		d := *l.DurationMS
		if d < best {
			best = d
		}
		sum += d
	}
	total = sum
	avg = int(math.Round(float64(sum) / float64(count)))
	return
}

func sampleExtremes(samples []model.TelemetrySample) (topSpeed, topAccelG float64) {
	for _, s := range samples {
		if s.SpeedMPH > topSpeed {
			topSpeed = s.SpeedMPH
		}
		g := math.Sqrt(s.AccelX*s.AccelX + s.AccelY*s.AccelY + s.AccelZ*s.AccelZ)
		if g > topAccelG {
			topAccelG = g
		}
	}
	return
}

// scoreConsistency returns 0–10 from the coefficient of variation of scorable
// lap durations: CV of 0 scores 10, CV at or above ConsistencyZeroCV scores 0.
//
// Returns nil, not a neutral value, when there are too few laps to measure
// spread at all. One lap has no spread; reporting 5.0 for it was inventing a
// result indistinguishable from a measured one.
func scoreConsistency(laps []model.Lap, p ScoringParams) (*float64, string) {
	if len(laps) < p.MinLapsForConsistency {
		return nil, model.ReasonInsufficientLaps
	}
	sum := 0.0
	for _, l := range laps {
		sum += float64(*l.DurationMS)
	}
	mean := sum / float64(len(laps))
	if mean <= 0 {
		return nil, model.ReasonInsufficientLaps
	}
	variance := 0.0
	for _, l := range laps {
		d := float64(*l.DurationMS) - mean
		variance += d * d
	}
	cv := math.Sqrt(variance/float64(len(laps))) / mean
	score := math.Max(0, math.Min(10, 10*(1-cv/p.ConsistencyZeroCV)))
	return &score, ""
}

// scoreHandling returns 0–10 from mean lateral jerk over racing-lap samples:
// 0 G/s scores 10, HandlingZeroJerkGPerS or above scores 0.
//
// Dividing each |Δaccel_y| by its elapsed interval is the point. Summing raw
// deltas made the score a function of the device's sample rate — a 20 Hz phone
// scored worse than a 10 Hz phone for identical driving — because a finer
// sampling grid yields more, smaller steps whose count grew faster than their
// size shrank. Jerk in G per second is invariant to that grid.
//
// Pairs spanning more than MaxSampleGapS, or a lap boundary, are skipped: a
// difference across a dropped-sample gap or a pit stop is not a rate of change.
// Returns nil when no usable pair survives.
func scoreHandling(samples []model.TelemetrySample, p ScoringParams) (*float64, string) {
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
	score := math.Max(0, math.Min(10, 10*(1-meanJerk/p.HandlingZeroJerkGPerS)))
	return &score, ""
}
