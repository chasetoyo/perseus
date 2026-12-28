package service

import (
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"perseus/internal/model"
	"perseus/internal/repository"
)

// ── fakes ────────────────────────────────────────────────────────────────────

type fakeImportTracks struct {
	cands     []repository.ConfigCandidate
	err       error
	invisible bool
}

func (f *fakeImportTracks) ConfigVisibleTo(context.Context, uuid.UUID, uuid.UUID) (bool, error) {
	return !f.invisible, nil
}

func (f *fakeImportTracks) CandidateConfigsNear(context.Context, uuid.UUID, float64, float64, float64) ([]repository.ConfigCandidate, error) {
	return f.cands, f.err
}

type fakeTrackWriter struct {
	tracks  []model.CreateTrackInput
	configs []model.CreateTrackConfigInput
	onTrack []string
	admin   []bool
}

func (f *fakeTrackWriter) CreateTrack(_ context.Context, _ uuid.UUID, isAdmin bool, in model.CreateTrackInput) (*model.Track, error) {
	f.tracks = append(f.tracks, in)
	f.admin = append(f.admin, isAdmin)
	return &model.Track{ID: uuid.New(), Name: in.Name}, nil
}

func (f *fakeTrackWriter) CreateTrackConfig(_ context.Context, _ uuid.UUID, isAdmin bool, trackID string, in model.CreateTrackConfigInput) (*model.TrackConfig, error) {
	f.configs = append(f.configs, in)
	f.onTrack = append(f.onTrack, trackID)
	f.admin = append(f.admin, isAdmin)
	return &model.TrackConfig{ID: uuid.New(), Name: in.Name}, nil
}

type fakeImportSessions struct{ found *model.Session }

func (f *fakeImportSessions) FindSessionByUploadID(context.Context, uuid.UUID, string) (*model.Session, error) {
	if f.found == nil {
		return nil, model.ErrNotFound
	}
	return f.found, nil
}

type fakeUploader struct{ calls []model.BackfillSessionInput }

func (f *fakeUploader) Backfill(_ context.Context, _ uuid.UUID, in model.BackfillSessionInput) (*model.Session, error) {
	f.calls = append(f.calls, in)
	return &model.Session{ID: uuid.New(), TrackConfigID: in.TrackConfigID}, nil
}

type importHarness struct {
	svc      ImportService
	tracks   *fakeImportTracks
	writer   *fakeTrackWriter
	sessions *fakeImportSessions
	uploader *fakeUploader
}

func newImportHarness() *importHarness {
	h := &importHarness{
		tracks: &fakeImportTracks{}, writer: &fakeTrackWriter{},
		sessions: &fakeImportSessions{}, uploader: &fakeUploader{},
	}
	h.svc = NewImportService(ImportServiceDeps{
		Tracks: h.tracks, TrackWriter: h.writer, Sessions: h.sessions, Uploader: h.uploader,
		Now: func() time.Time { return time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC) },
	})
	return h
}

// ovalCSV renders the synthetic oval as a TrackAddict-style file: an out-lap,
// six full laps and a cut-off lap, 10 Hz, with the finish point in the header.
func ovalCSV() string {
	path := ovalLap(ovalStraightM, ovalRadiusM, 400)
	finish := atMetres(0, -ovalRadiusM)

	var sb strings.Builder
	fmt.Fprintf(&sb, "# RaceRender Data: TrackAddict test\n# Vehicle: Test Car\n# End Point: %.7f, %.7f  @ -1.00 deg\n", finish.Lat, finish.Lng)
	sb.WriteString(`"Time","UTC Time","Lap","GPS_Update","Latitude","Longitude","Speed (MPH)"` + "\n")
	t := 0.0
	for _, s := range samplesFor(path, 6) {
		fmt.Fprintf(&sb, "%.3f,%.3f,%d,1,%.7f,%.7f,80.0\n", t, 1_780_000_000+t, s.LapNumber, s.Lat, s.Lng)
		t += 0.1
	}
	sb.WriteString("# Session End\n")
	return sb.String()
}

func importCSV(t *testing.T, h *importHarness, opts model.ImportOptions, csv string) *model.ImportResult {
	t.Helper()
	res, err := h.svc.ImportFile(context.Background(), uuid.New(), opts, strings.NewReader(csv))
	if err != nil {
		t.Fatalf("ImportFile: %v", err)
	}
	return res
}

// ── tests ────────────────────────────────────────────────────────────────────

func TestImportMatchesAnExistingLayout(t *testing.T) {
	h := newImportHarness()
	a, b := gateAt(0)
	full := candidate("Full", f32(ovalLengthM), lineJSON(a, b), nil)
	full.ID, full.TrackID = uuid.New(), uuid.New()
	h.tracks.cands = []repository.ConfigCandidate{full}

	res := importCSV(t, h, model.ImportOptions{}, ovalCSV())

	if res.Track.Outcome != model.TrackOutcomeMatched || *res.Track.ConfigID != full.ID {
		t.Fatalf("track = %+v, want matched to Full", res.Track)
	}
	if len(h.writer.tracks)+len(h.writer.configs) != 0 {
		t.Error("a matched import created a track or layout")
	}
	if got := h.uploader.calls[0].TrackConfigID; got == nil || *got != full.ID {
		t.Errorf("session filed under %v, want %v", got, full.ID)
	}
	if res.Session == nil || res.Recording.Laps != 8 || res.Recording.Samples == 0 {
		t.Errorf("summary = %+v", res.Recording)
	}
}

func TestImportAtAnUnknownPlaceCreatesAPrivateTrack(t *testing.T) {
	h := newImportHarness() // no candidates anywhere

	res := importCSV(t, h, model.ImportOptions{TrackName: "Backyard Kart Loop"}, ovalCSV())

	if res.Track.Outcome != model.TrackOutcomeNewTrack || res.Track.TrackName != "Backyard Kart Loop" {
		t.Fatalf("track = %+v", res.Track)
	}
	if len(h.writer.tracks) != 1 || len(h.writer.configs) != 1 {
		t.Fatalf("created %d tracks, %d layouts, want 1 and 1", len(h.writer.tracks), len(h.writer.configs))
	}
	for _, admin := range h.writer.admin {
		if admin {
			t.Error("an import created a track as admin; imports must never publish an official track")
		}
	}
	tr := h.writer.tracks[0]
	if tr.Bounds == nil || tr.Center == nil || tr.LengthM == nil || *tr.LengthM < 2000 {
		t.Errorf("new track = %+v, want bounds, center and a measured length", tr)
	}
	cfg := h.writer.configs[0]
	if cfg.StartLine == nil || cfg.SampleDrivingLine == nil || cfg.LengthM == nil {
		t.Errorf("new layout = %+v, want a start line, driving line and length", cfg)
	}
	if h.uploader.calls[0].TrackConfigID == nil {
		t.Error("session was not filed under the new layout")
	}
}

func TestImportOnAKnownTrackWithADifferentLayoutAddsALayout(t *testing.T) {
	h := newImportHarness()
	a, b := gateAt(0)
	short := candidate("Short", f32(1200), lineJSON(a, b), nil) // same gate, wrong length
	short.ID, short.TrackID = uuid.New(), uuid.New()
	h.tracks.cands = []repository.ConfigCandidate{short}

	res := importCSV(t, h, model.ImportOptions{}, ovalCSV())

	if res.Track.Outcome != model.TrackOutcomeNewLayout || *res.Track.TrackID != short.TrackID {
		t.Fatalf("track = %+v, want a new layout on the existing track", res.Track)
	}
	if len(h.writer.tracks) != 0 || len(h.writer.configs) != 1 || h.writer.onTrack[0] != short.TrackID.String() {
		t.Errorf("tracks=%d layouts=%d onTrack=%v", len(h.writer.tracks), len(h.writer.configs), h.writer.onTrack)
	}
}

func TestDryRunReportsTheDecisionAndWritesNothing(t *testing.T) {
	h := newImportHarness()

	res := importCSV(t, h, model.ImportOptions{DryRun: true}, ovalCSV())

	if res.Track.Outcome != model.TrackOutcomeNewTrack || !res.DryRun {
		t.Errorf("result = %+v", res)
	}
	if res.Session != nil || len(h.uploader.calls) != 0 || len(h.writer.tracks)+len(h.writer.configs) != 0 {
		t.Error("a dry run wrote something")
	}
}

func TestDryRunSaysTheFileWasAlreadyImported(t *testing.T) {
	h := newImportHarness()
	ended := time.Now()
	h.sessions.found = &model.Session{ID: uuid.New(), EndedAt: &ended}

	res := importCSV(t, h, model.ImportOptions{DryRun: true}, ovalCSV())

	if !res.AlreadyImported || res.Session != nil || res.Track.Outcome == "" {
		t.Errorf("result = %+v", res)
	}
}

// ovalVBO is ovalCSV's recording as a VBO file, which numbers no laps.
func ovalVBO() string {
	path := ovalLap(ovalStraightM, ovalRadiusM, 400)
	finish := atMetres(0, -ovalRadiusM)
	var sb strings.Builder
	sb.WriteString("File created on 01/06/2026 @ 10:00:00\n\n[laptiming]\n")
	fmt.Fprintf(&sb, "Start %+.6f %+.6f %+.6f %+.6f Start / Finish\n\n",
		-finish.Lng*60, finish.Lat*60, -finish.Lng*60, finish.Lat*60)
	sb.WriteString("[column names]\nsats time lat long velocity heading height\n\n[data]\n")
	for i, s := range samplesFor(path, 6) {
		at := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC).Add(time.Duration(i) * 100 * time.Millisecond)
		fmt.Fprintf(&sb, "010 %s %+.8f %+.8f 128.000 090.00 +00100.00\n",
			at.Format("150405.000"), s.Lat*60, -s.Lng*60)
	}
	return sb.String()
}

func TestImportReadsAVBOFile(t *testing.T) {
	h := newImportHarness()

	res := importCSV(t, h, model.ImportOptions{}, ovalVBO())

	if res.Recording.Source != "VBO" || res.Track.Outcome != model.TrackOutcomeNewTrack {
		t.Errorf("result = %+v", res)
	}
	if len(h.uploader.calls) == 0 {
		t.Error("nothing was stored")
	}
}

func TestReimportingTheSameFileReturnsTheFirstSession(t *testing.T) {
	h := newImportHarness()
	ended := time.Now()
	first := &model.Session{ID: uuid.New(), EndedAt: &ended}
	h.sessions.found = first

	res := importCSV(t, h, model.ImportOptions{}, ovalCSV())

	if !res.AlreadyImported || res.Session.ID != first.ID {
		t.Errorf("result = %+v, want the existing session", res)
	}
	if len(h.uploader.calls) != 0 || len(h.writer.tracks)+len(h.writer.configs) != 0 {
		t.Error("a repeat import did work")
	}
}

func TestAnInterruptedImportIsResumedNotSkipped(t *testing.T) {
	h := newImportHarness()
	h.sessions.found = &model.Session{ID: uuid.New()} // created, never finalised

	res := importCSV(t, h, model.ImportOptions{}, ovalCSV())

	if res.AlreadyImported || len(h.uploader.calls) == 0 {
		t.Error("an upload that never finished must be resumed")
	}
}

func TestImportChunksAndOnlyTheLastIsFinal(t *testing.T) {
	h := newImportHarness()
	importCSV(t, h, model.ImportOptions{}, ovalCSV())

	calls := h.uploader.calls
	if len(calls) < 2 {
		t.Fatalf("calls = %d, want the recording split into chunks", len(calls))
	}
	first := calls[0].UploadID
	for i, c := range calls {
		if *c.UploadID != *first || *c.ChunkIndex != i {
			t.Errorf("chunk %d: upload id %q index %d", i, *c.UploadID, *c.ChunkIndex)
		}
		if want := i == len(calls)-1; *c.Final != want {
			t.Errorf("chunk %d final = %v, want %v", i, *c.Final, want)
		}
		if len(c.Samples) > importChunkSamples {
			t.Errorf("chunk %d has %d samples", i, len(c.Samples))
		}
	}
	if !strings.HasPrefix(*first, importUploadPrefix) {
		t.Errorf("upload id %q is not namespaced", *first)
	}
}

func TestNamedLayoutSkipsMatchingEntirely(t *testing.T) {
	h := newImportHarness()
	id := uuid.New()

	res := importCSV(t, h, model.ImportOptions{TrackConfigID: &id}, ovalCSV())

	if res.Track.Outcome != model.TrackOutcomeProvided || *h.uploader.calls[0].TrackConfigID != id {
		t.Errorf("track = %+v", res.Track)
	}
	if len(h.writer.tracks)+len(h.writer.configs) != 0 {
		t.Error("created a track although the caller named one")
	}
}

func TestOnlyCircuitSessionsGetATrack(t *testing.T) {
	h := newImportHarness()

	res := importCSV(t, h, model.ImportOptions{SessionType: model.SessionTypeFreeDrive}, ovalCSV())

	if res.Track.Outcome != model.TrackOutcomeNone || h.uploader.calls[0].TrackConfigID != nil {
		t.Errorf("a free drive was filed under a track: %+v", res.Track)
	}
}

func TestRecordingWithNoCompleteLapStillImports(t *testing.T) {
	h := newImportHarness()
	csv := "Time,UTC Time,Lap,Latitude,Longitude\n0,1780000000,0,35.0,139.0\n1,1780000001,0,35.0001,139.0001\n"

	res := importCSV(t, h, model.ImportOptions{}, csv)

	if res.Track.Outcome != model.TrackOutcomeNone || res.Session == nil {
		t.Errorf("result = %+v, want the session stored with no track", res)
	}
	if len(res.Warnings) == 0 {
		t.Error("expected a warning that no laps were found")
	}
}

func TestUnreadableFileIsABadRequest(t *testing.T) {
	h := newImportHarness()
	_, err := h.svc.ImportFile(context.Background(), uuid.New(), model.ImportOptions{}, strings.NewReader("not,a,csv\n1,2,3\n"))
	if err == nil || !isBadRequest(err) {
		t.Errorf("err = %v, want ErrBadRequest", err)
	}
}

func TestBinaryFilesAreRefused(t *testing.T) {
	var zipped, gzipped bytes.Buffer
	zw := zip.NewWriter(&zipped)
	w, _ := zw.Create("day.csv")
	_, _ = w.Write([]byte(ovalCSV()))
	_ = zw.Close()
	gw := gzip.NewWriter(&gzipped)
	_, _ = gw.Write([]byte(ovalCSV()))
	_ = gw.Close()

	for name, content := range map[string]string{
		"zip": zipped.String(), "gzip": gzipped.String(), "pdf": "%PDF-1.7\n",
		"program": "\x7fELF\x02\x01\x01\x00", "utf-16": "T\x00i\x00m\x00e\x00",
	} {
		h := newImportHarness()
		_, err := h.svc.ImportFile(context.Background(), uuid.New(), model.ImportOptions{}, strings.NewReader(content))
		if err == nil || !isBadRequest(err) {
			t.Errorf("%s: err = %v, want ErrBadRequest", name, err)
		}
	}
}

func TestImportGateLetsADriverHoldOnePlace(t *testing.T) {
	var g importGate
	ctx := context.Background()
	a, b, c := uuid.New(), uuid.New(), uuid.New()

	if err := g.wait(ctx, a, time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if err := g.wait(ctx, a, time.Millisecond); !errors.Is(err, model.ErrBusy) {
		t.Errorf("a driver's second import: err = %v, want ErrBusy", err)
	}
	if err := g.wait(ctx, b, time.Millisecond); err != nil {
		t.Errorf("another driver: %v", err)
	}
	if err := g.wait(ctx, c, time.Millisecond); !errors.Is(err, model.ErrBusy) {
		t.Errorf("past the limit: err = %v, want ErrBusy", err)
	}
	go func() { time.Sleep(20 * time.Millisecond); g.leave(a) }()
	if err := g.wait(ctx, c, 5*time.Second); err != nil {
		t.Errorf("a place that came free: %v", err)
	}
}

func isBadRequest(err error) bool {
	for e := err; e != nil; {
		if e == model.ErrBadRequest {
			return true
		}
		u, ok := e.(interface{ Unwrap() error })
		if !ok {
			return false
		}
		e = u.Unwrap()
	}
	return false
}

func TestNamedLayoutTheCallerCannotSeeIsNotFound(t *testing.T) {
	h := newImportHarness()
	h.tracks.invisible = true
	id := uuid.New()

	_, err := h.svc.ImportFile(context.Background(), uuid.New(),
		model.ImportOptions{TrackConfigID: &id}, strings.NewReader(ovalCSV()))

	if !errors.Is(err, model.ErrNotFound) {
		t.Errorf("err = %v, want ErrNotFound for another driver's layout", err)
	}
	if len(h.uploader.calls) != 0 {
		t.Error("samples were uploaded against a layout the caller cannot see")
	}
}
