package service

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap"

	"perseus/internal/model"
	"perseus/internal/service/scoring"
)

// AnalysisQueue is how the rest of the service asks for analysis work. Both
// calls only record the request and ring the doorbell (see JobDispatcher); a
// run of the job endpoint does the work.
type AnalysisQueue interface {
	EnqueueSummary(ctx context.Context, userID, sessionID uuid.UUID) error
	EnqueueRescore(ctx context.Context, userID, trackConfigID uuid.UUID, fromDay *time.Time) error
	// Wake rings the doorbell for a job that was enqueued some other way —
	// inside a repository transaction — so it need not wait for the sweeper.
	Wake()
	// MaxAttempts is how many times a job runs before it is failed for good,
	// which the summary endpoint reports so a client can tell "retrying" from
	// "gave up".
	MaxAttempts() int
}

// JobDispatcher is the doorbell: it asks for a run of the job endpoint, after
// delay. It carries no work. The jobs live in Postgres, so a doorbell that is
// lost or rung twice costs nothing: an extra run finds nothing due, and the
// sweeper that calls the endpoint on a schedule picks up anything missed.
type JobDispatcher interface {
	Dispatch(ctx context.Context, delay time.Duration) error
}

// RunResult reports one run of the job endpoint.
type RunResult struct {
	// Processed is how many jobs the run took, whether they succeeded or not.
	Processed int `json:"processed"`
	// More is true when the run stopped because its budget ran out with work
	// possibly left; the caller rings the doorbell again.
	More bool `json:"more"`
}

// AnalysisJobRunner processes analysis jobs. It is an AnalysisQueue too, so
// that enqueuing from a request can ring the doorbell.
type AnalysisJobRunner interface {
	AnalysisQueue
	// RunFor claims and processes jobs, one at a time, until none are due or
	// budget has passed. It runs inside a request — the job endpoint — which is
	// what gives it CPU on a platform that only grants it per request.
	RunFor(ctx context.Context, budget time.Duration) (RunResult, error)
	// RunOnce claims and processes one batch, reporting how many jobs it took.
	RunOnce(ctx context.Context) (int, error)
}

// JobRunnerConfig tunes the runner. Zero values take the defaults.
type JobRunnerConfig struct {
	// BatchSize is how many jobs one claim takes. A run checks its budget
	// between claims, and a claimed job is held until its lease runs out, so
	// the default is one.
	BatchSize int
	// Lease is how long a claimed job is held before another runner may take
	// it. Longer than the slowest summary, or a slow job runs twice.
	Lease time.Duration
	// MaxAttempts is how many times a job runs before it is failed for good.
	MaxAttempts int
	// Backoff is the delay before the first retry; each later one doubles it.
	Backoff time.Duration
}

func (c JobRunnerConfig) withDefaults() JobRunnerConfig {
	if c.BatchSize <= 0 {
		c.BatchSize = 1
	}
	if c.Lease <= 0 {
		c.Lease = 5 * time.Minute
	}
	if c.MaxAttempts <= 0 {
		c.MaxAttempts = 3
	}
	if c.Backoff <= 0 {
		c.Backoff = 30 * time.Second
	}
	return c
}

// bookkeepingTimeout bounds recording a job's outcome after the run itself has
// ended, which must not depend on the run's own context: that is exactly what
// is cancelled when a request is cut short.
const bookkeepingTimeout = 10 * time.Second

// jobTimeout is how long one job may run: the lease less a margin. The two
// must differ. A job cut off at the instant its lease expires is cut off at the
// instant another instance becomes entitled to claim it, so a slow run would
// overlap its own retry. The margin is a tenth of the lease, up to 30 seconds,
// which leaves a failure time to be recorded before anyone else can take over.
func (c JobRunnerConfig) jobTimeout() time.Duration {
	margin := min(c.Lease/10, 30*time.Second)
	return c.Lease - margin
}

// jobStore is the slice of repository.JobRepository the runner uses.
type jobStore interface {
	EnqueueSummary(ctx context.Context, userID, sessionID uuid.UUID) error
	EnqueueRescore(ctx context.Context, userID, trackConfigID uuid.UUID, fromDay *time.Time) error
	Claim(ctx context.Context, limit int, lease time.Duration) ([]model.AnalysisJob, error)
	Complete(ctx context.Context, job model.AnalysisJob) (bool, error)
	Fail(ctx context.Context, job model.AnalysisJob, cause error, maxAttempts int, backoff time.Duration) (bool, error)
	SetSummaryStatus(ctx context.Context, sessionID uuid.UUID, status string, attempts int) error
}

// rollupStore is the slice of repository.RollupRepository the runner uses.
type rollupStore interface {
	RebuildDays(ctx context.Context, userID, trackConfigID uuid.UUID, fromDay *time.Time) error
	RebuildPersonalBests(ctx context.Context, userID, trackConfigID uuid.UUID) error
	ListSessionsForRescore(ctx context.Context, userID, trackConfigID uuid.UUID, fromDay *time.Time) ([]model.Session, error)
	UpdateSummaryScores(ctx context.Context, s *model.SessionSummary) error
}

// driverStatsStore is the slice of repository.DriverStatsRepository the runner
// uses.
type driverStatsStore interface {
	Refresh(ctx context.Context, userID uuid.UUID) error
}

// sessionReader is the slice of the telemetry repository the runner reads.
type sessionReader interface {
	GetSessionByID(ctx context.Context, id uuid.UUID) (*model.Session, error)
	ListSummariesBySessionIDs(ctx context.Context, sessionIDs []uuid.UUID) (map[uuid.UUID]*model.SessionSummary, error)
	// PurgeSessionDeletions drops deletion records older than before, which is
	// how the feed's retention window is enforced.
	PurgeSessionDeletions(ctx context.Context, before time.Time) (int64, error)
}

// paceReferenceResolver is the slice of ProgressService a re-score needs.
type paceReferenceResolver interface {
	ResolvePaceReference(ctx context.Context, sess *model.Session, p scoring.Params) *scoring.Reference
}

// eraser is the slice of ErasureService the runner uses.
type eraser interface {
	Run(ctx context.Context)
}

// AnalysisJobRunnerDeps are the collaborators an AnalysisJobRunner needs. All
// are required.
type AnalysisJobRunnerDeps struct {
	Jobs     jobStore
	Rollups  rollupStore
	Stats    driverStatsStore
	Sessions sessionReader
	Computer SummaryComputer
	Progress paceReferenceResolver
	// Dispatcher rings the doorbell after a job is enqueued or scheduled to
	// retry. Nil rings nothing: jobs then wait for the next call of the job
	// endpoint, which is what tests and a bare local run want.
	Dispatcher JobDispatcher
	// Eraser runs with the hourly clean-up. Nil erases nothing.
	Eraser eraser
	Config JobRunnerConfig
	Log    *zap.Logger
}

type analysisJobRunner struct {
	jobs     jobStore
	rollups  rollupStore
	stats    driverStatsStore
	sessions sessionReader
	computer SummaryComputer
	progress paceReferenceResolver
	params   AnalysisParams
	cfg      JobRunnerConfig
	log      *zap.Logger

	dispatcher JobDispatcher
	eraser     eraser
	// slots bounds how many batches this process runs at once.
	slots     chan struct{}
	purgeMu   sync.Mutex
	lastPurge time.Time
}

// maxConcurrentRuns is how many batches one process runs at once. Claim's
// SKIP LOCKED keeps concurrent runs on separate jobs, so this only bounds
// memory: a summarize job holds a whole session's samples.
const maxConcurrentRuns = 2

// NewAnalysisJobRunner constructs an AnalysisJobRunner.
func NewAnalysisJobRunner(deps AnalysisJobRunnerDeps) AnalysisJobRunner {
	log := deps.Log
	if log == nil {
		log = zap.NewNop()
	}
	return &analysisJobRunner{
		jobs:     deps.Jobs,
		rollups:  deps.Rollups,
		stats:    deps.Stats,
		sessions: deps.Sessions,
		computer: deps.Computer,
		progress: deps.Progress,
		params:   DefaultAnalysisParams(),
		cfg:      deps.Config.withDefaults(),
		log:      log,

		dispatcher: deps.Dispatcher,
		eraser:     deps.Eraser,
		slots:      make(chan struct{}, maxConcurrentRuns),
	}
}

func (r *analysisJobRunner) MaxAttempts() int { return r.cfg.MaxAttempts }

func (r *analysisJobRunner) EnqueueSummary(ctx context.Context, userID, sessionID uuid.UUID) error {
	if err := r.jobs.EnqueueSummary(ctx, userID, sessionID); err != nil {
		return err
	}
	r.ring(0)
	return nil
}

func (r *analysisJobRunner) EnqueueRescore(ctx context.Context, userID, trackConfigID uuid.UUID, fromDay *time.Time) error {
	if err := r.jobs.EnqueueRescore(ctx, userID, trackConfigID, fromDay); err != nil {
		return err
	}
	r.ring(0)
	return nil
}

func (r *analysisJobRunner) Wake() { r.ring(0) }

// ringTimeout bounds a doorbell. It is rung from inside a request, and on a
// platform that throttles CPU between requests it has to finish before the
// response does, so it is not left to a goroutine.
const ringTimeout = 3 * time.Second

// ring asks for a run after delay. A failure is logged and swallowed: the job
// is already saved, and the sweeper finds it on its next visit.
func (r *analysisJobRunner) ring(delay time.Duration) {
	if r.dispatcher == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), ringTimeout)
	defer cancel()
	if err := r.dispatcher.Dispatch(ctx, delay); err != nil {
		r.log.Warn("analysis jobs: doorbell failed; the sweeper will find the job", zap.Error(err))
	}
}

// deletionPurgeInterval is how often records past the retention window are
// removed, and how often deleted data is erased. The feed itself never reads past
// the window, so this only decides how soon after it a record is actually gone.
const deletionPurgeInterval = time.Hour

func (r *analysisJobRunner) purgeDeletions(ctx context.Context) {
	r.purgeMu.Lock()
	due := time.Since(r.lastPurge) >= deletionPurgeInterval
	if due {
		r.lastPurge = time.Now()
	}
	r.purgeMu.Unlock()
	if !due {
		return
	}
	cutoff := time.Now().Add(-model.SessionDeletionRetention)
	if _, err := r.sessions.PurgeSessionDeletions(ctx, cutoff); err != nil {
		r.log.Error("analysis jobs: purge session deletions failed", zap.Error(err))
	}
	if r.eraser != nil {
		r.eraser.Run(ctx)
	}
}

// RunFor takes due jobs until there are none or budget has passed. The budget
// is checked between claims, not inside a job, so a run can overshoot by one
// job; the caller's context is the hard stop.
func (r *analysisJobRunner) RunFor(ctx context.Context, budget time.Duration) (RunResult, error) {
	r.purgeDeletions(ctx)

	var res RunResult
	deadline := time.Now().Add(budget)
	for ctx.Err() == nil {
		if !time.Now().Before(deadline) {
			res.More = true
			return res, nil
		}
		n, err := r.RunOnce(ctx)
		if err != nil {
			return res, err
		}
		if n == 0 {
			return res, nil
		}
		res.Processed += n
	}
	return res, ctx.Err()
}

func (r *analysisJobRunner) RunOnce(ctx context.Context) (int, error) {
	// A wake that finds every slot busy waits for one, as it did when runs
	// were strictly serial; Claim keeps concurrent runs on different jobs.
	select {
	case r.slots <- struct{}{}:
	case <-ctx.Done():
		return 0, ctx.Err()
	}
	defer func() { <-r.slots }()

	jobs, err := r.jobs.Claim(ctx, r.cfg.BatchSize, r.cfg.Lease)
	if err != nil {
		return 0, err
	}
	for _, job := range jobs {
		r.process(ctx, job)
	}
	return len(jobs), nil
}

func (r *analysisJobRunner) process(ctx context.Context, job model.AnalysisJob) {
	jobCtx, cancel := context.WithTimeout(ctx, r.cfg.jobTimeout())
	defer cancel()

	var err error
	switch job.Kind {
	case model.JobSummarizeSession:
		err = r.summarize(jobCtx, job)
	case model.JobRescoreConfig:
		err = r.rescore(jobCtx, job)
	default:
		err = fmt.Errorf("unknown job kind %q", job.Kind)
	}

	// Record the outcome on a context that survives the run's cancellation. A
	// request cut short by the platform or the caller cancels ctx while a job is
	// mid-flight; recording that failure on the same context would fail too,
	// leaving the job leased until the lease ran out.
	bctx, bcancel := context.WithTimeout(context.WithoutCancel(ctx), bookkeepingTimeout)
	defer bcancel()

	if err == nil {
		r.complete(bctx, job)
		return
	}
	r.fail(bctx, job, err)
}

// complete records a finished job. A runner that overstayed its lease finds the
// job is no longer its own; that is not an error, only a reason to leave it be.
func (r *analysisJobRunner) complete(ctx context.Context, job model.AnalysisJob) {
	_, err := r.jobs.Complete(ctx, job)
	switch {
	case errors.Is(err, model.ErrLeaseLost):
		r.log.Warn("analysis jobs: lease lost before completing; another runner owns the job",
			zap.Int64("job_id", job.ID), zap.String("kind", string(job.Kind)))
	case err != nil:
		r.log.Error("analysis jobs: complete failed", zap.Int64("job_id", job.ID), zap.Error(err))
	}
}

// fail records a failed run, schedules its retry and tells the session where
// its summary stands.
func (r *analysisJobRunner) fail(ctx context.Context, job model.AnalysisJob, cause error) {
	backoff := r.cfg.Backoff << max(job.Attempts-1, 0)
	gaveUp, ferr := r.jobs.Fail(ctx, job, cause, r.cfg.MaxAttempts, backoff)
	if errors.Is(ferr, model.ErrLeaseLost) {
		// Another runner owns the job now. Its outcome is the one that counts:
		// neither the retry nor the session's status is ours to set.
		r.log.Warn("analysis jobs: lease lost before failing; another runner owns the job",
			zap.Int64("job_id", job.ID), zap.String("kind", string(job.Kind)), zap.Error(cause))
		return
	}
	if ferr != nil {
		r.log.Error("analysis jobs: recording failure failed", zap.Int64("job_id", job.ID), zap.Error(ferr))
	}
	r.log.Warn("analysis job failed",
		zap.Int64("job_id", job.ID), zap.String("kind", string(job.Kind)),
		zap.Int("attempt", job.Attempts), zap.Bool("gave_up", gaveUp), zap.Error(cause))
	if !gaveUp {
		// The retry is not due until the backoff has passed, and nothing else
		// would call back then.
		r.ring(backoff)
	}

	if job.Kind == model.JobSummarizeSession && job.SessionID != nil {
		status := model.SummaryStatusPending
		if gaveUp {
			status = model.SummaryStatusFailed
		}
		if serr := r.jobs.SetSummaryStatus(ctx, *job.SessionID, status, job.Attempts); serr != nil {
			r.log.Error("analysis jobs: summary status failed", zap.Error(serr))
		}
	}
}

// summarize runs the full pipeline for one session, then asks for its layout
// to be re-scored from the session's day: its laps may have set a new daily
// best, and any session after it is measured against that.
func (r *analysisJobRunner) summarize(ctx context.Context, job model.AnalysisJob) error {
	sess, err := r.sessions.GetSessionByID(ctx, *job.SessionID)
	if errors.Is(err, model.ErrNotFound) {
		return nil // deleted outright; nothing to do
	}
	if err != nil {
		return fmt.Errorf("load session: %w", err)
	}
	if sess.Deleted {
		return nil
	}

	if err := r.jobs.SetSummaryStatus(ctx, sess.ID, model.SummaryStatusProcessing, job.Attempts-1); err != nil {
		return err
	}
	if err := r.computer.Compute(ctx, sess.ID); err != nil {
		return fmt.Errorf("compute summary: %w", err)
	}
	if err := r.jobs.SetSummaryStatus(ctx, sess.ID, model.SummaryStatusReady, 0); err != nil {
		return err
	}
	if sess.TrackConfigID != nil {
		day := sess.StartedAt
		if err := r.jobs.EnqueueRescore(ctx, sess.UserID, *sess.TrackConfigID, &day); err != nil {
			return fmt.Errorf("enqueue rescore: %w", err)
		}
		// Due now, so the claim that follows in this run takes it.
		return nil
	}
	// No layout means no re-score to update the driver's totals.
	return r.stats.Refresh(ctx, sess.UserID)
}

// rescore brings a driver's derived data at one layout back in line with the
// sessions they still have, from the job's day on: the daily rollups, the
// personal bests built from them, the Pace and overall of every session
// measured against them, and last the driver's all-time totals, which count
// those scores.
//
// Days before FromDay are left alone. Pace is measured only against earlier
// sessions, so nothing that fed a score before the changed day has changed.
func (r *analysisJobRunner) rescore(ctx context.Context, job model.AnalysisJob) error {
	configID := *job.TrackConfigID
	if err := r.rollups.RebuildDays(ctx, job.UserID, configID, job.FromDay); err != nil {
		return err
	}
	if err := r.rollups.RebuildPersonalBests(ctx, job.UserID, configID); err != nil {
		return err
	}

	sessions, err := r.rollups.ListSessionsForRescore(ctx, job.UserID, configID, job.FromDay)
	if err != nil {
		return err
	}
	ids := make([]uuid.UUID, len(sessions))
	for i := range sessions {
		ids[i] = sessions[i].ID
	}
	summaries, err := r.sessions.ListSummariesBySessionIDs(ctx, ids)
	if err != nil {
		return fmt.Errorf("load summaries: %w", err)
	}
	changed := 0
	for i := range sessions {
		sess := &sessions[i]
		summary, ok := summaries[sess.ID]
		if !ok {
			continue
		}
		// An older row would recombine old sub-scores under the new weights and
		// stay labelled with the old version, so recompute it from scratch.
		if summary.ScoreVersion < model.ScoreVersionV5 {
			if err := r.computer.Compute(ctx, sess.ID); err != nil {
				return fmt.Errorf("recompute summary %s: %w", sess.ID, err)
			}
			changed++
			continue
		}
		// Never scored, so there is no Pace to re-measure.
		if sess.SessionType == model.SessionTypeFreeDrive {
			continue
		}
		ref := r.progress.ResolvePaceReference(ctx, sess, r.params.Scoring)
		if !RescorePace(summary, ref, r.params.Scoring) {
			continue
		}
		if err := r.rollups.UpdateSummaryScores(ctx, summary); err != nil {
			return err
		}
		changed++
	}
	if err := r.stats.Refresh(ctx, job.UserID); err != nil {
		return err
	}
	r.log.Info("rescored layout",
		zap.String("user_id", job.UserID.String()),
		zap.String("track_config_id", configID.String()),
		zap.Int("sessions", len(sessions)), zap.Int("changed", changed))
	return nil
}
