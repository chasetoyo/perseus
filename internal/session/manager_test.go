package session_test

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"perseus/internal/model"
	"perseus/internal/session"
)

// ── Fakes ─────────────────────────────────────────────────────────────────────

type fakeSessionRepo struct {
	created   []*model.Session
	active    *model.Session // returned by GetActiveSessionByUserID
	activeErr error
	expired   []model.Session
}

func (f *fakeSessionRepo) CreateSession(_ context.Context, userID uuid.UUID, trackConfigID, vehicleID *uuid.UUID, sessionType model.SessionType, status model.SessionStatus, startedAt time.Time) (*model.Session, error) {
	s := &model.Session{ID: uuid.New(), UserID: userID, TrackConfigID: trackConfigID, VehicleID: vehicleID, SessionType: sessionType, Status: status, StartedAt: startedAt}
	f.created = append(f.created, s)
	return s, nil
}
func (f *fakeSessionRepo) GetActiveSessionByUserID(_ context.Context, _ uuid.UUID, _ time.Time) (*model.Session, error) {
	if f.activeErr != nil {
		return nil, f.activeErr
	}
	if f.active != nil {
		return f.active, nil
	}
	return nil, model.ErrNotFound
}
func (f *fakeSessionRepo) UpdateSession(_ context.Context, id uuid.UUID, status model.SessionStatus, endedAt *time.Time) error {
	return nil
}
func (f *fakeSessionRepo) ListExpiredActiveSessions(_ context.Context, _ time.Time) ([]model.Session, error) {
	return f.expired, nil
}
func (f *fakeSessionRepo) CloseLap(_ context.Context, _ uuid.UUID, _ time.Time) error { return nil }
func (f *fakeSessionRepo) ListLapsBySessionID(_ context.Context, _ uuid.UUID) ([]model.Lap, error) {
	return nil, nil
}

type fakeTrackBounds struct {
	result    *model.TrackConfig
	resultErr error
	// gotCallerID records who the lookup was scoped to, so a test can assert
	// the driver's own identity reaches the query rather than a zero UUID.
	gotCallerID uuid.UUID
}

func (f *fakeTrackBounds) FindTrackConfigByLocation(_ context.Context, callerID uuid.UUID, _, _ float64) (*model.TrackConfig, error) {
	f.gotCallerID = callerID
	return f.result, f.resultErr
}

// fakeRedis is a minimal in-memory implementation of the redisClient interface.
type fakeRedis struct {
	store map[string]string
}

func newFakeRedis() *fakeRedis {
	return &fakeRedis{store: make(map[string]string)}
}

func (f *fakeRedis) Get(_ context.Context, key string) *redis.StringCmd {
	val, ok := f.store[key]
	cmd := redis.NewStringCmd(context.Background())
	if !ok {
		cmd.SetErr(redis.Nil)
	} else {
		cmd.SetVal(val)
	}
	return cmd
}
func (f *fakeRedis) Set(_ context.Context, key string, value interface{}, _ time.Duration) *redis.StatusCmd {
	b, _ := json.Marshal(value)
	f.store[key] = string(b)
	cmd := redis.NewStatusCmd(context.Background())
	cmd.SetVal("OK")
	return cmd
}
func (f *fakeRedis) Del(_ context.Context, keys ...string) *redis.IntCmd {
	for _, k := range keys {
		delete(f.store, k)
	}
	cmd := redis.NewIntCmd(context.Background())
	cmd.SetVal(int64(len(keys)))
	return cmd
}

// fakeSummaryDispatcher records DispatchIfAbsent calls.
type fakeSummaryDispatcher struct {
	mu         sync.Mutex
	dispatched []uuid.UUID
}

func (f *fakeSummaryDispatcher) DispatchIfAbsent(_ context.Context, id uuid.UUID) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.dispatched = append(f.dispatched, id)
	return nil
}

// ── Tests ─────────────────────────────────────────────────────────────────────

func newManager(repo *fakeSessionRepo, bounds *fakeTrackBounds, rdb *fakeRedis) session.SessionManager {
	return session.NewSessionManager(repo, bounds, rdb, nil, nil, nil)
}

func TestGetOrCreateSession_BelowSpeedThreshold_NoSessionCreated(t *testing.T) {
	t.Parallel()
	repo := &fakeSessionRepo{}
	mgr := newManager(repo, &fakeTrackBounds{result: &model.TrackConfig{ID: uuid.New()}}, newFakeRedis())

	sess, err := mgr.GetOrCreateSession(context.Background(), "user1", model.IngestSampleInput{
		SpeedMPH:   10.0, // below 15 mph threshold
		RecordedAt: time.Now(),
	})
	require.NoError(t, err)
	assert.Nil(t, sess, "no session should be created below speed threshold")
	assert.Empty(t, repo.created)
}

func TestGetOrCreateSession_AboveThresholdNoTrackMatch_NoSessionCreated(t *testing.T) {
	t.Parallel()
	repo := &fakeSessionRepo{}
	mgr := newManager(repo, &fakeTrackBounds{resultErr: model.ErrNotFound}, newFakeRedis())

	sess, err := mgr.GetOrCreateSession(context.Background(), uuid.New().String(), model.IngestSampleInput{
		SpeedMPH:   20.0,
		RecordedAt: time.Now(),
	})
	require.NoError(t, err)
	assert.Nil(t, sess)
	assert.Empty(t, repo.created)
}

func TestGetOrCreateSession_AboveThresholdWithTrackMatch_CreatesStagingSession(t *testing.T) {
	t.Parallel()
	repo := &fakeSessionRepo{}
	trackCfg := &model.TrackConfig{ID: uuid.New(), TrackID: uuid.New()}
	mgr := newManager(repo, &fakeTrackBounds{result: trackCfg}, newFakeRedis())

	sess, err := mgr.GetOrCreateSession(context.Background(), uuid.New().String(), model.IngestSampleInput{
		SpeedMPH:   20.0,
		RecordedAt: time.Now(),
	})
	require.NoError(t, err)
	require.NotNil(t, sess)
	assert.Equal(t, model.SessionStatusStaging, sess.Status)
	assert.Len(t, repo.created, 1)
}

// The bounding-box lookup must be scoped to the driver, so a stranger's private
// track can never capture their session. The repository enforces that in SQL;
// what the manager owes is passing the real caller down rather than a zero UUID.
func TestGetOrCreateSession_ScopesTrackLookupToDriver(t *testing.T) {
	t.Parallel()
	repo := &fakeSessionRepo{}
	bounds := &fakeTrackBounds{result: &model.TrackConfig{ID: uuid.New(), TrackID: uuid.New()}}
	mgr := newManager(repo, bounds, newFakeRedis())

	driverID := uuid.New()
	_, err := mgr.GetOrCreateSession(context.Background(), driverID.String(), model.IngestSampleInput{
		SpeedMPH:   20.0,
		RecordedAt: time.Now(),
	})
	require.NoError(t, err)
	assert.Equal(t, driverID, bounds.gotCallerID)
}

func TestGetOrCreateSession_RedisCacheHit_ReturnsWithoutDBCall(t *testing.T) {
	t.Parallel()
	repo := &fakeSessionRepo{}
	rdb := newFakeRedis()
	mgr := newManager(repo, &fakeTrackBounds{}, rdb)

	// Pre-populate Redis with an active session.
	sessionID := uuid.New()
	entry, _ := json.Marshal(map[string]interface{}{
		"session_id":   sessionID.String(),
		"status":       "active",
		"last_seen_at": time.Now().Format(time.RFC3339),
	})
	rdb.store["session:active:user1"] = string(entry)

	sess, err := mgr.GetOrCreateSession(context.Background(), "user1", model.IngestSampleInput{
		SpeedMPH:   20.0,
		RecordedAt: time.Now(),
	})
	require.NoError(t, err)
	require.NotNil(t, sess)
	assert.Equal(t, sessionID, sess.ID)
	assert.Empty(t, repo.created, "should not hit DB when Redis cache is warm")
}

func TestActivateSession_TransitionsStagingToActive(t *testing.T) {
	t.Parallel()
	userID := uuid.New()
	sessID := uuid.New()
	repo := &fakeSessionRepo{
		active: &model.Session{ID: sessID, UserID: userID, Status: model.SessionStatusStaging},
	}
	rdb := newFakeRedis()
	entry, _ := json.Marshal(map[string]interface{}{
		"session_id":   sessID.String(),
		"status":       "staging",
		"last_seen_at": time.Now().Format(time.RFC3339),
	})
	rdb.store["session:active:user1"] = string(entry)

	mgr := newManager(repo, &fakeTrackBounds{}, rdb)
	sess, err := mgr.ActivateSession(context.Background(), "user1", uuid.New())
	require.NoError(t, err)
	assert.Equal(t, model.SessionStatusActive, sess.Status)
}

func TestCloseSession_DeletesRedisKey(t *testing.T) {
	t.Parallel()
	sessID := uuid.New()
	rdb := newFakeRedis()
	entry, _ := json.Marshal(map[string]interface{}{
		"session_id":   sessID.String(),
		"status":       "active",
		"last_seen_at": time.Now().Format(time.RFC3339),
	})
	rdb.store["session:active:user1"] = string(entry)

	repo := &fakeSessionRepo{
		active: &model.Session{ID: sessID, Status: model.SessionStatusActive},
	}
	mgr := newManager(repo, &fakeTrackBounds{}, rdb)

	err := mgr.CloseSession(context.Background(), "user1")
	require.NoError(t, err)
	_, exists := rdb.store["session:active:user1"]
	assert.False(t, exists, "Redis key should be deleted after close")
}

func TestCloseSession_NoActiveSession_ReturnsErrNotFound(t *testing.T) {
	t.Parallel()
	repo := &fakeSessionRepo{activeErr: model.ErrNotFound}
	mgr := newManager(repo, &fakeTrackBounds{}, newFakeRedis())

	err := mgr.CloseSession(context.Background(), uuid.New().String())
	assert.True(t, errors.Is(err, model.ErrNotFound))
}

func TestCloseSession_DispatchesSummaryCompute(t *testing.T) {
	t.Parallel()
	sessID := uuid.New()
	rdb := newFakeRedis()
	entry, _ := json.Marshal(map[string]interface{}{
		"session_id":   sessID.String(),
		"status":       "active",
		"last_seen_at": time.Now().Format(time.RFC3339),
	})
	rdb.store["session:active:user1"] = string(entry)

	repo := &fakeSessionRepo{
		active: &model.Session{ID: sessID, Status: model.SessionStatusActive},
	}
	dispatcher := &fakeSummaryDispatcher{}
	mgr := session.NewSessionManager(repo, &fakeTrackBounds{}, rdb, dispatcher, nil, nil)

	err := mgr.CloseSession(context.Background(), "user1")
	require.NoError(t, err)

	dispatcher.mu.Lock()
	dispatched := dispatcher.dispatched
	dispatcher.mu.Unlock()
	require.Len(t, dispatched, 1)
	assert.Equal(t, sessID, dispatched[0])
}
