package repository_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"perseus/internal/model"
	"perseus/internal/repository"
)

func flaggedSessions(t *testing.T, db *sqlx.DB, userID, configID uuid.UUID) []uuid.UUID {
	t.Helper()
	var ids []uuid.UUID
	require.NoError(t, db.Select(&ids, `
		SELECT id FROM sessions
		WHERE user_id = $1 AND track_config_id = $2 AND deleted = false AND is_personal_best`,
		userID, configID))
	return ids
}

// A layout with a session always has exactly one best, clean lap or not, and it
// follows the quickest clean lap as sessions are scored and deleted.
func TestIsPersonalBest_FollowsTheBestSession(t *testing.T) {
	db := testDB(t)
	telemetry := repository.NewTelemetryRepository(db, zap.NewNop())
	rollups := repository.NewRollupRepository(db, zap.NewNop())
	ctx := context.Background()
	userID, configID := newUser(t, db), newTrackConfig(t, db)
	settle := func() {
		require.NoError(t, rollups.RebuildDays(ctx, userID, configID, nil))
		require.NoError(t, rollups.RebuildPersonalBests(ctx, userID, configID))
	}

	lapless, err := telemetry.CreateSession(ctx, userID, &configID, nil,
		model.SessionTypeCircuit, model.SessionStatusClosed, day(2026, 8, 1))
	require.NoError(t, err)
	assert.True(t, lapless.IsPersonalBest, "the first session is the best from the moment it exists")
	settle()
	assert.Equal(t, []uuid.UUID{lapless.ID}, flaggedSessions(t, db, userID, configID))

	slow := sessionAt(t, db, telemetry, userID, configID, day(2026, 8, 2), 91_000)
	settle()
	assert.Equal(t, []uuid.UUID{slow.ID}, flaggedSessions(t, db, userID, configID), "a clean lap beats none")

	_, err = db.Exec(`UPDATE sessions SET updated_at = '2020-01-01' WHERE user_id = $1`, userID)
	require.NoError(t, err)
	fast := sessionAt(t, db, telemetry, userID, configID, day(2026, 8, 3), 88_000)
	settle()
	assert.Equal(t, []uuid.UUID{fast.ID}, flaggedSessions(t, db, userID, configID))

	changed, err := telemetry.ListSessionChanges(ctx, userID, day(2021, 1, 1), uuid.Nil, 10)
	require.NoError(t, err)
	flags := map[uuid.UUID]bool{}
	for _, s := range changed {
		flags[s.ID] = s.IsPersonalBest
	}
	assert.Equal(t, map[uuid.UUID]bool{slow.ID: false, fast.ID: true}, flags,
		"the feed sends the old and new holder, and nothing that did not change")

	require.NoError(t, telemetry.DeleteSession(ctx, fast.ID))
	assert.Equal(t, []uuid.UUID{slow.ID}, flaggedSessions(t, db, userID, configID))
	require.NoError(t, telemetry.DeleteSession(ctx, slow.ID))
	assert.Equal(t, []uuid.UUID{lapless.ID}, flaggedSessions(t, db, userID, configID))
}

func TestIsPersonalBest_NoLayoutIsNeverABest(t *testing.T) {
	db := testDB(t)
	telemetry := repository.NewTelemetryRepository(db, zap.NewNop())
	s, err := telemetry.CreateSession(context.Background(), newUser(t, db), nil, nil,
		model.SessionTypeCircuit, model.SessionStatusClosed, day(2026, 8, 1))
	require.NoError(t, err)
	assert.False(t, s.IsPersonalBest)
}

func TestIsPersonalBest_ConcurrentWritesLeaveOneBest(t *testing.T) {
	db := testDB(t)
	telemetry := repository.NewTelemetryRepository(db, zap.NewNop())
	rollups := repository.NewRollupRepository(db, zap.NewNop())
	ctx := context.Background()
	userID, configID := newUser(t, db), newTrackConfig(t, db)
	var doomed []uuid.UUID
	for i := range 8 {
		doomed = append(doomed, sessionAt(t, db, telemetry, userID, configID, day(2026, 8, 1+i), 90_000-i*100).ID)
	}

	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(3)
		go func() {
			defer wg.Done()
			_, err := telemetry.CreateSession(ctx, userID, &configID, nil,
				model.SessionTypeCircuit, model.SessionStatusClosed, day(2026, 7, 1).Add(-time.Duration(i)*time.Hour))
			assert.NoError(t, err)
		}()
		go func() {
			defer wg.Done()
			assert.NoError(t, rollups.RebuildPersonalBests(ctx, userID, configID))
		}()
		go func() {
			defer wg.Done()
			assert.NoError(t, telemetry.DeleteSession(ctx, doomed[i]))
		}()
	}
	wg.Wait()
	assert.Len(t, flaggedSessions(t, db, userID, configID), 1)
}
