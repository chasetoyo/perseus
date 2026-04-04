package service

import (
	"context"
	"fmt"
	"strings"

	"go.uber.org/zap"

	"perseus/internal/model"
	"perseus/internal/repository"
)

// TrackService defines business logic related to tracks and configurations.
type TrackService interface {
	CreateTrack(ctx context.Context, input model.CreateTrackInput) (*model.Track, error)
	UpdateTrack(ctx context.Context, id string, input model.UpdateTrackInput) (*model.Track, error)
	DeleteTrack(ctx context.Context, id string) error
	GetTrack(ctx context.Context, id string) (*model.TrackWithConfigs, error)
	ListTracks(ctx context.Context, filters model.TrackQueryParams) ([]model.Track, error)
	GetTrackConfigs(ctx context.Context, trackID string) ([]model.TrackConfig, error)
	CreateTrackConfig(ctx context.Context, trackID string, input model.CreateTrackConfigInput) (*model.TrackConfig, error)
	UpdateTrackConfig(ctx context.Context, trackID, configID string, input model.UpdateTrackConfigInput) (*model.TrackConfig, error)
	DeleteTrackConfig(ctx context.Context, trackID, configID string) error
}

type trackService struct {
	repo repository.TrackRepository
	log  *zap.Logger
}

// NewTrackService constructs a TrackService backed by a TrackRepository.
func NewTrackService(repo repository.TrackRepository, log *zap.Logger) TrackService {
	return &trackService{repo: repo, log: log}
}

func (s *trackService) CreateTrack(ctx context.Context, input model.CreateTrackInput) (*model.Track, error) {
	input.Sanitize()

	if err := validateTrackName(input.Name); err != nil {
		return nil, err
	}
	if err := validateOptionalInt(input.LengthM, "length_m", 0, 100_000); err != nil {
		return nil, err
	}
	if err := validateOptionalInt(input.AltitudeM, "altitude_m", -500, 9_000); err != nil {
		return nil, err
	}
	if err := validateBounds(input.Bounds); err != nil {
		return nil, err
	}
	if err := validateCenter(input.Center); err != nil {
		return nil, err
	}

	track, err := s.repo.Create(ctx, input)
	if err != nil {
		s.log.Error("failed to create track", zap.String("name", input.Name), zap.Error(err))
		return nil, err
	}

	s.log.Info("track created", zap.String("track_id", track.ID.String()), zap.String("name", track.Name))
	return track, nil
}

func (s *trackService) UpdateTrack(ctx context.Context, id string, input model.UpdateTrackInput) (*model.Track, error) {
	if id == "" {
		return nil, model.ErrBadRequest
	}
	if !hasTrackUpdates(input) {
		return nil, model.ErrBadRequest
	}
	if input.Name != nil {
		trimmed := strings.TrimSpace(*input.Name)
		input.Name = &trimmed
		if err := validateTrackName(*input.Name); err != nil {
			return nil, err
		}
	}
	if err := validateOptionalInt(input.LengthM, "length_m", 0, 100_000); err != nil {
		return nil, err
	}
	if err := validateOptionalInt(input.AltitudeM, "altitude_m", -500, 9_000); err != nil {
		return nil, err
	}
	if err := validateBounds(input.Bounds); err != nil {
		return nil, err
	}
	if err := validateCenter(input.Center); err != nil {
		return nil, err
	}

	track, err := s.repo.Update(ctx, id, input)
	if err != nil {
		s.log.Error("failed to update track", zap.String("track_id", id), zap.Error(err))
		return nil, err
	}

	s.log.Info("track updated", zap.String("track_id", id))
	return track, nil
}

func (s *trackService) DeleteTrack(ctx context.Context, id string) error {
	if id == "" {
		return model.ErrBadRequest
	}

	if err := s.repo.Delete(ctx, id); err != nil {
		s.log.Error("failed to delete track", zap.String("track_id", id), zap.Error(err))
		return err
	}

	s.log.Info("track deleted", zap.String("track_id", id))
	return nil
}

func (s *trackService) GetTrack(ctx context.Context, id string) (*model.TrackWithConfigs, error) {
	if id == "" {
		return nil, model.ErrBadRequest
	}

	result, err := s.repo.GetWithConfigs(ctx, id)
	if err != nil {
		if err != model.ErrNotFound {
			s.log.Error("failed to get track", zap.String("track_id", id), zap.Error(err))
		}
		return nil, err
	}

	s.log.Debug("track retrieved", zap.String("track_id", id), zap.Int("config_count", len(result.Configs)))
	return result, nil
}

func (s *trackService) ListTracks(ctx context.Context, filters model.TrackQueryParams) ([]model.Track, error) {
	tracks, err := s.repo.List(ctx, filters)
	if err != nil {
		s.log.Error("failed to list tracks", zap.Error(err))
		return nil, err
	}

	s.log.Debug("tracks listed", zap.Int("count", len(tracks)), zap.Int("limit", filters.Limit), zap.Int("offset", filters.Offset))
	return tracks, nil
}

func (s *trackService) GetTrackConfigs(ctx context.Context, trackID string) ([]model.TrackConfig, error) {
	configs, err := s.repo.GetConfigs(ctx, trackID)
	if err != nil {
		s.log.Error("failed to get track configs", zap.String("track_id", trackID), zap.Error(err))
		return nil, err
	}

	s.log.Debug("track configs retrieved", zap.String("track_id", trackID), zap.Int("count", len(configs)))
	return configs, nil
}

func (s *trackService) CreateTrackConfig(ctx context.Context, trackID string, input model.CreateTrackConfigInput) (*model.TrackConfig, error) {
	if trackID == "" {
		return nil, model.ErrBadRequest
	}
	input.Sanitize()
	if err := validateTrackName(input.Name); err != nil {
		return nil, err
	}

	config, err := s.repo.CreateConfig(ctx, trackID, input)
	if err != nil {
		s.log.Error("failed to create track config", zap.String("track_id", trackID), zap.Error(err))
		return nil, err
	}

	s.log.Info("track config created", zap.String("config_id", config.ID.String()), zap.String("track_id", trackID))
	return config, nil
}

func (s *trackService) UpdateTrackConfig(ctx context.Context, trackID, configID string, input model.UpdateTrackConfigInput) (*model.TrackConfig, error) {
	if trackID == "" || configID == "" {
		return nil, model.ErrBadRequest
	}
	if !hasTrackConfigUpdates(input) {
		return nil, model.ErrBadRequest
	}
	if input.Name != nil {
		trimmed := strings.TrimSpace(*input.Name)
		input.Name = &trimmed
		if err := validateTrackName(*input.Name); err != nil {
			return nil, err
		}
	}

	config, err := s.repo.UpdateConfig(ctx, trackID, configID, input)
	if err != nil {
		s.log.Error("failed to update track config", zap.String("config_id", configID), zap.Error(err))
		return nil, err
	}

	s.log.Info("track config updated", zap.String("config_id", configID))
	return config, nil
}

func (s *trackService) DeleteTrackConfig(ctx context.Context, trackID, configID string) error {
	if trackID == "" || configID == "" {
		return model.ErrBadRequest
	}

	if err := s.repo.DeleteConfig(ctx, trackID, configID); err != nil {
		s.log.Error("failed to delete track config", zap.String("config_id", configID), zap.Error(err))
		return err
	}

	s.log.Info("track config deleted", zap.String("config_id", configID))
	return nil
}

// ─── Validation helpers ────────────────────────────────────────────────────────

func validateTrackName(name string) error {
	if name == "" || len(name) > 255 {
		return fmt.Errorf("%w: name must be 1–255 characters", model.ErrBadRequest)
	}
	return nil
}

func validateOptionalInt(v *int, field string, min, max int) error {
	if v == nil {
		return nil
	}
	if *v < min || *v > max {
		return fmt.Errorf("%w: %s must be between %d and %d", model.ErrBadRequest, field, min, max)
	}
	return nil
}

func validateBounds(b *model.TrackBounds) error {
	if b == nil {
		return nil
	}
	if b.North < -90 || b.North > 90 || b.South < -90 || b.South > 90 {
		return fmt.Errorf("%w: latitude must be between -90 and 90", model.ErrBadRequest)
	}
	if b.East < -180 || b.East > 180 || b.West < -180 || b.West > 180 {
		return fmt.Errorf("%w: longitude must be between -180 and 180", model.ErrBadRequest)
	}
	if b.North <= b.South {
		return fmt.Errorf("%w: bounds north must be greater than south", model.ErrBadRequest)
	}
	if b.East <= b.West {
		return fmt.Errorf("%w: bounds east must be greater than west", model.ErrBadRequest)
	}
	return nil
}

func validateCenter(c *model.TrackCenter) error {
	if c == nil {
		return nil
	}
	if c.Lat < -90 || c.Lat > 90 {
		return fmt.Errorf("%w: center latitude must be between -90 and 90", model.ErrBadRequest)
	}
	if c.Lng < -180 || c.Lng > 180 {
		return fmt.Errorf("%w: center longitude must be between -180 and 180", model.ErrBadRequest)
	}
	return nil
}

func hasTrackUpdates(input model.UpdateTrackInput) bool {
	return input.Name != nil ||
		input.LengthM != nil ||
		input.AltitudeM != nil ||
		input.Country != nil ||
		input.Official != nil ||
		input.TrackType != nil ||
		input.Bounds != nil ||
		input.Center != nil ||
		input.Types != nil
}

func hasTrackConfigUpdates(input model.UpdateTrackConfigInput) bool {
	return input.Name != nil ||
		input.IsDefault != nil ||
		input.Official != nil ||
		input.Deleted != nil ||
		input.BridgeToGate != nil ||
		input.HillClimb != nil ||
		input.HillClimbWithoutStart != nil ||
		input.LengthM != nil ||
		input.StartLine != nil ||
		input.SplitLines != nil ||
		input.FinishLine != nil ||
		input.Corners != nil ||
		input.SampleDrivingLine != nil
}
