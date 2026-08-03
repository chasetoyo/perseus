package service

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/google/uuid"
	"go.uber.org/zap"

	"perseus/internal/model"
	"perseus/internal/repository"
)

// DeviceService defines business logic for paired hardware.
type DeviceService interface {
	CreateDevice(ctx context.Context, userID uuid.UUID, input model.CreateDeviceInput) (*model.Device, error)
	GetDevice(ctx context.Context, userID, deviceID uuid.UUID) (*model.Device, error)
	ListDevices(ctx context.Context, userID uuid.UUID) ([]model.Device, error)
	UpdateDevice(ctx context.Context, userID, deviceID uuid.UUID, input model.UpdateDeviceInput) (*model.Device, error)
	DeleteDevice(ctx context.Context, userID, deviceID uuid.UUID) error
}

type deviceService struct {
	repo repository.DeviceRepository
	log  *zap.Logger
}

// NewDeviceService constructs a new DeviceService.
func NewDeviceService(repo repository.DeviceRepository, log *zap.Logger) DeviceService {
	if log == nil {
		log = zap.NewNop()
	}
	return &deviceService{repo: repo, log: log}
}

// CreateDevice validates the input and pairs a new device for the given user.
func (s *deviceService) CreateDevice(ctx context.Context, userID uuid.UUID, input model.CreateDeviceInput) (*model.Device, error) {
	if err := validateDeviceType(input.DeviceType); err != nil {
		return nil, err
	}
	name := strings.TrimSpace(input.DeviceName)
	if err := validateDeviceName(name); err != nil {
		return nil, err
	}
	mac, err := normalizeMacAddress(input.MacAddress)
	if err != nil {
		return nil, err
	}

	device, err := s.repo.Create(ctx, repository.CreateDeviceParams{
		UserID:     userID,
		DeviceType: input.DeviceType,
		DeviceName: name,
		MacAddress: mac,
	})
	if err != nil {
		if !errors.Is(err, model.ErrConflict) {
			s.log.Error("failed to create device", zap.String("user_id", userID.String()), zap.Error(err))
		}
		return nil, err
	}

	s.log.Info("device created", zap.String("user_id", userID.String()), zap.String("device_id", device.ID.String()))
	return device, nil
}

// GetDevice returns a device owned by userID.
func (s *deviceService) GetDevice(ctx context.Context, userID, deviceID uuid.UUID) (*model.Device, error) {
	return s.repo.GetByID(ctx, deviceID, userID)
}

// ListDevices returns every device userID has paired.
func (s *deviceService) ListDevices(ctx context.Context, userID uuid.UUID) ([]model.Device, error) {
	return s.repo.ListByUserID(ctx, userID)
}

// UpdateDevice applies a partial update. Present for API parity — the app
// itself never calls this, since a paired device's identity (type, MAC) has
// no reason to change once created; only its label plausibly would.
func (s *deviceService) UpdateDevice(ctx context.Context, userID, deviceID uuid.UUID, input model.UpdateDeviceInput) (*model.Device, error) {
	if input.DeviceType == nil && input.DeviceName == nil && input.MacAddress == nil {
		return nil, fmt.Errorf("%w: at least one field must be provided", model.ErrBadRequest)
	}

	params := repository.UpdateDeviceParams{}

	if input.DeviceType != nil {
		if err := validateDeviceType(*input.DeviceType); err != nil {
			return nil, err
		}
		params.DeviceType = input.DeviceType
	}
	if input.DeviceName != nil {
		name := strings.TrimSpace(*input.DeviceName)
		if err := validateDeviceName(name); err != nil {
			return nil, err
		}
		params.DeviceName = &name
	}
	if input.MacAddress != nil {
		mac, err := normalizeMacAddress(*input.MacAddress)
		if err != nil {
			return nil, err
		}
		params.MacAddress = &mac
	}

	device, err := s.repo.Update(ctx, deviceID, userID, params)
	if err != nil {
		if !errors.Is(err, model.ErrConflict) && !errors.Is(err, model.ErrNotFound) {
			s.log.Error("failed to update device", zap.String("device_id", deviceID.String()), zap.Error(err))
		}
		return nil, err
	}

	s.log.Info("device updated", zap.String("device_id", deviceID.String()))
	return device, nil
}

// DeleteDevice removes a device owned by userID.
func (s *deviceService) DeleteDevice(ctx context.Context, userID, deviceID uuid.UUID) error {
	if err := s.repo.Delete(ctx, deviceID, userID); err != nil {
		if !errors.Is(err, model.ErrNotFound) {
			s.log.Error("failed to delete device", zap.String("device_id", deviceID.String()), zap.Error(err))
		}
		return err
	}

	s.log.Info("device deleted", zap.String("device_id", deviceID.String()))
	return nil
}

// ─── Validation helpers ────────────────────────────────────────────────────────

func validateDeviceType(t model.DeviceType) error {
	if !t.IsValid() {
		return fmt.Errorf("%w: unsupported device_type %d", model.ErrBadRequest, t)
	}
	return nil
}

func validateDeviceName(name string) error {
	if name == "" || len(name) > 100 {
		return fmt.Errorf("%w: device_name must be 1-100 characters", model.ErrBadRequest)
	}
	return nil
}

// macAddressPattern accepts the common written forms of a MAC address:
// colon-separated (AA:BB:CC:DD:EE:FF), hyphen-separated, or bare hex with no
// separator. Six groups of two hex digits, nothing else.
var macAddressPattern = regexp.MustCompile(
	`^([0-9A-Fa-f]{2})[:-]?([0-9A-Fa-f]{2})[:-]?([0-9A-Fa-f]{2})[:-]?([0-9A-Fa-f]{2})[:-]?([0-9A-Fa-f]{2})[:-]?([0-9A-Fa-f]{2})$`,
)

// hardwareIDPattern bounds the non-MAC identifiers this accepts: hex digits,
// hyphens and underscores, which covers a CoreBluetooth UUID and the serial
// numbers devices publish over GATT. Deliberately narrow — the column is a
// uniqueness key, not a free-text field.
var hardwareIDPattern = regexp.MustCompile(`^[0-9A-Za-z_-]{8,64}$`)

// normalizeMacAddress canonicalizes the identifier a client uses to claim a
// piece of hardware.
//
// A MAC is rewritten to uppercase colon-separated form, so the unique index on
// mac_address can be a plain index rather than an expression over
// UPPER(mac_address), and so two callers writing the same address in different
// cases still collide.
//
// Anything else that looks like a stable identifier is accepted as-is
// (uppercased). This is not laxity: iOS never exposes a peripheral's MAC —
// CoreBluetooth substitutes a UUID of its own — so a MAC-only rule would make
// pairing impossible there. Clients resolve the best identifier they can, in
// order: one the device itself publishes (a GATT serial, or a serial embedded
// in the advertised name), then the platform handle, which is a real MAC on
// Android and a CoreBluetooth UUID on iOS.
//
// The cost is that the same generic dongle paired from an iPhone and from an
// Android phone can occupy two rows. Devices that publish their own serial —
// RaceBox does — are unaffected, because rung one resolves identically on both
// platforms.
func normalizeMacAddress(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)

	if matches := macAddressPattern.FindStringSubmatch(trimmed); matches != nil {
		octets := matches[1:]
		for i, octet := range octets {
			octets[i] = strings.ToUpper(octet)
		}
		return strings.Join(octets, ":"), nil
	}

	if hardwareIDPattern.MatchString(trimmed) {
		return strings.ToUpper(trimmed), nil
	}

	return "", fmt.Errorf("%w: mac_address must be a MAC address or a stable device identifier", model.ErrBadRequest)
}
