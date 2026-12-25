package repository_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"perseus/internal/model"
	"perseus/internal/repository"
)

// These exercise the real SQL: the CHECK constraint on device_type, the
// unique indexes, and ownership scoping via WHERE id AND
// user_id. A fake repository (see internal/service/device_service_test.go)
// cannot catch a typo in a column name or a constraint that doesn't fire the
// way the migration intends.
//
// Skipped unless TEST_DATABASE_URL is set — see testDB in
// telemetry_repository_test.go, shared across this package's tests.

func TestDeviceRepository_CreateGetListDelete(t *testing.T) {
	db := testDB(t)
	repo := repository.NewDeviceRepository(db, zap.NewNop())
	ctx := context.Background()
	userID := newUser(t, db)

	created, err := repo.Create(ctx, repository.CreateDeviceParams{
		UserID:     userID,
		DeviceType: model.DeviceTypeRaceBoxMini,
		DeviceName: "My RaceBox",
		MacAddress: "AA:BB:CC:DD:EE:01",
	})
	require.NoError(t, err)
	assert.Equal(t, model.DeviceTypeRaceBoxMini, created.DeviceType)

	got, err := repo.GetByID(ctx, created.ID, userID)
	require.NoError(t, err)
	assert.Equal(t, created.ID, got.ID)
	assert.Equal(t, "AA:BB:CC:DD:EE:01", got.MacAddress)

	devices, err := repo.ListByUserID(ctx, userID)
	require.NoError(t, err)
	require.Len(t, devices, 1)
	assert.Equal(t, created.ID, devices[0].ID)

	require.NoError(t, repo.Delete(ctx, created.ID, userID))
	_, err = repo.GetByID(ctx, created.ID, userID)
	assert.ErrorIs(t, err, model.ErrNotFound)
}

// The whole reason device_type is int-coded and CHECK-constrained rather than
// left as an unconstrained smallint: a value outside {1, 2, 3} must never reach
// the table, regardless of what validation the service layer does or doesn't
// do above it.
func TestDeviceRepository_RejectsUnsupportedDeviceType(t *testing.T) {
	db := testDB(t)
	repo := repository.NewDeviceRepository(db, zap.NewNop())
	ctx := context.Background()
	userID := newUser(t, db)

	_, err := repo.Create(ctx, repository.CreateDeviceParams{
		UserID:     userID,
		DeviceType: model.DeviceType(99),
		DeviceName: "Unsupported",
		MacAddress: "AA:BB:CC:DD:EE:02",
	})

	assert.ErrorIs(t, err, model.ErrBadRequest)
}

func TestDeviceRepository_MacAddressUniqueAcrossUsers(t *testing.T) {
	db := testDB(t)
	repo := repository.NewDeviceRepository(db, zap.NewNop())
	ctx := context.Background()
	owner := newUser(t, db)
	other := newUser(t, db)

	_, err := repo.Create(ctx, repository.CreateDeviceParams{
		UserID:     owner,
		DeviceType: model.DeviceTypeRaceBoxMini,
		DeviceName: "First",
		MacAddress: "AA:BB:CC:DD:EE:03",
	})
	require.NoError(t, err)

	// Same MAC, different account — rejected. This is what makes the index a
	// bare unique index rather than one scoped by user_id.
	_, err = repo.Create(ctx, repository.CreateDeviceParams{
		UserID:     other,
		DeviceType: model.DeviceTypeVeepeak,
		DeviceName: "Claiming the same hardware",
		MacAddress: "AA:BB:CC:DD:EE:03",
	})
	assert.ErrorIs(t, err, model.ErrConflict)
	// And specifically *not* the type conflict: the two are different problems
	// with different fixes, and the app shows different copy for each.
	assert.NotErrorIs(t, err, model.ErrDeviceTypeConflict)
}

func TestDeviceRepository_OneDevicePerTypePerUser(t *testing.T) {
	db := testDB(t)
	repo := repository.NewDeviceRepository(db, zap.NewNop())
	ctx := context.Background()
	owner := newUser(t, db)

	_, err := repo.Create(ctx, repository.CreateDeviceParams{
		UserID:     owner,
		DeviceType: model.DeviceTypeVeepeak,
		DeviceName: "My adapter",
		MacAddress: "AA:BB:CC:DD:EE:10",
	})
	require.NoError(t, err)

	// Different hardware, same type, same account. Refused, because there is
	// no honest way for a session to pick between two adapters — and the app
	// used to pick silently.
	_, err = repo.Create(ctx, repository.CreateDeviceParams{
		UserID:     owner,
		DeviceType: model.DeviceTypeVeepeak,
		DeviceName: "A second adapter",
		MacAddress: "AA:BB:CC:DD:EE:11",
	})
	assert.ErrorIs(t, err, model.ErrDeviceTypeConflict)

	// One of each is still fine — that is the whole point of the rule.
	_, err = repo.Create(ctx, repository.CreateDeviceParams{
		UserID:     owner,
		DeviceType: model.DeviceTypeRaceBoxMini,
		DeviceName: "My RaceBox",
		MacAddress: "RACEBOX-9000001",
	})
	assert.NoError(t, err)

	// And the rule is per account, not global: another driver may own the same
	// type of hardware.
	other := newUser(t, db)
	_, err = repo.Create(ctx, repository.CreateDeviceParams{
		UserID:     other,
		DeviceType: model.DeviceTypeVeepeak,
		DeviceName: "Someone else's adapter",
		MacAddress: "AA:BB:CC:DD:EE:12",
	})
	assert.NoError(t, err)
}

// A session records from one GPS device, so a RaceBox and a Dragy rule each
// other out even though their types differ.
func TestDeviceRepository_OneGPSDevicePerUser(t *testing.T) {
	db := testDB(t)
	repo := repository.NewDeviceRepository(db, zap.NewNop())
	ctx := context.Background()
	owner := newUser(t, db)

	raceBox, err := repo.Create(ctx, repository.CreateDeviceParams{
		UserID:     owner,
		DeviceType: model.DeviceTypeRaceBoxMini,
		DeviceName: "RaceBox",
		MacAddress: "RACEBOX-9000003",
	})
	require.NoError(t, err)
	adapter, err := repo.Create(ctx, repository.CreateDeviceParams{
		UserID:     owner,
		DeviceType: model.DeviceTypeVeepeak,
		DeviceName: "Adapter",
		MacAddress: "AA:BB:CC:DD:EE:30",
	})
	require.NoError(t, err)

	dragy := repository.CreateDeviceParams{
		UserID:     owner,
		DeviceType: model.DeviceTypeDragy,
		DeviceName: "DRG70-900001",
		MacAddress: "DRAGY-900001",
	}
	_, err = repo.Create(ctx, dragy)
	assert.ErrorIs(t, err, model.ErrDeviceTypeConflict)

	// Retyping the adapter would leave two GPS devices just the same.
	dragyType := model.DeviceTypeDragy
	_, err = repo.Update(ctx, adapter.ID, owner, repository.UpdateDeviceParams{
		DeviceType: &dragyType,
	})
	assert.ErrorIs(t, err, model.ErrDeviceTypeConflict)

	// Unpairing the RaceBox makes room for the Dragy, alongside the adapter.
	require.NoError(t, repo.Delete(ctx, raceBox.ID, owner))
	created, err := repo.Create(ctx, dragy)
	require.NoError(t, err)
	assert.Equal(t, model.DeviceTypeDragy, created.DeviceType)
}

func TestDeviceRepository_UpdateIntoATypeAlreadyHeldIsRefused(t *testing.T) {
	db := testDB(t)
	repo := repository.NewDeviceRepository(db, zap.NewNop())
	ctx := context.Background()
	owner := newUser(t, db)

	_, err := repo.Create(ctx, repository.CreateDeviceParams{
		UserID:     owner,
		DeviceType: model.DeviceTypeVeepeak,
		DeviceName: "Adapter",
		MacAddress: "AA:BB:CC:DD:EE:20",
	})
	require.NoError(t, err)
	raceBox, err := repo.Create(ctx, repository.CreateDeviceParams{
		UserID:     owner,
		DeviceType: model.DeviceTypeRaceBoxMini,
		DeviceName: "RaceBox",
		MacAddress: "RACEBOX-9000002",
	})
	require.NoError(t, err)

	// Retyping the RaceBox into a VEEPEAK would leave two adapters, so the
	// update path has to enforce the same rule the insert path does.
	veepeak := model.DeviceTypeVeepeak
	_, err = repo.Update(ctx, raceBox.ID, owner, repository.UpdateDeviceParams{
		DeviceType: &veepeak,
	})
	assert.ErrorIs(t, err, model.ErrDeviceTypeConflict)
}

func TestDeviceRepository_GetAndDeleteScopedToOwner(t *testing.T) {
	db := testDB(t)
	repo := repository.NewDeviceRepository(db, zap.NewNop())
	ctx := context.Background()
	owner := newUser(t, db)
	other := newUser(t, db)

	device, err := repo.Create(ctx, repository.CreateDeviceParams{
		UserID:     owner,
		DeviceType: model.DeviceTypeRaceBoxMini,
		DeviceName: "Owner's device",
		MacAddress: "AA:BB:CC:DD:EE:04",
	})
	require.NoError(t, err)

	// A foreign owner is indistinguishable from a missing device — 404, not
	// 403 — matching the convention already established for sessions.
	_, err = repo.GetByID(ctx, device.ID, other)
	assert.ErrorIs(t, err, model.ErrNotFound)

	err = repo.Delete(ctx, device.ID, other)
	assert.ErrorIs(t, err, model.ErrNotFound)

	// Still there — the wrong-owner delete must not have removed it.
	_, err = repo.GetByID(ctx, device.ID, owner)
	assert.NoError(t, err)
}

func TestDeviceRepository_UpdatePartialFields(t *testing.T) {
	db := testDB(t)
	repo := repository.NewDeviceRepository(db, zap.NewNop())
	ctx := context.Background()
	userID := newUser(t, db)

	device, err := repo.Create(ctx, repository.CreateDeviceParams{
		UserID:     userID,
		DeviceType: model.DeviceTypeRaceBoxMini,
		DeviceName: "Before",
		MacAddress: "AA:BB:CC:DD:EE:05",
	})
	require.NoError(t, err)

	newName := "After"
	updated, err := repo.Update(ctx, device.ID, userID, repository.UpdateDeviceParams{
		DeviceName: &newName,
	})
	require.NoError(t, err)
	assert.Equal(t, "After", updated.DeviceName)
	// Untouched fields survive the partial update.
	assert.Equal(t, model.DeviceTypeRaceBoxMini, updated.DeviceType)
	assert.Equal(t, "AA:BB:CC:DD:EE:05", updated.MacAddress)
}

// Devices are hard-deleted, unlike sessions — deleting the owning user must
// take any paired devices with it rather than leaving orphaned rows.
func TestDeviceRepository_CascadeDeletesWithUser(t *testing.T) {
	db := testDB(t)
	repo := repository.NewDeviceRepository(db, zap.NewNop())
	ctx := context.Background()
	userID := newUser(t, db)

	_, err := repo.Create(ctx, repository.CreateDeviceParams{
		UserID:     userID,
		DeviceType: model.DeviceTypeRaceBoxMini,
		DeviceName: "Orphan-to-be",
		MacAddress: "AA:BB:CC:DD:EE:06",
	})
	require.NoError(t, err)

	_, err = db.ExecContext(ctx, "DELETE FROM users WHERE id = $1", userID)
	require.NoError(t, err)

	devices, err := repo.ListByUserID(ctx, userID)
	require.NoError(t, err)
	assert.Empty(t, devices)
}
