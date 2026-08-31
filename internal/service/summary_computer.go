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

func (c *summaryComputer) Compute(ctx context.Context, sessionID uuid.UUID) error {
	laps, err := c.repo.ListLapsBySessionID(ctx, sessionID)
	if err != nil {
		return fmt.Errorf("list laps: %w", err)
	}
	samples, err := c.repo.GetAllSamplesForSession(ctx, sessionID)
	if err != nil {
		return fmt.Errorf("get samples: %w", err)
	}

	summary := computeSessionSummary(sessionID, laps, samples, DefaultScoringParams())
	if err := c.repo.UpsertSummary(ctx, summary); err != nil {
		return fmt.Errorf("upsert summary: %w", err)
	}
	return nil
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
// Lap 0 is the out-lap — it begins from a standing start in the paddock and
// says nothing about pace or repeatability. A lap with no EndedAt or
// DurationMS was never closed by a finish-line crossing; it is whatever
// happened between the last crossing and the driver stopping the timer.
//
// This is the crude version. Traffic, incident, and in-lap detection need
// per-segment times to separate "slow in one corner" from "slow everywhere",
// and arrive with lap classification (plan F2).
func scorableLaps(laps []model.Lap) []model.Lap {
	var out []model.Lap
	for _, l := range laps {
		if l.LapNumber > 0 && l.EndedAt != nil && l.DurationMS != nil && *l.DurationMS > 0 {
			out = append(out, l)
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
