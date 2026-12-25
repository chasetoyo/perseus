package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"go.uber.org/zap"

	"perseus/internal/model"
)

// DeviceRepository describes persistence operations for paired hardware.
//
// Every read and write beyond Create takes both id and userID and scopes the
// query to both — WHERE id = $1 AND user_id = $2 — so a foreign device is
// indistinguishable from a missing one at the database layer, matching the
// 404-not-403 convention used everywhere else in this codebase.
type DeviceRepository interface {
	Create(ctx context.Context, params CreateDeviceParams) (*model.Device, error)
	GetByID(ctx context.Context, id, userID uuid.UUID) (*model.Device, error)
	ListByUserID(ctx context.Context, userID uuid.UUID) ([]model.Device, error)
	Update(ctx context.Context, id, userID uuid.UUID, params UpdateDeviceParams) (*model.Device, error)
	Delete(ctx context.Context, id, userID uuid.UUID) error
}

// CreateDeviceParams holds all fields for inserting a new device row.
type CreateDeviceParams struct {
	UserID     uuid.UUID
	DeviceType model.DeviceType
	DeviceName string
	MacAddress string
}

// UpdateDeviceParams holds optional fields for a partial device update.
type UpdateDeviceParams struct {
	DeviceType *model.DeviceType
	DeviceName *string
	MacAddress *string
}

const deviceColumns = `
	id, user_id, device_type, device_name, mac_address,
	created_at, updated_at`

type deviceRepository struct {
	db  *sqlx.DB
	log *zap.Logger
}

// NewDeviceRepository constructs a DeviceRepository backed by sqlx.
func NewDeviceRepository(db *sqlx.DB, log *zap.Logger) DeviceRepository {
	return &deviceRepository{db: db, log: log}
}

// Index names, matched by name because that is all Postgres tells us about
// which uniqueness rule a 23505 broke.
const (
	deviceMacIndex      = "idx_devices_mac_address"
	deviceUserTypeIndex = "idx_devices_user_type"
	deviceUserGPSIndex  = "idx_devices_user_gps"
)

// deviceConflict says which uniqueness rule a 23505 broke.
//
// They are two different problems for the caller. A MAC conflict means the
// hardware is paired somewhere, possibly to another account, and this user
// cannot fix it. A user/type or user/GPS conflict means they already have one
// of these and can unpair it. Reporting both as ErrConflict left the app unable to
// tell a driver which of those it was.
func deviceConflict(err error) error {
	switch pgErrConstraint(err) {
	case deviceUserTypeIndex, deviceUserGPSIndex:
		return model.ErrDeviceTypeConflict
	}
	// Falls back to the MAC meaning, which is what every 23505 on this table
	// meant before the per-account indexes existed.
	return model.ErrConflict
}

// Create inserts a new device row and returns it.
func (r *deviceRepository) Create(ctx context.Context, params CreateDeviceParams) (*model.Device, error) {
	query := fmt.Sprintf(`
		INSERT INTO devices (user_id, device_type, device_name, mac_address)
		VALUES ($1, $2, $3, $4)
		RETURNING %s`, deviceColumns)

	var d model.Device
	if err := r.db.QueryRowxContext(ctx, query,
		params.UserID,
		params.DeviceType,
		params.DeviceName,
		params.MacAddress,
	).StructScan(&d); err != nil {
		switch pgErrCode(err) {
		case "23505":
			r.log.Warn("device conflict",
				zap.String("user_id", params.UserID.String()),
				zap.String("constraint", pgErrConstraint(err)))
			return nil, deviceConflict(err)
		case "23514":
			// Defense in depth: the service validates device_type before this
			// query runs, so reaching the CHECK constraint means that
			// validation was bypassed, not that the request was ever fine.
			return nil, model.ErrBadRequest
		}
		r.log.Error("failed to create device", zap.String("user_id", params.UserID.String()), zap.Error(err))
		return nil, err
	}

	r.log.Debug("device created", zap.String("user_id", params.UserID.String()), zap.String("device_id", d.ID.String()))
	return &d, nil
}

// GetByID retrieves a device owned by userID. Returns ErrNotFound if it
// doesn't exist or belongs to someone else.
func (r *deviceRepository) GetByID(ctx context.Context, id, userID uuid.UUID) (*model.Device, error) {
	query := fmt.Sprintf(`
		SELECT %s FROM devices WHERE id = $1 AND user_id = $2`, deviceColumns)

	var d model.Device
	if err := r.db.QueryRowxContext(ctx, query, id, userID).StructScan(&d); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, model.ErrNotFound
		}
		r.log.Error("failed to get device", zap.String("device_id", id.String()), zap.Error(err))
		return nil, err
	}

	return &d, nil
}

// ListByUserID returns every device the user has paired, newest first.
func (r *deviceRepository) ListByUserID(ctx context.Context, userID uuid.UUID) ([]model.Device, error) {
	query := fmt.Sprintf(`
		SELECT %s FROM devices WHERE user_id = $1 ORDER BY created_at DESC`, deviceColumns)

	devices := make([]model.Device, 0)
	if err := r.db.SelectContext(ctx, &devices, query, userID); err != nil {
		r.log.Error("failed to list devices", zap.String("user_id", userID.String()), zap.Error(err))
		return nil, err
	}

	return devices, nil
}

// Update applies a partial update to the device identified by id, scoped to
// userID. If no fields are provided, returns the current device untouched.
func (r *deviceRepository) Update(ctx context.Context, id, userID uuid.UUID, params UpdateDeviceParams) (*model.Device, error) {
	setClauses := make([]string, 0)
	args := make([]interface{}, 0)
	idx := 1

	if params.DeviceType != nil {
		setClauses = append(setClauses, fmt.Sprintf("device_type = $%d", idx))
		args = append(args, *params.DeviceType)
		idx++
	}
	if params.DeviceName != nil {
		setClauses = append(setClauses, fmt.Sprintf("device_name = $%d", idx))
		args = append(args, *params.DeviceName)
		idx++
	}
	if params.MacAddress != nil {
		setClauses = append(setClauses, fmt.Sprintf("mac_address = $%d", idx))
		args = append(args, *params.MacAddress)
		idx++
	}

	if len(setClauses) == 0 {
		return r.GetByID(ctx, id, userID)
	}

	setClauses = append(setClauses, "updated_at = NOW()")
	query := fmt.Sprintf(`
		UPDATE devices SET %s WHERE id = $%d AND user_id = $%d
		RETURNING %s`,
		strings.Join(setClauses, ", "), idx, idx+1, deviceColumns)

	args = append(args, id, userID)

	var d model.Device
	if err := r.db.QueryRowxContext(ctx, query, args...).StructScan(&d); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, model.ErrNotFound
		}
		switch pgErrCode(err) {
		case "23505":
			return nil, deviceConflict(err)
		case "23514":
			return nil, model.ErrBadRequest
		}
		r.log.Error("failed to update device", zap.String("device_id", id.String()), zap.Error(err))
		return nil, err
	}

	r.log.Debug("device updated", zap.String("device_id", id.String()))
	return &d, nil
}

// Delete removes a device owned by userID. Hard delete: a paired device is an
// ownership record, not something with audit or scoring history to preserve,
// unlike a session.
func (r *deviceRepository) Delete(ctx context.Context, id, userID uuid.UUID) error {
	res, err := r.db.ExecContext(ctx, "DELETE FROM devices WHERE id = $1 AND user_id = $2", id, userID)
	if err != nil {
		r.log.Error("failed to delete device", zap.String("device_id", id.String()), zap.Error(err))
		return err
	}

	affected, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return model.ErrNotFound
	}

	r.log.Debug("device deleted", zap.String("device_id", id.String()))
	return nil
}
