package repository_test

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"perseus/internal/model"
	"perseus/internal/repository"
)

// These exercise the real SQL behind the garage: the two partial unique
// indexes (one name per driver, one default per driver), the transactional
// promotion that keeps the second true across a two-row write, and the soft
// delete that frees a name while leaving recorded sessions attached. A fake
// repository cannot catch a predicate that does not fire the way the
// migration intends.
//
// Skipped unless TEST_DATABASE_URL is set — see testDB in
// telemetry_repository_test.go, shared across this package's tests.

func newVehicleRepo(t *testing.T) (repository.VehicleRepository, context.Context, uuid.UUID) {
	t.Helper()
	db := testDB(t)
	return repository.NewVehicleRepository(db, zap.NewNop()), context.Background(), newUser(t, db)
}

// The first car in an empty garage takes the default without being asked;
// the next one does not, because the driver already has an answer to "which
// car" and a silent change would be worse than none.
func TestVehicleRepository_FirstVehicleBecomesDefault(t *testing.T) {
	repo, ctx, userID := newVehicleRepo(t)

	first, err := repo.Create(ctx, repository.CreateVehicleParams{UserID: userID, Name: "Miata"})
	require.NoError(t, err)
	assert.True(t, first.IsDefault, "the first vehicle must become the default")

	second, err := repo.Create(ctx, repository.CreateVehicleParams{UserID: userID, Name: "M3"})
	require.NoError(t, err)
	assert.False(t, second.IsDefault, "a later vehicle must not steal the default")

	def, err := repo.GetDefault(ctx, userID)
	require.NoError(t, err)
	assert.Equal(t, first.ID, def.ID)
}

// Asking for the default explicitly moves it, and the partial unique index
// means "moves" has to mean the old holder was demoted in the same breath.
func TestVehicleRepository_ExplicitDefaultDemotesIncumbent(t *testing.T) {
	repo, ctx, userID := newVehicleRepo(t)

	first, err := repo.Create(ctx, repository.CreateVehicleParams{UserID: userID, Name: "Miata"})
	require.NoError(t, err)
	require.True(t, first.IsDefault)

	wantDefault := true
	second, err := repo.Create(ctx, repository.CreateVehicleParams{
		UserID: userID, Name: "M3", IsDefault: &wantDefault,
	})
	require.NoError(t, err)
	assert.True(t, second.IsDefault)

	demoted, err := repo.GetByID(ctx, first.ID, userID)
	require.NoError(t, err)
	assert.False(t, demoted.IsDefault, "the previous default must have been demoted")
}

func TestVehicleRepository_UpdatePromotesToDefault(t *testing.T) {
	repo, ctx, userID := newVehicleRepo(t)

	first, err := repo.Create(ctx, repository.CreateVehicleParams{UserID: userID, Name: "Miata"})
	require.NoError(t, err)
	second, err := repo.Create(ctx, repository.CreateVehicleParams{UserID: userID, Name: "M3"})
	require.NoError(t, err)
	require.False(t, second.IsDefault)

	promoted, err := repo.Update(ctx, second.ID, userID, repository.UpdateVehicleParams{Promote: true})
	require.NoError(t, err)
	assert.True(t, promoted.IsDefault)

	demoted, err := repo.GetByID(ctx, first.ID, userID)
	require.NoError(t, err)
	assert.False(t, demoted.IsDefault)
}

// Promoting the car that already holds the default must not demote it on the
// way to promoting it — the demote step skips this row for exactly this case.
func TestVehicleRepository_PromotingCurrentDefaultIsIdempotent(t *testing.T) {
	repo, ctx, userID := newVehicleRepo(t)

	only, err := repo.Create(ctx, repository.CreateVehicleParams{UserID: userID, Name: "Miata"})
	require.NoError(t, err)
	require.True(t, only.IsDefault)

	promoted, err := repo.Update(ctx, only.ID, userID, repository.UpdateVehicleParams{Promote: true})
	require.NoError(t, err)
	assert.True(t, promoted.IsDefault, "re-promoting the default must leave it the default")
}

// The name is unique within one garage and meaningless across them: two
// drivers both calling a car "Miata" is the expected case, not a collision.
func TestVehicleRepository_NameUniquePerDriverNotGlobally(t *testing.T) {
	db := testDB(t)
	repo := repository.NewVehicleRepository(db, zap.NewNop())
	ctx := context.Background()
	driverA := newUser(t, db)
	driverB := newUser(t, db)

	_, err := repo.Create(ctx, repository.CreateVehicleParams{UserID: driverA, Name: "Miata"})
	require.NoError(t, err)

	_, err = repo.Create(ctx, repository.CreateVehicleParams{UserID: driverA, Name: "Miata"})
	assert.ErrorIs(t, err, model.ErrConflict, "one driver must not hold two cars of the same name")

	_, err = repo.Create(ctx, repository.CreateVehicleParams{UserID: driverB, Name: "Miata"})
	assert.NoError(t, err, "a different driver's Miata is not a conflict")
}

// Deleting frees the name because the unique index is partial on deleted =
// false. The recreated car is a new row: sessions recorded in the old one
// stay with it, which is the honest outcome when the name may have been
// reused for a different car entirely.
func TestVehicleRepository_DeleteFreesNameAndRecreateIsANewRow(t *testing.T) {
	repo, ctx, userID := newVehicleRepo(t)

	original, err := repo.Create(ctx, repository.CreateVehicleParams{UserID: userID, Name: "Miata"})
	require.NoError(t, err)

	require.NoError(t, repo.Delete(ctx, original.ID, userID))

	_, err = repo.GetByID(ctx, original.ID, userID)
	assert.ErrorIs(t, err, model.ErrNotFound, "a deleted vehicle must read as missing")

	recreated, err := repo.Create(ctx, repository.CreateVehicleParams{UserID: userID, Name: "Miata"})
	require.NoError(t, err, "the name must be free again after deletion")
	assert.NotEqual(t, original.ID, recreated.ID, "recreating must not revive the old row")

	// The soft-deleted row survives so sessions keep pointing at it.
	var deleted bool
	require.NoError(t, testDB(t).GetContext(ctx, &deleted,
		"SELECT deleted FROM vehicles WHERE id = $1", original.ID))
	assert.True(t, deleted)
}

// A garage that still has cars must still have a default, or the app has
// nothing to pre-select and a session has nothing to fall back to.
func TestVehicleRepository_DeletingDefaultPromotesOldestRemaining(t *testing.T) {
	repo, ctx, userID := newVehicleRepo(t)

	oldest, err := repo.Create(ctx, repository.CreateVehicleParams{UserID: userID, Name: "Miata"})
	require.NoError(t, err)
	newer, err := repo.Create(ctx, repository.CreateVehicleParams{UserID: userID, Name: "M3"})
	require.NoError(t, err)

	// Promote the newer one so deleting it is deleting the default.
	_, err = repo.Update(ctx, newer.ID, userID, repository.UpdateVehicleParams{Promote: true})
	require.NoError(t, err)

	require.NoError(t, repo.Delete(ctx, newer.ID, userID))

	def, err := repo.GetDefault(ctx, userID)
	require.NoError(t, err, "a non-empty garage must still have a default")
	assert.Equal(t, oldest.ID, def.ID)
}

// Deleting the last car leaves no default and no error: an empty garage is a
// legitimate state, and GetDefault says so with ErrNotFound.
func TestVehicleRepository_DeletingLastVehicleLeavesNoDefault(t *testing.T) {
	repo, ctx, userID := newVehicleRepo(t)

	only, err := repo.Create(ctx, repository.CreateVehicleParams{UserID: userID, Name: "Miata"})
	require.NoError(t, err)
	require.NoError(t, repo.Delete(ctx, only.ID, userID))

	_, err = repo.GetDefault(ctx, userID)
	assert.ErrorIs(t, err, model.ErrNotFound)
}

// Scoped to the owner, and collapsed to 404 rather than 403 — a driver must
// not learn another's vehicle exists by guessing its UUID.
func TestVehicleRepository_ScopedToOwner(t *testing.T) {
	db := testDB(t)
	repo := repository.NewVehicleRepository(db, zap.NewNop())
	ctx := context.Background()
	owner := newUser(t, db)
	stranger := newUser(t, db)

	v, err := repo.Create(ctx, repository.CreateVehicleParams{UserID: owner, Name: "Miata"})
	require.NoError(t, err)

	_, err = repo.GetByID(ctx, v.ID, stranger)
	assert.ErrorIs(t, err, model.ErrNotFound)

	_, err = repo.Update(ctx, v.ID, stranger, repository.UpdateVehicleParams{Promote: true})
	assert.ErrorIs(t, err, model.ErrNotFound)

	assert.ErrorIs(t, repo.Delete(ctx, v.ID, stranger), model.ErrNotFound)

	list, err := repo.ListByUserID(ctx, stranger)
	require.NoError(t, err)
	assert.Empty(t, list, "a stranger's garage must not contain someone else's car")
}

func TestVehicleRepository_UpdatePersistsSpecs(t *testing.T) {
	repo, ctx, userID := newVehicleRepo(t)

	v, err := repo.Create(ctx, repository.CreateVehicleParams{UserID: userID, Name: "Miata"})
	require.NoError(t, err)

	makeName, modelName, mods := "Mazda", "MX-5", "Coilovers, RB exhaust"
	year, hp, weight := 1999, 140, 2300
	updated, err := repo.Update(ctx, v.ID, userID, repository.UpdateVehicleParams{
		Make: &makeName, Model: &modelName, Year: &year,
		Horsepower: &hp, WeightLbs: &weight, OtherModifications: &mods,
	})
	require.NoError(t, err)

	require.NotNil(t, updated.Make)
	assert.Equal(t, "Mazda", *updated.Make)
	require.NotNil(t, updated.Year)
	assert.Equal(t, 1999, *updated.Year)
	require.NotNil(t, updated.Horsepower)
	assert.Equal(t, 140, *updated.Horsepower)
	require.NotNil(t, updated.WeightLbs)
	assert.Equal(t, 2300, *updated.WeightLbs)
	require.NotNil(t, updated.OtherModifications)
	assert.Equal(t, mods, *updated.OtherModifications)
}

// Renaming onto a name the driver already uses is the same collision as
// creating one, and must surface as a conflict rather than a 500.
func TestVehicleRepository_RenameOntoExistingNameConflicts(t *testing.T) {
	repo, ctx, userID := newVehicleRepo(t)

	_, err := repo.Create(ctx, repository.CreateVehicleParams{UserID: userID, Name: "Miata"})
	require.NoError(t, err)
	second, err := repo.Create(ctx, repository.CreateVehicleParams{UserID: userID, Name: "M3"})
	require.NoError(t, err)

	taken := "Miata"
	_, err = repo.Update(ctx, second.ID, userID, repository.UpdateVehicleParams{Name: &taken})
	assert.ErrorIs(t, err, model.ErrConflict)
}
