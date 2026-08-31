package service

import (
	"context"
	"encoding/json"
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
	GetDrivingLineForSession(ctx context.Context, sessionID uuid.UUID) (*json.RawMessage, error)
}

// summaryRedisClient is the subset of go-redis needed here.
type summaryRedisClient interface {
	SetNX(ctx context.Context, key string, value interface{}, expiration time.Duration) *redis.BoolCmd
	Del(ctx context.Context, keys ...string) *redis.IntCmd
}

type summaryComputer struct {
	repo summaryRepository
	rdb  summaryRedisClient
	log  *zap.Logger
}

// NewSummaryComputer constructs a SummaryComputer.
func NewSummaryComputer(repo summaryRepository, rdb summaryRedisClient, log *zap.Logger) SummaryComputer {
	if log == nil {
		log = zap.NewNop()
	}
	return &summaryComputer{repo: repo, rdb: rdb, log: log}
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
// Each stage degrades rather than fails: a session with no driving line still
// gets classified and scored, and one whose frame cannot be fitted is scored on
// the raw axes with the failure recorded. Never fail the summary — a session
// with partial analysis is far better than a session with none.
func (c *summaryComputer) Compute(ctx context.Context, sessionID uuid.UUID) error {
	laps, err := c.repo.ListLapsBySessionID(ctx, sessionID)
	if err != nil {
		return fmt.Errorf("list laps: %w", err)
	}
	samples, err := c.repo.GetAllSamplesForSession(ctx, sessionID)
	if err != nil {
		return fmt.Errorf("get samples: %w", err)
	}

	c.alignFrame(ctx, sessionID, samples)
	c.mapDistances(ctx, sessionID, samples)
	laps = c.classifyLaps(ctx, sessionID, laps, samples)

	summary := computeSessionSummary(sessionID, laps, samples, DefaultScoringParams())
	if err := c.repo.UpsertSummary(ctx, summary); err != nil {
		return fmt.Errorf("upsert summary: %w", err)
	}
	return nil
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
func (c *summaryComputer) mapDistances(ctx context.Context, sessionID uuid.UUID, samples []model.TelemetrySample) {
	raw, err := c.repo.GetDrivingLineForSession(ctx, sessionID)
	if err != nil {
		c.log.Warn("load driving line failed",
			zap.String("session_id", sessionID.String()), zap.Error(err))
		return
	}

	line := ParseDrivingLine(raw)
	mapper := NewDistanceMapper(line, DefaultDistanceMapperParams())
	if mapper == nil {
		c.log.Debug("distance mapping skipped: no usable driving line",
			zap.String("session_id", sessionID.String()))
		return
	}

	placed := mapper.MapSession(samples)
	if err := c.repo.UpdateSampleDistances(ctx, samples); err != nil {
		c.log.Warn("persist sample distances failed",
			zap.String("session_id", sessionID.String()), zap.Error(err))
		return
	}
	c.log.Debug("distance mapping complete",
		zap.String("session_id", sessionID.String()),
		zap.Int("placed", placed), zap.Int("total", len(samples)))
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

func computeSessionSummary(sessionID uuid.UUID, laps []model.Lap, samples []model.TelemetrySample, p ScoringParams) *model.SessionSummary {
	racingLaps := scorableLaps(laps)

	s := &model.SessionSummary{
		ID:           uuid.New(),
		SessionID:    sessionID,
		ScoreVersion: model.ScoreVersionV15,
		ScoreReasons: make(model.ScoreReasons),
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
