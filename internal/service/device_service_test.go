package service_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"perseus/internal/model"
	"perseus/internal/repository"
	"perseus/internal/service"
)

// fakeDeviceRepo is a handwritten fake for DeviceRepository, mirroring the
// uniqueness rules and the ownership scoping the real Postgres-backed one
// enforces. A fake that is laxer than the database lets a service test pass on
// a request production would reject.
type fakeDeviceRepo struct {
	devices  map[uuid.UUID]*model.Device
	macIndex map[string]uuid.UUID // mac address -> owning device id
}

// typeTaken reports whether a device of userID's other than id rules out
// deviceType, mirroring idx_devices_user_type and idx_devices_user_gps.
func (f *fakeDeviceRepo) typeTaken(id, userID uuid.UUID, deviceType model.DeviceType) bool {
	isGPS := func(t model.DeviceType) bool {
		return t == model.DeviceTypeRaceBoxMini || t == model.DeviceTypeDragy
	}
	for _, d := range f.devices {
		if d.ID == id || d.UserID != userID {
			continue
		}
		if d.DeviceType == deviceType || (isGPS(d.DeviceType) && isGPS(deviceType)) {
			return true
		}
	}
	return false
}

func newFakeDeviceRepo() *fakeDeviceRepo {
	return &fakeDeviceRepo{
		devices:  make(map[uuid.UUID]*model.Device),
		macIndex: make(map[string]uuid.UUID),
	}
}

func (f *fakeDeviceRepo) Create(_ context.Context, params repository.CreateDeviceParams) (*model.Device, error) {
	if _, exists := f.macIndex[params.MacAddress]; exists {
		return nil, model.ErrConflict
	}
	if f.typeTaken(uuid.Nil, params.UserID, params.DeviceType) {
		return nil, model.ErrDeviceTypeConflict
	}
	now := time.Now()
	d := &model.Device{
		ID:         uuid.New(),
		UserID:     params.UserID,
		DeviceType: params.DeviceType,
		DeviceName: params.DeviceName,
		MacAddress: params.MacAddress,
		CreatedAt:  now,
		UpdatedAt:  now,
	}
	f.devices[d.ID] = d
	f.macIndex[params.MacAddress] = d.ID
	return d, nil
}

func (f *fakeDeviceRepo) GetByID(_ context.Context, id, userID uuid.UUID) (*model.Device, error) {
	d, ok := f.devices[id]
	if !ok || d.UserID != userID {
		return nil, model.ErrNotFound
	}
	return d, nil
}

func (f *fakeDeviceRepo) ListByUserID(_ context.Context, userID uuid.UUID) ([]model.Device, error) {
	out := make([]model.Device, 0)
	for _, d := range f.devices {
		if d.UserID == userID {
			out = append(out, *d)
		}
	}
	return out, nil
}

func (f *fakeDeviceRepo) Update(_ context.Context, id, userID uuid.UUID, params repository.UpdateDeviceParams) (*model.Device, error) {
	d, ok := f.devices[id]
	if !ok || d.UserID != userID {
		return nil, model.ErrNotFound
	}
	if params.MacAddress != nil {
		if owner, exists := f.macIndex[*params.MacAddress]; exists && owner != id {
			return nil, model.ErrConflict
		}
		delete(f.macIndex, d.MacAddress)
		d.MacAddress = *params.MacAddress
		f.macIndex[d.MacAddress] = id
	}
	if params.DeviceType != nil {
		if f.typeTaken(id, userID, *params.DeviceType) {
			return nil, model.ErrDeviceTypeConflict
		}
		d.DeviceType = *params.DeviceType
	}
	if params.DeviceName != nil {
		d.DeviceName = *params.DeviceName
	}
	return d, nil
}

func (f *fakeDeviceRepo) Delete(_ context.Context, id, userID uuid.UUID) error {
	d, ok := f.devices[id]
	if !ok || d.UserID != userID {
		return model.ErrNotFound
	}
	delete(f.macIndex, d.MacAddress)
	delete(f.devices, id)
	return nil
}

// Confirm fakeDeviceRepo satisfies the interface at compile time.
var _ repository.DeviceRepository = (*fakeDeviceRepo)(nil)

func createInput(deviceType model.DeviceType, mac string) model.CreateDeviceInput {
	return model.CreateDeviceInput{
		DeviceType: deviceType,
		DeviceName: "My Device",
		MacAddress: mac,
	}
}

func TestCreateDevice_ValidInput_Succeeds(t *testing.T) {
	t.Parallel()
	repo := newFakeDeviceRepo()
	svc := service.NewDeviceService(repo, nil)
	userID := uuid.New()

	device, err := svc.CreateDevice(context.Background(), userID, createInput(model.DeviceTypeRaceBoxMini, "AA:BB:CC:DD:EE:FF"))

	require.NoError(t, err)
	assert.Equal(t, userID, device.UserID)
	assert.Equal(t, model.DeviceTypeRaceBoxMini, device.DeviceType)
	assert.Equal(t, "AA:BB:CC:DD:EE:FF", device.MacAddress)
}

func TestCreateDevice_UnsupportedType_ReturnsBadRequest(t *testing.T) {
	t.Parallel()
	repo := newFakeDeviceRepo()
	svc := service.NewDeviceService(repo, nil)

	// 99 is not an assigned device type.
	_, err := svc.CreateDevice(context.Background(), uuid.New(), createInput(model.DeviceType(99), "AA:BB:CC:DD:EE:FF"))

	assert.ErrorIs(t, err, model.ErrBadRequest)
	assert.Empty(t, repo.devices, "a rejected device must not be persisted")
}

func TestCreateDevice_Dragy_Succeeds(t *testing.T) {
	t.Parallel()
	repo := newFakeDeviceRepo()
	svc := service.NewDeviceService(repo, nil)

	device, err := svc.CreateDevice(context.Background(), uuid.New(), createInput(model.DeviceTypeDragy, "DRAGY-204518"))

	require.NoError(t, err)
	assert.Equal(t, model.DeviceTypeDragy, device.DeviceType)
	assert.Equal(t, "DRAGY-204518", device.MacAddress)
}

func TestCreateDevice_ZeroType_ReturnsBadRequest(t *testing.T) {
	t.Parallel()
	// Go's JSON binding reads an absent device_type as the zero value; unlike
	// elapsed_s elsewhere in this codebase, zero was never assigned to a real
	// device type, so binding:"required" rejecting it is correct here.
	repo := newFakeDeviceRepo()
	svc := service.NewDeviceService(repo, nil)

	_, err := svc.CreateDevice(context.Background(), uuid.New(), createInput(model.DeviceType(0), "AA:BB:CC:DD:EE:FF"))

	assert.ErrorIs(t, err, model.ErrBadRequest)
}

func TestCreateDevice_NormalizesMacAddress(t *testing.T) {
	t.Parallel()

	cases := map[string]string{
		"aa:bb:cc:dd:ee:ff": "AA:BB:CC:DD:EE:FF",
		"AA-BB-CC-DD-EE-FF": "AA:BB:CC:DD:EE:FF",
		"aabbccddeeff":      "AA:BB:CC:DD:EE:FF",
	}
	for input, want := range cases {
		// A fresh repo per case: every input here normalizes to the same
		// address, and a shared repo would make case two and three collide
		// against case one's real (and correct) uniqueness check.
		repo := newFakeDeviceRepo()
		svc := service.NewDeviceService(repo, nil)

		device, err := svc.CreateDevice(context.Background(), uuid.New(), createInput(model.DeviceTypeVeepeak, input))
		require.NoError(t, err, "input %q", input)
		assert.Equal(t, want, device.MacAddress, "input %q", input)
	}
}

func TestCreateDevice_InvalidMac_ReturnsBadRequest(t *testing.T) {
	t.Parallel()

	// Too short to be a plausible identifier, and containing characters no
	// MAC, UUID or serial uses.
	for _, input := range []string{"", "  ", "nope", "AA:BB:CC", "has spaces here", "semi;colon;id"} {
		repo := newFakeDeviceRepo()
		svc := service.NewDeviceService(repo, nil)

		_, err := svc.CreateDevice(context.Background(), uuid.New(), createInput(model.DeviceTypeRaceBoxMini, input))

		assert.ErrorIs(t, err, model.ErrBadRequest, "input %q", input)
	}
}

// iOS never exposes a peripheral's MAC — CoreBluetooth substitutes a UUID of
// its own — so a MAC-only rule would make pairing impossible there. A device
// serial read over GATT lands here too.
func TestCreateDevice_AcceptsNonMacHardwareIdentifiers(t *testing.T) {
	t.Parallel()

	cases := map[string]string{
		"E1F5A2B3-4C6D-4F1E-9A2B-7C3D5E8F1A2B": "E1F5A2B3-4C6D-4F1E-9A2B-7C3D5E8F1A2B",
		"3241059358":                           "3241059358",
		"rb-mini-0012345":                      "RB-MINI-0012345",
	}
	for input, want := range cases {
		repo := newFakeDeviceRepo()
		svc := service.NewDeviceService(repo, nil)

		device, err := svc.CreateDevice(context.Background(), uuid.New(), createInput(model.DeviceTypeRaceBoxMini, input))

		require.NoError(t, err, "input %q", input)
		assert.Equal(t, want, device.MacAddress, "input %q", input)
	}
}

// A hardware identifier is a uniqueness key, not a free-text field: the same
// device claimed twice must still collide however it was identified.
func TestCreateDevice_NonMacIdentifierIsStillUnique(t *testing.T) {
	t.Parallel()
	repo := newFakeDeviceRepo()
	svc := service.NewDeviceService(repo, nil)

	_, err := svc.CreateDevice(context.Background(), uuid.New(), createInput(model.DeviceTypeRaceBoxMini, "rb-mini-0012345"))
	require.NoError(t, err)

	_, err = svc.CreateDevice(context.Background(), uuid.New(), createInput(model.DeviceTypeRaceBoxMini, "RB-Mini-0012345"))

	assert.ErrorIs(t, err, model.ErrConflict)
}

func TestCreateDevice_DuplicateMac_ReturnsConflict(t *testing.T) {
	t.Parallel()
	repo := newFakeDeviceRepo()
	svc := service.NewDeviceService(repo, nil)

	_, err := svc.CreateDevice(context.Background(), uuid.New(), createInput(model.DeviceTypeRaceBoxMini, "AA:BB:CC:DD:EE:FF"))
	require.NoError(t, err)

	// A different user, same physical device — still rejected. A MAC address
	// identifies real hardware, so it is unique across every account.
	_, err = svc.CreateDevice(context.Background(), uuid.New(), createInput(model.DeviceTypeVeepeak, "aa:bb:cc:dd:ee:ff"))

	assert.ErrorIs(t, err, model.ErrConflict)
}

func TestGetDevice_WrongUser_ReturnsNotFound(t *testing.T) {
	t.Parallel()
	repo := newFakeDeviceRepo()
	svc := service.NewDeviceService(repo, nil)
	owner := uuid.New()

	device, err := svc.CreateDevice(context.Background(), owner, createInput(model.DeviceTypeRaceBoxMini, "AA:BB:CC:DD:EE:FF"))
	require.NoError(t, err)

	// Collapsed to 404, never 403 — matches the convention used for every
	// other owned resource in this codebase.
	_, err = svc.GetDevice(context.Background(), uuid.New(), device.ID)
	assert.ErrorIs(t, err, model.ErrNotFound)
}

func TestListDevices_OnlyReturnsCallersDevices(t *testing.T) {
	t.Parallel()
	repo := newFakeDeviceRepo()
	svc := service.NewDeviceService(repo, nil)
	owner := uuid.New()

	_, err := svc.CreateDevice(context.Background(), owner, createInput(model.DeviceTypeRaceBoxMini, "AA:BB:CC:DD:EE:01"))
	require.NoError(t, err)
	_, err = svc.CreateDevice(context.Background(), uuid.New(), createInput(model.DeviceTypeVeepeak, "AA:BB:CC:DD:EE:02"))
	require.NoError(t, err)

	devices, err := svc.ListDevices(context.Background(), owner)
	require.NoError(t, err)
	assert.Len(t, devices, 1)
}

func TestUpdateDevice_NoFieldsProvided_ReturnsBadRequest(t *testing.T) {
	t.Parallel()
	repo := newFakeDeviceRepo()
	svc := service.NewDeviceService(repo, nil)
	owner := uuid.New()

	device, err := svc.CreateDevice(context.Background(), owner, createInput(model.DeviceTypeRaceBoxMini, "AA:BB:CC:DD:EE:FF"))
	require.NoError(t, err)

	_, err = svc.UpdateDevice(context.Background(), owner, device.ID, model.UpdateDeviceInput{})
	assert.ErrorIs(t, err, model.ErrBadRequest)
}

func TestUpdateDevice_RenamesWithoutTouchingOtherFields(t *testing.T) {
	t.Parallel()
	repo := newFakeDeviceRepo()
	svc := service.NewDeviceService(repo, nil)
	owner := uuid.New()

	device, err := svc.CreateDevice(context.Background(), owner, createInput(model.DeviceTypeRaceBoxMini, "AA:BB:CC:DD:EE:FF"))
	require.NoError(t, err)

	newName := "Track Day Rig"
	updated, err := svc.UpdateDevice(context.Background(), owner, device.ID, model.UpdateDeviceInput{DeviceName: &newName})

	require.NoError(t, err)
	assert.Equal(t, newName, updated.DeviceName)
	assert.Equal(t, model.DeviceTypeRaceBoxMini, updated.DeviceType)
	assert.Equal(t, "AA:BB:CC:DD:EE:FF", updated.MacAddress)
}

func TestDeleteDevice_WrongUser_ReturnsNotFound(t *testing.T) {
	t.Parallel()
	repo := newFakeDeviceRepo()
	svc := service.NewDeviceService(repo, nil)
	owner := uuid.New()

	device, err := svc.CreateDevice(context.Background(), owner, createInput(model.DeviceTypeRaceBoxMini, "AA:BB:CC:DD:EE:FF"))
	require.NoError(t, err)

	err = svc.DeleteDevice(context.Background(), uuid.New(), device.ID)
	assert.ErrorIs(t, err, model.ErrNotFound)
	assert.Contains(t, repo.devices, device.ID, "a rejected delete must not remove the device")
}

func TestDeleteDevice_Succeeds(t *testing.T) {
	t.Parallel()
	repo := newFakeDeviceRepo()
	svc := service.NewDeviceService(repo, nil)
	owner := uuid.New()

	device, err := svc.CreateDevice(context.Background(), owner, createInput(model.DeviceTypeRaceBoxMini, "AA:BB:CC:DD:EE:FF"))
	require.NoError(t, err)

	require.NoError(t, svc.DeleteDevice(context.Background(), owner, device.ID))
	assert.NotContains(t, repo.devices, device.ID)
}
