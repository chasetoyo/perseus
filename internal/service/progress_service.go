package service

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"go.uber.org/zap"

	"perseus/internal/model"
	"perseus/internal/repository"
	"perseus/internal/service/scoring"
)

// ProgressService maintains personal bests and answers "am I getting faster".
//
// It serves two readers that look unrelated and are not. The app reads it for
// progression — "1.2s faster at Laguna than in May" is the retention feature,
// and one the OEM tools structurally cannot match because they are
// single-session file browsers. The scorer reads it for the Pace reference
// ladder, because the only fair benchmark for a lap time is the same driver's
// own history at the same configuration.
type ProgressService interface {
	// RecordSessionBests promotes a session's quickest clean lap to a personal
	// best where it beats the stored one. A no-op for a session with no clean
	// lap, no track configuration, or no laps at all.
	RecordSessionBests(ctx context.Context, sess *model.Session, laps []model.Lap) error

	// ResolvePaceReference walks the reference ladder for one session,
	// returning nil when no rung hits — the honest state of a first-ever visit
	// to a track.
	ResolvePaceReference(ctx context.Context, sess *model.Session, p scoring.Params) *scoring.Reference

	// HandleSessionDeleted recomputes any personal best the session held.
	HandleSessionDeleted(ctx context.Context, sessionID uuid.UUID) error

	// ListBests returns every personal best the driver holds, newest first.
	ListBests(ctx context.Context, userID uuid.UUID) (*model.PersonalBestListResponse, error)

	// GetProgress returns the driver's session-by-session history at one
	// configuration. filterVehicle false means every vehicle; true with a nil
	// vehicleID means sessions recorded without one.
	GetProgress(ctx context.Context, userID, trackConfigID uuid.UUID, vehicleID *uuid.UUID, filterVehicle bool) (*model.ProgressResponse, error)
}

// vehicleLookup is the slice of the garage this package needs: the current
// session's power-to-weight, for scaling a reference set in another car.
type vehicleLookup interface {
	GetVehicle(ctx context.Context, userID, vehicleID uuid.UUID) (*model.Vehicle, error)
}

type progressService struct {
	repo     repository.ProgressRepository
	vehicles vehicleLookup
	log      *zap.Logger
}

// NewProgressService constructs a ProgressService.
// vehicles may be nil, in which case rung 2 of the Pace ladder — scaling a
// reference from another car — is unavailable and the ladder falls through.
func NewProgressService(repo repository.ProgressRepository, vehicles vehicleLookup, log *zap.Logger) ProgressService {
	if log == nil {
		log = zap.NewNop()
	}
	return &progressService{repo: repo, vehicles: vehicles, log: log}
}

// RecordSessionBests writes the session's quickest clean lap as a personal best.
//
// Clean only, and that is the reason F8 depends on F2: a best set on a
// traffic-shortened lap is worse than no best, because it becomes a benchmark
// the driver can never legitimately beat and a Pace reference every future
// session at this configuration is scored against.
func (s *progressService) RecordSessionBests(ctx context.Context, sess *model.Session, laps []model.Lap) error {
	if sess == nil || sess.TrackConfigID == nil {
		return nil
	}

	var best *model.Lap
	for i := range laps {
		l := &laps[i]
		if !l.IsClean() || l.DurationMS == nil || *l.DurationMS <= 0 {
			continue
		}
		if best == nil || *l.DurationMS < *best.DurationMS {
			best = l
		}
	}
	if best == nil {
		return nil
	}

	achievedAt := sess.StartedAt
	if best.EndedAt != nil {
		achievedAt = *best.EndedAt
	}

	_, err := s.repo.UpsertPersonalBest(ctx, model.PersonalBest{
		ID:            uuid.New(),
		UserID:        sess.UserID,
		TrackConfigID: *sess.TrackConfigID,
		VehicleID:     sess.VehicleID,
		LapID:         best.ID,
		SessionID:     sess.ID,
		DurationMS:    *best.DurationMS,
		AchievedAt:    achievedAt,
	})
	if err != nil {
		return fmt.Errorf("record session bests: %w", err)
	}
	return nil
}

// ResolvePaceReference walks the reference ladder, first match winning. Every
// rung reads only sessions that started before this one, so a session is
// measured against what the driver had already done, and re-scoring it later
// gives the same answer unless that history itself changed.
//
//  1. The driver's own best clean lap at this configuration in this same
//     vehicle. No assumptions in it at all.
//  2. Their best at this configuration in a different vehicle, adjusted for the
//     power-to-weight difference. An estimate, and labelled as one so the app
//     can present it with the caveat it deserves.
//  3. Nothing — Pace is null and the overall re-weights without it.
//
// The plan's third rung, anonymous population percentiles, was cut with track
// leaderboards. It is the gap that leaves a first-ever visit to a track with no
// Pace score, and is worth revisiting once there is enough data for it.
//
// Every failure here degrades to nil rather than to an error: a session must
// still be scored on its other three sub-scores when the benchmark lookup
// fails, exactly as it is when no benchmark exists.
func (s *progressService) ResolvePaceReference(ctx context.Context, sess *model.Session, p scoring.Params) *scoring.Reference {
	if sess == nil || sess.TrackConfigID == nil {
		return nil
	}

	bests, err := s.repo.ListConfigBestsBefore(ctx, sess.UserID, *sess.TrackConfigID, sess.ID, sess.StartedAt)
	if err != nil {
		s.log.Warn("resolve pace reference failed",
			zap.String("session_id", sess.ID.String()), zap.Error(err))
		return nil
	}
	if len(bests) == 0 {
		return nil
	}

	// Rung 1: the same vehicle, including the "no vehicle" category, which is
	// a real category rather than a wildcard — a lap in an unknown car is not
	// comparable to one in a known car.
	for _, b := range bests {
		if sameVehicle(b.VehicleID, sess.VehicleID) {
			return &scoring.Reference{
				DurationMS: b.DurationMS,
				Source:     model.PaceReferencePersonalBestVehicle,
			}
		}
	}

	// Rung 2: another vehicle, scaled. Needs power-to-weight for both cars,
	// and a session recorded without a vehicle has none by definition.
	currentPTW, ok := s.currentPowerToWeight(ctx, sess)
	if !ok {
		return nil
	}
	for _, b := range bests {
		referencePTW, ok := scoring.PowerToWeight(b.Horsepower, b.WeightLbs)
		if !ok {
			continue
		}
		scaled, ok := scoring.ScaleReference(b.DurationMS, referencePTW, currentPTW, p)
		if !ok {
			continue
		}
		return &scoring.Reference{
			DurationMS: scaled,
			Source:     model.PaceReferencePersonalBestScaled,
		}
	}

	return nil
}

// currentPowerToWeight looks up the session's own vehicle. Reports false
// whenever the figure would have to be guessed — no garage service, no vehicle
// on the session, or a vehicle whose horsepower or weight the driver has not
// filled in. A guessed power-to-weight silently moves the benchmark every other
// number on the summary is measured against.
func (s *progressService) currentPowerToWeight(ctx context.Context, sess *model.Session) (float64, bool) {
	if s.vehicles == nil || sess.VehicleID == nil {
		return 0, false
	}
	vehicle, err := s.vehicles.GetVehicle(ctx, sess.UserID, *sess.VehicleID)
	if err != nil {
		if !errors.Is(err, model.ErrNotFound) {
			s.log.Warn("pace reference vehicle lookup failed",
				zap.String("session_id", sess.ID.String()), zap.Error(err))
		}
		return 0, false
	}
	return scoring.PowerToWeight(vehicle.Horsepower, vehicle.WeightLbs)
}

func (s *progressService) HandleSessionDeleted(ctx context.Context, sessionID uuid.UUID) error {
	if err := s.repo.RecomputePersonalBestsForSession(ctx, sessionID); err != nil {
		return fmt.Errorf("handle session deleted: %w", err)
	}
	return nil
}

func (s *progressService) ListBests(ctx context.Context, userID uuid.UUID) (*model.PersonalBestListResponse, error) {
	bests, err := s.repo.ListPersonalBests(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("list bests: %w", err)
	}
	if bests == nil {
		bests = []model.PersonalBestDetail{}
	}
	return &model.PersonalBestListResponse{Bests: bests}, nil
}

// GetProgress assembles the driver's history at one configuration.
//
// ImprovementMS compares the first session to the last rather than to the
// personal best, because the question is "am I faster than I used to be", not
// "how close am I to my best day". Both are null for a single session, where
// there is no progression to report and a zero would read as "no improvement"
// rather than "not yet measurable".
func (s *progressService) GetProgress(ctx context.Context, userID, trackConfigID uuid.UUID, vehicleID *uuid.UUID, filterVehicle bool) (*model.ProgressResponse, error) {
	points, err := s.repo.ListProgress(ctx, userID, trackConfigID, vehicleID, filterVehicle)
	if err != nil {
		return nil, fmt.Errorf("get progress: %w", err)
	}

	out := &model.ProgressResponse{
		TrackConfigID: trackConfigID,
		Points:        points,
	}
	if filterVehicle {
		out.VehicleID = vehicleID
	}
	if out.Points == nil {
		out.Points = []model.ProgressPoint{}
	}
	if len(points) == 0 {
		return out, nil
	}

	best := points[0].BestLapMS
	for _, p := range points[1:] {
		if p.BestLapMS < best {
			best = p.BestLapMS
		}
	}
	out.PersonalBestMS = &best

	if len(points) >= 2 {
		improvement := points[0].BestLapMS - points[len(points)-1].BestLapMS
		out.ImprovementMS = &improvement
	}
	return out, nil
}

// sameVehicle compares two optional vehicles, treating "no vehicle" as a value
// that matches itself rather than as unknown.
func sameVehicle(a, b *uuid.UUID) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}
