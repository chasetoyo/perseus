package postgres

import (
	"context"
	"perseus/internal/models"
)

// CreateCar creates a new car in the database
func (r *postgresRepository) CreateCar(ctx context.Context, car *models.Car) error {
	ctx, cancel := r.withTimeout(ctx)
	defer cancel()

	err := r.db.WithContext(ctx).Create(car).Error
	return r.handleError(err, "create car")
}

// GetCarByID retrieves a car by its ID
func (r *postgresRepository) GetCarByID(ctx context.Context, id string) (*models.Car, error) {
	ctx, cancel := r.withTimeout(ctx)
	defer cancel()

	if _, err := parseUUID(id); err != nil {
		return nil, err
	}

	var car models.Car
	err := r.db.WithContext(ctx).First(&car, "id = ?", id).Error
	if err != nil {
		return nil, r.handleError(err, "get car by ID")
	}

	return &car, nil
}

// GetCarsByUserID retrieves all cars for a specific user
func (r *postgresRepository) GetCarsByUserID(ctx context.Context, userID string) ([]*models.Car, error) {
	ctx, cancel := r.withTimeout(ctx)
	defer cancel()

	if _, err := parseUUID(userID); err != nil {
		return nil, err
	}

	var cars []*models.Car
	err := r.db.WithContext(ctx).
		Where("user_id = ?", userID).
		Order("is_default DESC, created_at DESC").
		Find(&cars).Error

	if err != nil {
		return nil, r.handleError(err, "get cars by user ID")
	}

	return cars, nil
}

// UpdateCar updates an existing car
func (r *postgresRepository) UpdateCar(ctx context.Context, car *models.Car) error {
	ctx, cancel := r.withTimeout(ctx)
	defer cancel()

	// Ensure we don't update the ID
	updates := map[string]interface{}{
		"make":          car.Make,
		"model":         car.Model,
		"year":          car.Year,
		"color":         car.Color,
		"license_plate": car.LicensePlate,
		"vin":           car.VIN,
		"is_default":    car.IsDefault,
	}

	err := r.db.WithContext(ctx).Model(car).Updates(updates).Error
	if err != nil {
		return r.handleError(err, "update car")
	}

	// If this car is set as default, unset default for other cars of the same user
	if car.IsDefault {
		err = r.db.WithContext(ctx).
			Model(&models.Car{}).
			Where("user_id = ? AND id != ?", car.UserID, car.ID).
			Update("is_default", false).Error
		if err != nil {
			return r.handleError(err, "update default car")
		}
	}

	return nil
}

// DeleteCar deletes a car by its ID
func (r *postgresRepository) DeleteCar(ctx context.Context, id string) error {
	ctx, cancel := r.withTimeout(ctx)
	defer cancel()

	if _, err := parseUUID(id); err != nil {
		return err
	}

	err := r.db.WithContext(ctx).Delete(&models.Car{}, "id = ?", id).Error
	return r.handleError(err, "delete car")
}
