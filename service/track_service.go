package service

import (
	"context"

	"go.uber.org/zap"

	"perseus/model"
	"perseus/repository"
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
	if input.Name == "" {
		return nil, model.ErrBadRequest
	}

	track, err := s.repo.Create(ctx, input)
	if err != nil {
		s.log.Error("failed to create track", zap.Error(err))
		return nil, err
	}

	return track, nil
}

func (s *trackService) UpdateTrack(ctx context.Context, id string, input model.UpdateTrackInput) (*model.Track, error) {
	if id == "" {
		return nil, model.ErrBadRequest
	}

	if !hasTrackUpdates(input) {
		return nil, model.ErrBadRequest
	}

	track, err := s.repo.Update(ctx, id, input)
	if err != nil {
		return nil, err
	}

	return track, nil
}

func (s *trackService) DeleteTrack(ctx context.Context, id string) error {
	if id == "" {
		return model.ErrBadRequest
	}
	return s.repo.Delete(ctx, id)
}

func (s *trackService) GetTrack(ctx context.Context, id string) (*model.TrackWithConfigs, error) {
	if id == "" {
		return nil, model.ErrBadRequest
	}
	return s.repo.GetWithConfigs(ctx, id)
}

func (s *trackService) ListTracks(ctx context.Context, filters model.TrackQueryParams) ([]model.Track, error) {
	return s.repo.List(ctx, filters)
}

func (s *trackService) GetTrackConfigs(ctx context.Context, trackID string) ([]model.TrackConfig, error) {
	return s.repo.GetConfigs(ctx, trackID)
}

func (s *trackService) CreateTrackConfig(ctx context.Context, trackID string, input model.CreateTrackConfigInput) (*model.TrackConfig, error) {
	if trackID == "" {
		return nil, model.ErrBadRequest
	}

	config, err := s.repo.CreateConfig(ctx, trackID, input)
	if err != nil {
		return nil, err
	}

	return config, nil
}

func (s *trackService) UpdateTrackConfig(ctx context.Context, trackID, configID string, input model.UpdateTrackConfigInput) (*model.TrackConfig, error) {
	if trackID == "" || configID == "" {
		return nil, model.ErrBadRequest
	}

	if !hasTrackConfigUpdates(input) {
		return nil, model.ErrBadRequest
	}

	config, err := s.repo.UpdateConfig(ctx, trackID, configID, input)
	if err != nil {
		return nil, err
	}

	return config, nil
}

func (s *trackService) DeleteTrackConfig(ctx context.Context, trackID, configID string) error {
	if trackID == "" || configID == "" {
		return model.ErrBadRequest
	}

	return s.repo.DeleteConfig(ctx, trackID, configID)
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
