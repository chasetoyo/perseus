package service_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"perseus/internal/model"
	"perseus/internal/service"
)

// ── Fakes ─────────────────────────────────────────────────────────────────────

type fakeDeltaRepo struct {
	session      *model.Session
	laps         []model.Lap
	samplesByLap map[uuid.UUID][]model.TelemetrySample
}

func newFakeDeltaRepo() *fakeDeltaRepo {
	return &fakeDeltaRepo{samplesByLap: map[uuid.UUID][]model.TelemetrySample{}}
}

func (f *fakeDeltaRepo) GetSessionByID(_ context.Context, id uuid.UUID) (*model.Session, error) {
	if f.session != nil {
		return f.session, nil
	}
	return &model.Session{ID: id, UserID: uuid.New()}, nil
}

// Filtered by session, like the real query: a lap belonging to an earlier
// session must be reachable by id but must not appear among this session's laps.
func (f *fakeDeltaRepo) ListLapsBySessionID(_ context.Context, sessionID uuid.UUID) ([]model.Lap, error) {
	var out []model.Lap
	for _, l := range f.laps {
		if l.SessionID == sessionID {
			out = append(out, l)
		}
	}
	return out, nil
}

func (f *fakeDeltaRepo) GetLapByID(_ context.Context, lapID uuid.UUID) (*model.Lap, error) {
	for i := range f.laps {
		if f.laps[i].ID == lapID {
			return &f.laps[i], nil
		}
	}
	return nil, model.ErrNotFound
}

func (f *fakeDeltaRepo) GetSamplesForLap(_ context.Context, lapID uuid.UUID) ([]model.TelemetrySample, error) {
	return f.samplesByLap[lapID], nil
}

type fakeDeltaProgress struct {
	best *model.PersonalBest
}

func (f *fakeDeltaProgress) GetPersonalBest(_ context.Context, _, _ uuid.UUID, _ *uuid.UUID) (*model.PersonalBest, error) {
	if f.best == nil {
		return nil, model.ErrNotFound
	}
	return f.best, nil
}

// evenLapSamples builds a lap covering lengthM at a constant pace, so its time
// at any distance is exactly predictable.
func evenLapSamples(lapNumber int, lengthM, durationS float64, count int) []model.TelemetrySample {
	out := make([]model.TelemetrySample, count)
	for i := range out {
		frac := float64(i) / float64(count-1)
		d := lengthM * frac
		out[i] = model.TelemetrySample{
			ID:        uuid.New(),
			LapNumber: &lapNumber,
			ElapsedS:  durationS * frac,
			SpeedMPH:  lengthM / durationS * 2.23694,
			Lat:       36.0 + d/111_320.0,
			Lng:       -121.0,
			DistanceM: &d,
		}
	}
	return out
}

// addLap registers a lap and its samples on the fake.
func addLap(f *fakeDeltaRepo, sessionID uuid.UUID, number int, durationS float64, quality string) model.Lap {
	durationMS := int(durationS * 1000)
	ended := time.Now()
	lap := model.Lap{
		ID:         uuid.New(),
		SessionID:  sessionID,
		LapNumber:  number,
		EndedAt:    &ended,
		DurationMS: &durationMS,
		Quality:    quality,
	}
	f.laps = append(f.laps, lap)
	f.samplesByLap[lap.ID] = evenLapSamples(number, 1000, durationS, 101)
	return lap
}

// ── Tests ─────────────────────────────────────────────────────────────────────

func TestGetDelta_SlowerLapAccumulatesPositiveDelta(t *testing.T) {
	t.Parallel()
	sessionID := uuid.New()
	repo := newFakeDeltaRepo()
	addLap(repo, sessionID, 1, 90.0, model.LapQualityClean) // the reference
	addLap(repo, sessionID, 2, 92.0, model.LapQualityClean) // two seconds slower

	svc := service.NewDeltaService(repo, nil, nil)
	out, err := svc.GetDelta(context.Background(), sessionID, model.DeltaQueryParams{})
	require.NoError(t, err)

	assert.Equal(t, 2, out.LapNumber, "the default target is the last clean lap")
	assert.Equal(t, 1, out.Reference.LapNumber)
	assert.Equal(t, model.DeltaSourceSessionBest, out.Reference.Source)

	require.Len(t, out.DeltaMS, 750)
	assert.InDelta(t, 0, out.DeltaMS[0], 1,
		"both laps are anchored to the start of the shared range")
	assert.InDelta(t, 2000, out.DeltaMS[len(out.DeltaMS)-1], 30,
		"a lap two seconds slower has lost two seconds by the finish line")

	// Monotone here because the fixture is slower everywhere by the same
	// proportion; the point is that the trace accumulates rather than jumping.
	for i := 1; i < len(out.DeltaMS); i++ {
		assert.GreaterOrEqual(t, out.DeltaMS[i], out.DeltaMS[i-1]-1)
	}
}

func TestGetDelta_ReturnsBothDrivingLinesAndSpeeds(t *testing.T) {
	t.Parallel()
	sessionID := uuid.New()
	repo := newFakeDeltaRepo()
	addLap(repo, sessionID, 1, 90.0, model.LapQualityClean)
	addLap(repo, sessionID, 2, 92.0, model.LapQualityClean)

	svc := service.NewDeltaService(repo, nil, nil)
	out, err := svc.GetDelta(context.Background(), sessionID, model.DeltaQueryParams{Points: 100})
	require.NoError(t, err)

	require.Len(t, out.DistanceM, 100)
	require.Len(t, out.SpeedMPH, 100)
	require.Len(t, out.ReferenceSpeedMPH, 100)
	require.Len(t, out.Path, 100)
	require.Len(t, out.ReferencePath, 100)

	assert.Less(t, out.DistanceM[0], out.DistanceM[99])
	assert.Less(t, out.SpeedMPH[0], out.ReferenceSpeedMPH[0],
		"the reference lap is the quicker one, so it is going faster here")
	assert.InDelta(t, 36.0, out.Path[0][0], 0.01)
}

func TestGetDelta_PointsAreClamped(t *testing.T) {
	t.Parallel()
	sessionID := uuid.New()
	repo := newFakeDeltaRepo()
	addLap(repo, sessionID, 1, 90.0, model.LapQualityClean)
	addLap(repo, sessionID, 2, 92.0, model.LapQualityClean)

	svc := service.NewDeltaService(repo, nil, nil)
	for _, tt := range []struct{ requested, want int }{
		{0, 750}, {10, 50}, {900, 900}, {50_000, 2000},
	} {
		out, err := svc.GetDelta(context.Background(), sessionID,
			model.DeltaQueryParams{Points: tt.requested})
		require.NoError(t, err)
		assert.Len(t, out.DeltaMS, tt.want)
	}
}

func TestGetDelta_ExplicitReferenceLap(t *testing.T) {
	t.Parallel()
	sessionID := uuid.New()
	repo := newFakeDeltaRepo()
	addLap(repo, sessionID, 1, 95.0, model.LapQualityClean)
	addLap(repo, sessionID, 2, 90.0, model.LapQualityClean)
	addLap(repo, sessionID, 3, 92.0, model.LapQualityClean)

	svc := service.NewDeltaService(repo, nil, nil)
	lap := 3
	out, err := svc.GetDelta(context.Background(), sessionID,
		model.DeltaQueryParams{Lap: &lap, Reference: "1"})
	require.NoError(t, err)

	assert.Equal(t, 3, out.LapNumber)
	assert.Equal(t, 1, out.Reference.LapNumber)
	assert.Equal(t, model.DeltaSourceExplicit, out.Reference.Source)
	assert.Less(t, out.DeltaMS[len(out.DeltaMS)-1], 0.0,
		"lap 3 is quicker than lap 1, so it is ahead by the finish")
}

// Comparing today's lap against the one set in May is the comparison a
// single-session file browser structurally cannot make.
func TestGetDelta_PersonalBestReferenceFromAnotherSession(t *testing.T) {
	t.Parallel()
	sessionID := uuid.New()
	configID := uuid.New()
	repo := newFakeDeltaRepo()
	repo.session = &model.Session{ID: sessionID, UserID: uuid.New(), TrackConfigID: &configID}

	addLap(repo, sessionID, 1, 92.0, model.LapQualityClean)
	// A lap belonging to an earlier session, reachable only by its id.
	earlier := addLap(repo, uuid.New(), 7, 88.0, model.LapQualityClean)

	progress := &fakeDeltaProgress{best: &model.PersonalBest{LapID: earlier.ID, DurationMS: 88000}}
	svc := service.NewDeltaService(repo, progress, nil)

	out, err := svc.GetDelta(context.Background(), sessionID,
		model.DeltaQueryParams{Reference: model.DeltaSourcePersonalBest})
	require.NoError(t, err)

	assert.Equal(t, model.DeltaSourcePersonalBest, out.Reference.Source)
	assert.Equal(t, 7, out.Reference.LapNumber)
	assert.Equal(t, 88000, out.Reference.DurationMS)
	assert.InDelta(t, 4000, out.DeltaMS[len(out.DeltaMS)-1], 60)
}

func TestGetDelta_NoPersonalBestIsNotFound(t *testing.T) {
	t.Parallel()
	sessionID := uuid.New()
	configID := uuid.New()
	repo := newFakeDeltaRepo()
	repo.session = &model.Session{ID: sessionID, UserID: uuid.New(), TrackConfigID: &configID}
	addLap(repo, sessionID, 1, 92.0, model.LapQualityClean)

	svc := service.NewDeltaService(repo, &fakeDeltaProgress{}, nil)
	_, err := svc.GetDelta(context.Background(), sessionID,
		model.DeltaQueryParams{Reference: model.DeltaSourcePersonalBest})
	assert.ErrorIs(t, err, model.ErrNotFound)
}

// Without distance mapping there is no axis to compare on, and the error has to
// say so rather than return a trace built on sample index.
func TestGetDelta_UnmappedSamplesAreABadRequest(t *testing.T) {
	t.Parallel()
	sessionID := uuid.New()
	repo := newFakeDeltaRepo()
	lap := addLap(repo, sessionID, 1, 90.0, model.LapQualityClean)
	second := addLap(repo, sessionID, 2, 92.0, model.LapQualityClean)

	for _, id := range []uuid.UUID{lap.ID, second.ID} {
		stripped := repo.samplesByLap[id]
		for i := range stripped {
			stripped[i].DistanceM = nil
		}
	}

	svc := service.NewDeltaService(repo, nil, nil)
	_, err := svc.GetDelta(context.Background(), sessionID, model.DeltaQueryParams{})
	assert.ErrorIs(t, err, model.ErrBadRequest)
}

func TestGetDelta_UnknownReferenceIsABadRequest(t *testing.T) {
	t.Parallel()
	sessionID := uuid.New()
	repo := newFakeDeltaRepo()
	addLap(repo, sessionID, 1, 90.0, model.LapQualityClean)

	svc := service.NewDeltaService(repo, nil, nil)
	_, err := svc.GetDelta(context.Background(), sessionID,
		model.DeltaQueryParams{Reference: "yesterday"})
	assert.ErrorIs(t, err, model.ErrBadRequest)
}

func TestGetDelta_NoCleanLapIsNotFound(t *testing.T) {
	t.Parallel()
	sessionID := uuid.New()
	repo := newFakeDeltaRepo()
	addLap(repo, sessionID, 1, 90.0, model.LapQualityTraffic)

	svc := service.NewDeltaService(repo, nil, nil)
	_, err := svc.GetDelta(context.Background(), sessionID, model.DeltaQueryParams{})
	assert.ErrorIs(t, err, model.ErrNotFound)
}
