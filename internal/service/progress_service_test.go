package service_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"perseus/internal/model"
	"perseus/internal/service"
	"perseus/internal/service/scoring"
)

// ── Fakes ─────────────────────────────────────────────────────────────────────

type fakeProgressRepo struct {
	upserted    []model.PersonalBest
	configBests []model.ConfigBest
	bests       []model.PersonalBestDetail
	points      []model.ProgressPoint
	recomputed  []uuid.UUID
	err         error

	// lastExcluded and lastBefore record which session ListConfigBestsBefore
	// was asked to ignore and from when: a session is benchmarked only against
	// sessions that started before it, never against itself.
	lastExcluded uuid.UUID
	lastBefore   time.Time
}

func (f *fakeProgressRepo) UpsertPersonalBest(_ context.Context, pb model.PersonalBest) (bool, error) {
	if f.err != nil {
		return false, f.err
	}
	f.upserted = append(f.upserted, pb)
	return true, nil
}

func (f *fakeProgressRepo) GetPersonalBest(_ context.Context, _, _ uuid.UUID, _ *uuid.UUID) (*model.PersonalBest, error) {
	return nil, model.ErrNotFound
}

func (f *fakeProgressRepo) ListConfigBestsBefore(_ context.Context, _, _, exclude uuid.UUID, before time.Time) ([]model.ConfigBest, error) {
	f.lastExcluded = exclude
	f.lastBefore = before
	return f.configBests, f.err
}

func (f *fakeProgressRepo) ListPersonalBests(context.Context, uuid.UUID) ([]model.PersonalBestDetail, error) {
	return f.bests, f.err
}

func (f *fakeProgressRepo) ListProgress(context.Context, uuid.UUID, uuid.UUID, *uuid.UUID, bool) ([]model.ProgressPoint, error) {
	return f.points, f.err
}

func (f *fakeProgressRepo) RecomputePersonalBestsForSession(_ context.Context, sessionID uuid.UUID) error {
	f.recomputed = append(f.recomputed, sessionID)
	return f.err
}

type fakeVehicleLookup struct {
	vehicles map[uuid.UUID]*model.Vehicle
}

func (f *fakeVehicleLookup) GetVehicle(_ context.Context, _, vehicleID uuid.UUID) (*model.Vehicle, error) {
	if v, ok := f.vehicles[vehicleID]; ok {
		return v, nil
	}
	return nil, model.ErrNotFound
}

func vehicle(id uuid.UUID, hp, weight int) *model.Vehicle {
	return &model.Vehicle{ID: id, Horsepower: &hp, WeightLbs: &weight}
}

func trackSession(configID *uuid.UUID, vehicleID *uuid.UUID) *model.Session {
	return &model.Session{
		ID:            uuid.New(),
		UserID:        uuid.New(),
		TrackConfigID: configID,
		VehicleID:     vehicleID,
		StartedAt:     time.Now(),
	}
}

// ── RecordSessionBests ────────────────────────────────────────────────────────

func TestRecordSessionBests_PromotesTheQuickestCleanLap(t *testing.T) {
	t.Parallel()
	configID := uuid.New()
	sess := trackSession(&configID, nil)
	repo := &fakeProgressRepo{}

	laps := []model.Lap{cleanLap(1, 92000), cleanLap(2, 89000), cleanLap(3, 91000)}
	svc := service.NewProgressService(repo, nil, nil)
	require.NoError(t, svc.RecordSessionBests(context.Background(), sess, laps))

	require.Len(t, repo.upserted, 1)
	assert.Equal(t, 89000, repo.upserted[0].DurationMS)
	assert.Equal(t, laps[1].ID, repo.upserted[0].LapID)
	assert.Equal(t, sess.ID, repo.upserted[0].SessionID)
	assert.Equal(t, configID, repo.upserted[0].TrackConfigID)
}

// A best set on a traffic-shortened lap becomes a benchmark the driver can
// never legitimately beat, and one every future session is scored against.
func TestRecordSessionBests_IgnoresLapsThatAreNotClean(t *testing.T) {
	t.Parallel()
	configID := uuid.New()
	repo := &fakeProgressRepo{}

	quick := cleanLap(1, 70000)
	quick.Quality = model.LapQualityIncident
	laps := []model.Lap{quick, cleanLap(2, 90000)}

	svc := service.NewProgressService(repo, nil, nil)
	require.NoError(t, svc.RecordSessionBests(context.Background(), trackSession(&configID, nil), laps))

	require.Len(t, repo.upserted, 1)
	assert.Equal(t, 90000, repo.upserted[0].DurationMS)
}

func TestRecordSessionBests_NoConfigOrNoCleanLapRecordsNothing(t *testing.T) {
	t.Parallel()
	configID := uuid.New()
	svc := func(repo *fakeProgressRepo) service.ProgressService {
		return service.NewProgressService(repo, nil, nil)
	}

	// A session with no track configuration has nothing to be a best *at*.
	repo := &fakeProgressRepo{}
	require.NoError(t, svc(repo).RecordSessionBests(context.Background(),
		trackSession(nil, nil), []model.Lap{cleanLap(1, 90000)}))
	assert.Empty(t, repo.upserted)

	repo = &fakeProgressRepo{}
	traffic := cleanLap(1, 90000)
	traffic.Quality = model.LapQualityTraffic
	require.NoError(t, svc(repo).RecordSessionBests(context.Background(),
		trackSession(&configID, nil), []model.Lap{traffic}))
	assert.Empty(t, repo.upserted)
}

// ── ResolvePaceReference ──────────────────────────────────────────────────────

func TestResolvePaceReference_PrefersTheSameVehicle(t *testing.T) {
	t.Parallel()
	configID, vehicleID, otherID := uuid.New(), uuid.New(), uuid.New()
	sess := trackSession(&configID, &vehicleID)

	repo := &fakeProgressRepo{configBests: []model.ConfigBest{
		{VehicleID: &otherID, DurationMS: 85000, Horsepower: intp(400), WeightLbs: intp(3000)},
		{VehicleID: &vehicleID, DurationMS: 90000},
	}}
	svc := service.NewProgressService(repo, &fakeVehicleLookup{}, nil)

	ref := svc.ResolvePaceReference(context.Background(), sess, scoring.DefaultParams())
	require.NotNil(t, ref)
	assert.Equal(t, 90000, ref.DurationMS)
	assert.Equal(t, model.PaceReferencePersonalBestVehicle, ref.Source)
}

// Ordering in the pipeline is load-bearing, and this is the property that makes
// it so: a session benchmarked against a record it set itself would score
// exactly 5.0 forever.
func TestResolvePaceReference_ExcludesTheSessionBeingScored(t *testing.T) {
	t.Parallel()
	configID := uuid.New()
	sess := trackSession(&configID, nil)
	repo := &fakeProgressRepo{}

	svc := service.NewProgressService(repo, nil, nil)
	svc.ResolvePaceReference(context.Background(), sess, scoring.DefaultParams())
	assert.Equal(t, sess.ID, repo.lastExcluded)
}

func TestResolvePaceReference_ScalesABestFromAnotherCar(t *testing.T) {
	t.Parallel()
	configID, vehicleID, otherID := uuid.New(), uuid.New(), uuid.New()
	sess := trackSession(&configID, &vehicleID)

	// The best was set in a car with twice the power-to-weight, so the
	// benchmark for this one has to be a slower lap than the one recorded.
	repo := &fakeProgressRepo{configBests: []model.ConfigBest{
		{VehicleID: &otherID, DurationMS: 90000, Horsepower: intp(600), WeightLbs: intp(3000)},
	}}
	lookup := &fakeVehicleLookup{vehicles: map[uuid.UUID]*model.Vehicle{
		vehicleID: vehicle(vehicleID, 300, 3000),
	}}
	svc := service.NewProgressService(repo, lookup, nil)

	ref := svc.ResolvePaceReference(context.Background(), sess, scoring.DefaultParams())
	require.NotNil(t, ref)
	assert.Equal(t, model.PaceReferencePersonalBestScaled, ref.Source)
	assert.Greater(t, ref.DurationMS, 90000)
	assert.Less(t, ref.DurationMS, 180000)
}

// A guessed power-to-weight silently moves the benchmark every other number on
// the summary is measured against, so an unfilled garage falls off the ladder
// rather than being estimated around.
func TestResolvePaceReference_MissingVehicleFiguresFallOffTheLadder(t *testing.T) {
	t.Parallel()
	configID, vehicleID, otherID := uuid.New(), uuid.New(), uuid.New()
	sess := trackSession(&configID, &vehicleID)

	repo := &fakeProgressRepo{configBests: []model.ConfigBest{
		{VehicleID: &otherID, DurationMS: 90000, Horsepower: intp(600), WeightLbs: intp(3000)},
	}}
	// The driver never filled in this car's weight.
	lookup := &fakeVehicleLookup{vehicles: map[uuid.UUID]*model.Vehicle{
		vehicleID: {ID: vehicleID, Horsepower: intp(300)},
	}}
	svc := service.NewProgressService(repo, lookup, nil)

	assert.Nil(t, svc.ResolvePaceReference(context.Background(), sess, scoring.DefaultParams()))
}

func TestResolvePaceReference_NoHistoryIsNoReference(t *testing.T) {
	t.Parallel()
	configID := uuid.New()

	svc := service.NewProgressService(&fakeProgressRepo{}, nil, nil)
	assert.Nil(t, svc.ResolvePaceReference(context.Background(),
		trackSession(&configID, nil), scoring.DefaultParams()),
		"a first-ever visit to a track has no benchmark, and that is an ordinary state")

	assert.Nil(t, svc.ResolvePaceReference(context.Background(),
		trackSession(nil, nil), scoring.DefaultParams()))
}

// A lookup failure must cost the Pace score and nothing else: the session still
// has to be scored on its other three sub-scores.
func TestResolvePaceReference_RepositoryFailureDegradesToNil(t *testing.T) {
	t.Parallel()
	configID := uuid.New()
	repo := &fakeProgressRepo{err: errors.New("database down")}

	svc := service.NewProgressService(repo, nil, nil)
	assert.Nil(t, svc.ResolvePaceReference(context.Background(),
		trackSession(&configID, nil), scoring.DefaultParams()))
}

// ── GetProgress ───────────────────────────────────────────────────────────────

func TestGetProgress_SummarisesBestAndImprovement(t *testing.T) {
	t.Parallel()
	configID := uuid.New()
	repo := &fakeProgressRepo{points: []model.ProgressPoint{
		{SessionID: uuid.New(), BestLapMS: 93000, CleanLapCount: 5},
		{SessionID: uuid.New(), BestLapMS: 90500, CleanLapCount: 8},
		{SessionID: uuid.New(), BestLapMS: 91800, CleanLapCount: 6},
	}}

	svc := service.NewProgressService(repo, nil, nil)
	out, err := svc.GetProgress(context.Background(), uuid.New(), configID, nil, false)
	require.NoError(t, err)

	require.NotNil(t, out.PersonalBestMS)
	assert.Equal(t, 90500, *out.PersonalBestMS)

	// First session against last, not against the best day: the question is
	// "am I faster than I used to be".
	require.NotNil(t, out.ImprovementMS)
	assert.Equal(t, 1200, *out.ImprovementMS)
	assert.Nil(t, out.VehicleID, "no vehicle filter was requested")
}

func TestGetProgress_SingleSessionHasNoImprovement(t *testing.T) {
	t.Parallel()
	repo := &fakeProgressRepo{points: []model.ProgressPoint{
		{SessionID: uuid.New(), BestLapMS: 90000, CleanLapCount: 4},
	}}

	svc := service.NewProgressService(repo, nil, nil)
	out, err := svc.GetProgress(context.Background(), uuid.New(), uuid.New(), nil, false)
	require.NoError(t, err)

	require.NotNil(t, out.PersonalBestMS)
	assert.Nil(t, out.ImprovementMS,
		"zero would read as 'no improvement' rather than 'not yet measurable'")
}

func TestGetProgress_EmptyHistoryIsNotAnError(t *testing.T) {
	t.Parallel()
	svc := service.NewProgressService(&fakeProgressRepo{}, nil, nil)
	out, err := svc.GetProgress(context.Background(), uuid.New(), uuid.New(), nil, false)
	require.NoError(t, err)

	assert.NotNil(t, out.Points, "an empty history serialises as [] rather than null")
	assert.Empty(t, out.Points)
	assert.Nil(t, out.PersonalBestMS)
}

func TestHandleSessionDeleted_Recomputes(t *testing.T) {
	t.Parallel()
	repo := &fakeProgressRepo{}
	sessionID := uuid.New()

	svc := service.NewProgressService(repo, nil, nil)
	require.NoError(t, svc.HandleSessionDeleted(context.Background(), sessionID))
	assert.Equal(t, []uuid.UUID{sessionID}, repo.recomputed)
}

func intp(v int) *int { return &v }
