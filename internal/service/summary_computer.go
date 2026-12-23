package service

import (
	"context"
	"fmt"
	"math"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap"

	"perseus/internal/model"
	"perseus/internal/service/scoring"
)

const (
	// mphPerMS converts metres per second to miles per hour.
	mphPerMS = 2.2369362920544

	// maxDistanceGapS bounds the elapsed gap between two fixes that may be
	// treated as consecutive when accumulating ground distance. Across a
	// longer gap the straight line between two points is not the path the car
	// took, and believing it would credit a pit stop as a lap of the circuit.
	maxDistanceGapS = 5.0
)

// SummaryComputer handles distributed async dispatch and synchronous
// computation of session summaries.
// SummaryComputer runs the analysis pipeline for one session. It is called by
// the analysis job runner, never from a request: requests enqueue a job.
type SummaryComputer interface {
	Compute(ctx context.Context, sessionID uuid.UUID) error
}

// summaryRepository is the subset of TelemetryRepository needed here.
type summaryRepository interface {
	GetSessionByID(ctx context.Context, id uuid.UUID) (*model.Session, error)
	GetSummaryBySessionID(ctx context.Context, sessionID uuid.UUID) (*model.SessionSummary, error)
	UpsertSummary(ctx context.Context, summary *model.SessionSummary) error
	GetAllSamplesForSession(ctx context.Context, sessionID uuid.UUID) ([]model.TelemetrySample, error)
	ListLapsBySessionID(ctx context.Context, sessionID uuid.UUID) ([]model.Lap, error)
	UpdateLapQualities(ctx context.Context, laps []model.Lap) error
	SetLapTimings(ctx context.Context, laps []model.Lap) error
	UpdateSampleDistances(ctx context.Context, samples []model.TelemetrySample) error
	RescaleSessionAccel(ctx context.Context, sessionID uuid.UUID, factor float64) error
	UpdateSessionFrameAlignment(ctx context.Context, sessionID uuid.UUID, rotationRad, confidence *float64) error
	GetConfigGeometryForSession(ctx context.Context, sessionID uuid.UUID) (*model.ConfigGeometry, error)
}

// summarySegmentRepository is the subset of SegmentRepository needed here.
type summarySegmentRepository interface {
	ReplaceSegmentsForSession(ctx context.Context, sessionID uuid.UUID, segments []model.LapSegment) error
}

// summaryCornerRepository is the subset of CornerRepository needed here.
type summaryCornerRepository interface {
	ReplaceCornersForSession(ctx context.Context, sessionID uuid.UUID, corners []model.LapCorner) error
}

// summaryProgressService is the subset of ProgressService needed here: the
// benchmark Pace is scored against, and the record this session may set.
type summaryProgressService interface {
	RecordSessionBests(ctx context.Context, sess *model.Session, laps []model.Lap) error
	ResolvePaceReference(ctx context.Context, sess *model.Session, p scoring.Params) *scoring.Reference
}

// summaryRedisClient is the subset of go-redis needed here.
type summaryComputer struct {
	repo     summaryRepository
	segments summarySegmentRepository
	corners  summaryCornerRepository
	progress summaryProgressService
	params   AnalysisParams
	log      *zap.Logger
}

// NewSummaryComputer constructs a SummaryComputer.
//
// segments, corners and progress may each be nil, in which case that stage is
// skipped: no theoretical best, no corner metrics, no Pace reference and no
// personal bests respectively. Every one of them is an optional refinement of a
// summary that is worth producing without it, and a session missing one must
// still be scored on the rest.
func NewSummaryComputer(
	repo summaryRepository,
	segments summarySegmentRepository,
	corners summaryCornerRepository,
	progress summaryProgressService,
	log *zap.Logger,
) SummaryComputer {
	if log == nil {
		log = zap.NewNop()
	}
	return &summaryComputer{
		repo:     repo,
		segments: segments,
		corners:  corners,
		progress: progress,
		params:   DefaultAnalysisParams(),
		log:      log,
	}
}

// Compute runs the full analysis pipeline for one session and persists it.
//
// The order is a dependency chain, not a preference. Frame alignment comes
// first because everything derived from acceleration is wrong in a rotated
// frame. Distance mapping is independent of it but must precede anything
// positional. Classification uses the mapped, aligned samples.
//
// Segment timing then runs before classification is finalised, which looks
// backwards and is not: segments are timed for every lap regardless of quality,
// and their times are what let the classifier tell a lap held up in two corners
// from a lap driven badly everywhere. So laps are classified crudely, timed,
// re-judged against those times, and only then persisted and scored.
//
// Corner metrics and scoring both consume the final classification. Personal
// bests are recorded last, after the Pace reference has already been resolved,
// so that a session can never be scored against a benchmark it set itself.
//
// Each stage degrades rather than fails: a session with no driving line is
// still classified and scored, one with no split lines or corners is scored
// without segments, one whose frame cannot be fitted is scored on the raw axes
// with the failure recorded. Never fail the summary — a session with partial
// analysis is far better than a session with none.
func (c *summaryComputer) Compute(ctx context.Context, sessionID uuid.UUID) error {
	laps, err := c.repo.ListLapsBySessionID(ctx, sessionID)
	if err != nil {
		return fmt.Errorf("list laps: %w", err)
	}
	samples, err := c.repo.GetAllSamplesForSession(ctx, sessionID)
	if err != nil {
		return fmt.Errorf("get samples: %w", err)
	}

	if err := c.correctAccelScale(ctx, sessionID, samples); err != nil {
		return err
	}

	sess := c.loadSession(ctx, sessionID)
	geom := c.loadGeometry(ctx, sessionID)

	laps, unseen := c.timeLaps(ctx, sess, laps, samples, geom)

	aligned := c.alignFrame(ctx, sessionID, samples)
	mapper := c.mapDistances(ctx, sessionID, samples, geom)

	samplesByLap := GroupSamplesByLap(samples)
	layoutM := 0.0
	if mapper != nil {
		layoutM = mapper.LengthM()
	}
	laps = ClassifyLaps(laps, samplesByLap, layoutM, c.params.Classifier)
	rejectUnseenLaps(laps, unseen, c.params.Segment)

	plan, segments := c.computeSegments(ctx, sessionID, laps, samplesByLap, geom, mapper)
	laps = RefineLapQualities(laps, segments, c.params.Classifier)
	c.persistLapQualities(ctx, sessionID, laps)

	cornerPlan, _ := c.computeCorners(ctx, sessionID, laps, samplesByLap, geom, mapper)

	summary := computeSessionSummary(summaryInputs{
		sessionID:   sessionID,
		sessionType: sessionTypeOf(sess),
		laps:        laps,
		samples:     samples,
		aligned:     aligned,
		segments:    segments,
		plan:        plan,
		cornerCount: cornerPlan.Count(),
		reference:   c.paceReference(ctx, sess),
		params:      c.params,
	})
	if err := c.repo.UpsertSummary(ctx, summary); err != nil {
		return fmt.Errorf("upsert summary: %w", err)
	}

	c.recordBests(ctx, sess, laps)
	return nil
}

// timeLaps re-times the laps of an imported file; see timeImportedLaps. The
// times come from the samples alone, so a recompute lands on the same ones. Laps
// the app recorded are returned as they are.
func (c *summaryComputer) timeLaps(ctx context.Context, sess *model.Session, laps []model.Lap, samples []model.TelemetrySample, geom model.ConfigGeometry) ([]model.Lap, map[int]bool) {
	if !isImported(sess) {
		return laps, nil
	}
	line, hasLine := lineOf(geom.StartLine)
	timed, unseen := timeImportedLaps(laps, samples, line, hasLine, c.params.Segment)
	if err := c.repo.SetLapTimings(ctx, timed); err != nil {
		c.log.Warn("persist lap timings failed",
			zap.String("session_id", sess.ID.String()), zap.Error(err))
	}
	return timed, unseen
}

// sessionTypeOf returns the session's type, or "" when the session could not be
// loaded. An unknown type is scored as before rather than silently dropped.
func sessionTypeOf(sess *model.Session) model.SessionType {
	if sess == nil {
		return ""
	}
	return sess.SessionType
}

// loadSession fetches the session itself, which scoring needs for the driver,
// the configuration and the vehicle. A failure costs the Pace reference and the
// personal best, both of which the summary can be produced without.
func (c *summaryComputer) loadSession(ctx context.Context, sessionID uuid.UUID) *model.Session {
	sess, err := c.repo.GetSessionByID(ctx, sessionID)
	if err != nil {
		c.log.Warn("load session for summary failed",
			zap.String("session_id", sessionID.String()), zap.Error(err))
		return nil
	}
	return sess
}

// loadGeometry fetches the config's geometry once for the stages that need it.
// A failure is logged and treated as "no geometry", which costs distance
// mapping, segments and corners but still yields a summary.
func (c *summaryComputer) loadGeometry(ctx context.Context, sessionID uuid.UUID) model.ConfigGeometry {
	geom, err := c.repo.GetConfigGeometryForSession(ctx, sessionID)
	if err != nil {
		c.log.Warn("load config geometry failed",
			zap.String("session_id", sessionID.String()), zap.Error(err))
		return model.ConfigGeometry{}
	}
	if geom == nil {
		return model.ConfigGeometry{}
	}
	return *geom
}

// correctAccelScale puts the session's acceleration in G, in memory and on disk,
// when the recording stored it in another unit. Unlike the other stages this one
// fails the job, which is retried: carrying on would publish a summary that
// disagrees with the stored samples every other endpoint reads.
func (c *summaryComputer) correctAccelScale(ctx context.Context, sessionID uuid.UUID, samples []model.TelemetrySample) error {
	factor := AccelScale(samples, c.params.Frame)
	if factor == 1 {
		return nil
	}
	if err := c.repo.RescaleSessionAccel(ctx, sessionID, factor); err != nil {
		return fmt.Errorf("correct accel scale: %w", err)
	}
	for i := range samples {
		samples[i].AccelX *= factor
		samples[i].AccelY *= factor
		samples[i].AccelZ *= factor
	}
	c.log.Info("corrected accelerometer scale",
		zap.String("session_id", sessionID.String()), zap.Float64("factor", factor))
	return nil
}

// alignFrame derives the accelerometer rotation, applies it to samples in
// memory, and records it on the session. A failed fit leaves the samples in
// the device frame and stores nulls, which is the honest record. Reports
// whether the samples are now in the vehicle frame.
func (c *summaryComputer) alignFrame(ctx context.Context, sessionID uuid.UUID, samples []model.TelemetrySample) bool {
	alignment := AlignFrame(samples, c.params.Frame)

	var rotation, confidence *float64
	if alignment.OK {
		alignment.Apply(samples)
		rotation, confidence = &alignment.ThetaRad, &alignment.Confidence
		c.log.Debug("frame alignment applied",
			zap.String("session_id", sessionID.String()),
			zap.Float64("rotation_rad", alignment.ThetaRad),
			zap.Float64("confidence", alignment.Confidence))
	} else {
		c.log.Debug("frame alignment skipped",
			zap.String("session_id", sessionID.String()),
			zap.String("reason", alignment.Reason),
			zap.Int("samples", alignment.SampleCount))
	}

	if err := c.repo.UpdateSessionFrameAlignment(ctx, sessionID, rotation, confidence); err != nil {
		c.log.Warn("persist frame alignment failed",
			zap.String("session_id", sessionID.String()), zap.Error(err))
	}
	return alignment.OK
}

// mapDistances projects samples onto the config's racing line and persists the
// arc lengths. A session with no config, no driving line, or a line too short
// to describe a lap simply keeps null distances.
//
// Returns the mapper so segmentation and corner windows can reuse it: the same
// resampled line that places samples along the lap is what places the
// boundaries and apexes, and building it three times would be both wasteful and
// a way for the three to disagree. Returns nil when there is no usable line.
func (c *summaryComputer) mapDistances(ctx context.Context, sessionID uuid.UUID, samples []model.TelemetrySample, geom model.ConfigGeometry) *DistanceMapper {
	line := LapLine(geom)
	mapper := NewDistanceMapper(line, c.params.Distance)
	if mapper == nil {
		c.log.Debug("distance mapping skipped: no usable driving line",
			zap.String("session_id", sessionID.String()))
		return nil
	}

	placed := mapper.MapSession(samples)
	if err := c.repo.UpdateSampleDistances(ctx, samples); err != nil {
		c.log.Warn("persist sample distances failed",
			zap.String("session_id", sessionID.String()), zap.Error(err))
		return mapper
	}
	c.log.Debug("distance mapping complete",
		zap.String("session_id", sessionID.String()),
		zap.Int("placed", placed), zap.Int("total", len(samples)))
	return mapper
}

// computeSegments divides the lap and times every lap through it, persisting
// the result. Returns the plan and the segments so classification refinement
// and the summary can use them without a round trip.
//
// A session with no segment geometry returns nothing and still clears any
// previously stored segments: recomputing against a config that lost its splits
// must not leave the old segmentation behind claiming to describe this session.
func (c *summaryComputer) computeSegments(ctx context.Context, sessionID uuid.UUID, laps []model.Lap, samplesByLap map[int][]model.TelemetrySample, geom model.ConfigGeometry, mapper *DistanceMapper) (*SegmentPlan, []model.LapSegment) {
	if c.segments == nil {
		return nil, nil
	}

	plan := DeriveSegmentPlan(geom, mapper, c.params.Segment)
	if plan == nil {
		c.log.Debug("segmentation skipped: no split lines or corners",
			zap.String("session_id", sessionID.String()))
	}

	segments := ComputeSessionSegments(sessionID, laps, samplesByLap, plan, c.params.Segment)
	if err := c.segments.ReplaceSegmentsForSession(ctx, sessionID, segments); err != nil {
		c.log.Warn("persist lap segments failed",
			zap.String("session_id", sessionID.String()), zap.Error(err))
	}
	if plan != nil {
		c.log.Debug("segment timing complete",
			zap.String("session_id", sessionID.String()),
			zap.Int("segments_per_lap", plan.Count()),
			zap.String("source", plan.Source),
			zap.Int("rows", len(segments)))
	}
	return plan, segments
}

// computeCorners measures every lap through every corner and persists the
// result, on the same replace-and-clear contract as segments.
//
// Corner metrics read the longitudinal axis for brake points and exit
// acceleration, so they are only meaningful on a session whose frame was
// aligned. They are computed regardless: a session whose fit failed still gets
// apex speeds, which need no accelerometer at all, and the axes it does use are
// wrong in a way that is at least consistent across its own laps.
func (c *summaryComputer) computeCorners(ctx context.Context, sessionID uuid.UUID, laps []model.Lap, samplesByLap map[int][]model.TelemetrySample, geom model.ConfigGeometry, mapper *DistanceMapper) (*CornerPlan, []model.LapCorner) {
	if c.corners == nil {
		return nil, nil
	}

	plan := DeriveCornerPlan(geom, mapper, c.params.Corner)
	if plan == nil {
		c.log.Debug("corner metrics skipped: no corners or no driving line",
			zap.String("session_id", sessionID.String()))
	}

	corners := ComputeSessionCorners(sessionID, laps, samplesByLap, plan, c.params.Corner)
	if err := c.corners.ReplaceCornersForSession(ctx, sessionID, corners); err != nil {
		c.log.Warn("persist lap corners failed",
			zap.String("session_id", sessionID.String()), zap.Error(err))
	}
	if plan != nil {
		c.log.Debug("corner metrics complete",
			zap.String("session_id", sessionID.String()),
			zap.Int("corners", plan.Count()), zap.Int("rows", len(corners)))
	}
	return plan, corners
}

// persistLapQualities writes the final classification. On failure the
// in-memory labels are still used for this summary: it should reflect the
// classification even if the laps table could not be updated.
func (c *summaryComputer) persistLapQualities(ctx context.Context, sessionID uuid.UUID, laps []model.Lap) {
	if err := c.repo.UpdateLapQualities(ctx, laps); err != nil {
		c.log.Warn("persist lap qualities failed",
			zap.String("session_id", sessionID.String()), zap.Error(err))
	}
}

// paceReference resolves the benchmark Pace is scored against. Nil is an
// ordinary answer — a driver's first visit to a track has no benchmark — and
// leaves Pace null with the overall re-weighted over the remaining sub-scores.
func (c *summaryComputer) paceReference(ctx context.Context, sess *model.Session) *scoring.Reference {
	if c.progress == nil || sess == nil {
		return nil
	}
	return c.progress.ResolvePaceReference(ctx, sess, c.params.Scoring)
}

// recordBests promotes this session's quickest clean lap to a personal best.
//
// Last in the pipeline, and that ordering is load-bearing: the Pace reference
// was resolved before it, so a session cannot be benchmarked against a record
// it set itself and score a permanent 5.0.
func (c *summaryComputer) recordBests(ctx context.Context, sess *model.Session, laps []model.Lap) {
	if c.progress == nil || sess == nil {
		return
	}
	if err := c.progress.RecordSessionBests(ctx, sess, laps); err != nil {
		c.log.Warn("record personal bests failed",
			zap.String("session_id", sess.ID.String()), zap.Error(err))
	}
}

// summaryInputs is everything computeSessionSummary reads. A struct rather than
// eight positional arguments, which had become impossible to call correctly.
type summaryInputs struct {
	sessionID   uuid.UUID
	sessionType model.SessionType
	laps        []model.Lap
	samples     []model.TelemetrySample
	aligned     bool // samples are in the vehicle frame
	segments    []model.LapSegment
	plan        *SegmentPlan
	cornerCount int
	reference   *scoring.Reference
	params      AnalysisParams
}

// computeSessionSummary assembles one session's measurements and scores.
//
// Measurements and scores are kept apart deliberately. The theoretical best,
// the lap statistics and the distance covered are reported whenever they can be
// computed, independently of whether any score survived: they are measurements,
// not judgements, and the theoretical best in particular is the single most
// motivating number the summary carries.
func computeSessionSummary(in summaryInputs) *model.SessionSummary {
	p := in.params.Scoring
	clean := cleanLaps(in.laps)

	s := &model.SessionSummary{
		ID:           uuid.New(),
		SessionID:    in.sessionID,
		ScoreVersion: model.ScoreVersionV5,
		ScoreReasons: make(model.ScoreReasons),
	}

	cleanCount := len(clean)
	s.CleanLapCount = &cleanCount
	s.TheoreticalBestMS = TheoreticalBestMS(in.segments, in.laps, in.plan, in.params.Segment)
	if in.plan.Count() > 0 {
		count, source := in.plan.Count(), in.plan.Source
		s.SegmentCount, s.SegmentSource = &count, &source
	}
	if in.cornerCount > 0 {
		s.CornerCount = &in.cornerCount
	}

	if len(clean) > 0 {
		best, avg, total, count := lapStats(clean)
		s.BestLapMS = &best
		s.AvgLapMS = &avg
		s.TotalTimeMS = &total
		s.LapCount = &count
	}

	if len(in.samples) > 0 {
		topSpeed, topAccel := sampleExtremes(in.samples)
		s.TopSpeedMPH = &topSpeed
		s.TopAccelG = &topAccel
		if distance := totalDistanceM(in.samples); distance > 0 {
			s.TotalDistanceM = &distance
		}
		applyDriveStats(s, in.samples, in.params.Scoring.ControlMinSpeedMPH)
		if in.aligned {
			s.MaxLatG, s.MaxLongG = maxLatLongG(in.samples, in.params.Scoring.ControlMinSpeedMPH)
		}
		// Every sample, as the g-g endpoint does. Control's own envelope covers
		// only the clean laps, so its peak can differ from the one the app draws.
		if envelope := scoring.ComputeGripEnvelope(in.samples, p); envelope.OK {
			s.PeakG = &envelope.PeakG
		}
	}

	s.TraceChannels = TraceChannels(in.samples)

	applyScores(s, in, clean, p)

	if len(s.ScoreReasons) == 0 {
		s.ScoreReasons = nil
	}

	now := time.Now()
	s.ComputedAt = &now
	return s
}

// applyScores computes every sub-score, the confidence behind them, and the
// overall they combine into.
//
// A free drive is measured, never scored: it has no lap or benchmark to judge
// it by, so every score is left null with model.ReasonNotScoredFreeDrive. A
// session with no laps that is not a free drive is still scored as before, with
// Pace, Consistency and Improvement reported as model.ReasonNoLaps.
func applyScores(s *model.SessionSummary, in summaryInputs, clean []model.Lap, p scoring.Params) {
	if in.sessionType == model.SessionTypeFreeDrive {
		for _, key := range []string{
			"score_overall", "score_pace", "score_consistency", "score_execution",
			"score_improvement", "score_control", "score_handling",
		} {
			s.ScoreReasons[key] = model.ReasonNotScoredFreeDrive
		}
		return
	}

	lapReason := ""
	if len(in.laps) == 0 {
		lapReason = model.ReasonNoLaps
	}

	lapTimes := make([]scoring.LapTime, 0, len(clean))
	for _, l := range clean {
		lapTimes = append(lapTimes, scoring.LapTime{LapNumber: l.LapNumber, DurationMS: *l.DurationMS})
	}

	consistency, consistencyReason := scoring.Consistency(lapTimes, p)
	var controlResult scoring.ControlResult
	if len(in.laps) > 0 && len(clean) < p.MinCleanLapsToScore {
		controlResult.Reason = model.ReasonInsufficientLaps
	} else {
		controlResult = scoring.ScoreControl(samplesForLaps(in.samples, clean), p)
	}
	control, controlReason := controlResult.Score, controlResult.Reason
	improvement, improvementReason := scoring.Improvement(lapTimes, p)

	// The last deprecated v1.5 field, still written for one release so the app
	// can migrate to Control without a flag day. Its counterpart Performance is
	// gone: it never had an honest reference and had been a literal null since
	// Phase 0, so it was dropped ahead of this one rather than kept in step.
	handling, handlingReason := scoring.Handling(in.samples, p)

	s.ScoreConsistency = consistency
	execution, executionReason := scoring.Execution(bestCleanMS(s), s.TheoreticalBestMS, len(clean), p)
	s.ScoreExecution = execution
	s.ScoreControl = control
	s.ControlGripScore = controlResult.Grip
	s.ControlSmoothScore = controlResult.Smoothness
	s.ScoreImprovement = improvement
	s.ScoreHandling = handling

	applyPace(s, in.reference, lapReason, p)
	recordReason(s, "score_consistency", consistency, overrideLapReason(consistencyReason, lapReason))
	recordReason(s, "score_control", control, controlReason)
	recordReason(s, "score_execution", execution, overrideLapReason(executionReason, lapReason))
	recordReason(s, "score_improvement", improvement, overrideLapReason(improvementReason, lapReason))
	recordReason(s, "score_handling", handling, handlingReason)

	confidence := scoring.Confidence(scoring.ConfidenceInputs{
		CleanLaps:       len(clean),
		GPSAccuracyP75M: gpsAccuracyP75M(in.samples),
		SampleRateHz:    sampleRateHz(in.samples),
	}, p)
	s.ScoreConfidence = &confidence

	applyOverall(s, p)
}

// bestCleanMS is the session's best clean lap, or 0 when it has none.
func bestCleanMS(s *model.SessionSummary) int {
	if s.BestLapMS == nil {
		return 0
	}
	return *s.BestLapMS
}

// applyPace scores the session's best clean lap against reference and records
// what it was measured against. Shared by the full pipeline and by RescorePace,
// so a re-score is the same arithmetic as the first score and nothing else.
func applyPace(s *model.SessionSummary, reference *scoring.Reference, lapReason string, p scoring.Params) {
	pace, reason := scoring.Pace(bestCleanMS(s), reference, p)
	if s.CleanLapCount != nil && *s.CleanLapCount < p.MinCleanLapsToScore {
		pace, reason = nil, model.ReasonInsufficientLaps
	}
	s.ScorePace = pace
	s.PaceReferenceMS, s.PaceReferenceSource = nil, nil
	if reference != nil {
		ms, source := reference.DurationMS, reference.Source
		s.PaceReferenceMS, s.PaceReferenceSource = &ms, &source
	}
	delete(s.ScoreReasons, "score_pace")
	recordReason(s, "score_pace", pace, overrideLapReason(reason, lapReason))
}

// applyOverall combines the sub-scores already on s with its confidence.
func applyOverall(s *model.SessionSummary, p scoring.Params) {
	confidence := 0.0
	if s.ScoreConfidence != nil {
		confidence = *s.ScoreConfidence
	}
	overall, reason := scoring.Overall([]scoring.Weighted{
		{Score: s.ScorePace, Weight: p.WeightPace},
		{Score: s.ScoreConsistency, Weight: p.WeightConsistency},
		{Score: s.ScoreControl, Weight: p.WeightControl},
		{Score: s.ScoreExecution, Weight: p.WeightExecution},
	}, confidence, p)
	s.ScoreOverall = overall
	delete(s.ScoreReasons, "score_overall")
	recordReason(s, "score_overall", overall, reason)
}

// RescorePace re-measures a stored summary against a new Pace reference and
// recombines the overall. The other sub-scores and the confidence depend only
// on the session's own laps and samples, so they are left exactly as stored.
//
// Reports whether anything a reader would see changed; ComputedAt moves only
// then, so a client's cached copy is invalidated only when it is wrong.
func RescorePace(s *model.SessionSummary, reference *scoring.Reference, p scoring.Params) bool {
	before := struct {
		pace, overall *float64
		refMS         *int
		refSource     *string
		reasons       string
	}{s.ScorePace, s.ScoreOverall, s.PaceReferenceMS, s.PaceReferenceSource, fmt.Sprint(s.ScoreReasons)}

	if s.ScoreReasons == nil {
		s.ScoreReasons = make(model.ScoreReasons)
	}
	// A lap-less session's Pace is "no laps", not "too few": keep saying so.
	lapReason := ""
	if s.ScoreReasons["score_pace"] == model.ReasonNoLaps {
		lapReason = model.ReasonNoLaps
	}
	applyPace(s, reference, lapReason, p)
	applyOverall(s, p)
	if len(s.ScoreReasons) == 0 {
		s.ScoreReasons = nil
	}

	changed := !sameFloat(before.pace, s.ScorePace) ||
		!sameFloat(before.overall, s.ScoreOverall) ||
		!sameInt(before.refMS, s.PaceReferenceMS) ||
		!sameString(before.refSource, s.PaceReferenceSource) ||
		before.reasons != fmt.Sprint(s.ScoreReasons)
	if changed {
		now := time.Now()
		s.ComputedAt = &now
	}
	return changed
}

func sameFloat(a, b *float64) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return math.Abs(*a-*b) < 1e-9
}

func sameInt(a, b *int) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

func sameString(a, b *string) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

// overrideLapReason replaces "too few laps" with "no laps" for a session that
// recorded none. Both are true, but only the second tells the app it is looking
// at a free drive rather than at a circuit session that went wrong.
func overrideLapReason(reason, lapReason string) string {
	if lapReason != "" && reason == model.ReasonInsufficientLaps {
		return lapReason
	}
	return reason
}

// recordReason notes why a sub-score is null. A computed score records nothing.
func recordReason(s *model.SessionSummary, field string, score *float64, reason string) {
	if score == nil && reason != "" {
		s.ScoreReasons[field] = reason
	}
}

// cleanLaps returns the laps that represent actual driving.
//
// This is the classifier's verdict rather than an inline rule. Laps that
// predate the classifier, or that a persistence failure left unclassified, fall
// back to the original crude test so an old session still produces a summary
// rather than an empty one.
func cleanLaps(laps []model.Lap) []model.Lap {
	var out []model.Lap
	for _, l := range laps {
		switch l.Quality {
		case model.LapQualityClean:
			out = append(out, l)
		case model.LapQualityUnclassified, "":
			if l.LapNumber > 0 && l.EndedAt != nil && l.DurationMS != nil && *l.DurationMS > 0 {
				out = append(out, l)
			}
		}
	}
	return out
}

// samplesForLaps keeps the samples driven on the given laps, so out-laps,
// cool-downs and traffic cannot shape Control. With no laps at all (a free
// drive) every sample is kept, since there is nothing to filter by.
func samplesForLaps(samples []model.TelemetrySample, laps []model.Lap) []model.TelemetrySample {
	if len(laps) == 0 {
		return samples
	}
	keep := make(map[int]bool, len(laps))
	for _, l := range laps {
		keep[l.LapNumber] = true
	}
	var out []model.TelemetrySample
	for _, smp := range samples {
		if smp.LapNumber != nil && keep[*smp.LapNumber] {
			out = append(out, smp)
		}
	}
	return out
}

func lapStats(laps []model.Lap) (best, avg, total, count int) {
	count = len(laps)
	best = *laps[0].DurationMS
	sum := 0
	for _, l := range laps {
		d := *l.DurationMS
		if d < best {
			best = d
		}
		sum += d
	}
	total = sum
	avg = int(math.Round(float64(sum) / float64(count)))
	return
}

func sampleExtremes(samples []model.TelemetrySample) (topSpeed, topAccelG float64) {
	for _, s := range samples {
		if s.SpeedMPH > topSpeed {
			topSpeed = s.SpeedMPH
		}
		g := math.Sqrt(s.AccelX*s.AccelX + s.AccelY*s.AccelY + s.AccelZ*s.AccelZ)
		if g > topAccelG {
			topAccelG = g
		}
	}
	return
}

// maxLatLongG is the peak lateral and longitudinal load, in G, over samples
// already in the vehicle frame. Samples below minMovingMPH are skipped, as the
// g-g diagram does: a phone handled in the paddock is not the car. An axis that
// never left zero is nil: it was not recorded, or the car never moved.
func maxLatLongG(samples []model.TelemetrySample, minMovingMPH float64) (latG, longG *float64) {
	var lat, long float64
	for _, s := range samples {
		if s.SpeedMPH < minMovingMPH {
			continue
		}
		long = max(long, math.Abs(s.AccelX))
		lat = max(lat, math.Abs(s.AccelY))
	}
	if lat > 0 {
		latG = &lat
	}
	if long > 0 {
		longG = &long
	}
	return latG, longG
}

// totalDistanceM is ground covered, summed over consecutive GPS fixes.
//
// Deliberately not the distance-mapped arc length: that is measured along the
// config's racing line and exists only where a config has one, while this is
// the headline number for a free drive, which by definition has no line to
// measure against.
//
// Pairs separated by more than maxDistanceGapS are skipped. Over a longer gap
// the straight line between two fixes is not the path the car took, and
// counting it would credit the drive back from the paddock as track distance.
func totalDistanceM(samples []model.TelemetrySample) float64 {
	total := 0.0
	for i := 1; i < len(samples); i++ {
		prev, cur := samples[i-1], samples[i]
		dt := cur.ElapsedS - prev.ElapsedS
		if dt <= 0 || dt > maxDistanceGapS {
			continue
		}
		total += HaversineM(
			model.GeoPoint{Lat: prev.Lat, Lng: prev.Lng},
			model.GeoPoint{Lat: cur.Lat, Lng: cur.Lng},
		)
	}
	return total
}

// applyDriveStats fills the lap-independent figures a free drive is reported
// on: elapsed duration, and average speed over the time spent moving.
func applyDriveStats(s *model.SessionSummary, samples []model.TelemetrySample, minMovingMPH float64) {
	if len(samples) < 2 {
		return
	}
	if elapsed := samples[len(samples)-1].ElapsedS - samples[0].ElapsedS; elapsed > 0 {
		ms := int(math.Round(elapsed * 1000))
		s.DurationMS = &ms
	}
	if s.TotalDistanceM == nil {
		return
	}
	// Same gap rule as totalDistanceM, so distance and time cover the same span.
	moving := 0.0
	for i := 1; i < len(samples); i++ {
		dt := samples[i].ElapsedS - samples[i-1].ElapsedS
		if dt > 0 && dt <= maxDistanceGapS && samples[i].SpeedMPH >= minMovingMPH {
			moving += dt
		}
	}
	if moving > 0 {
		mph := *s.TotalDistanceM / moving * mphPerMS
		s.AvgSpeedMPH = &mph
	}
}

// gpsAccuracyP75M is the session's 75th-percentile reported accuracy. p75
// rather than the mean so a handful of bad fixes under a bridge do not condemn
// an otherwise well-located session.
func gpsAccuracyP75M(samples []model.TelemetrySample) float64 {
	if len(samples) == 0 {
		return math.MaxFloat64
	}
	return percentile(accuracies(samples), 0.75)
}

// sampleRateHz is the effective rate — samples divided by elapsed session time
// — rather than whatever rate the device claims. A device that promises 20 Hz
// and drops half its samples is a 10 Hz device for every purpose that matters
// here.
func sampleRateHz(samples []model.TelemetrySample) float64 {
	if len(samples) < 2 {
		return 0
	}
	elapsed := samples[len(samples)-1].ElapsedS - samples[0].ElapsedS
	if elapsed <= 0 {
		return 0
	}
	return float64(len(samples)) / elapsed
}
