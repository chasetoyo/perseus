package repository_test

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"perseus/internal/model"
	"perseus/internal/repository"
)

// statsSession records a summarised session. mph nil is a session that never moved.
func statsSession(t *testing.T, db *sqlx.DB, userID uuid.UUID, configID *uuid.UUID, metres float64, mph, score *float64) uuid.UUID {
	t.Helper()
	kind := model.SessionTypeCircuit
	if configID == nil {
		kind = model.SessionTypeFreeDrive
	}
	s, err := repository.NewTelemetryRepository(db, zap.NewNop()).CreateSession(context.Background(),
		userID, configID, nil, kind, model.SessionStatusClosed, day(2026, 8, 1))
	require.NoError(t, err)
	_, err = db.Exec(`
		INSERT INTO session_summaries (session_id, total_distance_m, avg_speed_mph, score_overall)
		VALUES ($1, $2, $3, $4)`, s.ID, metres, mph, score)
	require.NoError(t, err)
	return s.ID
}

func statsLap(t *testing.T, db *sqlx.DB, sessionID uuid.UUID, number int, durationMS *int, quality string) {
	t.Helper()
	_, err := db.Exec(`
		INSERT INTO laps (session_id, lap_number, started_at, ended_at, duration_ms, quality)
		VALUES ($1, $2, now(), CASE WHEN $3::int IS NULL THEN NULL ELSE now() END, $3, $4)`,
		sessionID, number, durationMS, quality)
	require.NoError(t, err)
}

func ptrTo[T any](v T) *T { return &v }

func TestDriverStats_AddsUpEverySummarisedSession(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	stats := repository.NewDriverStatsRepository(db)
	userID, configID, other := newUser(t, db), newTrackConfig(t, db), newTrackConfig(t, db)
	secondLayout := uuid.New()
	_, err := db.Exec(`
		INSERT INTO track_configs (id, track_id, name)
		SELECT $1, track_id, 'Short' FROM track_configs WHERE id = $2`, secondLayout, configID)
	require.NoError(t, err)

	// 10 m/s, so 1,000 m is 100 s of driving.
	mph := ptrTo(22.369362920544)
	first := statsSession(t, db, userID, &configID, 1000, mph, ptrTo(8.0))
	statsSession(t, db, userID, &secondLayout, 2000, mph, ptrTo(6.0))
	statsSession(t, db, userID, &other, 500, mph, nil) // too little data to score
	statsSession(t, db, userID, nil, 4000, mph, nil)   // free drive
	statsSession(t, db, userID, &other, 5, nil, nil)   // never moved

	statsLap(t, db, first, 0, ptrTo(60_000), model.LapQualityOut)
	statsLap(t, db, first, 1, ptrTo(90_000), model.LapQualityClean)
	statsLap(t, db, first, 2, ptrTo(99_000), model.LapQualityTraffic)
	statsLap(t, db, first, 3, ptrTo(10_000), model.LapQualityInvalid)
	statsLap(t, db, first, 4, nil, model.LapQualityIn)

	// Neither a session still to be summarised nor another driver's counts.
	_, err = repository.NewTelemetryRepository(db, zap.NewNop()).CreateSession(ctx, userID, &configID, nil,
		model.SessionTypeCircuit, model.SessionStatusActive, day(2026, 8, 2))
	require.NoError(t, err)
	statsSession(t, db, newUser(t, db), &configID, 9000, mph, ptrTo(10.0))

	_, err = stats.Get(ctx, userID)
	require.ErrorIs(t, err, model.ErrNotFound)
	require.NoError(t, stats.Refresh(ctx, userID))
	got, err := stats.Get(ctx, userID)
	require.NoError(t, err)

	assert.Equal(t, 5, got.SessionCount)
	assert.Equal(t, 2, got.ScoredSessionCount)
	assert.InDelta(t, 7505, got.DistanceM, 0.001)
	assert.EqualValues(t, 750_000, got.DrivingTimeMS)
	assert.Equal(t, 2, got.LapCount)
	assert.Equal(t, 2, got.TrackCount)
	assert.Equal(t, 3, got.LayoutCount)
	assert.InDelta(t, 8, *got.HighestScore, 0.001)
	assert.InDelta(t, 7, *got.AverageScore, 0.001)
	assert.False(t, got.Updating)

	trackOf := func(config uuid.UUID) *uuid.UUID {
		var id uuid.UUID
		require.NoError(t, db.Get(&id, `SELECT track_id FROM track_configs WHERE id = $1`, config))
		return &id
	}
	// Two layouts at one track are one entry, and the free drive has no track.
	assert.Equal(t, model.DriverTrackTotalsList{
		{SessionCount: 1, DistanceM: 4000, DrivingTimeMS: 400_000},
		{TrackID: trackOf(configID), SessionCount: 2, DistanceM: 3000, DrivingTimeMS: 300_000, LapCount: 2},
		{TrackID: trackOf(other), SessionCount: 2, DistanceM: 505, DrivingTimeMS: 50_000},
	}, got.Tracks)
}

// Rows saved before the split by track must not be served without it.
func TestDriverStats_ARowWithNoSplitCountsAsNotSaved(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	stats := repository.NewDriverStatsRepository(db)
	userID := newUser(t, db)
	require.NoError(t, stats.Refresh(ctx, userID))
	_, err := db.Exec(`UPDATE driver_stats SET tracks = NULL WHERE user_id = $1`, userID)
	require.NoError(t, err)

	_, err = stats.Get(ctx, userID)

	assert.ErrorIs(t, err, model.ErrNotFound)
}

func TestDriverStats_NewDriverHasZerosAndNoScores(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	stats := repository.NewDriverStatsRepository(db)
	userID := newUser(t, db)

	require.NoError(t, stats.Refresh(ctx, userID))
	got, err := stats.Get(ctx, userID)

	require.NoError(t, err)
	assert.Zero(t, got.SessionCount)
	assert.Zero(t, got.DistanceM)
	assert.Zero(t, got.LapCount)
	assert.Nil(t, got.HighestScore)
	assert.Nil(t, got.AverageScore)
	assert.NotNil(t, got.Tracks, "sent as an empty list, not null")
	assert.Empty(t, got.Tracks)
}

func TestDriverStats_DeletingASessionWithNoLayoutUpdatesThemAtOnce(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	stats := repository.NewDriverStatsRepository(db)
	userID := newUser(t, db)
	statsSession(t, db, userID, nil, 1000, nil, nil)
	gone := statsSession(t, db, userID, nil, 4000, nil, nil)
	require.NoError(t, stats.Refresh(ctx, userID))

	require.NoError(t, repository.NewTelemetryRepository(db, zap.NewNop()).DeleteSession(ctx, gone))

	got, err := stats.Get(ctx, userID)
	require.NoError(t, err)
	assert.Equal(t, 1, got.SessionCount)
	assert.InDelta(t, 1000, got.DistanceM, 0.001)
}

func TestDriverStats_GoWithTheAccount(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	stats := repository.NewDriverStatsRepository(db)
	userID := newUser(t, db)
	statsSession(t, db, userID, nil, 1000, nil, nil)
	require.NoError(t, stats.Refresh(ctx, userID))

	require.NoError(t, repository.NewUserRepository(db, zap.NewNop()).SoftDelete(ctx, userID))

	_, err := stats.Get(ctx, userID)
	assert.ErrorIs(t, err, model.ErrNotFound)
}
