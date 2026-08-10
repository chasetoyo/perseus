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

// fakeVehicleRepo is an in-memory VehicleRepository holding the same
// invariants the real one enforces in SQL — one name and one default per
// driver — so the service's own rules can be tested without a database.
type fakeVehicleRepo struct {
	vehicles map[uuid.UUID]*model.Vehicle
}

func newFakeVehicleRepo() *fakeVehicleRepo {
	return &fakeVehicleRepo{vehicles: map[uuid.UUID]*model.Vehicle{}}
}

func (f *fakeVehicleRepo) Create(_ context.Context, params repository.CreateVehicleParams) (*model.Vehicle, error) {
	count := 0
	for _, v := range f.vehicles {
		if v.UserID == params.UserID && !v.Deleted {
			if v.Name == params.Name {
				return nil, model.ErrConflict
			}
			count++
		}
	}

	makeDefault := count == 0
	if params.IsDefault != nil {
		makeDefault = *params.IsDefault
	}
	if makeDefault {
		f.demote(params.UserID)
	}

	v := &model.Vehicle{
		ID: uuid.New(), UserID: params.UserID, Name: params.Name,
		Make: params.Make, Model: params.Model, Year: params.Year,
		Horsepower: params.Horsepower, WeightLbs: params.WeightLbs,
		OtherModifications: params.OtherModifications,
		IsDefault:          makeDefault,
		CreatedAt:          time.Now(), UpdatedAt: time.Now(),
	}
	f.vehicles[v.ID] = v
	return v, nil
}

func (f *fakeVehicleRepo) demote(userID uuid.UUID) {
	for _, v := range f.vehicles {
		if v.UserID == userID && !v.Deleted {
			v.IsDefault = false
		}
	}
}

func (f *fakeVehicleRepo) GetByID(_ context.Context, id, userID uuid.UUID) (*model.Vehicle, error) {
	v, ok := f.vehicles[id]
	if !ok || v.UserID != userID || v.Deleted {
		return nil, model.ErrNotFound
	}
	return v, nil
}

func (f *fakeVehicleRepo) GetDefault(_ context.Context, userID uuid.UUID) (*model.Vehicle, error) {
	for _, v := range f.vehicles {
		if v.UserID == userID && v.IsDefault && !v.Deleted {
			return v, nil
		}
	}
	return nil, model.ErrNotFound
}

func (f *fakeVehicleRepo) ListByUserID(_ context.Context, userID uuid.UUID) ([]model.Vehicle, error) {
	out := make([]model.Vehicle, 0)
	for _, v := range f.vehicles {
		if v.UserID == userID && !v.Deleted {
			out = append(out, *v)
		}
	}
	return out, nil
}

func (f *fakeVehicleRepo) Update(_ context.Context, id, userID uuid.UUID, params repository.UpdateVehicleParams) (*model.Vehicle, error) {
	v, ok := f.vehicles[id]
	if !ok || v.UserID != userID || v.Deleted {
		return nil, model.ErrNotFound
	}
	if params.Name != nil {
		for _, other := range f.vehicles {
			if other.ID != id && other.UserID == userID && !other.Deleted && other.Name == *params.Name {
				return nil, model.ErrConflict
			}
		}
		v.Name = *params.Name
	}
	if params.Make != nil {
		v.Make = params.Make
	}
	if params.Year != nil {
		v.Year = params.Year
	}
	if params.Horsepower != nil {
		v.Horsepower = params.Horsepower
	}
	if params.WeightLbs != nil {
		v.WeightLbs = params.WeightLbs
	}
	if params.Promote {
		f.demote(userID)
		v.IsDefault = true
	}
	return v, nil
}

func (f *fakeVehicleRepo) Delete(_ context.Context, id, userID uuid.UUID) error {
	v, ok := f.vehicles[id]
	if !ok || v.UserID != userID || v.Deleted {
		return model.ErrNotFound
	}
	v.Deleted = true
	v.IsDefault = false
	return nil
}

// decodeJSON unmarshals a literal payload, so the tri-state tests exercise
// the same decoding path a request body takes.
func decodeJSON(payload string, out interface{}) error {
	return json.Unmarshal([]byte(payload), out)
}

// ── Tests ─────────────────────────────────────────────────────────────────────

func newVehicleService(t *testing.T) (service.VehicleService, *fakeVehicleRepo, uuid.UUID) {
	t.Helper()
	repo := newFakeVehicleRepo()
	return service.NewVehicleService(repo, nil), repo, uuid.New()
}

func TestCreateVehicle_TrimsNameAndDefaultsFirst(t *testing.T) {
	t.Parallel()
	svc, _, userID := newVehicleService(t)

	v, err := svc.CreateVehicle(context.Background(), userID, model.CreateVehicleInput{Name: "  Miata  "})
	require.NoError(t, err)
	assert.Equal(t, "Miata", v.Name, "surrounding whitespace must not become part of the name")
	assert.True(t, v.IsDefault)
}

func TestCreateVehicle_RejectsEmptyName(t *testing.T) {
	t.Parallel()
	svc, _, userID := newVehicleService(t)

	_, err := svc.CreateVehicle(context.Background(), userID, model.CreateVehicleInput{Name: "   "})
	assert.ErrorIs(t, err, model.ErrBadRequest, "a name of only whitespace is not a name")
}

func TestCreateVehicle_RejectsOutOfRangeSpecs(t *testing.T) {
	t.Parallel()
	svc, _, userID := newVehicleService(t)
	ctx := context.Background()

	badYear := 1200
	_, err := svc.CreateVehicle(ctx, userID, model.CreateVehicleInput{Name: "Ox Cart", Year: &badYear})
	assert.ErrorIs(t, err, model.ErrBadRequest)

	badHP := 99_999
	_, err = svc.CreateVehicle(ctx, userID, model.CreateVehicleInput{Name: "Rocket", Horsepower: &badHP})
	assert.ErrorIs(t, err, model.ErrBadRequest)

	negWeight := -1
	_, err = svc.CreateVehicle(ctx, userID, model.CreateVehicleInput{Name: "Feather", WeightLbs: &negWeight})
	assert.ErrorIs(t, err, model.ErrBadRequest)
}

// Next year's model year is a real car a driver may already own, so the
// upper bound sits ahead of the calendar rather than on it.
func TestCreateVehicle_AcceptsNextYearsModel(t *testing.T) {
	t.Parallel()
	svc, _, userID := newVehicleService(t)

	nextYear := time.Now().Year() + 1
	_, err := svc.CreateVehicle(context.Background(), userID,
		model.CreateVehicleInput{Name: "New Car", Year: &nextYear})
	assert.NoError(t, err)
}

func TestCreateVehicle_DuplicateNameConflicts(t *testing.T) {
	t.Parallel()
	svc, _, userID := newVehicleService(t)
	ctx := context.Background()

	_, err := svc.CreateVehicle(ctx, userID, model.CreateVehicleInput{Name: "Miata"})
	require.NoError(t, err)

	_, err = svc.CreateVehicle(ctx, userID, model.CreateVehicleInput{Name: "Miata"})
	assert.ErrorIs(t, err, model.ErrConflict)
}

func TestUpdateVehicle_EmptyPayloadRejected(t *testing.T) {
	t.Parallel()
	svc, _, userID := newVehicleService(t)
	ctx := context.Background()

	v, err := svc.CreateVehicle(ctx, userID, model.CreateVehicleInput{Name: "Miata"})
	require.NoError(t, err)

	_, err = svc.UpdateVehicle(ctx, userID, v.ID, model.UpdateVehicleInput{})
	assert.ErrorIs(t, err, model.ErrBadRequest)
}

// is_default: false is rejected rather than ignored. A garage with cars has
// exactly one default, and "stop being the default" does not say which car
// should take over — demotion happens by promoting another.
func TestUpdateVehicle_IsDefaultFalseRejected(t *testing.T) {
	t.Parallel()
	svc, _, userID := newVehicleService(t)
	ctx := context.Background()

	v, err := svc.CreateVehicle(ctx, userID, model.CreateVehicleInput{Name: "Miata"})
	require.NoError(t, err)

	no := false
	_, err = svc.UpdateVehicle(ctx, userID, v.ID, model.UpdateVehicleInput{IsDefault: &no})
	assert.ErrorIs(t, err, model.ErrBadRequest)

	still, err := svc.GetVehicle(ctx, userID, v.ID)
	require.NoError(t, err)
	assert.True(t, still.IsDefault, "the rejected request must not have demoted it anyway")
}

func TestUpdateVehicle_PromotesAndDemotes(t *testing.T) {
	t.Parallel()
	svc, _, userID := newVehicleService(t)
	ctx := context.Background()

	first, err := svc.CreateVehicle(ctx, userID, model.CreateVehicleInput{Name: "Miata"})
	require.NoError(t, err)
	second, err := svc.CreateVehicle(ctx, userID, model.CreateVehicleInput{Name: "M3"})
	require.NoError(t, err)

	yes := true
	promoted, err := svc.UpdateVehicle(ctx, userID, second.ID, model.UpdateVehicleInput{IsDefault: &yes})
	require.NoError(t, err)
	assert.True(t, promoted.IsDefault)

	demoted, err := svc.GetVehicle(ctx, userID, first.ID)
	require.NoError(t, err)
	assert.False(t, demoted.IsDefault)
}

// ── ResolveSessionVehicle ─────────────────────────────────────────────────────

// Absent means "the car I always drive" — the whole reason is_default exists.
func TestResolveSessionVehicle_AbsentUsesDefault(t *testing.T) {
	t.Parallel()
	svc, _, userID := newVehicleService(t)
	ctx := context.Background()

	def, err := svc.CreateVehicle(ctx, userID, model.CreateVehicleInput{Name: "Miata"})
	require.NoError(t, err)

	got, err := svc.ResolveSessionVehicle(ctx, userID, model.OptionalUUID{})
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, def.ID, *got)
}

// An empty garage is not an error: a driver can record before adding a car.
func TestResolveSessionVehicle_AbsentWithEmptyGarageIsNoVehicle(t *testing.T) {
	t.Parallel()
	svc, _, userID := newVehicleService(t)

	got, err := svc.ResolveSessionVehicle(context.Background(), userID, model.OptionalUUID{})
	require.NoError(t, err)
	assert.Nil(t, got)
}

// Explicit null is how a driver runs a session in a car that is not theirs,
// or not in their garage, without disturbing their default.
func TestResolveSessionVehicle_ExplicitNullOverridesDefault(t *testing.T) {
	t.Parallel()
	svc, _, userID := newVehicleService(t)
	ctx := context.Background()

	_, err := svc.CreateVehicle(ctx, userID, model.CreateVehicleInput{Name: "Miata"})
	require.NoError(t, err)

	got, err := svc.ResolveSessionVehicle(ctx, userID, model.OptionalUUID{Present: true, Value: nil})
	require.NoError(t, err)
	assert.Nil(t, got, "an explicit null must beat the default, or opting out is impossible")
}

func TestResolveSessionVehicle_NamedVehicleIsUsed(t *testing.T) {
	t.Parallel()
	svc, _, userID := newVehicleService(t)
	ctx := context.Background()

	_, err := svc.CreateVehicle(ctx, userID, model.CreateVehicleInput{Name: "Miata"})
	require.NoError(t, err)
	other, err := svc.CreateVehicle(ctx, userID, model.CreateVehicleInput{Name: "M3"})
	require.NoError(t, err)

	got, err := svc.ResolveSessionVehicle(ctx, userID, model.OptionalUUID{Present: true, Value: &other.ID})
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, other.ID, *got, "a named vehicle must win over the default")
}

// A session must never be attributed to another driver's car, and naming one
// reads as missing rather than forbidden.
func TestResolveSessionVehicle_ForeignVehicleNotFound(t *testing.T) {
	t.Parallel()
	repo := newFakeVehicleRepo()
	svc := service.NewVehicleService(repo, nil)
	ctx := context.Background()
	driver := uuid.New()
	stranger := uuid.New()

	theirs, err := svc.CreateVehicle(ctx, stranger, model.CreateVehicleInput{Name: "Miata"})
	require.NoError(t, err)

	_, err = svc.ResolveSessionVehicle(ctx, driver, model.OptionalUUID{Present: true, Value: &theirs.ID})
	assert.ErrorIs(t, err, model.ErrNotFound)
}

// The tri-state has to survive JSON decoding or none of the above holds:
// absent and null both land as a nil pointer in a plain *uuid.UUID.
func TestOptionalUUID_DistinguishesAbsentFromNull(t *testing.T) {
	t.Parallel()

	var absent model.BackfillSessionInput
	require.NoError(t, decodeJSON(`{"started_at":"2026-01-01T00:00:00Z","ended_at":"2026-01-01T01:00:00Z"}`, &absent))
	assert.False(t, absent.VehicleID.Present, "an omitted key must not read as present")
	assert.Nil(t, absent.VehicleID.Value)

	var null model.BackfillSessionInput
	require.NoError(t, decodeJSON(`{"vehicle_id":null,"started_at":"2026-01-01T00:00:00Z","ended_at":"2026-01-01T01:00:00Z"}`, &null))
	assert.True(t, null.VehicleID.Present, "an explicit null must read as present")
	assert.Nil(t, null.VehicleID.Value)

	id := uuid.New()
	var named model.BackfillSessionInput
	require.NoError(t, decodeJSON(`{"vehicle_id":"`+id.String()+`","started_at":"2026-01-01T00:00:00Z","ended_at":"2026-01-01T01:00:00Z"}`, &named))
	assert.True(t, named.VehicleID.Present)
	require.NotNil(t, named.VehicleID.Value)
	assert.Equal(t, id, *named.VehicleID.Value)

	// A client binding an unset picker to "" means "no vehicle", not a parse error.
	var empty model.BackfillSessionInput
	require.NoError(t, decodeJSON(`{"vehicle_id":"","started_at":"2026-01-01T00:00:00Z","ended_at":"2026-01-01T01:00:00Z"}`, &empty))
	assert.True(t, empty.VehicleID.Present)
	assert.Nil(t, empty.VehicleID.Value)
}
