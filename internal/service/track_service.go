package service

import (
	"context"
	"errors"

	"perseus/internal/models"
	"perseus/internal/repository"
	"perseus/pkg/logger"

	"github.com/google/uuid"
)

type TrackService struct {
	*BaseService
}

func NewTrackService(repo repository.Repository, log *logger.Logger) *TrackService {
	return &TrackService{
		BaseService: NewBaseService(repo, log),
	}
}

// CreateTrack creates a new track
func (s *TrackService) CreateTrack(ctx context.Context, track *models.Track) error {
	// Validate input
	if track.Name == "" || track.Length <= 0 {
		return ErrInvalidInput
	}

	// Set default values
	track.IsActive = true

	// Create the track in the repository
	err := s.repo.CreateTrack(ctx, track)
	return s.handleError(err, "create track")
}

// GetTrackByID retrieves a track by its ID along with its outlines
func (s *TrackService) GetTrackByID(ctx context.Context, id string) (*models.Track, error) {
	track, err := s.repo.GetTrackByID(ctx, id)
	if err != nil {
		return nil, s.handleError(err, "get track by ID")
	}

	// In a real application, you might want to add additional business logic here

	return track, nil
}

// ListTracks retrieves a paginated list of tracks with total count
func (s *TrackService) ListTracks(ctx context.Context, page, limit int) ([]*models.Track, int64, error) {
	// In a real application, you might want to add filtering, sorting, etc.

	tracks, total, err := s.repo.ListTracks(ctx, page, limit)
	if err != nil {
		return nil, 0, s.handleError(err, "list tracks")
	}

	return tracks, total, nil
}

// UpdateTrack updates an existing track
func (s *TrackService) UpdateTrack(ctx context.Context, track *models.Track) error {
	if track.ID == uuid.Nil {
		return ErrInvalidInput
	}

	// Get the existing track to verify it exists
	_, err := s.repo.GetTrackByID(ctx, track.ID.String())
	if err != nil {
		return s.handleError(err, "get existing track")
	}

	err = s.repo.UpdateTrack(ctx, track)
	return s.handleError(err, "update track")
}

// DeleteTrack deletes a track by its ID
func (s *TrackService) DeleteTrack(ctx context.Context, id string) error {
	if id == "" {
		return ErrInvalidInput
	}

	// In a real application, you would add authorization checks here

	err := s.repo.DeleteTrack(ctx, id)
	return s.handleError(err, "delete track")
}

// CreateOutline creates a new outline for a track
func (s *TrackService) CreateOutline(ctx context.Context, outline *models.Outline) error {
	// Validate input
	if outline.TrackID == uuid.Nil || outline.Name == "" || outline.Length <= 0 {
		return ErrInvalidInput
	}

	// Verify the track exists
	_, err := s.repo.GetTrackByID(ctx, outline.TrackID.String())
	if err != nil {
		return s.handleError(err, "get track for outline")
	}

	// If this is the first outline for the track, set it as default
	outlines, err := s.repo.GetOutlinesByTrackID(ctx, outline.TrackID.String())
	if err != nil && !errors.Is(err, repository.ErrNotFound) {
		return s.handleError(err, "check existing outlines")
	}

	if len(outlines) == 0 {
		outline.IsDefault = true
	}

	// Create the outline in the repository
	err = s.repo.CreateOutline(ctx, outline)
	return s.handleError(err, "create outline")
}

// GetOutlineByID retrieves an outline by its ID
func (s *TrackService) GetOutlineByID(ctx context.Context, id string) (*models.Outline, error) {
	outline, err := s.repo.GetOutlineByID(ctx, id)
	if err != nil {
		return nil, s.handleError(err, "get outline by ID")
	}

	return outline, nil
}

// GetOutlinesByTrackID retrieves all outlines for a specific track
func (s *TrackService) GetOutlinesByTrackID(ctx context.Context, trackID string) ([]*models.Outline, error) {
	if trackID == "" {
		return nil, ErrInvalidInput
	}

	// Verify the track exists
	_, err := s.repo.GetTrackByID(ctx, trackID)
	if err != nil {
		return nil, s.handleError(err, "get track for outlines")
	}

	outlines, err := s.repo.GetOutlinesByTrackID(ctx, trackID)
	if err != nil {
		return nil, s.handleError(err, "get outlines by track ID")
	}

	return outlines, nil
}

// UpdateOutline updates an existing outline
func (s *TrackService) UpdateOutline(ctx context.Context, outline *models.Outline) error {
	if outline.ID == uuid.Nil || outline.TrackID == uuid.Nil {
		return ErrInvalidInput
	}

	// Get the existing outline to verify it exists and get the track ID
	existingOutline, err := s.repo.GetOutlineByID(ctx, outline.ID.String())
	if err != nil {
		return s.handleError(err, "get existing outline")
	}

	// Ensure the track ID doesn't change
	outline.TrackID = existingOutline.TrackID

	err = s.repo.UpdateOutline(ctx, outline)
	return s.handleError(err, "update outline")
}

// DeleteOutline deletes an outline by its ID
func (s *TrackService) DeleteOutline(ctx context.Context, id string) error {
	if id == "" {
		return ErrInvalidInput
	}

	// Get the outline to verify it exists and get the track ID
	outline, err := s.repo.GetOutlineByID(ctx, id)
	if err != nil {
		return s.handleError(err, "get outline for deletion")
	}

	// In a real application, you would add authorization checks here

	// Delete the outline
	err = s.repo.DeleteOutline(ctx, id)
	if err != nil {
		return s.handleError(err, "delete outline")
	}

	// If the deleted outline was the default, set another outline as default
	if outline.IsDefault {
		outlines, err := s.repo.GetOutlinesByTrackID(ctx, outline.TrackID.String())
		if err != nil && !errors.Is(err, repository.ErrNotFound) {
			return s.handleError(err, "get outlines for default update")
		}

		if len(outlines) > 0 {
			outlines[0].IsDefault = true
			if err := s.repo.UpdateOutline(ctx, outlines[0]); err != nil {
				return s.handleError(err, "update default outline")
			}
		}
	}

	return nil
}
