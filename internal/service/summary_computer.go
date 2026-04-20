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

	summary := computeSessionSummary(sessionID, laps, samples)
	if err := c.repo.UpsertSummary(ctx, summary); err != nil {
		return fmt.Errorf("upsert summary: %w", err)
	}
	return nil
}

func computeSessionSummary(sessionID uuid.UUID, laps []model.Lap, samples []model.TelemetrySample) *model.SessionSummary {
	var racingLaps []model.Lap
	for _, l := range laps {
		if l.LapNumber > 0 && l.EndedAt != nil && l.DurationMS != nil {
			racingLaps = append(racingLaps, l)
		}
	}

	s := &model.SessionSummary{
		ID:        uuid.New(),
		SessionID: sessionID,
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

	consistency := scoreConsistency(racingLaps)
	handling := scoreHandling(samples)
	performance := scorePerformance(samples)
	overall := 0.40*performance + 0.35*consistency + 0.25*handling

	s.ScoreConsistency = &consistency
	s.ScoreHandling = &handling
	s.ScorePerformance = &performance
	s.ScoreOverall = &overall

	now := time.Now()
	s.ComputedAt = &now
	return s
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

// scoreConsistency returns 0–10 based on CV of racing lap durations.
// Returns 5.0 when fewer than 2 laps. CV=0% → 10, CV≥10% → 0.
func scoreConsistency(laps []model.Lap) float64 {
	if len(laps) < 2 {
		return 5.0
	}
	sum := 0.0
	for _, l := range laps {
		sum += float64(*l.DurationMS)
	}
	mean := sum / float64(len(laps))
	variance := 0.0
	for _, l := range laps {
		d := float64(*l.DurationMS) - mean
		variance += d * d
	}
	stddev := math.Sqrt(variance / float64(len(laps)))
	cv := stddev / mean
	return math.Max(0, math.Min(10, 10*(1-cv/0.10)))
}

// scoreHandling returns 0–10 based on smoothness of lateral acceleration.
// Mean |Δaccel_y| between consecutive samples: 0→10, ≥0.30G→0.
// Returns 5.0 when fewer than 2 samples.
func scoreHandling(samples []model.TelemetrySample) float64 {
	var racing []model.TelemetrySample
	for _, s := range samples {
		if s.LapNumber != nil && *s.LapNumber > 0 {
			racing = append(racing, s)
		}
	}
	if len(racing) < 2 {
		return 5.0
	}
	sum := 0.0
	for i := 1; i < len(racing); i++ {
		sum += math.Abs(racing[i].AccelY - racing[i-1].AccelY)
	}
	mean := sum / float64(len(racing)-1)
	return math.Max(0, math.Min(10, 10*(1-mean/0.30)))
}

// scorePerformance returns 0–10 based on avg speed on racing-lap samples
// relative to 85 mph reference. Returns 5.0 when no racing-lap samples.
func scorePerformance(samples []model.TelemetrySample) float64 {
	var speedSum float64
	var count int
	for _, s := range samples {
		if s.LapNumber != nil && *s.LapNumber > 0 {
			speedSum += s.SpeedMPH
			count++
		}
	}
	if count == 0 {
		return 5.0
	}
	avg := speedSum / float64(count)
	return math.Max(0, math.Min(10, 10*avg/85.0))
}
