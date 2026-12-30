package service_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"perseus/internal/model"
	"perseus/internal/repository"
	"perseus/internal/service"
)

// fakeTrackRepo is a handwritten fake for TrackRepository, mirroring the
// ownership scoping the real Postgres-backed one enforces: List/Get expose a
// row only when it is official or owned by the caller, and Owner reports the
// row's owner (nil for an unowned/official row) so the service can
// authorize a mutation. A fake laxer than the database lets a service test
// pass on a request production would reject.
type fakeTrackRepo struct {
	tracks  map[uuid.UUID]*model.Track
	configs map[uuid.UUID]*model.TrackConfig
	// timed holds the configurations a (non-deleted) session was recorded on.
	timed map[uuid.UUID]bool
}

func newFakeTrackRepo() *fakeTrackRepo {
	return &fakeTrackRepo{
		tracks:  make(map[uuid.UUID]*model.Track),
		configs: make(map[uuid.UUID]*model.TrackConfig),
		timed:   make(map[uuid.UUID]bool),
	}
}

func (f *fakeTrackRepo) Create(_ context.Context, userID uuid.UUID, input model.CreateTrackInput) (*model.Track, error) {
	official := false
	if input.Official != nil {
		official = *input.Official
	}
	now := time.Now()
	owner := userID
	t := &model.Track{
		ID:        uuid.New(),
		Name:      input.Name,
		LengthM:   input.LengthM,
		AltitudeM: input.AltitudeM,
		Country:   input.Country,
		Official:  official,
		TrackType: input.TrackType,
		Types:     input.Types,
		UserID:    &owner,
		CreatedAt: now,
		UpdatedAt: now,
	}
	f.tracks[t.ID] = t
	return t, nil
}

func (f *fakeTrackRepo) Update(_ context.Context, id string, input model.UpdateTrackInput) (*model.Track, error) {
	tid, err := uuid.Parse(id)
	if err != nil {
		return nil, model.ErrNotFound
	}
	t, ok := f.tracks[tid]
	if !ok || t.Deleted {
		return nil, model.ErrNotFound
	}
	if input.Name != nil {
		t.Name = *input.Name
	}
	if input.LengthM != nil {
		t.LengthM = input.LengthM
	}
	if input.AltitudeM != nil {
		t.AltitudeM = input.AltitudeM
	}
	if input.Country != nil {
		t.Country = input.Country
	}
	if input.Official != nil {
		t.Official = *input.Official
	}
	if input.TrackType != nil {
		t.TrackType = input.TrackType
	}
	if input.Types != nil {
		t.Types = input.Types
	}
	t.UpdatedAt = time.Now()
	return t, nil
}

func (f *fakeTrackRepo) Delete(_ context.Context, id string) error {
	tid, err := uuid.Parse(id)
	if err != nil {
		return model.ErrNotFound
	}
	if _, ok := f.tracks[tid]; !ok {
		return model.ErrNotFound
	}
	delete(f.tracks, tid)
	return nil
}

func (f *fakeTrackRepo) GetWithConfigs(_ context.Context, callerID uuid.UUID, id string) (*model.TrackWithConfigs, error) {
	tid, err := uuid.Parse(id)
	if err != nil {
		return nil, model.ErrNotFound
	}
	t, ok := f.tracks[tid]
	if !ok || t.Deleted {
		return nil, model.ErrNotFound
	}
	if !t.Official && (t.UserID == nil || *t.UserID != callerID) {
		return nil, model.ErrNotFound
	}
	cfgs := make([]model.TrackConfig, 0)
	for _, c := range f.configs {
		if c.TrackID == tid {
			cfgs = append(cfgs, *c)
		}
	}
	return &model.TrackWithConfigs{Track: *t, Configs: cfgs}, nil
}

func (f *fakeTrackRepo) ListWithConfigs(_ context.Context, callerID uuid.UUID, _ model.TrackQueryParams) ([]model.TrackWithConfigs, error) {
	out := make([]model.TrackWithConfigs, 0)
	for _, t := range f.tracks {
		if t.Deleted {
			continue
		}
		if t.Official || (t.UserID != nil && *t.UserID == callerID) {
			out = append(out, model.TrackWithConfigs{Track: *t})
		}
	}
	return out, nil
}

func (f *fakeTrackRepo) Count(ctx context.Context, callerID uuid.UUID, filters model.TrackQueryParams) (int, error) {
	ids, err := f.ListIDs(ctx, callerID, filters)
	return len(ids), err
}

func (f *fakeTrackRepo) ListIDs(ctx context.Context, callerID uuid.UUID, filters model.TrackQueryParams) ([]uuid.UUID, error) {
	listed, err := f.ListWithConfigs(ctx, callerID, filters)
	ids := make([]uuid.UUID, 0, len(listed))
	for _, t := range listed {
		ids = append(ids, t.Track.ID)
	}
	return ids, err
}

func (f *fakeTrackRepo) CreateConfig(_ context.Context, trackID string, createdBy uuid.UUID, input model.CreateTrackConfigInput) (*model.TrackConfig, error) {
	tid, err := uuid.Parse(trackID)
	if err != nil {
		return nil, model.ErrNotFound
	}
	if _, ok := f.tracks[tid]; !ok {
		return nil, model.ErrNotFound
	}
	now := time.Now()
	by := createdBy
	cfg := &model.TrackConfig{
		ID:        uuid.New(),
		TrackID:   tid,
		Name:      input.Name,
		CreatedBy: &by,
		CreatedAt: now,
		UpdatedAt: now,
	}
	if input.Official != nil {
		cfg.Official = *input.Official
	}
	if input.IsDefault != nil {
		cfg.IsDefault = *input.IsDefault
	}
	f.configs[cfg.ID] = cfg
	return cfg, nil
}

func (f *fakeTrackRepo) UpdateConfig(_ context.Context, _, configID string, input model.UpdateTrackConfigInput) (*model.TrackConfig, error) {
	cid, err := uuid.Parse(configID)
	if err != nil {
		return nil, model.ErrNotFound
	}
	cfg, ok := f.configs[cid]
	if !ok {
		return nil, model.ErrNotFound
	}
	if input.Name != nil {
		cfg.Name = *input.Name
	}
	if input.IsDefault != nil {
		cfg.IsDefault = *input.IsDefault
	}
	if input.Official != nil {
		cfg.Official = *input.Official
	}
	if input.StartLine != nil {
		cfg.StartLine = input.StartLine
	}
	if input.SampleDrivingLine != nil {
		cfg.SampleDrivingLine = input.SampleDrivingLine
	}
	cfg.UpdatedAt = time.Now()
	return cfg, nil
}

func (f *fakeTrackRepo) DeleteConfig(_ context.Context, _, configID string) error {
	cid, err := uuid.Parse(configID)
	if err != nil {
		return model.ErrNotFound
	}
	if _, ok := f.configs[cid]; !ok {
		return model.ErrNotFound
	}
	delete(f.configs, cid)
	return nil
}

func (f *fakeTrackRepo) CandidateConfigsNear(_ context.Context, _ uuid.UUID, _, _, _ float64) ([]repository.ConfigCandidate, error) {
	return nil, nil
}

func (f *fakeTrackRepo) ConfigVisibleTo(_ context.Context, _, _ uuid.UUID) (bool, error) {
	return true, nil
}

// ConfigCreator mirrors the real repository's lookup off the same map
// CreateConfig/UpdateConfig already maintain, so a test sets up creator
// scenarios by seeding f.configs directly rather than through a bespoke
// field the fake alone would understand.
func (f *fakeTrackRepo) ConfigCreator(_ context.Context, trackID, configID string) (*uuid.UUID, bool, error) {
	cid, err := uuid.Parse(configID)
	if err != nil {
		return nil, false, model.ErrNotFound
	}
	cfg, ok := f.configs[cid]
	if !ok || cfg.Deleted || cfg.TrackID.String() != trackID {
		return nil, false, model.ErrNotFound
	}
	return cfg.CreatedBy, cfg.Official, nil
}

func (f *fakeTrackRepo) Owner(_ context.Context, trackID string) (*uuid.UUID, bool, error) {
	tid, err := uuid.Parse(trackID)
	if err != nil {
		return nil, false, model.ErrNotFound
	}
	t, ok := f.tracks[tid]
	if !ok || t.Deleted {
		return nil, false, model.ErrNotFound
	}
	return t.UserID, t.Official, nil
}

func (f *fakeTrackRepo) ConfigHasSessions(_ context.Context, configID string) (bool, error) {
	cid, err := uuid.Parse(configID)
	if err != nil {
		return false, nil
	}
	return f.timed[cid], nil
}

// TrackHasSessions counts deleted layouts too, as the real query does.
func (f *fakeTrackRepo) TrackHasSessions(_ context.Context, trackID string) (bool, error) {
	for cid, timed := range f.timed {
		if cfg, ok := f.configs[cid]; ok && timed && cfg.TrackID.String() == trackID {
			return true, nil
		}
	}
	return false, nil
}

// addOfficialTrack seeds an unowned, official track directly — the shape a
// seeded circuit takes, and not reachable through Create since a caller can
// never leave a track ownerless.
func (f *fakeTrackRepo) addOfficialTrack(name string) *model.Track {
	now := time.Now()
	t := &model.Track{ID: uuid.New(), Name: name, Official: true, CreatedAt: now, UpdatedAt: now}
	f.tracks[t.ID] = t
	return t
}

// Confirm fakeTrackRepo satisfies the interface at compile time.
var _ repository.TrackRepository = (*fakeTrackRepo)(nil)

// ─── CreateTrack ────────────────────────────────────────────────────────────

func TestCreateTrack_SetsOwner(t *testing.T) {
	t.Parallel()
	repo := newFakeTrackRepo()
	svc := service.NewTrackService(repo, nil)
	callerID := uuid.New()

	track, err := svc.CreateTrack(context.Background(), callerID, false, model.CreateTrackInput{Name: "My Circuit"})

	require.NoError(t, err)
	require.NotNil(t, track.UserID)
	assert.Equal(t, callerID, *track.UserID)
}

func TestCreateTrack_NonAdminForcesOfficialFalse(t *testing.T) {
	t.Parallel()
	repo := newFakeTrackRepo()
	svc := service.NewTrackService(repo, nil)
	official := true

	// Listing sorts official DESC, name ASC — a self-declared "official"
	// user track would outrank real circuits, so a non-admin's request for
	// official=true must be silently overridden, not rejected.
	track, err := svc.CreateTrack(context.Background(), uuid.New(), false,
		model.CreateTrackInput{Name: "Not Really Official", Official: &official})

	require.NoError(t, err)
	assert.False(t, track.Official)
}

func TestCreateTrack_AdminMaySetOfficial(t *testing.T) {
	t.Parallel()
	repo := newFakeTrackRepo()
	svc := service.NewTrackService(repo, nil)
	official := true

	track, err := svc.CreateTrack(context.Background(), uuid.New(), true,
		model.CreateTrackInput{Name: "Admin-Made Circuit", Official: &official})

	require.NoError(t, err)
	assert.True(t, track.Official)
}

// ─── ListTracks / GetTrack ──────────────────────────────────────────────────

func TestListTracks_ExcludesOtherUsersTracksButIncludesOfficial(t *testing.T) {
	t.Parallel()
	repo := newFakeTrackRepo()
	svc := service.NewTrackService(repo, nil)
	owner := uuid.New()

	mine, err := svc.CreateTrack(context.Background(), owner, false, model.CreateTrackInput{Name: "Mine"})
	require.NoError(t, err)
	_, err = svc.CreateTrack(context.Background(), uuid.New(), false, model.CreateTrackInput{Name: "Someone Else's"})
	require.NoError(t, err)
	official := repo.addOfficialTrack("Real Circuit")

	results, err := svc.ListTracks(context.Background(), owner, model.TrackQueryParams{})
	require.NoError(t, err)

	ids := make(map[uuid.UUID]bool, len(results))
	for _, r := range results {
		ids[r.Track.ID] = true
	}
	assert.True(t, ids[mine.ID], "the caller's own track should be listed")
	assert.True(t, ids[official.ID], "an official track should be listed for everyone")
	assert.Len(t, results, 2, "another user's track must not be listed")
}

func TestGetTrack_OtherUsersTrack_NotFound(t *testing.T) {
	t.Parallel()
	repo := newFakeTrackRepo()
	svc := service.NewTrackService(repo, nil)
	owner := uuid.New()

	track, err := svc.CreateTrack(context.Background(), owner, false, model.CreateTrackInput{Name: "Private Circuit"})
	require.NoError(t, err)

	// Collapsed to 404, never 403 — a caller must not learn a track exists
	// by guessing its UUID.
	_, err = svc.GetTrack(context.Background(), uuid.New(), track.ID.String())
	assert.ErrorIs(t, err, model.ErrNotFound)
}

func TestGetTrack_OfficialTrack_VisibleToAnyCaller(t *testing.T) {
	t.Parallel()
	repo := newFakeTrackRepo()
	svc := service.NewTrackService(repo, nil)
	official := repo.addOfficialTrack("Real Circuit")

	result, err := svc.GetTrack(context.Background(), uuid.New(), official.ID.String())
	require.NoError(t, err)
	assert.Equal(t, official.ID, result.Track.ID)
}

// ─── UpdateTrack / DeleteTrack authorization ───────────────────────────────

func TestUpdateTrack_NonOwner_Forbidden(t *testing.T) {
	t.Parallel()
	repo := newFakeTrackRepo()
	svc := service.NewTrackService(repo, nil)
	owner := uuid.New()

	track, err := svc.CreateTrack(context.Background(), owner, false, model.CreateTrackInput{Name: "Owned Circuit"})
	require.NoError(t, err)

	newName := "Hijacked Name"
	_, err = svc.UpdateTrack(context.Background(), uuid.New(), false, track.ID.String(), model.UpdateTrackInput{Name: &newName})
	assert.ErrorIs(t, err, model.ErrForbidden)
}

func TestUpdateTrack_Owner_Succeeds(t *testing.T) {
	t.Parallel()
	repo := newFakeTrackRepo()
	svc := service.NewTrackService(repo, nil)
	owner := uuid.New()

	track, err := svc.CreateTrack(context.Background(), owner, false, model.CreateTrackInput{Name: "Owned Circuit"})
	require.NoError(t, err)

	newName := "Renamed By Owner"
	updated, err := svc.UpdateTrack(context.Background(), owner, false, track.ID.String(), model.UpdateTrackInput{Name: &newName})
	require.NoError(t, err)
	assert.Equal(t, newName, updated.Name)
}

func TestUpdateTrack_NonAdminCannotMakeItOfficial(t *testing.T) {
	t.Parallel()
	repo := newFakeTrackRepo()
	svc := service.NewTrackService(repo, nil)
	owner := uuid.New()

	track, err := svc.CreateTrack(context.Background(), owner, false, model.CreateTrackInput{Name: "Owned Circuit"})
	require.NoError(t, err)

	official := true
	updated, err := svc.UpdateTrack(context.Background(), owner, false, track.ID.String(), model.UpdateTrackInput{Official: &official})
	require.NoError(t, err)
	assert.False(t, updated.Official, "a non-admin owner must not be able to flip their own track to official")
}

func TestUpdateTrack_UnownedOfficialTrack_NonAdminForbidden(t *testing.T) {
	t.Parallel()
	repo := newFakeTrackRepo()
	svc := service.NewTrackService(repo, nil)
	official := repo.addOfficialTrack("Seeded Circuit")

	newName := "Renamed Seeded Circuit"
	_, err := svc.UpdateTrack(context.Background(), uuid.New(), false, official.ID.String(), model.UpdateTrackInput{Name: &newName})
	assert.ErrorIs(t, err, model.ErrForbidden)
}

func TestUpdateTrack_Admin_CanMutateOfficialTrack(t *testing.T) {
	t.Parallel()
	repo := newFakeTrackRepo()
	svc := service.NewTrackService(repo, nil)
	official := repo.addOfficialTrack("Seeded Circuit")

	newName := "Renamed By Admin"
	updated, err := svc.UpdateTrack(context.Background(), uuid.New(), true, official.ID.String(), model.UpdateTrackInput{Name: &newName})
	require.NoError(t, err)
	assert.Equal(t, newName, updated.Name)
}

func TestDeleteTrack_NonOwner_Forbidden(t *testing.T) {
	t.Parallel()
	repo := newFakeTrackRepo()
	svc := service.NewTrackService(repo, nil)
	owner := uuid.New()

	track, err := svc.CreateTrack(context.Background(), owner, false, model.CreateTrackInput{Name: "Owned Circuit"})
	require.NoError(t, err)

	err = svc.DeleteTrack(context.Background(), uuid.New(), false, track.ID.String())
	assert.ErrorIs(t, err, model.ErrForbidden)
	assert.Contains(t, repo.tracks, track.ID, "a rejected delete must not remove the track")
}

func TestDeleteTrack_Owner_Succeeds(t *testing.T) {
	t.Parallel()
	repo := newFakeTrackRepo()
	svc := service.NewTrackService(repo, nil)
	owner := uuid.New()

	track, err := svc.CreateTrack(context.Background(), owner, false, model.CreateTrackInput{Name: "Owned Circuit"})
	require.NoError(t, err)

	require.NoError(t, svc.DeleteTrack(context.Background(), owner, false, track.ID.String()))
	assert.NotContains(t, repo.tracks, track.ID)
}

func TestDeleteTrack_NotFound(t *testing.T) {
	t.Parallel()
	repo := newFakeTrackRepo()
	svc := service.NewTrackService(repo, nil)

	err := svc.DeleteTrack(context.Background(), uuid.New(), false, uuid.New().String())
	assert.ErrorIs(t, err, model.ErrNotFound)
}

// ─── Track configs ──────────────────────────────────────────────────────────

func TestCreateTrackConfig_SetsCreatedBy(t *testing.T) {
	t.Parallel()
	repo := newFakeTrackRepo()
	svc := service.NewTrackService(repo, nil)
	owner := uuid.New()

	track, err := svc.CreateTrack(context.Background(), owner, false, model.CreateTrackInput{Name: "Owned Circuit"})
	require.NoError(t, err)

	cfg, err := svc.CreateTrackConfig(context.Background(), owner, false, track.ID.String(), model.CreateTrackConfigInput{Name: "Layout A"})
	require.NoError(t, err)
	require.NotNil(t, cfg.CreatedBy)
	assert.Equal(t, owner, *cfg.CreatedBy)
}

func TestCreateTrackConfig_NonOwner_ForcesPrivateDefaults(t *testing.T) {
	t.Parallel()
	repo := newFakeTrackRepo()
	svc := service.NewTrackService(repo, nil)
	owner := uuid.New()
	stranger := uuid.New()

	track, err := svc.CreateTrack(context.Background(), owner, false, model.CreateTrackInput{Name: "Owned Circuit"})
	require.NoError(t, err)

	// A driver who doesn't own the track may still add their own layout to
	// it; the layout is scoped to created_by, so ownership isn't the gate.
	official := true
	isDefault := true
	cfg, err := svc.CreateTrackConfig(context.Background(), stranger, false, track.ID.String(),
		model.CreateTrackConfigInput{Name: "Layout A", Official: &official, IsDefault: &isDefault})

	require.NoError(t, err, "a signed-in driver may add their own layout to any track")
	require.NotNil(t, cfg.CreatedBy)
	assert.Equal(t, stranger, *cfg.CreatedBy)
	assert.False(t, cfg.Official, "only an admin may declare a layout official")
	assert.False(t, cfg.IsDefault, "a private layout must not reorder the circuit for everyone else")
}

func TestCreateTrackConfig_OnUnownedTrack_Allowed(t *testing.T) {
	t.Parallel()
	repo := newFakeTrackRepo()
	svc := service.NewTrackService(repo, nil)
	// A seeded circuit: official, and owned by nobody.
	official := repo.addOfficialTrack("Seeded Circuit")
	stranger := uuid.New()

	isOfficial := true
	isDefault := true
	cfg, err := svc.CreateTrackConfig(context.Background(), stranger, false, official.ID.String(),
		model.CreateTrackConfigInput{Name: "Club layout", Official: &isOfficial, IsDefault: &isDefault})

	require.NoError(t, err, "a signed-in driver may add their own layout to a seeded circuit")
	require.NotNil(t, cfg.CreatedBy)
	assert.Equal(t, stranger, *cfg.CreatedBy)
	// Listing sorts official first; a self-declared official layout would
	// outrank the real ones.
	assert.False(t, cfg.Official)
	// And it must not reorder the circuit for everyone else.
	assert.False(t, cfg.IsDefault)
}

func TestCreateTrackConfig_Owner_KeepsIsDefault(t *testing.T) {
	t.Parallel()
	repo := newFakeTrackRepo()
	svc := service.NewTrackService(repo, nil)
	owner := uuid.New()

	track, err := svc.CreateTrack(context.Background(), owner, false, model.CreateTrackInput{Name: "Owned Circuit"})
	require.NoError(t, err)

	isDefault := true
	cfg, err := svc.CreateTrackConfig(context.Background(), owner, false, track.ID.String(),
		model.CreateTrackConfigInput{Name: "Main", IsDefault: &isDefault})

	require.NoError(t, err)
	assert.True(t, cfg.IsDefault, "a track's owner still sets its default layout")
}

func TestCreateTrackConfig_MissingTrack(t *testing.T) {
	t.Parallel()
	repo := newFakeTrackRepo()
	svc := service.NewTrackService(repo, nil)

	_, err := svc.CreateTrackConfig(context.Background(), uuid.New(), false, uuid.New().String(),
		model.CreateTrackConfigInput{Name: "Main"})

	assert.ErrorIs(t, err, model.ErrNotFound)
}

func TestCreateTrackConfig_Admin_MaySetOfficial(t *testing.T) {
	t.Parallel()
	repo := newFakeTrackRepo()
	svc := service.NewTrackService(repo, nil)
	official := repo.addOfficialTrack("Seeded Circuit")

	isOfficial := true
	cfg, err := svc.CreateTrackConfig(context.Background(), uuid.New(), true, official.ID.String(),
		model.CreateTrackConfigInput{Name: "Layout A", Official: &isOfficial})
	require.NoError(t, err)
	assert.Equal(t, official.ID, cfg.TrackID)
	assert.True(t, cfg.Official, "an admin may declare a layout official")
}

func TestUpdateTrackConfig_NonOwner_Forbidden(t *testing.T) {
	t.Parallel()
	repo := newFakeTrackRepo()
	svc := service.NewTrackService(repo, nil)
	owner := uuid.New()

	track, err := svc.CreateTrack(context.Background(), owner, false, model.CreateTrackInput{Name: "Owned Circuit"})
	require.NoError(t, err)
	cfg, err := svc.CreateTrackConfig(context.Background(), owner, false, track.ID.String(), model.CreateTrackConfigInput{Name: "Layout A"})
	require.NoError(t, err)

	newName := "Hijacked Layout"
	_, err = svc.UpdateTrackConfig(context.Background(), uuid.New(), false, track.ID.String(), cfg.ID.String(), model.UpdateTrackConfigInput{Name: &newName})
	assert.ErrorIs(t, err, model.ErrForbidden)
}

func TestDeleteTrackConfig_NonOwner_Forbidden(t *testing.T) {
	t.Parallel()
	repo := newFakeTrackRepo()
	svc := service.NewTrackService(repo, nil)
	owner := uuid.New()

	track, err := svc.CreateTrack(context.Background(), owner, false, model.CreateTrackInput{Name: "Owned Circuit"})
	require.NoError(t, err)
	cfg, err := svc.CreateTrackConfig(context.Background(), owner, false, track.ID.String(), model.CreateTrackConfigInput{Name: "Layout A"})
	require.NoError(t, err)

	err = svc.DeleteTrackConfig(context.Background(), uuid.New(), false, track.ID.String(), cfg.ID.String())
	assert.ErrorIs(t, err, model.ErrForbidden)
	assert.Contains(t, repo.configs, cfg.ID, "a rejected delete must not remove the config")
}

func TestDeleteTrackConfig_Owner_Succeeds(t *testing.T) {
	t.Parallel()
	repo := newFakeTrackRepo()
	svc := service.NewTrackService(repo, nil)
	owner := uuid.New()

	track, err := svc.CreateTrack(context.Background(), owner, false, model.CreateTrackInput{Name: "Owned Circuit"})
	require.NoError(t, err)
	cfg, err := svc.CreateTrackConfig(context.Background(), owner, false, track.ID.String(), model.CreateTrackConfigInput{Name: "Layout A"})
	require.NoError(t, err)

	require.NoError(t, svc.DeleteTrackConfig(context.Background(), owner, false, track.ID.String(), cfg.ID.String()))
	assert.NotContains(t, repo.configs, cfg.ID)
}

// ─── Config mutation authorized on the config, not the track ──────────────────

func TestUpdateConfigAuthorizesOnCreator(t *testing.T) {
	t.Parallel()
	repo := newFakeTrackRepo()
	svc := service.NewTrackService(repo, nil)
	driver := uuid.New()

	// A seeded circuit, and a layout this driver made on it.
	seeded := repo.addOfficialTrack("Seeded Circuit")
	cfg, err := svc.CreateTrackConfig(context.Background(), driver, false, seeded.ID.String(),
		model.CreateTrackConfigInput{Name: "My layout"})
	require.NoError(t, err)

	newName := "Renamed"
	_, err = svc.UpdateTrackConfig(context.Background(), driver, false, seeded.ID.String(), cfg.ID.String(),
		model.UpdateTrackConfigInput{Name: &newName})
	require.NoError(t, err, "my own layout is mine to edit")
}

func TestUpdateSeededConfigIsForbidden(t *testing.T) {
	t.Parallel()
	repo := newFakeTrackRepo()
	svc := service.NewTrackService(repo, nil)

	seeded := repo.addOfficialTrack("Seeded Circuit")
	// The seeded layout itself: official, created by nobody.
	now := time.Now()
	official := true
	cfg := &model.TrackConfig{
		ID: uuid.New(), TrackID: seeded.ID, Name: "Seeded layout",
		Official: official, CreatedAt: now, UpdatedAt: now,
	}
	repo.configs[cfg.ID] = cfg

	newName := "Renamed"
	_, err := svc.UpdateTrackConfig(context.Background(), uuid.New(), false, seeded.ID.String(), cfg.ID.String(),
		model.UpdateTrackConfigInput{Name: &newName})
	require.ErrorIs(t, err, model.ErrForbidden)
}

func TestTrackOwnerMayEditConfigsOnTheirTrack(t *testing.T) {
	t.Parallel()
	repo := newFakeTrackRepo()
	svc := service.NewTrackService(repo, nil)
	owner := uuid.New()
	somebodyElse := uuid.New()

	track, err := svc.CreateTrack(context.Background(), owner, false, model.CreateTrackInput{Name: "Owned Circuit"})
	require.NoError(t, err)
	cfg, err := svc.CreateTrackConfig(context.Background(), somebodyElse, false, track.ID.String(),
		model.CreateTrackConfigInput{Name: "Someone else's layout"})
	require.NoError(t, err)

	newName := "Renamed"
	_, err = svc.UpdateTrackConfig(context.Background(), owner, false, track.ID.String(), cfg.ID.String(),
		model.UpdateTrackConfigInput{Name: &newName})
	require.NoError(t, err, "a track's owner administers layouts on it")
}

func TestUpdateTrackConfig_NonAdminForcesOfficialFalse(t *testing.T) {
	t.Parallel()
	repo := newFakeTrackRepo()
	svc := service.NewTrackService(repo, nil)
	owner := uuid.New()

	track, err := svc.CreateTrack(context.Background(), owner, false, model.CreateTrackInput{Name: "Owned Circuit"})
	require.NoError(t, err)
	cfg, err := svc.CreateTrackConfig(context.Background(), owner, false, track.ID.String(), model.CreateTrackConfigInput{Name: "Layout A"})
	require.NoError(t, err)

	official := true
	updated, err := svc.UpdateTrackConfig(context.Background(), owner, false, track.ID.String(), cfg.ID.String(),
		model.UpdateTrackConfigInput{Official: &official})
	require.NoError(t, err)
	assert.False(t, updated.Official, "a non-admin must not be able to promote a layout to official")
}

func TestUpdateTrackConfig_NonOwnerForcesIsDefaultFalse(t *testing.T) {
	t.Parallel()
	repo := newFakeTrackRepo()
	svc := service.NewTrackService(repo, nil)
	owner := uuid.New()

	track, err := svc.CreateTrack(context.Background(), owner, false, model.CreateTrackInput{Name: "Owned Circuit"})
	require.NoError(t, err)
	// A layout someone else made on the owner's track — the driver may edit
	// it (it's theirs), but must not be able to reorder the circuit's
	// default for everyone else since they don't own the track.
	driver := uuid.New()
	cfg, err := svc.CreateTrackConfig(context.Background(), driver, false, track.ID.String(), model.CreateTrackConfigInput{Name: "Layout A"})
	require.NoError(t, err)

	isDefault := true
	updated, err := svc.UpdateTrackConfig(context.Background(), driver, false, track.ID.String(), cfg.ID.String(),
		model.UpdateTrackConfigInput{IsDefault: &isDefault})
	require.NoError(t, err)
	assert.False(t, updated.IsDefault, "a non-owner must not be able to set a layout as default")
}

// ─── Edit lock: driver-created and no sessions ──────────────────────────────

// ownedLayout creates a track and a layout on it, both by owner.
func ownedLayout(t *testing.T, svc service.TrackService, owner uuid.UUID) (*model.Track, *model.TrackConfig) {
	t.Helper()
	track, err := svc.CreateTrack(context.Background(), owner, false, model.CreateTrackInput{Name: "Willow Lake Karting"})
	require.NoError(t, err)
	cfg, err := svc.CreateTrackConfig(context.Background(), owner, false, track.ID.String(),
		model.CreateTrackConfigInput{Name: "Full Course"})
	require.NoError(t, err)
	return track, cfg
}

func rawLine() *json.RawMessage {
	raw := json.RawMessage(`{"a":{"lat":1,"lng":2},"b":{"lat":1.001,"lng":2}}`)
	return &raw
}

func TestUpdateTrackConfig_NoSessions_Editable(t *testing.T) {
	t.Parallel()
	repo := newFakeTrackRepo()
	svc := service.NewTrackService(repo, nil)
	owner := uuid.New()
	track, cfg := ownedLayout(t, svc, owner)

	_, err := svc.UpdateTrackConfig(context.Background(), owner, false, track.ID.String(), cfg.ID.String(),
		model.UpdateTrackConfigInput{StartLine: rawLine()})
	require.NoError(t, err, "a layout nobody has driven is still being drawn")
}

func TestUpdateTrackConfig_WithSessions_Locked(t *testing.T) {
	t.Parallel()
	repo := newFakeTrackRepo()
	svc := service.NewTrackService(repo, nil)
	owner := uuid.New()
	track, cfg := ownedLayout(t, svc, owner)
	repo.timed[cfg.ID] = true

	newName := "Renamed"
	for name, input := range map[string]model.UpdateTrackConfigInput{
		"geometry": {StartLine: rawLine()},
		"name":     {Name: &newName},
		// A lock-exempt field riding along does not exempt the rest.
		"mixed": {Name: &newName, SampleDrivingLine: rawLine()},
	} {
		_, err := svc.UpdateTrackConfig(context.Background(), owner, false, track.ID.String(), cfg.ID.String(), input)
		assert.ErrorIs(t, err, model.ErrLocked, name)
	}
}

func TestUpdateTrackConfig_WithSessions_LockedForAdminToo(t *testing.T) {
	t.Parallel()
	repo := newFakeTrackRepo()
	svc := service.NewTrackService(repo, nil)
	track, cfg := ownedLayout(t, svc, uuid.New())
	repo.timed[cfg.ID] = true

	_, err := svc.UpdateTrackConfig(context.Background(), uuid.New(), true, track.ID.String(), cfg.ID.String(),
		model.UpdateTrackConfigInput{StartLine: rawLine()})
	assert.ErrorIs(t, err, model.ErrLocked, "the lock protects lap times, not ownership")
}

func TestUpdateTrackConfig_DrivingLineBackfill_ExemptFromLock(t *testing.T) {
	t.Parallel()
	repo := newFakeTrackRepo()
	svc := service.NewTrackService(repo, nil)
	owner := uuid.New()
	track, cfg := ownedLayout(t, svc, owner)
	repo.timed[cfg.ID] = true

	// The app PATCHes the outline from the first lap after the session that
	// locked the layout has uploaded — refusing it would mean no layout ever
	// gets a real outline.
	_, err := svc.UpdateTrackConfig(context.Background(), owner, false, track.ID.String(), cfg.ID.String(),
		model.UpdateTrackConfigInput{SampleDrivingLine: rawLine()})
	require.NoError(t, err)
}

func TestUpdateTrackConfig_SessionsOnAnotherLayout_DoNotLockThisOne(t *testing.T) {
	t.Parallel()
	repo := newFakeTrackRepo()
	svc := service.NewTrackService(repo, nil)
	owner := uuid.New()
	track, driven := ownedLayout(t, svc, owner)
	repo.timed[driven.ID] = true
	copied, err := svc.CreateTrackConfig(context.Background(), owner, false, track.ID.String(),
		model.CreateTrackConfigInput{Name: "Full Course (copy)"})
	require.NoError(t, err, "a locked layout is changed by copying it")

	_, err = svc.UpdateTrackConfig(context.Background(), owner, false, track.ID.String(), copied.ID.String(),
		model.UpdateTrackConfigInput{StartLine: rawLine()})
	require.NoError(t, err)
}

func TestUpdateTrackConfig_SeededLayout_ForbiddenEvenWithoutSessions(t *testing.T) {
	t.Parallel()
	repo := newFakeTrackRepo()
	svc := service.NewTrackService(repo, nil)
	owner := uuid.New()
	track, err := svc.CreateTrack(context.Background(), owner, false, model.CreateTrackInput{Name: "Owned Circuit"})
	require.NoError(t, err)
	// Created by nobody — the shape a seeded layout takes — even though the
	// caller owns the track it sits on.
	now := time.Now()
	cfg := &model.TrackConfig{ID: uuid.New(), TrackID: track.ID, Name: "Seeded", CreatedAt: now, UpdatedAt: now}
	repo.configs[cfg.ID] = cfg

	_, err = svc.UpdateTrackConfig(context.Background(), owner, false, track.ID.String(), cfg.ID.String(),
		model.UpdateTrackConfigInput{StartLine: rawLine()})
	assert.ErrorIs(t, err, model.ErrForbidden)
}

func TestDeleteTrackConfig_WithSessions_StillAllowed(t *testing.T) {
	t.Parallel()
	repo := newFakeTrackRepo()
	svc := service.NewTrackService(repo, nil)
	owner := uuid.New()
	track, cfg := ownedLayout(t, svc, owner)
	repo.timed[cfg.ID] = true

	require.NoError(t, svc.DeleteTrackConfig(context.Background(), owner, false, track.ID.String(), cfg.ID.String()),
		"deleting is not editing; the lock is on changing what a lap time means")
}

func TestUpdateTrack_WithSessions_Locked(t *testing.T) {
	t.Parallel()
	repo := newFakeTrackRepo()
	svc := service.NewTrackService(repo, nil)
	owner := uuid.New()
	track, cfg := ownedLayout(t, svc, owner)
	repo.timed[cfg.ID] = true

	newName := "Renamed"
	_, err := svc.UpdateTrack(context.Background(), owner, false, track.ID.String(), model.UpdateTrackInput{Name: &newName})
	assert.ErrorIs(t, err, model.ErrLocked)
}

func TestUpdateTrack_SessionsOnDeletedLayout_StillLock(t *testing.T) {
	t.Parallel()
	repo := newFakeTrackRepo()
	svc := service.NewTrackService(repo, nil)
	owner := uuid.New()
	track, cfg := ownedLayout(t, svc, owner)
	repo.timed[cfg.ID] = true
	cfg.Deleted = true

	newName := "Renamed"
	_, err := svc.UpdateTrack(context.Background(), owner, false, track.ID.String(), model.UpdateTrackInput{Name: &newName})
	assert.ErrorIs(t, err, model.ErrLocked)
}

func TestUpdateTrack_Admin_OfficialTrackWithSessions_Locked(t *testing.T) {
	t.Parallel()
	repo := newFakeTrackRepo()
	svc := service.NewTrackService(repo, nil)
	official := repo.addOfficialTrack("Seeded Circuit")
	now := time.Now()
	cfg := &model.TrackConfig{ID: uuid.New(), TrackID: official.ID, Name: "Seeded", Official: true, CreatedAt: now, UpdatedAt: now}
	repo.configs[cfg.ID] = cfg
	repo.timed[cfg.ID] = true

	newName := "Renamed By Admin"
	_, err := svc.UpdateTrack(context.Background(), uuid.New(), true, official.ID.String(), model.UpdateTrackInput{Name: &newName})
	assert.ErrorIs(t, err, model.ErrLocked)
}
