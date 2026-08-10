package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap"

	"perseus/internal/model"
	"perseus/internal/repository"
)

// VehicleService defines business logic for a driver's cars.
//
// Every method takes the caller's internal user UUID and scopes to it: a
// vehicle belongs to exactly one driver, and another driver's is reported as
// missing rather than forbidden.
type VehicleService interface {
	CreateVehicle(ctx context.Context, userID uuid.UUID, input model.CreateVehicleInput) (*model.Vehicle, error)
	GetVehicle(ctx context.Context, userID, vehicleID uuid.UUID) (*model.Vehicle, error)
	ListVehicles(ctx context.Context, userID uuid.UUID) ([]model.Vehicle, error)
	UpdateVehicle(ctx context.Context, userID, vehicleID uuid.UUID, input model.UpdateVehicleInput) (*model.Vehicle, error)
	DeleteVehicle(ctx context.Context, userID, vehicleID uuid.UUID) error
	// ResolveSessionVehicle turns what a session request said about a vehicle
	// into the id to store. See the implementation for the three cases.
	ResolveSessionVehicle(ctx context.Context, userID uuid.UUID, requested model.OptionalUUID) (*uuid.UUID, error)
}

type vehicleService struct {
	repo repository.VehicleRepository
	log  *zap.Logger
}

// NewVehicleService constructs a VehicleService backed by a VehicleRepository.
func NewVehicleService(repo repository.VehicleRepository, log *zap.Logger) VehicleService {
	if log == nil {
		log = zap.NewNop()
	}
	return &vehicleService{repo: repo, log: log}
}

func (s *vehicleService) CreateVehicle(ctx context.Context, userID uuid.UUID, input model.CreateVehicleInput) (*model.Vehicle, error) {
	name := strings.TrimSpace(input.Name)
	if err := validateVehicleName(name); err != nil {
		return nil, err
	}

	params := repository.CreateVehicleParams{
		UserID:             userID,
		Name:               name,
		Make:               trimOptional(input.Make),
		Model:              trimOptional(input.Model),
		Year:               input.Year,
		Horsepower:         input.Horsepower,
		WeightLbs:          input.WeightLbs,
		OtherModifications: trimOptional(input.OtherModifications),
		IsDefault:          input.IsDefault,
	}

	if err := validateVehicleSpecs(params.Year, params.Horsepower, params.WeightLbs); err != nil {
		return nil, err
	}

	vehicle, err := s.repo.Create(ctx, params)
	if err != nil {
		if !errors.Is(err, model.ErrConflict) && !errors.Is(err, model.ErrBadRequest) {
			s.log.Error("failed to create vehicle", zap.String("user_id", userID.String()), zap.Error(err))
		}
		return nil, err
	}

	s.log.Info("vehicle created",
		zap.String("user_id", userID.String()),
		zap.String("vehicle_id", vehicle.ID.String()),
		zap.Bool("is_default", vehicle.IsDefault))
	return vehicle, nil
}

func (s *vehicleService) GetVehicle(ctx context.Context, userID, vehicleID uuid.UUID) (*model.Vehicle, error) {
	return s.repo.GetByID(ctx, vehicleID, userID)
}

func (s *vehicleService) ListVehicles(ctx context.Context, userID uuid.UUID) ([]model.Vehicle, error) {
	return s.repo.ListByUserID(ctx, userID)
}

// UpdateVehicle applies a partial update.
//
// is_default: true promotes this vehicle and demotes whichever held it. false
// is rejected, not ignored — a garage with vehicles must have exactly one
// default, and "stop being the default" does not say which car should take
// over. Demoting happens as a side effect of promoting another.
func (s *vehicleService) UpdateVehicle(ctx context.Context, userID, vehicleID uuid.UUID, input model.UpdateVehicleInput) (*model.Vehicle, error) {
	if !hasVehicleUpdates(input) {
		return nil, fmt.Errorf("%w: at least one field must be provided", model.ErrBadRequest)
	}

	params := repository.UpdateVehicleParams{
		Make:               trimOptional(input.Make),
		Model:              trimOptional(input.Model),
		Year:               input.Year,
		Horsepower:         input.Horsepower,
		WeightLbs:          input.WeightLbs,
		OtherModifications: trimOptional(input.OtherModifications),
	}

	if input.Name != nil {
		name := strings.TrimSpace(*input.Name)
		if err := validateVehicleName(name); err != nil {
			return nil, err
		}
		params.Name = &name
	}
	if err := validateVehicleSpecs(params.Year, params.Horsepower, params.WeightLbs); err != nil {
		return nil, err
	}
	if input.IsDefault != nil {
		if !*input.IsDefault {
			return nil, fmt.Errorf(
				"%w: is_default cannot be set to false; promote another vehicle instead", model.ErrBadRequest)
		}
		params.Promote = true
	}

	vehicle, err := s.repo.Update(ctx, vehicleID, userID, params)
	if err != nil {
		if !errors.Is(err, model.ErrConflict) && !errors.Is(err, model.ErrNotFound) && !errors.Is(err, model.ErrBadRequest) {
			s.log.Error("failed to update vehicle", zap.String("vehicle_id", vehicleID.String()), zap.Error(err))
		}
		return nil, err
	}

	s.log.Info("vehicle updated", zap.String("vehicle_id", vehicleID.String()))
	return vehicle, nil
}

func (s *vehicleService) DeleteVehicle(ctx context.Context, userID, vehicleID uuid.UUID) error {
	if err := s.repo.Delete(ctx, vehicleID, userID); err != nil {
		if !errors.Is(err, model.ErrNotFound) {
			s.log.Error("failed to delete vehicle", zap.String("vehicle_id", vehicleID.String()), zap.Error(err))
		}
		return err
	}

	s.log.Info("vehicle deleted", zap.String("vehicle_id", vehicleID.String()))
	return nil
}

// ResolveSessionVehicle decides which vehicle a session records against.
//
//	absent  → the driver's default vehicle, or none if their garage is empty.
//	null    → none, even when they have a default. This is how a driver
//	          records a session in a car they have not added, or in someone
//	          else's, without disturbing their garage.
//	a uuid  → that vehicle, after confirming they own it. A vehicle they do
//	          not own reads as ErrNotFound, so a session can never be
//	          attributed to another driver's car.
func (s *vehicleService) ResolveSessionVehicle(ctx context.Context, userID uuid.UUID, requested model.OptionalUUID) (*uuid.UUID, error) {
	if requested.Present {
		if requested.Value == nil {
			return nil, nil
		}
		vehicle, err := s.repo.GetByID(ctx, *requested.Value, userID)
		if err != nil {
			if errors.Is(err, model.ErrNotFound) {
				return nil, fmt.Errorf("vehicle %s: %w", requested.Value, model.ErrNotFound)
			}
			return nil, err
		}
		return &vehicle.ID, nil
	}

	vehicle, err := s.repo.GetDefault(ctx, userID)
	if err != nil {
		if errors.Is(err, model.ErrNotFound) {
			// An empty garage is not an error: a driver can record before
			// ever adding a car.
			return nil, nil
		}
		return nil, err
	}
	return &vehicle.ID, nil
}

// ─── Validation helpers ────────────────────────────────────────────────────────

func validateVehicleName(name string) error {
	if name == "" || len(name) > 100 {
		return fmt.Errorf("%w: name must be 1-100 characters", model.ErrBadRequest)
	}
	return nil
}

// validateVehicleSpecs bounds the numeric fields, matching the CHECK
// constraints on the table so a bad value comes back as a 400 naming the
// field rather than a 23514 the caller has to guess at.
//
// The upper year bound is deliberately ahead of now: manufacturers sell a
// model year before the calendar reaches it, and a driver entering next
// year's car is right, not early.
func validateVehicleSpecs(year, horsepower, weightLbs *int) error {
	if err := validateOptionalInt(year, "year", 1885, time.Now().Year()+2); err != nil {
		return err
	}
	if err := validateOptionalInt(horsepower, "horsepower", 0, 5_000); err != nil {
		return err
	}
	return validateOptionalInt(weightLbs, "weight_lbs", 0, 100_000)
}

func hasVehicleUpdates(input model.UpdateVehicleInput) bool {
	return input.Name != nil ||
		input.Make != nil ||
		input.Model != nil ||
		input.Year != nil ||
		input.Horsepower != nil ||
		input.WeightLbs != nil ||
		input.OtherModifications != nil ||
		input.IsDefault != nil
}

// trimOptional trims a present string, leaving absent ones absent so a
// partial update can tell "not mentioned" from "set to empty".
func trimOptional(s *string) *string {
	if s == nil {
		return nil
	}
	trimmed := strings.TrimSpace(*s)
	return &trimmed
}
