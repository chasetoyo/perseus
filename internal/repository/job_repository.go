package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"go.uber.org/zap"

	"perseus/internal/model"
)

// JobRepository persists background analysis jobs.
//
// Jobs are rows in Postgres rather than goroutines guarded by a Redis lock, so
// they survive a restart, a scale-to-zero and a Redis flush, and can be
// enqueued in the same transaction as the change that makes them necessary.
type JobRepository interface {
	// EnqueueSummary asks for a session to be summarised. A request for a
	// session that already has one queued or running merges into it.
	EnqueueSummary(ctx context.Context, userID, sessionID uuid.UUID) error

	// EnqueueRescore asks for a driver's rollups, bests and Pace scores at one
	// layout to be rebuilt from fromDay on (nil: the whole history). Requests
	// for the same layout merge, keeping the earlier day.
	EnqueueRescore(ctx context.Context, userID, trackConfigID uuid.UUID, fromDay *time.Time) error

	// Claim leases up to limit due jobs to the caller. Two workers never claim
	// the same job; a job whose lease runs out is claimable again.
	Claim(ctx context.Context, limit int, lease time.Duration) ([]model.AnalysisJob, error)

	// Complete removes a finished job. Reports false when the job was
	// requested again while it ran, in which case it is released to run once
	// more instead. Returns model.ErrLeaseLost, and changes nothing, when the
	// caller's lease ran out and another runner took the job.
	Complete(ctx context.Context, job model.AnalysisJob) (bool, error)

	// Fail records a failed run and schedules a retry after backoff, or marks
	// the job failed for good once it has used maxAttempts. Reports whether it
	// is now failed for good. Like Complete, it returns model.ErrLeaseLost and
	// changes nothing when the caller no longer holds the job.
	Fail(ctx context.Context, job model.AnalysisJob, cause error, maxAttempts int, backoff time.Duration) (bool, error)

	// SetSummaryStatus records where a session's summary job stands, and bumps
	// the session's updated_at so the change feed carries it to every device.
	SetSummaryStatus(ctx context.Context, sessionID uuid.UUID, status string, attempts int) error
}

type jobRepository struct {
	db  *sqlx.DB
	log *zap.Logger
}

// NewJobRepository constructs a JobRepository backed by sqlx.
func NewJobRepository(db *sqlx.DB, log *zap.Logger) JobRepository {
	if log == nil {
		log = zap.NewNop()
	}
	return &jobRepository{db: db, log: log}
}

// enqueueSummarySQL inserts or merges a summarize job. $1 user, $2 session.
//
// updated_at moves on a merge with clock_timestamp(), not now(): it is the
// job's version, and a merge inside the same transaction that claimed it must
// still look like a change.
const enqueueSummarySQL = `
	INSERT INTO analysis_jobs (kind, user_id, session_id)
	VALUES ('summarize_session', $1, $2)
	ON CONFLICT (session_id) WHERE kind = 'summarize_session' AND status = 'pending'
	DO UPDATE SET run_after  = LEAST(analysis_jobs.run_after, now()),
	              updated_at = clock_timestamp()`

// enqueueRescoreSQL inserts or merges a rescore job. $1 user, $2 layout, $3
// from_day (nullable). A null on either side means the whole history wins.
const enqueueRescoreSQL = `
	INSERT INTO analysis_jobs (kind, user_id, track_config_id, from_day)
	VALUES ('rescore_config', $1, $2, $3::date)
	ON CONFLICT (user_id, track_config_id) WHERE kind = 'rescore_config' AND status = 'pending'
	DO UPDATE SET from_day = CASE
	                  WHEN analysis_jobs.from_day IS NULL OR EXCLUDED.from_day IS NULL THEN NULL
	                  ELSE LEAST(analysis_jobs.from_day, EXCLUDED.from_day)
	              END,
	              run_after  = LEAST(analysis_jobs.run_after, now()),
	              updated_at = clock_timestamp()`

// utcDay truncates a moment to the UTC calendar day the rollups bucket it in.
func utcDay(t time.Time) time.Time {
	u := t.UTC()
	return time.Date(u.Year(), u.Month(), u.Day(), 0, 0, 0, 0, time.UTC)
}

func (r *jobRepository) EnqueueSummary(ctx context.Context, userID, sessionID uuid.UUID) error {
	tx, err := r.db.BeginTxx(ctx, nil)
	if err != nil {
		return fmt.Errorf("enqueue summary: begin: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck

	if _, err := tx.ExecContext(ctx, enqueueSummarySQL, userID, sessionID); err != nil {
		return fmt.Errorf("enqueue summary: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE sessions SET summary_status = 'pending', updated_at = NOW()
		WHERE id = $1 AND summary_status <> 'pending'`, sessionID); err != nil {
		return fmt.Errorf("enqueue summary: status: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("enqueue summary: commit: %w", err)
	}
	return nil
}

func (r *jobRepository) EnqueueRescore(ctx context.Context, userID, trackConfigID uuid.UUID, fromDay *time.Time) error {
	var day *time.Time
	if fromDay != nil {
		d := utcDay(*fromDay)
		day = &d
	}
	if _, err := r.db.ExecContext(ctx, enqueueRescoreSQL, userID, trackConfigID, day); err != nil {
		return fmt.Errorf("enqueue rescore: %w", err)
	}
	return nil
}

// Claim takes the lease in the same statement that finds the jobs, so the
// SKIP LOCKED row locks and the lease cannot be separated by a crash.
func (r *jobRepository) Claim(ctx context.Context, limit int, lease time.Duration) ([]model.AnalysisJob, error) {
	var out []model.AnalysisJob
	err := r.db.SelectContext(ctx, &out, `
		UPDATE analysis_jobs j
		SET locked_until = now() + make_interval(secs => $2),
		    attempts     = j.attempts + 1
		FROM (
			SELECT id FROM analysis_jobs
			WHERE status = 'pending'
			  AND run_after <= now()
			  AND (locked_until IS NULL OR locked_until < now())
			ORDER BY run_after, id
			FOR UPDATE SKIP LOCKED
			LIMIT $1
		) due
		WHERE j.id = due.id
		RETURNING j.id, j.kind, j.user_id, j.session_id, j.track_config_id,
		          j.from_day, j.attempts, j.updated_at, j.locked_until`,
		limit, lease.Seconds(),
	)
	if err != nil {
		return nil, fmt.Errorf("claim jobs: %w", err)
	}
	return out, nil
}

// Complete and Fail are fenced on the lease the claim took (locked_until). A
// runner that outlives its lease while another instance claims the job would
// otherwise delete, or fail for good, a job it no longer owns. The lease is
// compared rather than the attempt count because a release resets the count,
// so two different claims can share one; every claim's lease is a distinct
// moment.
func (r *jobRepository) Complete(ctx context.Context, job model.AnalysisJob) (bool, error) {
	res, err := r.db.ExecContext(ctx,
		`DELETE FROM analysis_jobs WHERE id = $1 AND updated_at = $2 AND locked_until = $3`,
		job.ID, job.UpdatedAt, job.LockedUntil)
	if err != nil {
		return false, fmt.Errorf("complete job: %w", err)
	}
	if n, _ := res.RowsAffected(); n > 0 {
		return true, nil
	}
	// Requested again while it ran: run it again with the merged request. The
	// attempt count restarts, because this run succeeded. Still fenced, so a
	// stale runner cannot release a job its successor is running.
	res, err = r.db.ExecContext(ctx, `
		UPDATE analysis_jobs SET locked_until = NULL, attempts = 0, run_after = now()
		WHERE id = $1 AND locked_until = $2`, job.ID, job.LockedUntil)
	if err != nil {
		return false, fmt.Errorf("release re-requested job: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return false, fmt.Errorf("complete job %d: %w", job.ID, model.ErrLeaseLost)
	}
	return false, nil
}

func (r *jobRepository) Fail(ctx context.Context, job model.AnalysisJob, cause error, maxAttempts int, backoff time.Duration) (bool, error) {
	var status string
	err := r.db.QueryRowxContext(ctx, `
		UPDATE analysis_jobs
		SET last_error   = $2,
		    locked_until = NULL,
		    status       = CASE WHEN attempts >= $3 THEN 'failed' ELSE 'pending' END,
		    run_after    = now() + make_interval(secs => $4)
		WHERE id = $1 AND locked_until = $5
		RETURNING status`,
		job.ID, cause.Error(), maxAttempts, backoff.Seconds(), job.LockedUntil,
	).Scan(&status)
	if errors.Is(err, sql.ErrNoRows) {
		return false, fmt.Errorf("fail job %d: %w", job.ID, model.ErrLeaseLost)
	}
	if err != nil {
		return false, fmt.Errorf("fail job: %w", err)
	}
	return status == "failed", nil
}

func (r *jobRepository) SetSummaryStatus(ctx context.Context, sessionID uuid.UUID, status string, attempts int) error {
	if _, err := r.db.ExecContext(ctx, `
		UPDATE sessions SET summary_status = $2, summary_attempts = $3, updated_at = NOW()
		WHERE id = $1`, sessionID, status, attempts); err != nil {
		return fmt.Errorf("set summary status: %w", err)
	}
	return nil
}
