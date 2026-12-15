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
// calls only record the request; the runner does the work.
type AnalysisQueue interface {
	EnqueueSummary(ctx context.Context, userID, sessionID uuid.UUID) error
	EnqueueRescore(ctx context.Context, userID, trackConfigID uuid.UUID, fromDay *time.Time) error
	// Wake tells the runner in this process that a job was enqueued some other
	// way — inside a repository transaction — so it need not wait for a poll.
	Wake()
	// MaxAttempts is how many times a job runs before it is failed for good,
	// which the summary endpoint reports so a client can tell "retrying" from
	// "gave up".
	MaxAttempts() int
}

// AnalysisJobRunner processes analysis jobs. It is an AnalysisQueue too, so
// that enqueuing from a request can wake it immediately.
type AnalysisJobRunner interface {
	AnalysisQueue
	// Run processes jobs until ctx is cancelled: on every poll tick, and
	// straight away when something is enqueued in this process.
	Run(ctx context.Context)
	// RunOnce claims and processes one batch, reporting how many jobs it took.
	RunOnce(ctx context.Context) (int, error)
}

// JobRunnerConfig tunes the runner. Zero values take the defaults.
type JobRunnerConfig struct {
	// PollInterval is how often the runner looks for due jobs when nothing in
	// this process has asked it to. It is also what picks up jobs left behind
	// by an instance that stopped mid-run, once their lease expires.
	PollInterval time.Duration
	// BatchSize is how many jobs one claim takes.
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
	if c.PollInterval <= 0 {
		c.PollInterval = 15 * time.Second
	}
	if c.BatchSize <= 0 {
		c.BatchSize = 4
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

// sessionReader is the slice of the telemetry repository the runner reads.
type sessionReader interface {
	GetSessionByID(ctx context.Context, id uuid.UUID) (*model.Session, error)
	GetSummaryBySessionID(ctx context.Context, sessionID uuid.UUID) (*model.SessionSummary, error)
	// PurgeSessionDeletions drops deletion records older than before, which is
	// how the feed's retention window is enforced.
	PurgeSessionDeletions(ctx context.Context, before time.Time) (int64, error)
}

// paceReferenceResolver is the slice of ProgressService a re-score needs.
type paceReferenceResolver interface {
	ResolvePaceReference(ctx context.Context, sess *model.Session, p scoring.Params) *scoring.Reference
}

// AnalysisJobRunnerDeps are the collaborators an AnalysisJobRunner needs. All
// are required.
type AnalysisJobRunnerDeps struct {
	Jobs     jobStore
	Rollups  rollupStore
	Sessions sessionReader
	Computer SummaryComputer
	Progress paceReferenceResolver
	Config   JobRunnerConfig
	Log      *zap.Logger
}

type analysisJobRunner struct {
	jobs     jobStore
	rollups  rollupStore
	sessions sessionReader
	computer SummaryComputer
	progress paceReferenceResolver
	params   AnalysisParams
	cfg      JobRunnerConfig
	log      *zap.Logger

	wake    chan struct{}
	running sync.Mutex
}

// NewAnalysisJobRunner constructs an AnalysisJobRunner.
func NewAnalysisJobRunner(deps AnalysisJobRunnerDeps) AnalysisJobRunner {
	log := deps.Log
	if log == nil {
		log = zap.NewNop()
	}
	return &analysisJobRunner{
		jobs:     deps.Jobs,
		rollups:  deps.Rollups,
		sessions: deps.Sessions,
		computer: deps.Computer,
		progress: deps.Progress,
		params:   DefaultAnalysisParams(),
		cfg:      deps.Config.withDefaults(),
		log:      log,
		wake:     make(chan struct{}, 1),
	}
}

func (r *analysisJobRunner) MaxAttempts() int { return r.cfg.MaxAttempts }

func (r *analysisJobRunner) EnqueueSummary(ctx context.Context, userID, sessionID uuid.UUID) error {
	if err := r.jobs.EnqueueSummary(ctx, userID, sessionID); err != nil {
		return err
	}
	r.kick()
	return nil
}

func (r *analysisJobRunner) EnqueueRescore(ctx context.Context, userID, trackConfigID uuid.UUID, fromDay *time.Time) error {
	if err := r.jobs.EnqueueRescore(ctx, userID, trackConfigID, fromDay); err != nil {
		return err
	}
	r.kick()
	return nil
}

func (r *analysisJobRunner) Wake() { r.kick() }

// kick wakes Run without blocking; one pending wake is enough.
func (r *analysisJobRunner) kick() {
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

// deletionPurgeInterval is how often records past the retention window are
// removed. The feed itself never reads past the window, so this only decides
// how soon after it a record is actually gone.
const deletionPurgeInterval = time.Hour

func (r *analysisJobRunner) Run(ctx context.Context) {
	ticker := time.NewTicker(r.cfg.PollInterval)
	defer ticker.Stop()
	purge := time.NewTicker(deletionPurgeInterval)
	defer purge.Stop()
	r.purgeDeletions(ctx)
	r.drain(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-purge.C:
			r.purgeDeletions(ctx)
			continue
		case <-ticker.C:
		case <-r.wake:
		}
		r.drain(ctx)
	}
}

func (r *analysisJobRunner) purgeDeletions(ctx context.Context) {
	cutoff := time.Now().Add(-model.SessionDeletionRetention)
	if _, err := r.sessions.PurgeSessionDeletions(ctx, cutoff); err != nil {
		r.log.Error("analysis jobs: purge session deletions failed", zap.Error(err))
	}
}

// drain runs batches until a claim comes back empty.
func (r *analysisJobRunner) drain(ctx context.Context) {
	for ctx.Err() == nil {
		n, err := r.RunOnce(ctx)
		if err != nil {
			r.log.Error("analysis jobs: claim failed", zap.Error(err))
			return
		}
		if n == 0 {
			return
		}
	}
}

func (r *analysisJobRunner) RunOnce(ctx context.Context) (int, error) {
	// One batch at a time per process: the database already keeps two
	// processes apart, and this keeps one from racing itself on a wake.
	r.running.Lock()
	defer r.running.Unlock()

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
	jobCtx, cancel := context.WithTimeout(ctx, r.cfg.Lease)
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

	if err == nil {
		if _, cerr := r.jobs.Complete(ctx, job); cerr != nil {
			r.log.Error("analysis jobs: complete failed", zap.Int64("job_id", job.ID), zap.Error(cerr))
		}
		return
	}

	backoff := r.cfg.Backoff << max(job.Attempts-1, 0)
	gaveUp, ferr := r.jobs.Fail(ctx, job, err, r.cfg.MaxAttempts, backoff)
	if ferr != nil {
		r.log.Error("analysis jobs: recording failure failed", zap.Int64("job_id", job.ID), zap.Error(ferr))
	}
	r.log.Warn("analysis job failed",
		zap.Int64("job_id", job.ID), zap.String("kind", string(job.Kind)),
		zap.Int("attempt", job.Attempts), zap.Bool("gave_up", gaveUp), zap.Error(err))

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
		r.kick()
	}
	return nil
}

// rescore brings a driver's derived data at one layout back in line with the
// sessions they still have, from the job's day on: the daily rollups, the
// personal bests built from them, and the Pace and overall of every session
// measured against them.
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
	changed := 0
	for i := range sessions {
		sess := &sessions[i]
		summary, err := r.sessions.GetSummaryBySessionID(ctx, sess.ID)
		if errors.Is(err, model.ErrNotFound) {
			continue
		}
		if err != nil {
			return fmt.Errorf("load summary %s: %w", sess.ID, err)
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
	r.log.Info("rescored layout",
		zap.String("user_id", job.UserID.String()),
		zap.String("track_config_id", configID.String()),
		zap.Int("sessions", len(sessions)), zap.Int("changed", changed))
	return nil
}
