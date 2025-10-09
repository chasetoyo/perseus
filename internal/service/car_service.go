package service

import (
	"context"
	"errors"

	"perseus/internal/models"
	"perseus/internal/repository"
	"perseus/pkg/logger"

	"github.com/google/uuid"
)

type CarService struct {
	*BaseService
}

func NewCarService(repo repository.Repository, log *logger.Logger) *CarService {
	return &CarService{
		BaseService: NewBaseService(repo, log),
	}
}

// CreateCar creates a new car for a user
func (s *CarService) CreateCar(ctx context.Context, car *models.Car) error {
	// Validate input
	if car.UserID == uuid.Nil || car.Make == "" || car.Model == "" || car.Year == 0 {
		return ErrInvalidInput
	}

	// If this is the first car for the user, set it as default
	cars, err := s.repo.GetCarsByUserID(ctx, car.UserID.String())
	if err != nil && !errors.Is(err, repository.ErrNotFound) {
		return s.handleError(err, "check existing cars")
	}

	if len(cars) == 0 {
		car.IsDefault = true
	}

	// Create the car in the repository
	err = s.repo.CreateCar(ctx, car)
	return s.handleError(err, "create car")
}

// GetCarByID retrieves a car by its ID
func (s *CarService) GetCarByID(ctx context.Context, id string) (*models.Car, error) {
	car, err := s.repo.GetCarByID(ctx, id)
	if err != nil {
		return nil, s.handleError(err, "get car by ID")
	}

	// In a real application, you would add authorization checks here
	// to ensure the requesting user has permission to view this car

	return car, nil
}

// GetCarsByUserID retrieves all cars for a specific user
func (s *CarService) GetCarsByUserID(ctx context.Context, userID string) ([]*models.Car, error) {
	if userID == "" {
		return nil, ErrInvalidInput
	}

	// In a real application, you would add authorization checks here
	// to ensure the requesting user has permission to view these cars

	cars, err := s.repo.GetCarsByUserID(ctx, userID)
	if err != nil {
		return nil, s.handleError(err, "get cars by user ID")
	}

	return cars, nil
}

// UpdateCar updates an existing car
func (s *CarService) UpdateCar(ctx context.Context, car *models.Car) error {
	if car.ID == uuid.Nil {
		return ErrInvalidInput
	}

	// Get the existing car to verify ownership
	existingCar, err := s.repo.GetCarByID(ctx, car.ID.String())
	if err != nil {
		return s.handleError(err, "get existing car")
	}

	// In a real application, you would add authorization checks here
	// to ensure the requesting user has permission to update this car

	// Preserve the user ID
	car.UserID = existingCar.UserID

	err = s.repo.UpdateCar(ctx, car)
	return s.handleError(err, "update car")
}

// DeleteCar deletes a car by its ID
func (s *CarService) DeleteCar(ctx context.Context, id string) error {
	if id == "" {
		return ErrInvalidInput
	}

	// Get the car to verify ownership
	car, err := s.repo.GetCarByID(ctx, id)
	if err != nil {
		return s.handleError(err, "get car for deletion")
	}

	// In a real application, you would add authorization checks here

	// Delete the car
	err = s.repo.DeleteCar(ctx, id)
	if err != nil {
		return s.handleError(err, "delete car")
	}

	// If the deleted car was the default, set another car as default
	if car.IsDefault {
		cars, err := s.repo.GetCarsByUserID(ctx, car.UserID.String())
		if err != nil && !errors.Is(err, repository.ErrNotFound) {
			return s.handleError(err, "get cars for default update")
		}

		if len(cars) > 0 {
			cars[0].IsDefault = true
			if err := s.repo.UpdateCar(ctx, cars[0]); err != nil {
				return s.handleError(err, "update default car")
			}
		}
	}

	return nil
}
