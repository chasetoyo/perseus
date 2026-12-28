package service

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap"

	"perseus/internal/importer/racerender"
	"perseus/internal/importer/vbo"
	"perseus/internal/model"
	"perseus/internal/repository"
)

const (
	// importChunkSamples is how many samples go in each backfill request.
	// Small enough that one failed chunk is cheap to redo, large enough that a
	// two-hour session at 10Hz is a dozen requests rather than hundreds.
	importChunkSamples = 5000

	// importUploadPrefix namespaces upload ids made from file hashes, so one
	// can never collide with an id a client chose. Every format shares it: it is
	// stored on sessions, and isImported and the re-scoring migrations look for
	// it.
	importUploadPrefix = "racerender:"

	// candidatePadDeg widens the track bounds searched when looking for the
	// layouts a recording might belong to; see boundsPaddingDeg.
	candidatePadDeg = 0.003
)

// ImportService turns an uploaded telemetry file into a session in the app.
type ImportService interface {
	// ImportFile reads a RaceRender-format CSV or a VBO file, told apart by
	// content, works out which track layout it was driven on — creating a private track or layout when the
	// catalog has none that fits — and stores it as a historical session.
	//
	// Importing the same file twice returns the first session. Nothing is
	// written when opts.DryRun is set; AlreadyImported still says whether an
	// import would find an earlier one.
	ImportFile(ctx context.Context, userID uuid.UUID, opts model.ImportOptions, src io.Reader) (*model.ImportResult, error)
}

// importTracks is the slice of the track repository an import reads.
type importTracks interface {
	CandidateConfigsNear(ctx context.Context, callerID uuid.UUID, lat, lng, padDeg float64) ([]repository.ConfigCandidate, error)
	ConfigVisibleTo(ctx context.Context, callerID, configID uuid.UUID) (bool, error)
}

// importTrackWriter is the slice of TrackService an import writes through.
// Going through the service, not the repository, keeps its ownership and
// official-flag rules: an import can never create an official track.
type importTrackWriter interface {
	CreateTrack(ctx context.Context, callerID uuid.UUID, isAdmin bool, input model.CreateTrackInput) (*model.Track, error)
	CreateTrackConfig(ctx context.Context, callerID uuid.UUID, isAdmin bool, trackID string, input model.CreateTrackConfigInput) (*model.TrackConfig, error)
}

// importSessions finds a session an earlier upload already created.
type importSessions interface {
	FindSessionByUploadID(ctx context.Context, userID uuid.UUID, uploadID string) (*model.Session, error)
}

// importUploader stores a recording; the TelemetryService's backfill.
type importUploader interface {
	Backfill(ctx context.Context, userID uuid.UUID, input model.BackfillSessionInput) (*model.Session, error)
}

// ImportServiceDeps are the collaborators an ImportService is built from.
type ImportServiceDeps struct {
	Tracks      importTracks
	TrackWriter importTrackWriter
	Sessions    importSessions
	Uploader    importUploader
	Log         *zap.Logger
	// Now is the clock; nil means time.Now.
	Now func() time.Time
}

type importService struct {
	ImportServiceDeps
	gate importGate
}

const (
	// maxConcurrentImports is how many files are read at once. A file at every
	// limit takes about 200 MB while it is read, and the API runs in 512 MB.
	maxConcurrentImports = 2

	// importWait is how long an import waits for a place before it is refused.
	importWait = 15 * time.Second
	importPoll = 100 * time.Millisecond
)

// importGate limits how many imports run at once, and lets a driver hold only
// one of the places, so no one account can keep the rest out.
type importGate struct {
	mu      sync.Mutex
	running map[uuid.UUID]struct{}
}

// wait takes a place, or answers ErrBusy when none comes free within limit.
func (g *importGate) wait(ctx context.Context, userID uuid.UUID, limit time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	for !g.enter(userID) {
		select {
		case <-ctx.Done():
			return fmt.Errorf("too many imports are running: %w", model.ErrBusy)
		case <-time.After(importPoll):
		}
	}
	return nil
}

func (g *importGate) enter(userID uuid.UUID) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if _, busy := g.running[userID]; busy || len(g.running) >= maxConcurrentImports {
		return false
	}
	if g.running == nil {
		g.running = map[uuid.UUID]struct{}{}
	}
	g.running[userID] = struct{}{}
	return true
}

func (g *importGate) leave(userID uuid.UUID) {
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.running, userID)
}

// NewImportService constructs an ImportService.
func NewImportService(deps ImportServiceDeps) ImportService {
	if deps.Log == nil {
		deps.Log = zap.NewNop()
	}
	if deps.Now == nil {
		deps.Now = time.Now
	}
	return &importService{ImportServiceDeps: deps}
}

func (s *importService) ImportFile(ctx context.Context, userID uuid.UUID, opts model.ImportOptions, src io.Reader) (*model.ImportResult, error) {
	if opts.SessionType == "" {
		opts.SessionType = model.SessionTypeCircuit
	}
	if err := validateSessionType(opts.SessionType); err != nil {
		return nil, err
	}

	// Before the body is read, since reading it is what takes the memory.
	if err := s.gate.wait(ctx, userID, importWait); err != nil {
		return nil, err
	}
	defer s.gate.leave(userID)

	rec, err := parseRecording(src, racerender.Options{FileName: opts.FileName, Now: s.Now()})
	if err != nil {
		return nil, err
	}

	result := &model.ImportResult{DryRun: opts.DryRun, Warnings: rec.Warnings}
	uploadID := importUploadPrefix + rec.SHA256[:40]

	circuit := RecordedCircuit{Samples: rec.Samples}
	if rec.Meta.Finish != nil {
		circuit.Finish = &TimingPoint{
			Point:   model.GeoPoint{Lat: rec.Meta.Finish.Lat, Lng: rec.Meta.Finish.Lng},
			Heading: rec.Meta.Finish.Heading,
		}
	}
	for _, sp := range rec.Meta.Splits {
		circuit.Splits = append(circuit.Splits, TimingPoint{
			Point: model.GeoPoint{Lat: sp.Lat, Lng: sp.Lng}, Heading: sp.Heading,
		})
	}
	analysis := AnalyseCircuit(circuit)

	result.Recording = summarise(rec, analysis)

	existing, err := s.Sessions.FindSessionByUploadID(ctx, userID, uploadID)
	if err != nil && !errors.Is(err, model.ErrNotFound) {
		return nil, fmt.Errorf("look up earlier import: %w", err)
	}
	if existing != nil && existing.EndedAt != nil {
		result.AlreadyImported = true
		if !opts.DryRun {
			result.Session = existing
			result.Track = existingTrack(existing)
			return result, nil
		}
	}

	configID, track, warnings, err := s.resolveTrack(ctx, userID, opts, rec, circuit, analysis)
	if err != nil {
		return nil, err
	}
	result.Track = track
	result.Warnings = append(result.Warnings, warnings...)
	if opts.DryRun {
		return result, nil
	}

	sess, err := s.upload(ctx, userID, opts, rec, configID, uploadID)
	if err != nil {
		return nil, err
	}
	result.Session = sess
	return result, nil
}

// sniffBytes is enough of a file to tell its format by.
const sniffBytes = 512

func parseRecording(src io.Reader, opts racerender.Options) (*racerender.Recording, error) {
	r := bufio.NewReaderSize(src, sniffBytes)
	// A short or failed read is not judged here: the parser meets the same
	// error and reports it.
	head, _ := r.Peek(sniffBytes)
	// Archives, images and programs stop here. Nothing in this service unpacks
	// an upload, so a zip bomb is only ever its compressed bytes.
	if kind := http.DetectContentType(head); !strings.HasPrefix(kind, "text/") {
		return nil, fmt.Errorf("not a text file (%s): %w", kind, model.ErrBadRequest)
	}
	if vbo.Sniff(head) {
		return vbo.Parse(r, opts)
	}
	return racerender.Parse(r, opts)
}

func summarise(rec *racerender.Recording, c *Circuit) model.ImportRecordingSummary {
	laps := map[int]struct{}{}
	for _, s := range rec.Samples {
		laps[s.LapNumber] = struct{}{}
	}
	return model.ImportRecordingSummary{
		Source:     rec.Meta.Software,
		Vehicle:    rec.Meta.Vehicle,
		Samples:    len(rec.Samples),
		Skipped:    rec.SkippedRows,
		Laps:       len(laps),
		DurationS:  rec.EndedAt.Sub(rec.StartedAt).Seconds(),
		StartedAt:  rec.StartedAt,
		EndedAt:    rec.EndedAt,
		TimeSource: rec.TimeSource,
		SpeedUnit:  rec.SpeedUnit,
		OBDColumns: rec.OBDColumns,
		SHA256:     rec.SHA256,
	}
}

func existingTrack(sess *model.Session) model.ImportTrackResolution {
	if sess.TrackConfigID == nil {
		return model.ImportTrackResolution{Outcome: model.TrackOutcomeNone}
	}
	return model.ImportTrackResolution{Outcome: model.TrackOutcomeMatched, ConfigID: sess.TrackConfigID}
}

// upload sends the recording through backfill in chunks. The upload id makes
// every chunk and the whole request safe to repeat: a retry after a failure
// resumes where the last one stopped.
func (s *importService) upload(ctx context.Context, userID uuid.UUID, opts model.ImportOptions, rec *racerender.Recording, configID *uuid.UUID, uploadID string) (*model.Session, error) {
	var sess *model.Session
	total := len(rec.Samples)
	for index, from := 0, 0; from < total; index, from = index+1, from+importChunkSamples {
		to := min(from+importChunkSamples, total)
		final := to == total
		idx := index
		input := model.BackfillSessionInput{
			SessionType:   opts.SessionType,
			TrackConfigID: configID,
			VehicleID:     opts.VehicleID,
			StartedAt:     rec.StartedAt,
			EndedAt:       rec.EndedAt,
			UploadID:      &uploadID,
			ChunkIndex:    &idx,
			Final:         &final,
			Samples:       rec.Samples[from:to],
		}
		var err error
		if sess, err = s.Uploader.Backfill(ctx, userID, input); err != nil {
			return nil, fmt.Errorf("upload samples %d-%d of %d: %w", from, to, total, err)
		}
	}
	return sess, nil
}
