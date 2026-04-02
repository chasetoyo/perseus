package postgres

import (
	"context"
	"strings"
	"time"

	"gorm.io/gorm"
	"perseus/internal/models"
)

// CreateUser creates a new user in the database
func (r *postgresRepository) CreateUser(ctx context.Context, user *models.User) error {
	ctx, cancel := r.withTimeout(ctx)
	defer cancel()

	err := r.db.WithContext(ctx).Create(user).Error
	return r.handleError(err, "create user")
}

// GetUserByID retrieves a user by their ID
func (r *postgresRepository) GetUserByID(ctx context.Context, id string) (*models.User, error) {
	ctx, cancel := r.withTimeout(ctx)
	defer cancel()

	if _, err := parseUUID(id); err != nil {
		return nil, err
	}

	var user models.User
	err := r.db.WithContext(ctx).Preload("Profile").First(&user, "id = ?", id).Error
	if err != nil {
		return nil, r.handleError(err, "get user by ID")
	}

	return &user, nil
}

// GetUserByEmail retrieves a user by their email
func (r *postgresRepository) GetUserByEmail(ctx context.Context, email string) (*models.User, error) {
	ctx, cancel := r.withTimeout(ctx)
	defer cancel()

	var user models.User
	err := r.db.WithContext(ctx).Preload("Profile").First(&user, "email = ?", strings.ToLower(email)).Error
	if err != nil {
		return nil, r.handleError(err, "get user by email")
	}

	return &user, nil
}

// UpdateUser updates an existing user
func (r *postgresRepository) UpdateUser(ctx context.Context, user *models.User) error {
	ctx, cancel := r.withTimeout(ctx)
	defer cancel()

	// Ensure we don't update the ID
	updates := map[string]interface{}{
		"email":      user.Email,
		"username":   user.Username,
		"first_name": user.FirstName,
		"last_name":  user.LastName,
		"is_active":  user.IsActive,
		"role":       user.Role,
	}

	// Only update last_login_at if it's set
	if !user.LastLoginAt.IsZero() {
		updates["last_login_at"] = user.LastLoginAt
	}

	err := r.db.WithContext(ctx).Model(user).Updates(updates).Error
	return r.handleError(err, "update user")
}

// DeleteUser deletes a user by their ID
func (r *postgresRepository) DeleteUser(ctx context.Context, id string) error {
	ctx, cancel := r.withTimeout(ctx)
	defer cancel()

	if _, err := parseUUID(id); err != nil {
		return err
	}

	err := r.db.WithContext(ctx).Delete(&models.User{}, "id = ?", id).Error
	return r.handleError(err, "delete user")
}

// ListUsers retrieves a paginated list of users
func (r *postgresRepository) ListUsers(ctx context.Context, page, limit int) ([]*models.User, error) {
	ctx, cancel := r.withTimeout(ctx)
	defer cancel()

	// Set default values
	if page < 1 {
		page = 1
	}
	if limit < 1 || limit > 100 {
		limit = 10
	}
	offset := (page - 1) * limit

	var users []*models.User
	err := r.db.WithContext(ctx).
		Offset(offset).
		Limit(limit).
		Order("created_at DESC").
		Find(&users).Error

	if err != nil {
		return nil, r.handleError(err, "list users")
	}

	return users, nil
}

// CreateOrUpdateProfile creates or updates a user profile
func (r *postgresRepository) CreateOrUpdateProfile(ctx context.Context, profile *models.Profile) error {
	ctx, cancel := r.withTimeout(ctx)
	defer cancel()

	// Check if profile exists
	var existingProfile models.Profile
	err := r.db.WithContext(ctx).Where("user_id = ?", profile.UserID).First(&existingProfile).Error

	switch err {
	case nil:
		// Profile exists, update it
		profile.ID = existingProfile.ID
		profile.CreatedAt = existingProfile.CreatedAt
		err = r.db.WithContext(ctx).Save(profile).Error
	case gorm.ErrRecordNotFound:
		// Profile doesn't exist, create it
		err = r.db.WithContext(ctx).Create(profile).Error
	default:
		// Some other error occurred
		return r.handleError(err, "check profile existence")
	}

	return r.handleError(err, "create or update profile")
}

// UpsertByFirebaseUID looks up a user by their Firebase UID, creating one if none exists,
// and updates last_login_at on every call.
func (r *postgresRepository) UpsertByFirebaseUID(ctx context.Context, firebaseUID, email string) (*models.User, error) {
	ctx, cancel := r.withTimeout(ctx)
	defer cancel()

	var user models.User
	err := r.db.WithContext(ctx).
		Where("firebase_uid = ?", firebaseUID).
		First(&user).Error

	switch err {
	case nil:
		// User exists — refresh last login timestamp.
		if updateErr := r.db.WithContext(ctx).Model(&user).
			Update("last_login_at", time.Now()).Error; updateErr != nil {
			r.logger.Warnf("UpsertByFirebaseUID: update last_login_at: %v", updateErr)
		}
	case gorm.ErrRecordNotFound:
		// New user — derive a unique username from the email local-part.
		username := strings.Split(email, "@")[0]
		user = models.User{
			FirebaseUID: &firebaseUID,
			Email:       strings.ToLower(email),
			Username:    username,
			IsActive:    true,
			Role:        models.RoleUser,
			LastLoginAt: time.Now(),
		}
		if createErr := r.db.WithContext(ctx).Create(&user).Error; createErr != nil {
			return nil, r.handleError(createErr, "upsert by firebase uid")
		}
	default:
		return nil, r.handleError(err, "upsert by firebase uid")
	}

	return &user, nil
}

// GetProfileByUserID retrieves a profile by user ID
func (r *postgresRepository) GetProfileByUserID(ctx context.Context, userID string) (*models.Profile, error) {
	ctx, cancel := r.withTimeout(ctx)
	defer cancel()

	if _, err := parseUUID(userID); err != nil {
		return nil, err
	}

	var profile models.Profile
	err := r.db.WithContext(ctx).First(&profile, "user_id = ?", userID).Error
	if err != nil {
		return nil, r.handleError(err, "get profile by user ID")
	}

	return &profile, nil
}
