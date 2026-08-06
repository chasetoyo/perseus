package service

import (
	"context"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"go.uber.org/zap"

	"perseus/internal/model"
	"perseus/internal/repository"
)

// TrackService defines business logic related to tracks and configurations.
//
// Every method takes the caller's internal user UUID and, where a mutation
// or an official-only decision is at stake, whether the caller's Firebase
// token carries the admin claim. User-created tracks are visible only to
// their creator; official tracks are visible to everyone. Only the owner of
// a track (or an admin) may mutate it or its configs; an unowned track
// (NULL user_id — the seeded circuits, or a track orphaned by user
// deletion) can only be mutated by an admin.
type TrackService interface {
	CreateTrack(ctx context.Context, callerID uuid.UUID, isAdmin bool, input model.CreateTrackInput) (*model.Track, error)
	UpdateTrack(ctx context.Context, callerID uuid.UUID, isAdmin bool, id string, input model.UpdateTrackInput) (*model.Track, error)
	DeleteTrack(ctx context.Context, callerID uuid.UUID, isAdmin bool, id string) error
	GetTrack(ctx context.Context, callerID uuid.UUID, id string) (*model.TrackWithConfigs, error)
	ListTracks(ctx context.Context, callerID uuid.UUID, filters model.TrackQueryParams) ([]model.TrackWithConfigs, error)
	CreateTrackConfig(ctx context.Context, callerID uuid.UUID, isAdmin bool, trackID string, input model.CreateTrackConfigInput) (*model.TrackConfig, error)
	UpdateTrackConfig(ctx context.Context, callerID uuid.UUID, isAdmin bool, trackID, configID string, input model.UpdateTrackConfigInput) (*model.TrackConfig, error)
	DeleteTrackConfig(ctx context.Context, callerID uuid.UUID, isAdmin bool, trackID, configID string) error
}

type trackService struct {
	repo repository.TrackRepository
	log  *zap.Logger
}

// NewTrackService constructs a TrackService backed by a TrackRepository.
func NewTrackService(repo repository.TrackRepository, log *zap.Logger) TrackService {
	if log == nil {
		log = zap.NewNop()
	}
	return &trackService{repo: repo, log: log}
}

func (s *trackService) CreateTrack(ctx context.Context, callerID uuid.UUID, isAdmin bool, input model.CreateTrackInput) (*model.Track, error) {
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

	// Listing sorts official DESC, name ASC — a self-declared "official" user
	// track would outrank real circuits. Only an admin may set it.
	if !isAdmin {
		notOfficial := false
		input.Official = &notOfficial
	}

	track, err := s.repo.Create(ctx, callerID, input)
	if err != nil {
		s.log.Error("failed to create track", zap.String("name", input.Name), zap.Error(err))
		return nil, err
	}

	s.log.Info("track created", zap.String("track_id", track.ID.String()), zap.String("name", track.Name))
	return track, nil
}

func (s *trackService) UpdateTrack(ctx context.Context, callerID uuid.UUID, isAdmin bool, id string, input model.UpdateTrackInput) (*model.Track, error) {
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

	if err := s.authorizeTrackMutation(ctx, callerID, isAdmin, id); err != nil {
		if err != model.ErrNotFound && err != model.ErrForbidden {
			s.log.Error("failed to authorize track update", zap.String("track_id", id), zap.Error(err))
		}
		return nil, err
	}

	// Same reasoning as CreateTrack: only an admin may make a track official.
	if !isAdmin && input.Official != nil {
		notOfficial := false
		input.Official = &notOfficial
	}

	track, err := s.repo.Update(ctx, id, input)
	if err != nil {
		s.log.Error("failed to update track", zap.String("track_id", id), zap.Error(err))
		return nil, err
	}

	s.log.Info("track updated", zap.String("track_id", id))
	return track, nil
}

func (s *trackService) DeleteTrack(ctx context.Context, callerID uuid.UUID, isAdmin bool, id string) error {
	if id == "" {
		return model.ErrBadRequest
	}

	if err := s.authorizeTrackMutation(ctx, callerID, isAdmin, id); err != nil {
		if err != model.ErrNotFound && err != model.ErrForbidden {
			s.log.Error("failed to authorize track delete", zap.String("track_id", id), zap.Error(err))
		}
		return err
	}

	if err := s.repo.Delete(ctx, id); err != nil {
		s.log.Error("failed to delete track", zap.String("track_id", id), zap.Error(err))
		return err
	}

	s.log.Info("track deleted", zap.String("track_id", id))
	return nil
}

func (s *trackService) GetTrack(ctx context.Context, callerID uuid.UUID, id string) (*model.TrackWithConfigs, error) {
	if id == "" {
		return nil, model.ErrBadRequest
	}

	result, err := s.repo.GetWithConfigs(ctx, callerID, id)
	if err != nil {
		if err != model.ErrNotFound {
			s.log.Error("failed to get track", zap.String("track_id", id), zap.Error(err))
		}
		return nil, err
	}

	s.log.Debug("track retrieved", zap.String("track_id", id), zap.Int("config_count", len(result.Configs)))
	return result, nil
}

func (s *trackService) ListTracks(ctx context.Context, callerID uuid.UUID, filters model.TrackQueryParams) ([]model.TrackWithConfigs, error) {
	tracks, err := s.repo.ListWithConfigs(ctx, callerID, filters)
	if err != nil {
		s.log.Error("failed to list tracks", zap.Error(err))
		return nil, err
	}

	s.log.Debug("tracks listed", zap.Int("count", len(tracks)), zap.Int("limit", filters.Limit), zap.Int("offset", filters.Offset))
	return tracks, nil
}

func (s *trackService) CreateTrackConfig(ctx context.Context, callerID uuid.UUID, isAdmin bool, trackID string, input model.CreateTrackConfigInput) (*model.TrackConfig, error) {
	if trackID == "" {
		return nil, model.ErrBadRequest
	}
	input.Sanitize()
	if err := validateTrackName(input.Name); err != nil {
		return nil, err
	}

	// Deliberately not authorizeTrackMutation. A driver at a seeded circuit
	// that runs a layout the catalog does not carry has to be able to add it,
	// and they will never own that track. The layout is theirs — created_by
	// scopes who can see and edit it — so the only thing to check here is
	// that the track exists.
	ownerID, _, err := s.repo.Owner(ctx, trackID)
	if err != nil {
		if err != model.ErrNotFound {
			s.log.Error("failed to resolve track owner",
				zap.String("track_id", trackID), zap.Error(err))
		}
		return nil, err
	}

	isOwner := ownerID != nil && *ownerID == callerID

	// Same reasoning as CreateTrack: listing sorts official first, so only an
	// admin may declare a layout official.
	if !isAdmin && input.Official != nil {
		notOfficial := false
		input.Official = &notOfficial
	}
	// A private layout must not reorder a circuit for everyone else.
	if !isAdmin && !isOwner && input.IsDefault != nil {
		notDefault := false
		input.IsDefault = &notDefault
	}

	config, err := s.repo.CreateConfig(ctx, trackID, callerID, input)
	if err != nil {
		s.log.Error("failed to create track config", zap.String("track_id", trackID), zap.Error(err))
		return nil, err
	}

	s.log.Info("track config created", zap.String("config_id", config.ID.String()), zap.String("track_id", trackID))
	return config, nil
}

func (s *trackService) UpdateTrackConfig(ctx context.Context, callerID uuid.UUID, isAdmin bool, trackID, configID string, input model.UpdateTrackConfigInput) (*model.TrackConfig, error) {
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

	if err := s.authorizeConfigMutation(ctx, callerID, isAdmin, trackID, configID); err != nil {
		if err != model.ErrNotFound && err != model.ErrForbidden {
			s.log.Error("failed to authorize track config update", zap.String("track_id", trackID), zap.Error(err))
		}
		return nil, err
	}

	// Same reasoning as CreateTrackConfig: listing sorts official first, so
	// only an admin may declare a layout official.
	if !isAdmin && input.Official != nil {
		notOfficial := false
		input.Official = &notOfficial
	}
	// A private layout must not reorder a circuit for everyone else — only
	// the track's owner (or an admin) may set the default.
	ownerID, _, err := s.repo.Owner(ctx, trackID)
	if err != nil {
		return nil, err
	}
	if !isAdmin && (ownerID == nil || *ownerID != callerID) && input.IsDefault != nil {
		notDefault := false
		input.IsDefault = &notDefault
	}

	config, err := s.repo.UpdateConfig(ctx, trackID, configID, input)
	if err != nil {
		s.log.Error("failed to update track config", zap.String("config_id", configID), zap.Error(err))
		return nil, err
	}

	s.log.Info("track config updated", zap.String("config_id", configID))
	return config, nil
}

func (s *trackService) DeleteTrackConfig(ctx context.Context, callerID uuid.UUID, isAdmin bool, trackID, configID string) error {
	if trackID == "" || configID == "" {
		return model.ErrBadRequest
	}

	if err := s.authorizeConfigMutation(ctx, callerID, isAdmin, trackID, configID); err != nil {
		if err != model.ErrNotFound && err != model.ErrForbidden {
			s.log.Error("failed to authorize track config delete", zap.String("track_id", trackID), zap.Error(err))
		}
		return err
	}

	if err := s.repo.DeleteConfig(ctx, trackID, configID); err != nil {
		s.log.Error("failed to delete track config", zap.String("config_id", configID), zap.Error(err))
		return err
	}

	s.log.Info("track config deleted", zap.String("config_id", configID))
	return nil
}

// authorizeTrackMutation rejects a caller who may not mutate trackID or one
// of its configs. An admin may mutate anything. Otherwise the caller must be
// the track's owner — an unowned track (NULL user_id: the seeded circuits,
// or a track orphaned by its owner's deletion) can only be touched by an
// admin, never merely "nobody in particular".
func (s *trackService) authorizeTrackMutation(ctx context.Context, callerID uuid.UUID, isAdmin bool, trackID string) error {
	if isAdmin {
		// Still need to know the track exists so a bad ID surfaces as
		// ErrNotFound rather than falling through to a repo call that
		// no-ops on zero rows affected.
		if _, _, err := s.repo.Owner(ctx, trackID); err != nil {
			return err
		}
		return nil
	}

	ownerID, _, err := s.repo.Owner(ctx, trackID)
	if err != nil {
		return err
	}
	if ownerID == nil || *ownerID != callerID {
		return model.ErrForbidden
	}
	return nil
}

// authorizeConfigMutation rejects a caller who may not mutate one
// configuration. Unlike authorizeTrackMutation this asks about the config
// itself: a driver's private layout at a seeded circuit is theirs to edit,
// and a seeded layout is nobody's. The track's owner is granted too, so they
// still administer layouts on a track they created.
func (s *trackService) authorizeConfigMutation(ctx context.Context, callerID uuid.UUID, isAdmin bool, trackID, configID string) error {
	createdBy, _, err := s.repo.ConfigCreator(ctx, trackID, configID)
	if err != nil {
		return err
	}
	if isAdmin {
		return nil
	}
	if createdBy != nil && *createdBy == callerID {
		return nil
	}

	ownerID, _, err := s.repo.Owner(ctx, trackID)
	if err != nil {
		return err
	}
	if ownerID != nil && *ownerID == callerID {
		return nil
	}
	return model.ErrForbidden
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
