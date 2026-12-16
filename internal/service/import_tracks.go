package service

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"go.uber.org/zap"

	"perseus/internal/importer/racerender"
	"perseus/internal/model"
)

// resolveTrack decides which layout the recording is filed under.
//
// In order: a layout the caller named, an existing layout that fits, a new
// private layout on a track the catalog already has, and last a new private
// track. A recording is never refused for being somewhere unknown — a driver
// importing a day at a track we have never heard of should get their laps, and
// the track becomes theirs to name and share later.
//
// With opts.DryRun the same decision is made and reported but nothing is
// created, so a client can show "this will create a new track" before it does.
func (s *importService) resolveTrack(
	ctx context.Context,
	userID uuid.UUID,
	opts model.ImportOptions,
	rec *racerender.Recording,
	circuit RecordedCircuit,
	analysis *Circuit,
) (*uuid.UUID, model.ImportTrackResolution, []string, error) {
	if opts.TrackConfigID != nil {
		// Checked before any work, so a dry run and a real import agree and a
		// layout that is not the caller's is indistinguishable from one that
		// does not exist.
		visible, err := s.Tracks.ConfigVisibleTo(ctx, userID, *opts.TrackConfigID)
		if err != nil {
			return nil, model.ImportTrackResolution{}, nil, fmt.Errorf("check layout: %w", err)
		}
		if !visible {
			return nil, model.ImportTrackResolution{}, nil, model.ErrNotFound
		}
		return opts.TrackConfigID, model.ImportTrackResolution{
			Outcome: model.TrackOutcomeProvided, ConfigID: opts.TrackConfigID,
		}, nil, nil
	}

	none := model.ImportTrackResolution{Outcome: model.TrackOutcomeNone}
	if opts.SessionType != model.SessionTypeCircuit {
		// Hill climbs, drag runs and free drives are not timed around a lap, so
		// there is no layout to match or draw.
		return nil, none, nil, nil
	}
	if analysis == nil {
		return nil, none, []string{
			"no complete laps were found, so the session was stored without a track; " +
				"pass track_config_id to file it under one",
		}, nil
	}

	cands, err := s.Tracks.CandidateConfigsNear(ctx, userID, analysis.Reference.Lat, analysis.Reference.Lng, candidatePadDeg)
	if err != nil {
		return nil, none, nil, fmt.Errorf("find candidate layouts: %w", err)
	}
	matches := MatchLayouts(analysis, cands)

	if len(matches) > 0 && matches[0].Accepted {
		m := matches[0]
		return &m.Candidate.ID, matchedResolution(m, len(cands)), nil, nil
	}

	var warnings []string
	if len(analysis.Laps) < MinLapsForGeometry {
		warnings = append(warnings, fmt.Sprintf(
			"only %d complete laps: the new layout's driving line comes from one lap, not a median of several",
			len(analysis.Laps)))
	}

	nearest, onKnownTrack := NearestTrack(matches)
	layout := BuildLayout(circuit, analysis)
	if layout == nil {
		return nil, none, warnings, nil
	}

	if onKnownTrack {
		res := model.ImportTrackResolution{
			Outcome:    model.TrackOutcomeNewLayout,
			TrackID:    &nearest.Candidate.TrackID,
			TrackName:  nearest.Candidate.TrackName,
			ConfigName: layoutName(opts),
			Candidates: len(cands),
		}
		if opts.DryRun {
			return nil, res, warnings, nil
		}
		cfg, err := s.createLayout(ctx, userID, nearest.Candidate.TrackID.String(), layout, res.ConfigName, rec)
		if err != nil {
			return nil, none, nil, err
		}
		res.ConfigID, res.ConfigName = &cfg.ID, cfg.Name
		return &cfg.ID, res, warnings, nil
	}

	res := model.ImportTrackResolution{
		Outcome:    model.TrackOutcomeNewTrack,
		TrackName:  trackName(opts, analysis),
		ConfigName: layoutName(opts),
	}
	if opts.DryRun {
		return nil, res, warnings, nil
	}
	track, err := s.createTrack(ctx, userID, layout, res.TrackName, rec)
	if err != nil {
		return nil, none, nil, err
	}
	cfg, err := s.createLayout(ctx, userID, track.ID.String(), layout, res.ConfigName, rec)
	if err != nil {
		return nil, none, nil, err
	}
	res.TrackID, res.TrackName = &track.ID, track.Name
	res.ConfigID, res.ConfigName = &cfg.ID, cfg.Name
	return &cfg.ID, res, warnings, nil
}

func matchedResolution(m LayoutMatch, candidates int) model.ImportTrackResolution {
	start := m.StartDistM
	res := model.ImportTrackResolution{
		Outcome:       model.TrackOutcomeMatched,
		TrackID:       &m.Candidate.TrackID,
		TrackName:     m.Candidate.TrackName,
		ConfigID:      &m.Candidate.ID,
		ConfigName:    m.Candidate.Name,
		StartDistance: &start,
		Candidates:    candidates,
	}
	if m.LengthErrFrac >= 0 {
		pct := m.LengthErrFrac * 100
		res.LengthErrPct = &pct
	}
	return res
}

func trackName(opts model.ImportOptions, c *Circuit) string {
	if opts.TrackName != "" {
		return opts.TrackName
	}
	return fmt.Sprintf("Imported track (%.4f, %.4f)", c.Reference.Lat, c.Reference.Lng)
}

func layoutName(opts model.ImportOptions) string {
	if opts.ConfigName != "" {
		return opts.ConfigName
	}
	return "Imported layout"
}

// createTrack makes a private track. It goes through TrackService with
// isAdmin=false on purpose: an import must never be able to publish a track to
// every driver, however it is called.
func (s *importService) createTrack(ctx context.Context, userID uuid.UUID, l *NewLayout, name string, rec *racerender.Recording) (*model.Track, error) {
	lengthM := int(l.LengthM)
	car := model.TrackTypeCar
	build := func(n string) model.CreateTrackInput {
		return model.CreateTrackInput{
			Name:      n,
			LengthM:   &lengthM,
			TrackType: &car,
			Types:     model.TrackTypeList{car},
			Bounds:    &l.Bounds,
			Center:    &l.Center,
		}
	}
	track, err := s.TrackWriter.CreateTrack(ctx, userID, false, build(name))
	if errors.Is(err, model.ErrConflict) {
		// Same name already taken by this driver: it is a different place,
		// since an import at the same place would have matched it.
		track, err = s.TrackWriter.CreateTrack(ctx, userID, false, build(name+" "+rec.SHA256[:6]))
	}
	if err != nil {
		return nil, fmt.Errorf("create track: %w", err)
	}
	return track, nil
}

func (s *importService) createLayout(ctx context.Context, userID uuid.UUID, trackID string, l *NewLayout, name string, rec *racerender.Recording) (*model.TrackConfig, error) {
	in, err := l.ToConfigInput(name)
	if err != nil {
		return nil, fmt.Errorf("encode layout: %w", err)
	}
	cfg, err := s.TrackWriter.CreateTrackConfig(ctx, userID, false, trackID, in)
	if errors.Is(err, model.ErrConflict) {
		in.Name = name + " " + rec.SHA256[:6]
		cfg, err = s.TrackWriter.CreateTrackConfig(ctx, userID, false, trackID, in)
	}
	if err != nil {
		return nil, fmt.Errorf("create layout: %w", err)
	}
	s.Log.Info("import created layout",
		zap.String("config_id", cfg.ID.String()), zap.String("track_id", trackID))
	return cfg, nil
}
