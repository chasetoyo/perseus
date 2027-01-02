package service

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"

	"perseus/internal/model"
	"perseus/internal/repository"
)

// SharedSessionService reads other drivers' sessions, and has no way to change
// one. Every method checks that the caller can open the session, each time it
// is called, so access that was taken away is gone at the next request.
type SharedSessionService interface {
	Feed(ctx context.Context, caller uuid.UUID, page model.PageParams) (*model.SharedSessionListResponse, error)
	DriverSessions(ctx context.Context, caller, driver uuid.UUID, page model.PageParams) (*model.SharedSessionListResponse, error)
	Session(ctx context.Context, caller, session uuid.UUID) (*model.SharedSessionResponse, error)

	// Summary returns nil while the session is still being analysed.
	Summary(ctx context.Context, caller, session uuid.UUID) (*model.SessionSummary, error)
	Laps(ctx context.Context, caller, session uuid.UUID) ([]model.Lap, error)
	Segments(ctx context.Context, caller, session uuid.UUID) (*model.SessionSegmentsResponse, error)
	Opportunities(ctx context.Context, caller, session uuid.UUID) (*model.SessionOpportunitiesResponse, error)
	Corners(ctx context.Context, caller, session uuid.UUID) (*model.SessionCornersResponse, error)
	Delta(ctx context.Context, caller, session uuid.UUID, params model.DeltaQueryParams) (*model.DeltaResponse, error)
	GG(ctx context.Context, caller, session uuid.UUID) (*model.GGResponse, error)
	Trace(ctx context.Context, caller, session uuid.UUID, params model.TraceQueryParams) (*model.TraceResponse, error)
	MultiTrace(ctx context.Context, caller, session uuid.UUID, params model.TraceQueryParams) (*model.MultiTraceResponse, error)
	Samples(ctx context.Context, caller, session uuid.UUID, hz int) (*model.SampleColumnsResponse, error)
}

// sharedSessionReads is the read half of TelemetryService, which is all this
// may touch.
type sharedSessionReads interface {
	GetSummary(ctx context.Context, sessionID uuid.UUID) (*model.SessionSummary, error)
	ListLaps(ctx context.Context, sessionID uuid.UUID) ([]model.Lap, error)
	GetSegments(ctx context.Context, sessionID uuid.UUID) (*model.SessionSegmentsResponse, error)
	GetOpportunities(ctx context.Context, sessionID uuid.UUID) (*model.SessionOpportunitiesResponse, error)
	GetCorners(ctx context.Context, sessionID uuid.UUID) (*model.SessionCornersResponse, error)
}

type sharedBriefs interface {
	ListSummaryBriefs(ctx context.Context, sessionIDs []uuid.UUID) ([]model.SessionSummaryBrief, error)
}

// SharedSessionServiceDeps groups the constructor's dependencies.
type SharedSessionServiceDeps struct {
	Sharing  repository.SharingRepository
	Briefs   sharedBriefs
	Reads    sharedSessionReads
	Delta    DeltaService
	Analysis AnalysisService
}

type sharedSessionService struct {
	sharing  repository.SharingRepository
	briefs   sharedBriefs
	reads    sharedSessionReads
	delta    DeltaService
	analysis AnalysisService
}

// NewSharedSessionService constructs a SharedSessionService.
func NewSharedSessionService(deps SharedSessionServiceDeps) SharedSessionService {
	return &sharedSessionService{
		sharing: deps.Sharing, briefs: deps.Briefs, reads: deps.Reads,
		delta: deps.Delta, analysis: deps.Analysis,
	}
}

func (s *sharedSessionService) Feed(ctx context.Context, caller uuid.UUID, page model.PageParams) (*model.SharedSessionListResponse, error) {
	page = page.Clamped()
	rows, total, err := s.sharing.Feed(ctx, caller, page)
	if err != nil {
		return nil, err
	}
	return s.page(ctx, rows, total, page)
}

func (s *sharedSessionService) DriverSessions(ctx context.Context, caller, driver uuid.UUID, page model.PageParams) (*model.SharedSessionListResponse, error) {
	if _, err := s.sharing.Driver(ctx, caller, driver); err != nil {
		return nil, err
	}
	page = page.Clamped()
	rows, total, err := s.sharing.DriverSessions(ctx, caller, driver, page)
	if err != nil {
		return nil, err
	}
	return s.page(ctx, rows, total, page)
}

func (s *sharedSessionService) page(ctx context.Context, rows []repository.SharedSessionRow, total int, page model.PageParams) (*model.SharedSessionListResponse, error) {
	sessions, layouts, err := s.present(ctx, rows)
	if err != nil {
		return nil, err
	}
	return &model.SharedSessionListResponse{
		Sessions: sessions, Layouts: layouts, Limit: page.Limit, Offset: page.Offset, TotalCount: total,
	}, nil
}

func (s *sharedSessionService) Session(ctx context.Context, caller, session uuid.UUID) (*model.SharedSessionResponse, error) {
	row, err := s.sharing.SharedSession(ctx, caller, session)
	if err != nil {
		return nil, err
	}
	sessions, layouts, err := s.present(ctx, []repository.SharedSessionRow{*row})
	if err != nil {
		return nil, err
	}
	out := &model.SharedSessionResponse{Session: sessions[0]}
	if len(layouts) > 0 {
		out.Layout = &layouts[0]
	}
	return out, nil
}

// present turns rows into what the caller may see, with the list figures and
// the layouts they were driven on.
func (s *sharedSessionService) present(ctx context.Context, rows []repository.SharedSessionRow) ([]model.SharedSession, []model.SharedLayout, error) {
	ids := make([]uuid.UUID, len(rows))
	seen := map[uuid.UUID]bool{}
	var layoutIDs []uuid.UUID
	for i, row := range rows {
		ids[i] = row.ID
		if id := row.TrackConfigID; id != nil && !seen[*id] {
			seen[*id] = true
			layoutIDs = append(layoutIDs, *id)
		}
	}
	briefs, err := s.briefs.ListSummaryBriefs(ctx, ids)
	if err != nil {
		return nil, nil, err
	}
	bySession := make(map[uuid.UUID]*model.SessionSummaryBrief, len(briefs))
	for i := range briefs {
		bySession[briefs[i].SessionID] = &briefs[i]
	}
	layouts, err := s.sharing.Layouts(ctx, layoutIDs)
	if err != nil {
		return nil, nil, err
	}
	out := make([]model.SharedSession, len(rows))
	for i, row := range rows {
		out[i] = model.SharedSession{
			ID:            row.ID,
			Driver:        row.Driver.Card(),
			TrackConfigID: row.TrackConfigID,
			SessionType:   row.SessionType,
			Status:        row.Status,
			StartedAt:     row.StartedAt,
			EndedAt:       row.EndedAt,
			SummaryStatus: row.SummaryStatus,
			SharedWithYou: row.SharedByName,
			Summary:       bySession[row.ID],
		}
	}
	return out, layouts, nil
}

// opened runs read once the caller is known to be able to open the session.
func opened[T any](ctx context.Context, s *sharedSessionService, caller, session uuid.UUID, read func(context.Context, uuid.UUID) (T, error)) (T, error) {
	if _, err := s.sharing.SharedSession(ctx, caller, session); err != nil {
		var none T
		return none, err
	}
	return read(ctx, session)
}

func (s *sharedSessionService) Summary(ctx context.Context, caller, session uuid.UUID) (*model.SessionSummary, error) {
	if _, err := s.sharing.SharedSession(ctx, caller, session); err != nil {
		return nil, err
	}
	summary, err := s.reads.GetSummary(ctx, session)
	if errors.Is(err, model.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	// The lap it was scored against can be from a session that isn't shared.
	out := *summary
	out.PaceReferenceMS = nil
	out.PaceReferenceSource = nil
	return &out, nil
}

func (s *sharedSessionService) Laps(ctx context.Context, caller, session uuid.UUID) ([]model.Lap, error) {
	return opened(ctx, s, caller, session, s.reads.ListLaps)
}

func (s *sharedSessionService) Segments(ctx context.Context, caller, session uuid.UUID) (*model.SessionSegmentsResponse, error) {
	return opened(ctx, s, caller, session, s.reads.GetSegments)
}

func (s *sharedSessionService) Opportunities(ctx context.Context, caller, session uuid.UUID) (*model.SessionOpportunitiesResponse, error) {
	return opened(ctx, s, caller, session, s.reads.GetOpportunities)
}

func (s *sharedSessionService) Corners(ctx context.Context, caller, session uuid.UUID) (*model.SessionCornersResponse, error) {
	return opened(ctx, s, caller, session, s.reads.GetCorners)
}

func (s *sharedSessionService) Delta(ctx context.Context, caller, session uuid.UUID, params model.DeltaQueryParams) (*model.DeltaResponse, error) {
	return opened(ctx, s, caller, session, func(ctx context.Context, id uuid.UUID) (*model.DeltaResponse, error) {
		// That lap, route and all, can be from a session that isn't shared.
		if params.Reference == model.DeltaSourcePersonalBest {
			return nil, fmt.Errorf("a shared session is only compared with its own laps: %w", model.ErrBadRequest)
		}
		return s.delta.GetDelta(ctx, id, params)
	})
}

func (s *sharedSessionService) GG(ctx context.Context, caller, session uuid.UUID) (*model.GGResponse, error) {
	return opened(ctx, s, caller, session, s.analysis.GetGG)
}

// openedRoute is opened for the reads that carry positions. Away from a track
// it leaves out where the drive started and ended.
func openedRoute[T any](ctx context.Context, s *sharedSessionService, caller, session uuid.UUID, read func(context.Context, uuid.UUID) (*T, error), hide func(hiddenAreas, *T) *T) (*T, error) {
	row, err := s.sharing.SharedSession(ctx, caller, session)
	if err != nil {
		return nil, err
	}
	out, err := read(ctx, session)
	if err != nil {
		return nil, err
	}
	if row.SessionType != model.SessionTypeFreeDrive && row.TrackConfigID != nil {
		return out, nil
	}
	ends, err := s.sharing.SessionEnds(ctx, session)
	if err != nil {
		return nil, err
	}
	return hide(newHiddenAreas(ends), out), nil
}

func (s *sharedSessionService) Trace(ctx context.Context, caller, session uuid.UUID, params model.TraceQueryParams) (*model.TraceResponse, error) {
	return openedRoute(ctx, s, caller, session, func(ctx context.Context, id uuid.UUID) (*model.TraceResponse, error) {
		return s.analysis.GetTrace(ctx, id, params)
	}, hiddenAreas.trace)
}

func (s *sharedSessionService) MultiTrace(ctx context.Context, caller, session uuid.UUID, params model.TraceQueryParams) (*model.MultiTraceResponse, error) {
	return openedRoute(ctx, s, caller, session, func(ctx context.Context, id uuid.UUID) (*model.MultiTraceResponse, error) {
		return s.analysis.GetMultiTrace(ctx, id, params)
	}, hiddenAreas.multiTrace)
}

func (s *sharedSessionService) Samples(ctx context.Context, caller, session uuid.UUID, hz int) (*model.SampleColumnsResponse, error) {
	return openedRoute(ctx, s, caller, session, func(ctx context.Context, id uuid.UUID) (*model.SampleColumnsResponse, error) {
		return s.analysis.GetSampleColumns(ctx, id, hz)
	}, hiddenAreas.columns)
}
