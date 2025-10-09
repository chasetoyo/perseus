package repository

import "errors"

var (
	// ErrNotFound is returned when a record is not found
	ErrNotFound = errors.New("record not found")
	// ErrDuplicate is returned when a duplicate record is found
	ErrDuplicate = errors.New("duplicate record")
	// ErrInvalidUUID is returned when an invalid UUID is provided
	ErrInvalidUUID = errors.New("invalid UUID format")
	// ErrDatabase is returned for general database errors
	ErrDatabase = errors.New("database error")
	// ErrForeignKeyViolation is returned when a foreign key constraint is violated
	ErrForeignKeyViolation = errors.New("foreign key violation")
)
