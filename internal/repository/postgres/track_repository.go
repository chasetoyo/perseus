package postgres

import (
	"context"

	"gorm.io/gorm"
	"perseus/internal/models"
)

// CreateTrack creates a new track in the database
func (r *postgresRepository) CreateTrack(ctx context.Context, track *models.Track) error {
	ctx, cancel := r.withTimeout(ctx)
	defer cancel()

	err := r.db.WithContext(ctx).Create(track).Error
	return r.handleError(err, "create track")
}

// GetTrackByID retrieves a track by its ID along with its outlines
func (r *postgresRepository) GetTrackByID(ctx context.Context, id string) (*models.Track, error) {
	ctx, cancel := r.withTimeout(ctx)
	defer cancel()

	if _, err := parseUUID(id); err != nil {
		return nil, err
	}

	var track models.Track
	err := r.db.WithContext(ctx).Preload("Outlines").First(&track, "id = ?", id).Error
	if err != nil {
		return nil, r.handleError(err, "get track by ID")
	}

	return &track, nil
}

// ListTracks retrieves a paginated list of tracks with total count
func (r *postgresRepository) ListTracks(ctx context.Context, page, limit int) ([]*models.Track, int64, error) {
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

	var tracks []*models.Track
	var total int64

	// Get total count
	err := r.db.WithContext(ctx).Model(&models.Track{}).Count(&total).Error
	if err != nil {
		return nil, 0, r.handleError(err, "count tracks")
	}

	// Get paginated results
	err = r.db.WithContext(ctx).
		Offset(offset).
		Limit(limit).
		Order("name ASC").
		Find(&tracks).Error

	if err != nil {
		return nil, 0, r.handleError(err, "list tracks")
	}

	return tracks, total, nil
}

// UpdateTrack updates an existing track
func (r *postgresRepository) UpdateTrack(ctx context.Context, track *models.Track) error {
	ctx, cancel := r.withTimeout(ctx)
	defer cancel()

	updates := map[string]interface{}{
		"name":        track.Name,
		"description": track.Description,
		"location":    track.Location,
		"country":     track.Country,
		"length":      track.Length,
		"turns":       track.Turns,
		"is_active":   track.IsActive,
	}

	err := r.db.WithContext(ctx).Model(track).Updates(updates).Error
	return r.handleError(err, "update track")
}

// DeleteTrack deletes a track by its ID
func (r *postgresRepository) DeleteTrack(ctx context.Context, id string) error {
	ctx, cancel := r.withTimeout(ctx)
	defer cancel()

	if _, err := parseUUID(id); err != nil {
		return err
	}

	// Use a transaction to ensure data consistency
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// First delete the outlines
		if err := tx.Delete(&models.Outline{}, "track_id = ?", id).Error; err != nil {
			return err
		}

		// Then delete the track
		return tx.Delete(&models.Track{}, "id = ?", id).Error
	})

	return r.handleError(err, "delete track")
}

// CreateOutline creates a new outline for a track
func (r *postgresRepository) CreateOutline(ctx context.Context, outline *models.Outline) error {
	ctx, cancel := r.withTimeout(ctx)
	defer cancel()

	err := r.db.WithContext(ctx).Create(outline).Error
	if err != nil {
		return r.handleError(err, "create outline")
	}

	// If this outline is set as default, unset default for other outlines of the same track
	if outline.IsDefault {
		err = r.db.WithContext(ctx).
			Model(&models.Outline{}).
			Where("track_id = ? AND id != ?", outline.TrackID, outline.ID).
			Update("is_default", false).Error
		if err != nil {
			return r.handleError(err, "update default outline")
		}
	}

	return nil
}

// GetOutlineByID retrieves an outline by its ID
func (r *postgresRepository) GetOutlineByID(ctx context.Context, id string) (*models.Outline, error) {
	ctx, cancel := r.withTimeout(ctx)
	defer cancel()

	if _, err := parseUUID(id); err != nil {
		return nil, err
	}

	var outline models.Outline
	err := r.db.WithContext(ctx).First(&outline, "id = ?", id).Error
	if err != nil {
		return nil, r.handleError(err, "get outline by ID")
	}

	return &outline, nil
}

// GetOutlinesByTrackID retrieves all outlines for a specific track
func (r *postgresRepository) GetOutlinesByTrackID(ctx context.Context, trackID string) ([]*models.Outline, error) {
	ctx, cancel := r.withTimeout(ctx)
	defer cancel()

	if _, err := parseUUID(trackID); err != nil {
		return nil, err
	}

	var outlines []*models.Outline
	err := r.db.WithContext(ctx).
		Where("track_id = ?", trackID).
		Order("is_default DESC, name ASC").
		Find(&outlines).Error

	if err != nil {
		return nil, r.handleError(err, "get outlines by track ID")
	}

	return outlines, nil
}

// UpdateOutline updates an existing outline
func (r *postgresRepository) UpdateOutline(ctx context.Context, outline *models.Outline) error {
	ctx, cancel := r.withTimeout(ctx)
	defer cancel()

	updates := map[string]interface{}{
		"name":         outline.Name,
		"description":  outline.Description,
		"track_type":   outline.TrackType,
		"surface_type": outline.SurfaceType,
		"direction":    outline.Direction,
		"length":       outline.Length,
		"is_default":   outline.IsDefault,
		"geojson":      outline.GeoJSON,
	}

	err := r.db.WithContext(ctx).Model(outline).Updates(updates).Error
	if err != nil {
		return r.handleError(err, "update outline")
	}

	// If this outline is set as default, unset default for other outlines of the same track
	if outline.IsDefault {
		err = r.db.WithContext(ctx).
			Model(&models.Outline{}).
			Where("track_id = ? AND id != ?", outline.TrackID, outline.ID).
			Update("is_default", false).Error
		if err != nil {
			return r.handleError(err, "update default outline")
		}
	}

	return nil
}

// DeleteOutline deletes an outline by its ID
func (r *postgresRepository) DeleteOutline(ctx context.Context, id string) error {
	ctx, cancel := r.withTimeout(ctx)
	defer cancel()

	if _, err := parseUUID(id); err != nil {
		return err
	}

	err := r.db.WithContext(ctx).Delete(&models.Outline{}, "id = ?", id).Error
	return r.handleError(err, "delete outline")
}
