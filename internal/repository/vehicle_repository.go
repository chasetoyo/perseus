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

// VehicleRepository describes persistence operations for a driver's cars.
//
// Every read and write beyond Create takes both id and userID and scopes the
// query to both — WHERE id = $1 AND user_id = $2 — so another driver's
// vehicle is indistinguishable from a missing one, matching the 404-not-403
// convention used everywhere else in this codebase.
type VehicleRepository interface {
	Create(ctx context.Context, params CreateVehicleParams) (*model.Vehicle, error)
	GetByID(ctx context.Context, id, userID uuid.UUID) (*model.Vehicle, error)
	ListByUserID(ctx context.Context, userID uuid.UUID) ([]model.Vehicle, error)
	Update(ctx context.Context, id, userID uuid.UUID, params UpdateVehicleParams) (*model.Vehicle, error)
	Delete(ctx context.Context, id, userID uuid.UUID) error
	// GetDefault returns the driver's default vehicle, or ErrNotFound when
	// their garage is empty. Used to resolve a session that names no vehicle.
	GetDefault(ctx context.Context, userID uuid.UUID) (*model.Vehicle, error)
}

// CreateVehicleParams holds the fields for inserting a vehicle.
//
// IsDefault is a pointer so nil can mean "decide from the garage": the first
// vehicle a driver adds becomes their default, later ones do not.
type CreateVehicleParams struct {
	UserID             uuid.UUID
	Name               string
	Make               *string
	Model              *string
	Year               *int
	Horsepower         *int
	WeightLbs          *int
	OtherModifications *string
	IsDefault          *bool
}

// UpdateVehicleParams holds optional fields for a partial vehicle update.
// A non-nil field is written; nil leaves the column alone.
type UpdateVehicleParams struct {
	Name               *string
	Make               *string
	Model              *string
	Year               *int
	Horsepower         *int
	WeightLbs          *int
	OtherModifications *string
	// Promote sets this vehicle as the driver's default, demoting whichever
	// held it. Only promotion is expressible — see VehicleService.
	Promote bool
}

const vehicleColumns = `
	id, user_id, name, make, model, year, horsepower, weight_lbs,
	other_modifications, is_default, deleted, deleted_at, created_at, updated_at`

// Index names, matched by name because that is all Postgres tells us about
// which uniqueness rule a 23505 broke.
const (
	vehicleUserNameIndex    = "idx_vehicles_user_name"
	vehicleUserDefaultIndex = "idx_vehicles_user_default"
)

type vehicleRepository struct {
	db  *sqlx.DB
	log *zap.Logger
}

// NewVehicleRepository constructs a VehicleRepository backed by sqlx.
func NewVehicleRepository(db *sqlx.DB, log *zap.Logger) VehicleRepository {
	if log == nil {
		log = zap.NewNop()
	}
	return &vehicleRepository{db: db, log: log}
}

// vehicleConflict translates a 23505 on this table.
//
// A name collision is the caller's problem to fix and the only one they can:
// hitting the default index instead means two writes raced to promote a
// vehicle, which is ours, not theirs.
func (r *vehicleRepository) vehicleConflict(err error) error {
	switch pgErrConstraint(err) {
	case vehicleUserNameIndex:
		return model.ErrConflict
	case vehicleUserDefaultIndex:
		r.log.Error("concurrent default promotion left two defaults", zap.Error(err))
		return fmt.Errorf("promote default vehicle: %w", err)
	}
	return model.ErrConflict
}

// Create inserts a vehicle, deciding or applying its default flag in the same
// transaction as the insert.
//
// The transaction is what makes "exactly one default" true rather than
// usually-true. Reading the garage to decide whether this is the first car,
// and demoting the incumbent when this one is promoted, are both writes that
// race with a second Create; the partial unique index catches the loser, and
// the rollback keeps a half-applied promotion from reaching the table.
func (r *vehicleRepository) Create(ctx context.Context, params CreateVehicleParams) (*model.Vehicle, error) {
	tx, err := r.db.BeginTxx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin create vehicle: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	makeDefault := false
	if params.IsDefault != nil {
		makeDefault = *params.IsDefault
	}

	if params.IsDefault == nil {
		// Unstated: the first car in an empty garage becomes the default so a
		// driver never has to make that choice explicitly.
		var count int
		if err := tx.GetContext(ctx, &count,
			`SELECT count(*) FROM vehicles WHERE user_id = $1 AND deleted = false`,
			params.UserID); err != nil {
			return nil, fmt.Errorf("count vehicles: %w", err)
		}
		makeDefault = count == 0
	}

	if makeDefault {
		if err := demoteDefault(ctx, tx, params.UserID); err != nil {
			return nil, err
		}
	}

	query := fmt.Sprintf(`
		INSERT INTO vehicles (
			user_id, name, make, model, year, horsepower, weight_lbs,
			other_modifications, is_default
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		RETURNING %s`, vehicleColumns)

	var v model.Vehicle
	if err := tx.QueryRowxContext(ctx, query,
		params.UserID, params.Name, params.Make, params.Model, params.Year,
		params.Horsepower, params.WeightLbs, params.OtherModifications, makeDefault,
	).StructScan(&v); err != nil {
		switch pgErrCode(err) {
		case "23505":
			r.log.Warn("vehicle conflict",
				zap.String("user_id", params.UserID.String()),
				zap.String("constraint", pgErrConstraint(err)))
			return nil, r.vehicleConflict(err)
		case "23514":
			// Defense in depth: the service range-checks year, horsepower and
			// weight before this runs, so reaching the CHECK means validation
			// was bypassed, not that the request was ever acceptable.
			return nil, model.ErrBadRequest
		}
		r.log.Error("failed to create vehicle", zap.String("user_id", params.UserID.String()), zap.Error(err))
		return nil, err
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit create vehicle: %w", err)
	}

	r.log.Debug("vehicle created",
		zap.String("user_id", params.UserID.String()), zap.String("vehicle_id", v.ID.String()))
	return &v, nil
}

// demoteDefault clears the driver's current default so a new one can take it.
// Runs inside the caller's transaction: the gap between clearing and setting
// is exactly the window the partial unique index would otherwise reject.
func demoteDefault(ctx context.Context, tx *sqlx.Tx, userID uuid.UUID) error {
	_, err := tx.ExecContext(ctx,
		`UPDATE vehicles SET is_default = false, updated_at = NOW()
		 WHERE user_id = $1 AND is_default = true AND deleted = false`, userID)
	if err != nil {
		return fmt.Errorf("demote current default vehicle: %w", err)
	}
	return nil
}

// GetByID retrieves a vehicle owned by userID. Returns ErrNotFound if it does
// not exist, is soft-deleted, or belongs to someone else.
func (r *vehicleRepository) GetByID(ctx context.Context, id, userID uuid.UUID) (*model.Vehicle, error) {
	query := fmt.Sprintf(`
		SELECT %s FROM vehicles
		WHERE id = $1 AND user_id = $2 AND deleted = false`, vehicleColumns)

	var v model.Vehicle
	if err := r.db.QueryRowxContext(ctx, query, id, userID).StructScan(&v); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, model.ErrNotFound
		}
		r.log.Error("failed to get vehicle", zap.String("vehicle_id", id.String()), zap.Error(err))
		return nil, err
	}
	return &v, nil
}

// GetDefault returns the driver's default vehicle, or ErrNotFound when they
// have none.
func (r *vehicleRepository) GetDefault(ctx context.Context, userID uuid.UUID) (*model.Vehicle, error) {
	query := fmt.Sprintf(`
		SELECT %s FROM vehicles
		WHERE user_id = $1 AND is_default = true AND deleted = false`, vehicleColumns)

	var v model.Vehicle
	if err := r.db.QueryRowxContext(ctx, query, userID).StructScan(&v); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, model.ErrNotFound
		}
		r.log.Error("failed to get default vehicle", zap.String("user_id", userID.String()), zap.Error(err))
		return nil, err
	}
	return &v, nil
}

// ListByUserID returns the driver's vehicles, default first then newest.
func (r *vehicleRepository) ListByUserID(ctx context.Context, userID uuid.UUID) ([]model.Vehicle, error) {
	query := fmt.Sprintf(`
		SELECT %s FROM vehicles
		WHERE user_id = $1 AND deleted = false
		ORDER BY is_default DESC, created_at DESC`, vehicleColumns)

	vehicles := make([]model.Vehicle, 0)
	if err := r.db.SelectContext(ctx, &vehicles, query, userID); err != nil {
		r.log.Error("failed to list vehicles", zap.String("user_id", userID.String()), zap.Error(err))
		return nil, err
	}
	return vehicles, nil
}

// Update applies a partial update to a vehicle owned by userID. Promotion to
// default shares the transaction with the field writes, for the same reason
// Create's does.
func (r *vehicleRepository) Update(ctx context.Context, id, userID uuid.UUID, params UpdateVehicleParams) (*model.Vehicle, error) {
	setClauses := make([]string, 0)
	args := make([]interface{}, 0)
	idx := 1

	appendSet := func(column string, value interface{}) {
		setClauses = append(setClauses, fmt.Sprintf("%s = $%d", column, idx))
		args = append(args, value)
		idx++
	}

	if params.Name != nil {
		appendSet("name", *params.Name)
	}
	if params.Make != nil {
		appendSet("make", *params.Make)
	}
	if params.Model != nil {
		appendSet("model", *params.Model)
	}
	if params.Year != nil {
		appendSet("year", *params.Year)
	}
	if params.Horsepower != nil {
		appendSet("horsepower", *params.Horsepower)
	}
	if params.WeightLbs != nil {
		appendSet("weight_lbs", *params.WeightLbs)
	}
	if params.OtherModifications != nil {
		appendSet("other_modifications", *params.OtherModifications)
	}
	if params.Promote {
		appendSet("is_default", true)
	}

	if len(setClauses) == 0 {
		return r.GetByID(ctx, id, userID)
	}

	tx, err := r.db.BeginTxx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin update vehicle: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if params.Promote {
		// Demote before the update, and skip this row so promoting the vehicle
		// that already holds it is a no-op rather than a demote-then-promote.
		if _, err := tx.ExecContext(ctx,
			`UPDATE vehicles SET is_default = false, updated_at = NOW()
			 WHERE user_id = $1 AND is_default = true AND deleted = false AND id <> $2`,
			userID, id); err != nil {
			return nil, fmt.Errorf("demote current default vehicle: %w", err)
		}
	}

	setClauses = append(setClauses, "updated_at = NOW()")
	query := fmt.Sprintf(`
		UPDATE vehicles SET %s
		WHERE id = $%d AND user_id = $%d AND deleted = false
		RETURNING %s`,
		strings.Join(setClauses, ", "), idx, idx+1, vehicleColumns)

	args = append(args, id, userID)

	var v model.Vehicle
	if err := tx.QueryRowxContext(ctx, query, args...).StructScan(&v); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, model.ErrNotFound
		}
		switch pgErrCode(err) {
		case "23505":
			return nil, r.vehicleConflict(err)
		case "23514":
			return nil, model.ErrBadRequest
		}
		r.log.Error("failed to update vehicle", zap.String("vehicle_id", id.String()), zap.Error(err))
		return nil, err
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit update vehicle: %w", err)
	}

	r.log.Debug("vehicle updated", zap.String("vehicle_id", id.String()))
	return &v, nil
}

// Delete soft-deletes a vehicle owned by userID, and hands the default flag
// to the driver's oldest remaining car if this one held it.
//
// Soft, for the reason tracks are: sessions reference vehicle_id, and a hard
// delete would strip the car from every lap ever recorded in it. The partial
// indexes are all WHERE deleted = false, so the row stops competing for the
// name and the default the moment the flag flips — deleting "Miata" frees the
// name for a new one immediately.
//
// Promoting a successor keeps the invariant a non-empty garage has exactly one
// default. Oldest rather than newest is the more stable choice: it is
// typically the car the driver has had longest.
func (r *vehicleRepository) Delete(ctx context.Context, id, userID uuid.UUID) error {
	tx, err := r.db.BeginTxx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin delete vehicle: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	res, err := tx.ExecContext(ctx, `
		UPDATE vehicles
		SET deleted = true, deleted_at = NOW(), is_default = false, updated_at = NOW()
		WHERE id = $1 AND user_id = $2 AND deleted = false`, id, userID)
	if err != nil {
		r.log.Error("failed to delete vehicle", zap.String("vehicle_id", id.String()), zap.Error(err))
		return err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return model.ErrNotFound
	}

	// Unconditional: the promotion is itself guarded by "no default exists",
	// which is true exactly when the row just deleted was holding it.
	if err := promoteSuccessorDefault(ctx, tx, userID); err != nil {
		return err
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit delete vehicle: %w", err)
	}

	r.log.Debug("vehicle deleted", zap.String("vehicle_id", id.String()))
	return nil
}

// promoteSuccessorDefault gives the default to the driver's oldest remaining
// vehicle when nothing holds it. A no-op when a default already exists or the
// garage is now empty.
func promoteSuccessorDefault(ctx context.Context, tx *sqlx.Tx, userID uuid.UUID) error {
	_, err := tx.ExecContext(ctx, `
		UPDATE vehicles SET is_default = true, updated_at = NOW()
		WHERE id = (
			SELECT id FROM vehicles
			WHERE user_id = $1 AND deleted = false
			ORDER BY created_at ASC
			LIMIT 1
		)
		AND NOT EXISTS (
			SELECT 1 FROM vehicles
			WHERE user_id = $1 AND is_default = true AND deleted = false
		)`, userID)
	if err != nil {
		return fmt.Errorf("promote successor default vehicle: %w", err)
	}
	return nil
}
