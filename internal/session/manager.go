package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"go.uber.org/zap"

	"perseus/internal/model"
)

const (
	sessionCacheTTL   = 20 * time.Minute
	sessionKeyPrefix  = "session:active:"
	speedThresholdMPH = 15.0
)

// redisClient is the subset of go-redis operations used by SessionManager.
// *redis.Client satisfies this interface.
type redisClient interface {
	Get(ctx context.Context, key string) *redis.StringCmd
	Set(ctx context.Context, key string, value interface{}, expiration time.Duration) *redis.StatusCmd
	Del(ctx context.Context, keys ...string) *redis.IntCmd
}

// sessionRepository is the subset of TelemetryRepository needed by SessionManager.
type sessionRepository interface {
	CreateSession(ctx context.Context, userID uuid.UUID, trackConfigID, vehicleID *uuid.UUID, sessionType model.SessionType, status model.SessionStatus, startedAt time.Time) (*model.Session, error)
	GetActiveSessionByUserID(ctx context.Context, userID uuid.UUID, cutoff time.Time) (*model.Session, error)
	UpdateSession(ctx context.Context, id uuid.UUID, status model.SessionStatus, endedAt *time.Time) error
	ListExpiredActiveSessions(ctx context.Context, cutoff time.Time) ([]model.Session, error)
	CloseLap(ctx context.Context, lapID uuid.UUID, endedAt time.Time) error
	ListLapsBySessionID(ctx context.Context, sessionID uuid.UUID) ([]model.Lap, error)
}

// TrackBoundsQuerier looks up a track config by geographic coordinates, scoped
// to the tracks callerID may see. Satisfied by repository.TrackRepository.
type TrackBoundsQuerier interface {
	FindTrackConfigByLocation(ctx context.Context, callerID uuid.UUID, lat, lng float64) (*model.TrackConfig, error)
}

// summaryDispatcher is satisfied by service.AnalysisQueue: a closed session
// is enqueued for summary, not computed in-process. Defined here as a narrow
// interface to avoid an import cycle.
type summaryDispatcher interface {
	EnqueueSummary(ctx context.Context, userID, sessionID uuid.UUID) error
}

// vehicleResolver is satisfied by service.VehicleService. Narrow, for the
// same reason as summaryDispatcher.
//
// A live session waking on the track has nobody to ask which car the driver
// is in — there is no request, only a stream of samples — so it resolves the
// absent case, meaning the driver's default vehicle.
type vehicleResolver interface {
	ResolveSessionVehicle(ctx context.Context, userID uuid.UUID, requested model.OptionalUUID) (*uuid.UUID, error)
}

// SessionManager handles session lifecycle for the MQTT ingestion path.
type SessionManager interface {
	GetOrCreateSession(ctx context.Context, userID string, sample model.IngestSampleInput) (*model.Session, error)
	ActivateSession(ctx context.Context, userID string, trackConfigID uuid.UUID) (*model.Session, error)
	CloseSession(ctx context.Context, userID string) error
	RunSweeper(ctx context.Context)
	StopSweeper()
}

// cacheEntry is stored in Redis under session:active:{userID}.
type cacheEntry struct {
	SessionID  uuid.UUID           `json:"session_id"`
	Status     model.SessionStatus `json:"status"`
	LastSeenAt time.Time           `json:"last_seen_at"`
}

type sessionManager struct {
	repo       sessionRepository
	bounds     TrackBoundsQuerier
	rdb        redisClient
	dispatcher summaryDispatcher
	vehicles   vehicleResolver
	log        *zap.Logger
	stopChan   chan struct{}
}

// NewSessionManager constructs a SessionManager.
// dispatcher may be nil — summary dispatch is skipped when nil.
// vehicles may be nil — sessions are then created without a vehicle.
func NewSessionManager(repo sessionRepository, bounds TrackBoundsQuerier, rdb redisClient, dispatcher summaryDispatcher, vehicles vehicleResolver, log *zap.Logger) SessionManager {
	if log == nil {
		log = zap.NewNop()
	}
	return &sessionManager{
		repo:       repo,
		bounds:     bounds,
		rdb:        rdb,
		dispatcher: dispatcher,
		vehicles:   vehicles,
		log:        log,
		stopChan:   make(chan struct{}),
	}
}

// defaultVehicle resolves the driver's default car for a session that has no
// request to name one. A failure here is logged and swallowed: a driver whose
// garage is momentarily unreadable should still get their session recorded,
// just without a vehicle attached.
func (m *sessionManager) defaultVehicle(ctx context.Context, userID uuid.UUID) *uuid.UUID {
	if m.vehicles == nil {
		return nil
	}
	vehicleID, err := m.vehicles.ResolveSessionVehicle(ctx, userID, model.OptionalUUID{})
	if err != nil {
		m.log.Warn("could not resolve default vehicle for session",
			zap.String("user_id", userID.String()), zap.Error(err))
		return nil
	}
	return vehicleID
}

func cacheKey(userID string) string { return sessionKeyPrefix + userID }

func (m *sessionManager) readCache(ctx context.Context, userID string) (*cacheEntry, error) {
	val, err := m.rdb.Get(ctx, cacheKey(userID)).Result()
	if errors.Is(err, redis.Nil) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("redis get: %w", err)
	}
	var entry cacheEntry
	if err := json.Unmarshal([]byte(val), &entry); err != nil {
		return nil, fmt.Errorf("unmarshal cache entry: %w", err)
	}
	return &entry, nil
}

func (m *sessionManager) writeCache(ctx context.Context, userID string, sess *model.Session) error {
	entry := cacheEntry{SessionID: sess.ID, Status: sess.Status, LastSeenAt: time.Now()}
	b, err := json.Marshal(entry)
	if err != nil {
		return fmt.Errorf("marshal cache entry: %w", err)
	}
	return m.rdb.Set(ctx, cacheKey(userID), string(b), sessionCacheTTL).Err()
}

// GetOrCreateSession returns the active session for userID, creating a staging
// session if: the waking threshold (speed > 15 mph) is met AND the coordinates
// are within a known track's bounds.
func (m *sessionManager) GetOrCreateSession(ctx context.Context, userID string, sample model.IngestSampleInput) (*model.Session, error) {
	// 1. Redis cache hit — no UUID parsing required.
	entry, err := m.readCache(ctx, userID)
	if err != nil {
		m.log.Warn("redis cache read failed", zap.String("user_id", userID), zap.Error(err))
	}
	if entry != nil {
		// Refresh TTL and return a minimal session object from cache.
		sess := &model.Session{ID: entry.SessionID, Status: entry.Status}
		if wErr := m.writeCache(ctx, userID, sess); wErr != nil {
			m.log.Warn("redis cache refresh failed", zap.Error(wErr))
		}
		return sess, nil
	}

	// 2. Waking gate: bail early before any DB call if speed is too low.
	if sample.SpeedMPH <= speedThresholdMPH {
		return nil, nil
	}

	// 3. DB fallback (requires valid UUID userID).
	cutoff := time.Now().Add(-sessionCacheTTL)
	sess, err := m.repo.GetActiveSessionByUserID(ctx, mustParseUserUUID(userID), cutoff)
	if err != nil && !errors.Is(err, model.ErrNotFound) {
		return nil, fmt.Errorf("get active session: %w", err)
	}
	if sess != nil {
		_ = m.writeCache(ctx, userID, sess)
		return sess, nil
	}

	// 4. Waking: create a new staging session if the coordinates match a track
	// this driver can see — official circuits, or one they created themselves.
	// Someone else's private track must not capture their session.
	userUUID := mustParseUserUUID(userID)
	trackCfg, err := m.bounds.FindTrackConfigByLocation(ctx, userUUID, sample.Lat, sample.Lng)
	if errors.Is(err, model.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("find track config: %w", err)
	}

	// Waking on a known track's bounds is only ever a circuit lap-timing
	// session — hill climb, drag and free drive are all driver-selected up
	// front through the REST backfill path, which this auto-detected live
	// path has no way to ask about.
	sess, err = m.repo.CreateSession(ctx, userUUID, &trackCfg.ID, m.defaultVehicle(ctx, userUUID),
		model.SessionTypeCircuit, model.SessionStatusStaging, sample.RecordedAt)
	if err != nil {
		return nil, fmt.Errorf("create staging session: %w", err)
	}
	_ = m.writeCache(ctx, userID, sess)
	m.log.Info("created staging session", zap.String("user_id", userID), zap.String("session_id", sess.ID.String()))
	return sess, nil
}

// ActivateSession transitions the current session from staging → active and
// records the track_config_id provided by the client's session_start event.
func (m *sessionManager) ActivateSession(ctx context.Context, userID string, trackConfigID uuid.UUID) (*model.Session, error) {
	sess, err := m.getSessionFromCacheOrDB(ctx, userID)
	if err != nil {
		return nil, err
	}
	if err := m.repo.UpdateSession(ctx, sess.ID, model.SessionStatusActive, nil); err != nil {
		return nil, fmt.Errorf("activate session: %w", err)
	}
	sess.Status = model.SessionStatusActive
	sess.TrackConfigID = &trackConfigID
	_ = m.writeCache(ctx, userID, sess)
	m.log.Info("session activated", zap.String("session_id", sess.ID.String()))
	return sess, nil
}

// CloseSession transitions the current session to closed and removes the Redis key.
func (m *sessionManager) CloseSession(ctx context.Context, userID string) error {
	sess, err := m.getSessionFromCacheOrDB(ctx, userID)
	if err != nil {
		return err
	}
	now := time.Now()
	if err := m.repo.UpdateSession(ctx, sess.ID, model.SessionStatusClosed, &now); err != nil {
		return fmt.Errorf("close session: %w", err)
	}
	// Close any open laps.
	laps, _ := m.repo.ListLapsBySessionID(ctx, sess.ID)
	for _, lap := range laps {
		if lap.EndedAt == nil {
			_ = m.repo.CloseLap(ctx, lap.ID, now)
		}
	}
	m.rdb.Del(ctx, cacheKey(userID)) //nolint:errcheck
	if m.dispatcher != nil {
		if err := m.dispatcher.EnqueueSummary(ctx, sess.UserID, sess.ID); err != nil {
			m.log.Error("enqueue summary on close failed",
				zap.String("session_id", sess.ID.String()), zap.Error(err))
		}
	}
	m.log.Info("session closed", zap.String("session_id", sess.ID.String()))
	return nil
}

// RunSweeper starts a background goroutine that closes sessions with no
// activity for > 20 minutes. Call it once from the telemetry-worker main().
func (m *sessionManager) RunSweeper(ctx context.Context) {
	m.stopChan = make(chan struct{})
	go func() {
		ticker := time.NewTicker(5 * time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-m.stopChan:
				return
			case <-ticker.C:
				m.sweep(ctx)
			}
		}
	}()
}

func (m *sessionManager) StopSweeper() {
	close(m.stopChan)
}

func (m *sessionManager) sweep(ctx context.Context) {
	cutoff := time.Now().Add(-sessionCacheTTL)
	sessions, err := m.repo.ListExpiredActiveSessions(ctx, cutoff)
	if err != nil {
		m.log.Error("sweeper: list expired sessions", zap.Error(err))
		return
	}
	for _, sess := range sessions {
		now := time.Now()
		if err := m.repo.UpdateSession(ctx, sess.ID, model.SessionStatusClosed, &now); err != nil {
			m.log.Error("sweeper: close session", zap.String("session_id", sess.ID.String()), zap.Error(err))
			continue
		}
		laps, _ := m.repo.ListLapsBySessionID(ctx, sess.ID)
		for _, lap := range laps {
			if lap.EndedAt == nil {
				_ = m.repo.CloseLap(ctx, lap.ID, now)
			}
		}
		m.log.Info("sweeper: closed expired session", zap.String("session_id", sess.ID.String()))
		if m.dispatcher != nil {
			if err := m.dispatcher.EnqueueSummary(ctx, sess.UserID, sess.ID); err != nil {
				m.log.Error("sweeper: enqueue summary failed",
					zap.String("session_id", sess.ID.String()), zap.Error(err))
			}
		}
	}
}

func (m *sessionManager) getSessionFromCacheOrDB(ctx context.Context, userID string) (*model.Session, error) {
	entry, err := m.readCache(ctx, userID)
	if err != nil {
		m.log.Warn("redis read failed", zap.Error(err))
	}
	if entry != nil {
		return &model.Session{ID: entry.SessionID, Status: entry.Status}, nil
	}
	cutoff := time.Now().Add(-sessionCacheTTL)
	sess, err := m.repo.GetActiveSessionByUserID(ctx, mustParseUserUUID(userID), cutoff)
	if errors.Is(err, model.ErrNotFound) {
		return nil, fmt.Errorf("no active session for user %s: %w", userID, model.ErrNotFound)
	}
	if err != nil {
		return nil, fmt.Errorf("get active session: %w", err)
	}
	return sess, nil
}

// mustParseUserUUID parses userID as a UUID. Firebase UIDs are not UUIDs, so
// for now user_id in sessions uses the DB user's UUID, not the Firebase UID.
// The worker must resolve Firebase UID → internal UUID before calling.
// This is a stub that will panic if given a non-UUID string (intentional: catch bugs early).
func mustParseUserUUID(userID string) uuid.UUID {
	id, err := uuid.Parse(userID)
	if err != nil {
		panic(fmt.Sprintf("sessionManager: userID is not a UUID: %s", userID))
	}
	return id
}
