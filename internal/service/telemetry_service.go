package service

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap"

	"perseus/internal/model"
	"perseus/internal/repository"
)

// TelemetryService handles sample ingestion, backfill, and read operations.
type TelemetryService interface {
	IngestSamples(ctx context.Context, sessionID uuid.UUID, samples []model.IngestSampleInput) error
	Backfill(ctx context.Context, userID uuid.UUID, input model.BackfillSessionInput) (*model.Session, error)
	ListSamples(ctx context.Context, sessionID uuid.UUID, params model.TelemetryQueryParams) (*model.SampleListResponse, error)
	ListLaps(ctx context.Context, sessionID uuid.UUID) ([]model.Lap, error)
	ListSessions(ctx context.Context, userID uuid.UUID, params model.SessionQueryParams) (*model.SessionListResponse, error)
	ListSessionChanges(ctx context.Context, userID uuid.UUID, since *time.Time, cursor string) (*model.SessionChangesResponse, error)
	GetSessionByID(ctx context.Context, sessionID, userID uuid.UUID) (*model.Session, error)
	GetSummary(ctx context.Context, sessionID uuid.UUID) (*model.SessionSummary, error)
	ComputeSummary(ctx context.Context, sessionID uuid.UUID) (*model.SessionSummary, error)
	GetSegments(ctx context.Context, sessionID uuid.UUID) (*model.SessionSegmentsResponse, error)
	GetOpportunities(ctx context.Context, sessionID uuid.UUID) (*model.SessionOpportunitiesResponse, error)
	GetCorners(ctx context.Context, sessionID uuid.UUID) (*model.SessionCornersResponse, error)
	DeleteSession(ctx context.Context, sessionID, userID uuid.UUID) error
}

// progressRecorder is the slice of ProgressService this package needs: a
// deleted session may have held a personal best, and that best has to be
// re-derived from the laps that remain.
type progressRecorder interface {
	HandleSessionDeleted(ctx context.Context, sessionID uuid.UUID) error
}

// vehicleResolver is the slice of VehicleService this package needs to decide
// which car a session was run in. Declared narrowly here so telemetry depends
// on the one question it asks, not on the whole garage API.
type vehicleResolver interface {
	ResolveSessionVehicle(ctx context.Context, userID uuid.UUID, requested model.OptionalUUID) (*uuid.UUID, error)
}

type telemetryService struct {
	repo     repository.TelemetryRepository
	segments repository.SegmentRepository
	corners  repository.CornerRepository
	computer SummaryComputer
	queue    AnalysisQueue
	vehicles vehicleResolver
	progress progressRecorder
	log      *zap.Logger
}

// TelemetryServiceDeps are the collaborators a TelemetryService is built from.
//
// A struct rather than seven positional arguments: every one of them is
// optional in the sense that the service degrades rather than fails without it,
// so the list only grows, and a positional call site had already become a
// puzzle to read at the one place it appears.
type TelemetryServiceDeps struct {
	// Repo is the only required field.
	Repo repository.TelemetryRepository
	// Segments nil makes the segment and opportunity endpoints report
	// ErrNotImplemented; Corners nil does the same for corner metrics.
	Segments repository.SegmentRepository
	Corners  repository.CornerRepository
	// Computer nil makes ComputeSummary report ErrNotImplemented.
	Computer SummaryComputer
	// Queue nil leaves a finished upload unsummarised until its summary is
	// requested; in production it is the analysis job runner.
	Queue AnalysisQueue
	// Vehicles nil records every session without a vehicle.
	Vehicles vehicleResolver
	// Progress nil skips recomputing personal bests when a session is
	// deleted, which leaves a best pointing at a deleted session.
	Progress progressRecorder
	Log      *zap.Logger
}

// NewTelemetryService constructs a TelemetryService.
func NewTelemetryService(deps TelemetryServiceDeps) TelemetryService {
	log := deps.Log
	if log == nil {
		log = zap.NewNop()
	}
	return &telemetryService{
		repo:     deps.Repo,
		segments: deps.Segments,
		corners:  deps.Corners,
		computer: deps.Computer,
		queue:    deps.Queue,
		vehicles: deps.Vehicles,
		progress: deps.Progress,
		log:      log,
	}
}

// resolveVehicle asks the garage which vehicle this session belongs to,
// yielding no vehicle when the service was constructed without one.
func (s *telemetryService) resolveVehicle(ctx context.Context, userID uuid.UUID, requested model.OptionalUUID) (*uuid.UUID, error) {
	if s.vehicles == nil {
		return nil, nil
	}
	return s.vehicles.ResolveSessionVehicle(ctx, userID, requested)
}

func (s *telemetryService) IngestSamples(ctx context.Context, sessionID uuid.UUID, samples []model.IngestSampleInput) error {
	// A lap starts when its earliest sample was recorded, not when its first
	// sample happens to appear in the payload. Those coincide only for a
	// caller that already sorted the array, and an unsorted one used to
	// produce silently wrong lap durations with no error anywhere.
	lapStarts := earliestPerLap(samples)

	// Ensure a Lap row exists for every distinct lap_number in the batch.
	lapCache := map[int]*model.Lap{}
	for _, sample := range samples {
		if _, exists := lapCache[sample.LapNumber]; exists {
			continue
		}
		lap, err := s.repo.GetLapBySessionAndNumber(ctx, sessionID, sample.LapNumber)
		if err != nil {
			if !errors.Is(err, model.ErrNotFound) {
				return fmt.Errorf("get lap %d: %w", sample.LapNumber, err)
			}
			lap, err = s.repo.CreateLap(ctx, sessionID, sample.LapNumber, lapStarts[sample.LapNumber])
			if err != nil {
				return fmt.Errorf("create lap %d: %w", sample.LapNumber, err)
			}
		}
		lapCache[sample.LapNumber] = lap
	}

	rows, err := buildSampleRows(sessionID, samples, func(n int) *uuid.UUID {
		if lap := lapCache[n]; lap != nil {
			return &lap.ID
		}
		return nil
	})
	if err != nil {
		return err
	}
	return s.repo.BulkInsertSamples(ctx, rows)
}

// buildSampleRows maps wire samples to storage rows. lapID names the lap row
// for a lap number, or is nil when the caller does not have lap ids yet — the
// backfill path, where the repository creates the laps in the same transaction
// as the samples and fills them in.
func buildSampleRows(sessionID uuid.UUID, samples []model.IngestSampleInput, lapID func(lapNumber int) *uuid.UUID) ([]model.TelemetrySample, error) {
	rows := make([]model.TelemetrySample, len(samples))
	for i, inp := range samples {
		var id *uuid.UUID
		if lapID != nil {
			id = lapID(inp.LapNumber)
		}

		var obd *json.RawMessage
		if len(inp.OBD) > 0 {
			raw, err := json.Marshal(inp.OBD)
			if err != nil {
				return nil, fmt.Errorf("marshal obd: %w", err)
			}
			rm := json.RawMessage(raw)
			obd = &rm
		}

		lapNum := inp.LapNumber
		// v7 ids are time-ordered, so inserts append to the primary key index
		// instead of landing on random pages of it.
		id7, err := uuid.NewV7()
		if err != nil {
			return nil, fmt.Errorf("sample id: %w", err)
		}
		rows[i] = model.TelemetrySample{
			ID:         id7,
			SessionID:  sessionID,
			LapID:      id,
			ElapsedS:   inp.ElapsedS,
			LapNumber:  &lapNum,
			GPSUpdate:  inp.GPSUpdate,
			GPSDelayS:  inp.GPSDelayS,
			AccuracyM:  inp.AccuracyM,
			Lat:        inp.Lat,
			Lng:        inp.Lng,
			AltitudeM:  inp.AltitudeM,
			SpeedMPH:   inp.SpeedMPH,
			Heading:    inp.Heading,
			AccelX:     inp.AccelX,
			AccelY:     inp.AccelY,
			AccelZ:     inp.AccelZ,
			OBDUpdate:  inp.OBDUpdate,
			OBD:        obd,
			RecordedAt: inp.RecordedAt,
		}
	}
	return rows, nil
}

// Backfill uploads one chunk of a recorded session.
//
// With an upload id the call is idempotent: a repeat finds the original session
// and its already-landed chunks, so a client may retry freely after a timeout.
// A session the user deleted is not found again, so re-uploading that recording
// creates a new session; that is intended, not an oversight.
func (s *telemetryService) Backfill(ctx context.Context, userID uuid.UUID, input model.BackfillSessionInput) (*model.Session, error) {
	if err := validateSessionType(input.SessionType); err != nil {
		return nil, err
	}
	if input.EndedAt.Before(input.StartedAt) {
		return nil, fmt.Errorf("ended_at must be after started_at: %w", model.ErrBadRequest)
	}
	if len(input.Samples) == 0 {
		return nil, fmt.Errorf("samples must not be empty: %w", model.ErrBadRequest)
	}
	// Before anything is created: a bad sample must not leave a half-made session behind.
	if err := input.Validate(); err != nil {
		return nil, err
	}
	clientLaps, err := validateBackfillLaps(input.Laps)
	if err != nil {
		return nil, err
	}

	sess, err := s.resolveBackfillSession(ctx, userID, input)
	if err != nil {
		return nil, err
	}

	// Insert this chunk's samples exactly once. A retry after a timeout — the
	// one failure where the client cannot tell whether the request landed —
	// loses the race for the chunk row and skips straight to finalizing.
	//
	// The claim, the lap rows and the samples land in one transaction. Were the
	// claim its own commit, a request that died between it and the insert would
	// leave the chunk marked done with nothing behind it, and the retry would
	// report success for a session with no samples — after which the app
	// deletes its only copy of the drive.
	rows, err := buildSampleRows(sess.ID, input.Samples, nil)
	if err != nil {
		return nil, fmt.Errorf("build backfill samples: %w", err)
	}
	claimed, err := s.repo.IngestBackfillChunk(ctx, sess.ID, input.Chunk(), earliestPerLap(input.Samples), rows)
	if err != nil {
		return nil, fmt.Errorf("ingest backfill chunk: %w", err)
	}
	if !claimed {
		s.log.Info("backfill: chunk already ingested, skipping",
			zap.String("session_id", sess.ID.String()),
			zap.Int("chunk_index", input.Chunk()))
	}

	if !input.IsFinal() {
		return sess, nil
	}
	if err := s.finalizeBackfill(ctx, sess, input.EndedAt, clientLaps); err != nil {
		return nil, err
	}
	return sess, nil
}

// validateBackfillLaps checks client-supplied lap timing before any of it is
// trusted, and indexes what survives by lap number.
//
// Absent laps are not an error — an older client sends none and the
// sample-derived fallback applies — but present-and-wrong is an error rather
// than a silent fallback. A lap time that quietly disagrees with the one the
// driver watched at the track is the exact confusion this field exists to
// remove, and a bad duration does not stay in its own session: it writes a
// personal best and becomes the benchmark every later session is scored
// against.
func validateBackfillLaps(laps []model.BackfillLapInput) (map[int]model.BackfillLapInput, error) {
	if len(laps) == 0 {
		return nil, nil
	}

	byNumber := make(map[int]model.BackfillLapInput, len(laps))
	open, highest := -1, -1
	for _, l := range laps {
		switch {
		case l.LapNumber < 0:
			return nil, fmt.Errorf("lap_number %d is negative: %w", l.LapNumber, model.ErrBadRequest)
		case l.StartedAt.IsZero():
			return nil, fmt.Errorf("lap %d: started_at is required: %w", l.LapNumber, model.ErrBadRequest)
		}
		if _, duplicate := byNumber[l.LapNumber]; duplicate {
			return nil, fmt.Errorf("lap_number %d appears twice: %w", l.LapNumber, model.ErrBadRequest)
		}

		if l.EndedAt == nil {
			if l.DurationMS != nil {
				return nil, fmt.Errorf("lap %d: duration_ms without ended_at: %w", l.LapNumber, model.ErrBadRequest)
			}
			if open >= 0 {
				return nil, fmt.Errorf("laps %d and %d are both unclosed: %w", open, l.LapNumber, model.ErrBadRequest)
			}
			open = l.LapNumber
		} else {
			if l.EndedAt.Before(l.StartedAt) {
				return nil, fmt.Errorf("lap %d: ended_at precedes started_at: %w", l.LapNumber, model.ErrBadRequest)
			}
			if l.DurationMS != nil && *l.DurationMS <= 0 {
				return nil, fmt.Errorf("lap %d: duration_ms must be positive: %w", l.LapNumber, model.ErrBadRequest)
			}
		}

		if l.LapNumber > highest {
			highest = l.LapNumber
		}
		byNumber[l.LapNumber] = l
	}

	// An unclosed lap is the drive back to the pits, so it ends the session.
	// One in the middle means the client mislabelled a crossing, and taking it
	// at its word would drop a real lap out of the analysis with nothing to
	// show for it.
	if open >= 0 && open != highest {
		return nil, fmt.Errorf("lap %d is unclosed but is not the last lap: %w", open, model.ErrBadRequest)
	}
	return byNumber, nil
}

// resolveBackfillSession finds the session this upload belongs to, creating it
// on first sight.
//
// With an upload id the answer is exact, which is the whole point: the overlap
// check below cannot see historical sessions, so before upload ids a retried
// POST was indistinguishable from a second drive. Without one, the original
// overlap behaviour still applies so an older client keeps working.
func (s *telemetryService) resolveBackfillSession(ctx context.Context, userID uuid.UUID, input model.BackfillSessionInput) (*model.Session, error) {
	if input.UploadID != nil && *input.UploadID != "" {
		sess, err := s.repo.FindSessionByUploadID(ctx, userID, *input.UploadID)
		if err != nil && !errors.Is(err, model.ErrNotFound) {
			return nil, fmt.Errorf("find session by upload id: %w", err)
		}
		if sess != nil {
			return sess, nil
		}
		// Resolved only on the path that creates a session. A later chunk of
		// an upload already under way must not re-decide which car it was,
		// and a driver who promotes a different default mid-upload would
		// otherwise split one recording across two vehicles.
		vehicleID, err := s.resolveVehicle(ctx, userID, input.VehicleID)
		if err != nil {
			return nil, err
		}
		sess, err = s.repo.CreateBackfillSession(ctx, userID, input.TrackConfigID, vehicleID, input.SessionType, input.StartedAt, input.UploadID)
		if errors.Is(err, model.ErrConflict) {
			// A concurrent request with the same upload id created it between
			// our lookup and our insert. It is the same recording, so adopt it.
			sess, err = s.repo.FindSessionByUploadID(ctx, userID, *input.UploadID)
		}
		if err != nil {
			return nil, fmt.Errorf("create session: %w", err)
		}
		return sess, nil
	}

	sess, err := s.repo.FindOverlappingSession(ctx, userID, input.StartedAt, input.EndedAt)
	if err != nil && !errors.Is(err, model.ErrNotFound) {
		return nil, fmt.Errorf("find overlapping session: %w", err)
	}
	if sess != nil {
		return sess, nil
	}
	vehicleID, err := s.resolveVehicle(ctx, userID, input.VehicleID)
	if err != nil {
		return nil, err
	}
	sess, err = s.repo.CreateBackfillSession(ctx, userID, input.TrackConfigID, vehicleID, input.SessionType, input.StartedAt, nil)
	if err != nil {
		return nil, fmt.Errorf("create session: %w", err)
	}
	return sess, nil
}

// finalizeBackfill closes the session and its laps once the last chunk lands,
// then hands the summary off to be computed in the background.
func (s *telemetryService) finalizeBackfill(
	ctx context.Context,
	sess *model.Session,
	endedAt time.Time,
	clientLaps map[int]model.BackfillLapInput,
) error {
	// Never report success for a session that holds no samples. The app deletes
	// its local recording on a 2xx, so an empty session answered with success is
	// a drive lost for good. A 5xx makes it keep the recording and retry.
	stored, err := s.repo.LapBoundsBySessionID(ctx, sess.ID)
	if err != nil {
		return fmt.Errorf("check stored samples: %w", err)
	}
	if len(stored) == 0 {
		return fmt.Errorf("session %s has no stored samples after backfill", sess.ID)
	}

	if sess.EndedAt == nil {
		if err := s.repo.UpdateSession(ctx, sess.ID, model.SessionStatusHistorical, &endedAt); err != nil {
			return fmt.Errorf("set session ended_at: %w", err)
		}
		sess.EndedAt = &endedAt
	}

	if err := s.closeBackfilledLaps(ctx, sess, stored, clientLaps); err != nil {
		return fmt.Errorf("close backfill laps: %w", err)
	}

	// Enqueue rather than compute. Scoring a session means reading back every
	// sample just inserted, and holding the request open for it is what made a
	// large upload need a five-minute client timeout. The job is durable, so
	// it survives the instance stopping before it runs; a client that polls
	// before it finishes sees summary_status pending, which it already handles.
	if s.queue != nil {
		if err := s.queue.EnqueueSummary(ctx, sess.UserID, sess.ID); err != nil {
			s.log.Error("backfill: enqueue summary failed",
				zap.String("session_id", sess.ID.String()), zap.Error(err))
			// Non-fatal: the session and its samples are persisted, and the
			// summary endpoint enqueues it on the first read.
		}
	}
	return nil
}

// earliestPerLap returns the minimum RecordedAt for each lap_number present.
func earliestPerLap(samples []model.IngestSampleInput) map[int]time.Time {
	starts := make(map[int]time.Time, 4)
	for _, sample := range samples {
		if t, ok := starts[sample.LapNumber]; !ok || sample.RecordedAt.Before(t) {
			starts[sample.LapNumber] = sample.RecordedAt
		}
	}
	return starts
}

// closeBackfilledLaps writes each lap's timing so ended_at and duration_ms are
// populated without waiting on the sweeper.
//
// The device's own timing wins wherever it sent some: it detected the
// finish-line crossings at full GPS rate, which is both more precise than
// anything recoverable from the samples and the number the driver already saw.
// It is also the only way a lap of more than one sample can arrive unclosed,
// since a lap derived from its own samples looks complete.
//
// The fallback for a lap the client did not describe comes from bounds, read
// from the samples already stored rather than the request body: a lap spanning a chunk boundary
// has half its samples in an earlier request, and asking the database is the
// only way to see both halves. It also makes the result independent of the
// order samples arrived in.
func (s *telemetryService) closeBackfilledLaps(
	ctx context.Context,
	sess *model.Session,
	bounds map[int]model.LapBounds,
	clientLaps map[int]model.BackfillLapInput,
) error {
	laps, err := s.repo.ListLapsBySessionID(ctx, sess.ID)
	if err != nil {
		return fmt.Errorf("list laps: %w", err)
	}

	// An upload id means this session exists only because of this upload, so
	// its laps are ours to rewrite. Without one we may have appended into a
	// session recorded live, where an already-closed lap was timed by the
	// session manager and must not be second-guessed here.
	ownsSession := sess.UploadID != nil

	timed := make([]model.Lap, 0, len(laps))
	for _, lap := range laps {
		if lap.EndedAt != nil && !ownsSession {
			continue
		}
		if client, ok := clientLaps[lap.LapNumber]; ok {
			endedAt, durationMS := client.Timing()
			timed = append(timed, model.Lap{ID: lap.ID, StartedAt: client.StartedAt, EndedAt: endedAt, DurationMS: durationMS})
			continue
		}
		b, ok := bounds[lap.LapNumber]
		if !ok {
			continue
		}
		// A recording that stops just past the line leaves a last lap of one
		// sample. It has no time, so it stays unclosed rather than taking 0 ms.
		if !b.EndedAt.After(b.StartedAt) {
			timed = append(timed, model.Lap{ID: lap.ID, StartedAt: b.StartedAt})
			continue
		}
		endedAt := b.EndedAt
		durationMS := int(math.Round(float64(b.EndedAt.Sub(b.StartedAt).Microseconds()) / 1000))
		timed = append(timed, model.Lap{ID: lap.ID, StartedAt: b.StartedAt, EndedAt: &endedAt, DurationMS: &durationMS})
	}
	if err := s.repo.SetLapTimings(ctx, timed); err != nil {
		return fmt.Errorf("set lap timings: %w", err)
	}
	return nil
}

func (s *telemetryService) ListSamples(ctx context.Context, sessionID uuid.UUID, params model.TelemetryQueryParams) (*model.SampleListResponse, error) {
	if params.Offset < 0 {
		params.Offset = 0
	}
	if params.Limit <= 0 {
		params.Limit = 100
	}
	if params.Limit > 1000 {
		params.Limit = 1000
	}

	samples, total, err := s.repo.ListSamples(ctx, sessionID, params)
	if err != nil {
		return nil, fmt.Errorf("list samples: %w", err)
	}
	return &model.SampleListResponse{
		Samples:    samples,
		SessionID:  sessionID,
		Limit:      params.Limit,
		Offset:     params.Offset,
		TotalCount: total,
	}, nil
}

func (s *telemetryService) ListLaps(ctx context.Context, sessionID uuid.UUID) ([]model.Lap, error) {
	laps, err := s.repo.ListLapsBySessionID(ctx, sessionID)
	if err != nil {
		return nil, fmt.Errorf("list laps: %w", err)
	}
	return laps, nil
}

func (s *telemetryService) ListSessions(ctx context.Context, userID uuid.UUID, params model.SessionQueryParams) (*model.SessionListResponse, error) {
	if params.Limit <= 0 {
		params.Limit = 20
	}
	if params.Limit > 100 {
		params.Limit = 100
	}
	// A negative OFFSET is a Postgres error, which would surface as a 500.
	if params.Offset < 0 {
		params.Offset = 0
	}

	sessions, total, err := s.repo.ListSessionsByUserID(ctx, userID, params)
	if err != nil {
		return nil, fmt.Errorf("list sessions: %w", err)
	}
	if err := s.attachBriefs(ctx, sessions); err != nil {
		return nil, err
	}
	return &model.SessionListResponse{
		Sessions:   sessions,
		Limit:      params.Limit,
		Offset:     params.Offset,
		TotalCount: total,
	}, nil
}

func (s *telemetryService) GetSessionByID(ctx context.Context, sessionID, userID uuid.UUID) (*model.Session, error) {
	sess, err := s.repo.GetSessionByID(ctx, sessionID)
	if errors.Is(err, model.ErrNotFound) {
		return nil, model.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get session: %w", err)
	}
	if sess.UserID != userID {
		return nil, model.ErrNotFound
	}
	return sess, nil
}

// DeleteSession soft-deletes a session and re-derives any personal best it
// held.
//
// Recompute rather than cascade, as the plan requires. Cascading would silently
// erase a driver's personal best at a track because they tidied up one session,
// leaving them with no benchmark where they still hold the second-quickest lap
// they ever drove there — and, through the Pace reference ladder, changing the
// score of every session that follows.
//
// The repository re-elects the bests in the same transaction as the delete, so
// a best can no longer outlive its session. The progress hook below is kept for
// whatever else a deletion should trigger; for bests it now finds nothing left
// to do, and its failure still does not fail a delete that succeeded.
func (s *telemetryService) DeleteSession(ctx context.Context, sessionID, userID uuid.UUID) error {
	// First ensure the session exists and is owned by the user.
	_, err := s.GetSessionByID(ctx, sessionID, userID)
	if err != nil {
		return err
	}
	if err := s.repo.DeleteSession(ctx, sessionID); err != nil {
		return err
	}

	if s.progress != nil {
		if err := s.progress.HandleSessionDeleted(ctx, sessionID); err != nil {
			s.log.Error("recompute personal bests after delete failed",
				zap.String("session_id", sessionID.String()), zap.Error(err))
		}
	}
	// The delete enqueued a re-score of the layout in its own transaction.
	if s.queue != nil {
		s.queue.Wake()
	}
	return nil
}

func (s *telemetryService) GetSummary(ctx context.Context, sessionID uuid.UUID) (*model.SessionSummary, error) {
	summary, err := s.repo.GetSummaryBySessionID(ctx, sessionID)
	if errors.Is(err, model.ErrNotFound) {
		return nil, model.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get summary: %w", err)
	}
	return summary, nil
}

func (s *telemetryService) ComputeSummary(ctx context.Context, sessionID uuid.UUID) (*model.SessionSummary, error) {
	if s.computer == nil {
		return nil, fmt.Errorf("compute summary: %w", model.ErrNotImplemented)
	}
	if err := s.computer.Compute(ctx, sessionID); err != nil {
		return nil, fmt.Errorf("compute summary: %w", err)
	}
	return s.GetSummary(ctx, sessionID)
}

// GetSegments returns the session's lap × segment matrix.
//
// A session with no stored segments is not an error: most track configs carry
// no split lines or corners, and the honest answer is an empty matrix with a
// zero segment count rather than a 404 the client has to special-case.
func (s *telemetryService) GetSegments(ctx context.Context, sessionID uuid.UUID) (*model.SessionSegmentsResponse, error) {
	if s.segments == nil {
		return nil, fmt.Errorf("get segments: %w", model.ErrNotImplemented)
	}

	segments, err := s.segments.ListSegmentsBySessionID(ctx, sessionID)
	if err != nil {
		return nil, fmt.Errorf("get segments: %w", err)
	}

	out := &model.SessionSegmentsResponse{SessionID: sessionID, Segments: segments}
	if out.Segments == nil {
		out.Segments = []model.LapSegment{}
	}

	// The count and provenance live on the summary because they describe the
	// segmentation, not any one row. A session whose summary has not been
	// computed yet simply reports neither.
	if summary, err := s.repo.GetSummaryBySessionID(ctx, sessionID); err == nil {
		if summary.SegmentCount != nil {
			out.SegmentCount = *summary.SegmentCount
		}
		if summary.SegmentSource != nil {
			out.SegmentSource = *summary.SegmentSource
		}
	} else if !errors.Is(err, model.ErrNotFound) {
		return nil, fmt.Errorf("get segments summary: %w", err)
	}

	return out, nil
}

// GetOpportunities returns the ranked list of where the driver is losing time.
//
// The ranking is computed on read rather than stored. It is a pure function of
// the segments already persisted and costs a sort over a few hundred rows, so
// storing it would buy nothing and add a second thing to invalidate when a
// session is recomputed.
func (s *telemetryService) GetOpportunities(ctx context.Context, sessionID uuid.UUID) (*model.SessionOpportunitiesResponse, error) {
	if s.segments == nil {
		return nil, fmt.Errorf("get opportunities: %w", model.ErrNotImplemented)
	}

	segments, err := s.segments.ListSegmentsBySessionID(ctx, sessionID)
	if err != nil {
		return nil, fmt.Errorf("get opportunities: %w", err)
	}
	laps, err := s.repo.ListLapsBySessionID(ctx, sessionID)
	if err != nil {
		return nil, fmt.Errorf("get opportunities laps: %w", err)
	}

	out := &model.SessionOpportunitiesResponse{
		SessionID:     sessionID,
		Opportunities: RankOpportunities(segments, laps, DefaultSegmentComputerParams()),
	}
	if out.Opportunities == nil {
		out.Opportunities = []model.SegmentOpportunity{}
	}

	if summary, err := s.repo.GetSummaryBySessionID(ctx, sessionID); err == nil {
		out.TheoreticalBestMS = summary.TheoreticalBestMS
		out.BestLapMS = summary.BestLapMS
		if summary.CleanLapCount != nil {
			out.CleanLapCount = *summary.CleanLapCount
		}
		if summary.SegmentSource != nil {
			out.SegmentSource = *summary.SegmentSource
		}
	} else if !errors.Is(err, model.ErrNotFound) {
		return nil, fmt.Errorf("get opportunities summary: %w", err)
	}

	return out, nil
}

// GetCorners returns the session's lap × corner matrix and the per-corner
// ranking that makes it actionable.
//
// Like the segment matrix, an empty result is not an error: most track configs
// carry no corners, and the honest answer is an empty matrix with a zero corner
// count rather than a 404 the client has to special-case.
//
// The ranking is computed on read for the same reason the opportunities ranking
// is: it is a pure function of the rows already persisted, so storing it would
// buy nothing and add a second thing to invalidate on recompute.
func (s *telemetryService) GetCorners(ctx context.Context, sessionID uuid.UUID) (*model.SessionCornersResponse, error) {
	if s.corners == nil {
		return nil, fmt.Errorf("get corners: %w", model.ErrNotImplemented)
	}

	corners, err := s.corners.ListCornersBySessionID(ctx, sessionID)
	if err != nil {
		return nil, fmt.Errorf("get corners: %w", err)
	}
	laps, err := s.repo.ListLapsBySessionID(ctx, sessionID)
	if err != nil {
		return nil, fmt.Errorf("get corners laps: %w", err)
	}

	out := &model.SessionCornersResponse{
		SessionID: sessionID,
		Corners:   corners,
		Summaries: RankCorners(corners, laps, DefaultCornerComputerParams()),
	}
	if out.Corners == nil {
		out.Corners = []model.LapCorner{}
	}
	if out.Summaries == nil {
		out.Summaries = []model.CornerSummary{}
	}

	// The count lives on the summary because it describes the configuration,
	// not any one row. A session whose summary has not been computed yet
	// simply reports zero.
	if summary, err := s.repo.GetSummaryBySessionID(ctx, sessionID); err == nil {
		if summary.CornerCount != nil {
			out.CornerCount = *summary.CornerCount
		}
	} else if !errors.Is(err, model.ErrNotFound) {
		return nil, fmt.Errorf("get corners summary: %w", err)
	}

	return out, nil
}

// ─── Validation helpers ────────────────────────────────────────────────────────

func validateSessionType(t model.SessionType) error {
	if !t.IsValid() {
		return fmt.Errorf("%w: unsupported session_type %q", model.ErrBadRequest, t)
	}
	return nil
}

// changeOverlap is how far before the client's since the feed looks. A
// transaction stamps updated_at when it starts and becomes visible when it
// commits, so a sync that ran in between would otherwise step past a row that
// lands a moment later. Re-sending a row is harmless; missing one is not.
const changeOverlap = time.Minute

const (
	// changesPageSize is how many sessions one feed response carries.
	changesPageSize = 200
	// maxFeedDeletions is how many deleted ids the first page will carry. They
	// are bare ids, so this is generous; past it a rebuild is the cheaper way.
	maxFeedDeletions = 10000
)

// feedCursor is where one walk of the feed resumes. It carries the walk's
// ServerTime so every page reports the same one: the client saves it as its
// next since, and a row that changes while the pages are being read has to land
// after it.
type feedCursor struct {
	ServerTime time.Time `json:"s"`
	UpdatedAt  time.Time `json:"u"`
	ID         uuid.UUID `json:"i"`
}

func (c feedCursor) encode() string {
	raw, _ := json.Marshal(c) // fixed-shape struct; cannot fail
	return base64.RawURLEncoding.EncodeToString(raw)
}

func decodeFeedCursor(s string) (feedCursor, error) {
	var c feedCursor
	raw, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil || json.Unmarshal(raw, &c) != nil || c.ServerTime.IsZero() {
		return feedCursor{}, fmt.Errorf("%w: invalid cursor", model.ErrBadRequest)
	}
	return c, nil
}

// ListSessionChanges is the incremental half of session sync: what was
// created, changed or deleted since the client's last sync. A device that
// deleted a session, or whose sessions were re-scored by a job, shows up here
// for every other device signed in to the account.
//
// The server keeps no record of who synced when. since is the ServerTime this
// returned last time, handed back by the client; cursor, when set, continues
// the walk that since started.
func (s *telemetryService) ListSessionChanges(ctx context.Context, userID uuid.UUID, since *time.Time, cursor string) (*model.SessionChangesResponse, error) {
	now := time.Now().UTC()
	resp := &model.SessionChangesResponse{
		ServerTime: now,
		Sessions:   []model.Session{},
		DeletedIDs: []uuid.UUID{},
	}

	var (
		from      time.Time
		afterID   uuid.UUID
		firstPage = cursor == ""
	)
	if firstPage {
		// No since, one older than deletions are kept for, or one from the
		// future all mean the same thing: this server cannot say what the
		// client missed.
		if since == nil || since.Before(now.Add(-model.SessionDeletionRetention)) || since.After(now) {
			resp.ResyncRequired = true
			return resp, nil
		}
		from = since.Add(-changeOverlap)
	} else {
		c, err := decodeFeedCursor(cursor)
		if err != nil {
			return nil, err
		}
		resp.ServerTime, from, afterID = c.ServerTime, c.UpdatedAt, c.ID
	}

	if firstPage {
		deleted, err := s.repo.ListSessionDeletions(ctx, userID, from, maxFeedDeletions+1)
		if err != nil {
			return nil, fmt.Errorf("list session changes: %w", err)
		}
		if len(deleted) > maxFeedDeletions {
			resp.ResyncRequired = true
			return resp, nil
		}
		if len(deleted) > 0 {
			resp.DeletedIDs = deleted
		}
	}

	rows, err := s.repo.ListSessionChanges(ctx, userID, from, afterID, changesPageSize+1)
	if err != nil {
		return nil, fmt.Errorf("list session changes: %w", err)
	}
	if len(rows) > changesPageSize {
		rows = rows[:changesPageSize]
		last := rows[len(rows)-1]
		resp.NextCursor = feedCursor{ServerTime: resp.ServerTime, UpdatedAt: last.UpdatedAt, ID: last.ID}.encode()
	}
	if len(rows) > 0 {
		resp.Sessions = rows
	}
	if err := s.attachBriefs(ctx, resp.Sessions); err != nil {
		return nil, err
	}
	return resp, nil
}

// attachBriefs joins each session's summary brief in place.
func (s *telemetryService) attachBriefs(ctx context.Context, sessions []model.Session) error {
	ids := make([]uuid.UUID, 0, len(sessions))
	for _, sess := range sessions {
		ids = append(ids, sess.ID)
	}
	briefs, err := s.repo.ListSummaryBriefs(ctx, ids)
	if err != nil {
		return err
	}
	byID := make(map[uuid.UUID]*model.SessionSummaryBrief, len(briefs))
	for i := range briefs {
		byID[briefs[i].SessionID] = &briefs[i]
	}
	for i := range sessions {
		sessions[i].Summary = byID[sessions[i].ID]
	}
	return nil
}
