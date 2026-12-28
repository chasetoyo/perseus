package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/lib/pq"
	"go.uber.org/zap"

	"perseus/internal/model"
)

// uploadIDIndex is the unique index on (user_id, upload_id) for live sessions.
const uploadIDIndex = "idx_sessions_user_upload_id"

// TelemetryRepository describes persistence operations for telemetry data.
type TelemetryRepository interface {
	// Sessions
	CreateSession(ctx context.Context, userID uuid.UUID, trackConfigID, vehicleID *uuid.UUID, sessionType model.SessionType, status model.SessionStatus, startedAt time.Time) (*model.Session, error)
	GetSessionByID(ctx context.Context, id uuid.UUID) (*model.Session, error)
	GetActiveSessionByUserID(ctx context.Context, userID uuid.UUID, cutoff time.Time) (*model.Session, error)
	UpdateSession(ctx context.Context, id uuid.UUID, status model.SessionStatus, endedAt *time.Time) error
	ListSessionsByUserID(ctx context.Context, userID uuid.UUID, params model.SessionQueryParams) ([]model.Session, int, error)
	FindOverlappingSession(ctx context.Context, userID uuid.UUID, startedAt, endedAt time.Time) (*model.Session, error)
	FindSessionByUploadID(ctx context.Context, userID uuid.UUID, uploadID string) (*model.Session, error)
	CreateBackfillSession(ctx context.Context, userID uuid.UUID, trackConfigID, vehicleID *uuid.UUID, sessionType model.SessionType, startedAt time.Time, uploadID *string) (*model.Session, error)
	ListExpiredActiveSessions(ctx context.Context, cutoff time.Time) ([]model.Session, error)

	// Backfill chunks
	//
	// IngestBackfillChunk claims a chunk, creates the laps its samples belong
	// to, and inserts the samples, all in one transaction. It reports whether
	// this call landed the chunk: false means an earlier call already did and
	// nothing was written. A chunk is therefore either fully present with its
	// claim or entirely absent, which is what lets a client retry after a
	// timeout without ever being told "uploaded" for a session with no samples.
	//
	// rows must carry LapNumber; their LapID is filled in from lapStarts,
	// which names each lap the chunk touches and when it began.
	IngestBackfillChunk(ctx context.Context, sessionID uuid.UUID, chunkIndex int, lapStarts map[int]time.Time, rows []model.TelemetrySample) (bool, error)

	// Laps
	CreateLap(ctx context.Context, sessionID uuid.UUID, lapNumber int, startedAt time.Time) (*model.Lap, error)
	GetLapBySessionAndNumber(ctx context.Context, sessionID uuid.UUID, lapNumber int) (*model.Lap, error)
	CloseLap(ctx context.Context, lapID uuid.UUID, endedAt time.Time) error
	// SetLapTimings writes started_at, ended_at and duration_ms of many laps
	// in one statement, nils included.
	SetLapTimings(ctx context.Context, laps []model.Lap) error
	LapBoundsBySessionID(ctx context.Context, sessionID uuid.UUID) (map[int]model.LapBounds, error)
	ListLapsBySessionID(ctx context.Context, sessionID uuid.UUID) ([]model.Lap, error)
	GetLapByID(ctx context.Context, lapID uuid.UUID) (*model.Lap, error)

	// Samples
	BulkInsertSamples(ctx context.Context, samples []model.TelemetrySample) error
	// ListSamples returns one page and, where it is known without a second
	// pass, the total: from the page itself on the last page, from a COUNT
	// on the first. A page between returns nil.
	ListSamples(ctx context.Context, sessionID uuid.UUID, params model.TelemetryQueryParams) ([]model.TelemetrySample, *int, error)
	// GetSamplesForLap returns every sample of one lap, unpaginated. The
	// comparison endpoints need a whole lap at once; ListSamples caps at a
	// page and a long lap at 20 Hz exceeds it.
	GetSamplesForLap(ctx context.Context, lapID uuid.UUID) ([]model.TelemetrySample, error)
	// GetMotionSamples returns a session's samples without the obd column, on
	// one lap when lap is set. For readers that only need position, speed and
	// acceleration.
	GetMotionSamples(ctx context.Context, sessionID uuid.UUID, lap *int) ([]model.TelemetrySample, error)

	// Analysis (Phase 1 foundations)
	UpdateLapQualities(ctx context.Context, laps []model.Lap) error
	UpdateSampleDistances(ctx context.Context, samples []model.TelemetrySample) error
	RescaleSessionAccel(ctx context.Context, sessionID uuid.UUID, factor float64) error
	UpdateSessionFrameAlignment(ctx context.Context, sessionID uuid.UUID, rotationRad, confidence *float64) error
	GetConfigGeometryForSession(ctx context.Context, sessionID uuid.UUID) (*model.ConfigGeometry, error)

	// Summary
	GetSummaryBySessionID(ctx context.Context, sessionID uuid.UUID) (*model.SessionSummary, error)
	// ListSummariesBySessionIDs returns the full summaries of those sessions
	// that have one, keyed by session id.
	ListSummariesBySessionIDs(ctx context.Context, sessionIDs []uuid.UUID) (map[uuid.UUID]*model.SessionSummary, error)
	UpsertSummary(ctx context.Context, summary *model.SessionSummary) error
	GetAllSamplesForSession(ctx context.Context, sessionID uuid.UUID) ([]model.TelemetrySample, error)
	DeleteSession(ctx context.Context, id uuid.UUID) error

	// ListSessionChanges returns a user's live sessions whose (updated_at, id)
	// is after the given pair, oldest first, at most limit of them. Keyed on the
	// pair, not the time alone, so a bulk re-score that stamps many rows with
	// the same now() neither repeats nor skips rows across a page boundary.
	ListSessionChanges(ctx context.Context, userID uuid.UUID, afterUpdated time.Time, afterID uuid.UUID, limit int) ([]model.Session, error)

	// ListSessionDeletions returns the ids of sessions the user deleted after
	// the given time, oldest first, at most limit of them.
	ListSessionDeletions(ctx context.Context, userID uuid.UUID, after time.Time, limit int) ([]uuid.UUID, error)

	// PurgeSessionDeletions removes deletion records older than before and
	// reports how many it removed.
	PurgeSessionDeletions(ctx context.Context, before time.Time) (int64, error)

	// ListSummaryBriefs returns the list-row slice of each session's summary,
	// for those that have one.
	ListSummaryBriefs(ctx context.Context, sessionIDs []uuid.UUID) ([]model.SessionSummaryBrief, error)
}

const sessionColumns = `id, user_id, track_config_id, vehicle_id, session_type, status, started_at, ended_at, upload_id,
	accel_rotation_rad, accel_rotation_confidence, summary_status, summary_attempts,
	is_personal_best, deleted, deleted_at, created_at, updated_at`

const lapColumns = `id, session_id, lap_number, started_at, ended_at, duration_ms, quality, quality_reason, quality_reason_code, created_at`

const sampleColumns = `id, session_id, lap_id, elapsed_s, lap_number,
	gps_update, gps_delay_s, accuracy_m, lat, lng, altitude_m,
	speed_mph, heading, accel_x, accel_y, accel_z,
	obd_update, obd, distance_m, recorded_at`

const qualifiedSampleColumns = `t.id, t.session_id, t.lap_id, t.elapsed_s, t.lap_number,
	t.gps_update, t.gps_delay_s, t.accuracy_m, t.lat, t.lng, t.altitude_m,
	t.speed_mph, t.heading, t.accel_x, t.accel_y, t.accel_z,
	t.obd_update, t.obd, t.distance_m, t.recorded_at`

// motionSampleColumns is sampleColumns without obd, the one wide column.
const motionSampleColumns = `id, session_id, lap_id, elapsed_s, lap_number,
	gps_update, gps_delay_s, accuracy_m, lat, lng, altitude_m,
	speed_mph, heading, accel_x, accel_y, accel_z,
	obd_update, distance_m, recorded_at`

// telemetryRepository is a sqlx-backed TelemetryRepository implementation.
type telemetryRepository struct {
	db  *sqlx.DB
	log *zap.Logger
}

// NewTelemetryRepository constructs a TelemetryRepository backed by sqlx.
func NewTelemetryRepository(db *sqlx.DB, log *zap.Logger) TelemetryRepository {
	return &telemetryRepository{db: db, log: log}
}

// ── Sessions ──────────────────────────────────────────────────────────────────

func (r *telemetryRepository) CreateSession(ctx context.Context, userID uuid.UUID, trackConfigID, vehicleID *uuid.UUID, sessionType model.SessionType, status model.SessionStatus, startedAt time.Time) (*model.Session, error) {
	s, err := r.insertSession(ctx, userID, trackConfigID, `
		INSERT INTO sessions (id, user_id, track_config_id, vehicle_id, session_type, status, started_at, created_at, updated_at)
		VALUES (uuid_generate_v4(), $1, $2, $3, $4, $5, $6, NOW(), NOW())
		RETURNING `+sessionColumns,
		userID, trackConfigID, vehicleID, string(sessionType), string(status), startedAt,
	)
	if err != nil {
		return nil, fmt.Errorf("create session: %w", err)
	}
	r.touchTrackForConfig(ctx, trackConfigID)
	return s, nil
}

// insertSession runs an INSERT ... RETURNING sessionColumns and, in the same
// transaction, settles which session is the best at its layout: the first one
// there is the best until another beats it.
func (r *telemetryRepository) insertSession(ctx context.Context, userID uuid.UUID, trackConfigID *uuid.UUID, query string, args ...interface{}) (*model.Session, error) {
	tx, err := r.db.BeginTxx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck

	if trackConfigID != nil {
		if err := lockBests(ctx, tx, userID, *trackConfigID); err != nil {
			return nil, err
		}
	}
	var s model.Session
	if err := tx.QueryRowxContext(ctx, query, args...).StructScan(&s); err != nil {
		return nil, err
	}
	if trackConfigID != nil {
		if err := flagBestSession(ctx, tx, userID, *trackConfigID); err != nil {
			return nil, err
		}
		if err := tx.GetContext(ctx, &s.IsPersonalBest,
			`SELECT is_personal_best FROM sessions WHERE id = $1`, s.ID); err != nil {
			return nil, fmt.Errorf("read best flag: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit: %w", err)
	}
	return &s, nil
}

// CreateBackfillSession creates a historical session tagged with the client's
// upload id. Separate from CreateSession because only backfill has an upload to
// identify — live sessions are matched by user and recency instead.
func (r *telemetryRepository) CreateBackfillSession(ctx context.Context, userID uuid.UUID, trackConfigID, vehicleID *uuid.UUID, sessionType model.SessionType, startedAt time.Time, uploadID *string) (*model.Session, error) {
	// A client names the layout, so it is checked here, where every route that
	// creates a backfill session passes. Without this a driver could file a
	// session under another driver's private layout — which locks that layout
	// against its owner's edits — or under a layout that does not exist.
	if trackConfigID != nil {
		visible, err := r.configVisibleTo(ctx, userID, *trackConfigID)
		if err != nil {
			return nil, err
		}
		if !visible {
			return nil, model.ErrNotFound
		}
	}
	s, err := r.insertSession(ctx, userID, trackConfigID, `
		INSERT INTO sessions (id, user_id, track_config_id, vehicle_id, session_type, status, started_at, upload_id, created_at, updated_at)
		VALUES (uuid_generate_v4(), $1, $2, $3, $4, $5, $6, $7, NOW(), NOW())
		RETURNING `+sessionColumns,
		userID, trackConfigID, vehicleID, string(sessionType), string(model.SessionStatusHistorical), startedAt, uploadID,
	)
	if err != nil {
		// Two requests with one upload id can both miss FindSessionByUploadID
		// and race to here. The unique index lets exactly one in; the loser is
		// told it conflicted so the caller can adopt the winner's session
		// rather than fail an upload that is in fact fine.
		if pgErrCode(err) == "23505" && pgErrConstraint(err) == uploadIDIndex {
			return nil, fmt.Errorf("create backfill session: %w", model.ErrConflict)
		}
		return nil, fmt.Errorf("create backfill session: %w", err)
	}
	r.touchTrackForConfig(ctx, trackConfigID)
	return s, nil
}

// configVisibleTo reports whether a layout exists and the user may see it: not
// deleted, and both layout and track official or the user's own. It is the
// predicate TrackRepository.CandidateConfigsNear applies, and the two must
// agree or an import could create a layout it then cannot file a session under.
func (r *telemetryRepository) configVisibleTo(ctx context.Context, userID, configID uuid.UUID) (bool, error) {
	var visible bool
	err := r.db.QueryRowxContext(ctx, `
		SELECT EXISTS (
			SELECT 1
			FROM track_configs tc
			JOIN tracks t ON t.id = tc.track_id
			WHERE tc.id = $1
			  AND tc.deleted = false
			  AND t.deleted  = false
			  AND (t.official  = true OR t.user_id    = $2)
			  AND (tc.official = true OR tc.created_by = $2)
		)`, configID, userID).Scan(&visible)
	if err != nil {
		return false, fmt.Errorf("check track config visibility: %w", err)
	}
	return visible, nil
}

// FindSessionByUploadID returns the session already created for this upload, if
// any. Returns model.ErrNotFound when the upload has not been seen.
func (r *telemetryRepository) FindSessionByUploadID(ctx context.Context, userID uuid.UUID, uploadID string) (*model.Session, error) {
	var s model.Session
	err := r.db.QueryRowxContext(ctx, `
		SELECT `+sessionColumns+`
		FROM sessions
		WHERE user_id = $1 AND upload_id = $2 AND deleted = false`,
		userID, uploadID,
	).StructScan(&s)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, model.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("find session by upload id: %w", err)
	}
	return &s, nil
}

// IngestBackfillChunk lands one backfill chunk atomically.
//
// The claim is the first statement of the transaction, and it is what makes a
// replay a no-op: the primary key admits one winner, and a concurrent retry of
// the same chunk blocks on that row until the winner commits (then loses) or
// rolls back (then wins, and ingests). If anything after the claim fails the
// claim rolls back with it, so a retry starts clean instead of finding a chunk
// marked done that has no samples behind it.
//
// This is deliberately not a claim followed by an insert with a cleanup on
// error: cleanup does not run when the request context is cancelled or the
// process dies, and those are exactly the failures a timeout retry follows.
func (r *telemetryRepository) IngestBackfillChunk(ctx context.Context, sessionID uuid.UUID, chunkIndex int, lapStarts map[int]time.Time, rows []model.TelemetrySample) (bool, error) {
	tx, err := r.db.BeginTxx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("begin backfill chunk: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck

	res, err := tx.ExecContext(ctx, `
		INSERT INTO backfill_chunks (session_id, chunk_index)
		VALUES ($1, $2)
		ON CONFLICT (session_id, chunk_index) DO NOTHING`,
		sessionID, chunkIndex,
	)
	if err != nil {
		return false, fmt.Errorf("claim backfill chunk: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("claim backfill chunk rows: %w", err)
	}
	if affected == 0 {
		return false, nil
	}

	lapIDs, err := upsertLaps(ctx, tx, sessionID, lapStarts)
	if err != nil {
		return false, err
	}
	for i := range rows {
		if rows[i].LapNumber == nil {
			return false, fmt.Errorf("sample %d has no lap number: %w", i, model.ErrBadRequest)
		}
		id, ok := lapIDs[*rows[i].LapNumber]
		if !ok {
			return false, fmt.Errorf("sample %d names lap %d, which the chunk did not declare: %w", i, *rows[i].LapNumber, model.ErrBadRequest)
		}
		rows[i].LapID = &id
	}
	if err := insertSamples(ctx, tx, rows); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("commit backfill chunk: %w", err)
	}
	return true, nil
}

// upsertLaps makes sure a lap row exists for every lap number and returns their
// ids. A lap that already exists keeps its started_at: it was created by an
// earlier chunk, and closeBackfilledLaps rewrites the bounds from the stored
// samples once the upload finishes.
//
// Laps are inserted in ascending order so two chunks of one session running
// concurrently take their row locks in the same order and cannot deadlock.
func upsertLaps(ctx context.Context, tx *sqlx.Tx, sessionID uuid.UUID, lapStarts map[int]time.Time) (map[int]uuid.UUID, error) {
	numbers := make([]int, 0, len(lapStarts))
	for n := range lapStarts {
		numbers = append(numbers, n)
	}
	sort.Ints(numbers)
	starts := make([]time.Time, len(numbers))
	for i, n := range numbers {
		starts[i] = lapStarts[n]
	}

	// The no-op DO UPDATE is what makes RETURNING yield the existing row;
	// DO NOTHING returns nothing on conflict. WITH ORDINALITY plus ORDER BY
	// keeps the insert in ascending lap order.
	rows, err := tx.QueryxContext(ctx, `
		INSERT INTO laps (id, session_id, lap_number, started_at, created_at)
		SELECT uuid_generate_v4(), $1, v.lap_number, v.started_at, NOW()
		FROM unnest($2::int[], $3::timestamptz[]) WITH ORDINALITY AS v(lap_number, started_at, ord)
		ORDER BY v.ord
		ON CONFLICT (session_id, lap_number) DO UPDATE SET lap_number = EXCLUDED.lap_number
		RETURNING lap_number, id`,
		sessionID, pq.Array(numbers), pq.Array(starts),
	)
	if err != nil {
		return nil, fmt.Errorf("upsert laps: %w", err)
	}
	defer rows.Close() //nolint:errcheck

	ids := make(map[int]uuid.UUID, len(numbers))
	for rows.Next() {
		var n int
		var id uuid.UUID
		if err := rows.Scan(&n, &id); err != nil {
			return nil, fmt.Errorf("scan upserted lap: %w", err)
		}
		ids[n] = id
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("upsert laps: %w", err)
	}
	return ids, nil
}

func (r *telemetryRepository) GetSessionByID(ctx context.Context, id uuid.UUID) (*model.Session, error) {
	var s model.Session
	err := r.db.QueryRowxContext(ctx,
		`SELECT `+sessionColumns+` FROM sessions WHERE id = $1 AND deleted = false`, id,
	).StructScan(&s)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, model.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get session: %w", err)
	}
	return &s, nil
}

func (r *telemetryRepository) GetActiveSessionByUserID(ctx context.Context, userID uuid.UUID, cutoff time.Time) (*model.Session, error) {
	var s model.Session
	err := r.db.QueryRowxContext(ctx, `
		SELECT `+sessionColumns+`
		FROM sessions
		WHERE user_id = $1
		  AND status IN ('staging', 'active')
		  AND updated_at > $2
		  AND deleted = false
		ORDER BY updated_at DESC
		LIMIT 1`,
		userID, cutoff,
	).StructScan(&s)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, model.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get active session: %w", err)
	}
	return &s, nil
}

func (r *telemetryRepository) UpdateSession(ctx context.Context, id uuid.UUID, status model.SessionStatus, endedAt *time.Time) error {
	_, err := r.db.ExecContext(ctx, `
		UPDATE sessions SET status = $1, ended_at = $2, updated_at = NOW()
		WHERE id = $3`,
		string(status), endedAt, id,
	)
	if err != nil {
		return fmt.Errorf("update session: %w", err)
	}
	return nil
}

// DeleteSession soft-deletes a session and, in the same transaction, re-elects
// every personal best it held from the laps that remain and enqueues a
// re-score of the layout from the session's day on.
//
// One transaction because the two halves only make sense together. Run apart,
// a recompute that failed after a delete that succeeded left the deleted
// session's lap on the driver's shelf of bests indefinitely — a best no session
// in their list explains, and the benchmark Pace kept scoring them against.
func (r *telemetryRepository) DeleteSession(ctx context.Context, id uuid.UUID) error {
	tx, err := r.db.BeginTxx(ctx, nil)
	if err != nil {
		return fmt.Errorf("delete session: begin: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck

	var (
		userID        uuid.UUID
		trackConfigID *uuid.UUID
		startedAt     time.Time
	)
	err = tx.QueryRowxContext(ctx, `
		SELECT user_id, track_config_id, started_at
		FROM sessions WHERE id = $1 AND deleted = false`, id).Scan(&userID, &trackConfigID, &startedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return model.ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("delete session: %w", err)
	}
	if trackConfigID != nil {
		if err := lockBests(ctx, tx, userID, *trackConfigID); err != nil {
			return fmt.Errorf("delete session: %w", err)
		}
	}
	res, err := tx.ExecContext(ctx, `
		UPDATE sessions SET deleted = true, deleted_at = NOW(), updated_at = NOW()
		WHERE id = $1 AND deleted = false`, id)
	if err != nil {
		return fmt.Errorf("delete session: %w", err)
	}
	// Another request may have deleted it while this one waited for the lock.
	if n, err := res.RowsAffected(); err != nil {
		return fmt.Errorf("delete session: rows: %w", err)
	} else if n == 0 {
		return model.ErrNotFound
	}

	// The record other devices learn the deletion from: id and time only.
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO session_deletions (session_id, user_id, deleted_at)
		VALUES ($1, $2, NOW())
		ON CONFLICT (session_id) DO NOTHING`, id, userID); err != nil {
		return fmt.Errorf("delete session: record deletion: %w", err)
	}
	if _, err := tx.ExecContext(ctx, recomputeBestsForSessionSQL, id); err != nil {
		return fmt.Errorf("delete session: recompute personal bests: %w", err)
	}
	// Every later session at the layout may have been measured against this
	// one's laps. The job is enqueued here, in the same transaction, so a
	// delete can never commit without the re-score that follows from it.
	if trackConfigID != nil {
		if err := flagBestSession(ctx, tx, userID, *trackConfigID); err != nil {
			return fmt.Errorf("delete session: %w", err)
		}
		if _, err := tx.ExecContext(ctx, enqueueRescoreSQL,
			userID, *trackConfigID, utcDay(startedAt)); err != nil {
			return fmt.Errorf("delete session: enqueue rescore: %w", err)
		}
	} else if err := refreshDriverStats(ctx, tx, userID); err != nil {
		// No layout means no re-score to update the driver's totals.
		return fmt.Errorf("delete session: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("delete session: commit: %w", err)
	}

	r.touchTrackForConfig(ctx, trackConfigID)
	return nil
}

// touchTrackForConfig bumps the updated_at of the track a layout belongs to.
//
// A layout's has_sessions flips when its first session lands or its last one
// is deleted, but nothing on the track or layout row changes — and the app
// syncs tracks with updated_after, so without this a driver's catalog would
// keep showing a layout as editable after they had timed on it. Best effort:
// the session is already written, and a missed touch costs a stale lock badge
// until the weekly full rebuild, which the server re-checks on edit anyway.
func (r *telemetryRepository) touchTrackForConfig(ctx context.Context, trackConfigID *uuid.UUID) {
	if trackConfigID == nil {
		return
	}
	_, err := r.db.ExecContext(ctx, `
		UPDATE tracks SET updated_at = NOW()
		WHERE id = (SELECT track_id FROM track_configs WHERE id = $1)`, *trackConfigID)
	if err != nil {
		r.log.Warn("failed to touch track after session change",
			zap.String("track_config_id", trackConfigID.String()), zap.Error(err))
	}
}

func (r *telemetryRepository) ListSessionsByUserID(ctx context.Context, userID uuid.UUID, params model.SessionQueryParams) ([]model.Session, int, error) {
	whereClause := `WHERE user_id = $1 AND deleted = false`
	args := []interface{}{userID}

	if params.Status != "" {
		args = append(args, string(params.Status))
		whereClause += fmt.Sprintf(` AND status = $%d`, len(args))
	}
	if params.SessionType != "" {
		args = append(args, string(params.SessionType))
		whereClause += fmt.Sprintf(` AND session_type = $%d`, len(args))
	}

	var total int
	if err := r.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sessions `+whereClause, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count sessions: %w", err)
	}

	limitArg := len(args) + 1
	offsetArg := len(args) + 2
	query := fmt.Sprintf(`SELECT `+sessionColumns+` FROM sessions `+whereClause+
		` ORDER BY started_at DESC LIMIT $%d OFFSET $%d`, limitArg, offsetArg)
	args = append(args, params.Limit, params.Offset)

	var sessions []model.Session
	if err := r.db.SelectContext(ctx, &sessions, query, args...); err != nil {
		return nil, 0, fmt.Errorf("list sessions: %w", err)
	}
	return sessions, total, nil
}

func (r *telemetryRepository) FindOverlappingSession(ctx context.Context, userID uuid.UUID, startedAt, endedAt time.Time) (*model.Session, error) {
	var s model.Session
	err := r.db.QueryRowxContext(ctx, `
		SELECT `+sessionColumns+`
		FROM sessions
		WHERE user_id = $1
		  AND started_at <= $3
		  AND (ended_at IS NULL OR ended_at >= $2)
		  AND status != 'historical'
		  AND deleted = false
		ORDER BY started_at DESC
		LIMIT 1`,
		userID, startedAt, endedAt,
	).StructScan(&s)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, model.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("find overlapping session: %w", err)
	}
	return &s, nil
}

func (r *telemetryRepository) ListExpiredActiveSessions(ctx context.Context, cutoff time.Time) ([]model.Session, error) {
	var sessions []model.Session
	err := r.db.SelectContext(ctx, &sessions, `
		SELECT `+sessionColumns+`
		FROM sessions
		WHERE status IN ('staging', 'active')
		  AND updated_at < $1
		  AND deleted = false`,
		cutoff,
	)
	if err != nil {
		return nil, fmt.Errorf("list expired sessions: %w", err)
	}
	return sessions, nil
}

// ── Laps ─────────────────────────────────────────────────────────────────────

func (r *telemetryRepository) CreateLap(ctx context.Context, sessionID uuid.UUID, lapNumber int, startedAt time.Time) (*model.Lap, error) {
	var l model.Lap
	err := r.db.QueryRowxContext(ctx, `
		INSERT INTO laps (id, session_id, lap_number, started_at, created_at)
		VALUES (uuid_generate_v4(), $1, $2, $3, NOW())
		RETURNING `+lapColumns,
		sessionID, lapNumber, startedAt,
	).StructScan(&l)
	if err != nil {
		return nil, fmt.Errorf("create lap: %w", err)
	}
	return &l, nil
}

func (r *telemetryRepository) GetLapBySessionAndNumber(ctx context.Context, sessionID uuid.UUID, lapNumber int) (*model.Lap, error) {
	var l model.Lap
	err := r.db.QueryRowxContext(ctx,
		`SELECT `+lapColumns+` FROM laps WHERE session_id = $1 AND lap_number = $2`,
		sessionID, lapNumber,
	).StructScan(&l)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, model.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get lap: %w", err)
	}
	return &l, nil
}

func (r *telemetryRepository) CloseLap(ctx context.Context, lapID uuid.UUID, endedAt time.Time) error {
	_, err := r.db.ExecContext(ctx, `
		UPDATE laps
		SET ended_at    = $1,
		    duration_ms = ROUND(EXTRACT(EPOCH FROM ($1 - started_at)) * 1000)::INTEGER
		WHERE id = $2`,
		endedAt, lapID,
	)
	if err != nil {
		return fmt.Errorf("close lap: %w", err)
	}
	return nil
}

// SetLapTimings writes each lap's started_at, ended_at and duration_ms as
// given, nils included, so re-sending the final chunk of an upload lands on the
// same rows with the same result. One statement for all laps, like
// UpdateLapQualities.
func (r *telemetryRepository) SetLapTimings(ctx context.Context, laps []model.Lap) error {
	if len(laps) == 0 {
		return nil
	}
	ids := make([]uuid.UUID, len(laps))
	starts := make([]time.Time, len(laps))
	ends := make([]sql.NullTime, len(laps))
	durations := make([]sql.NullInt64, len(laps))
	for i, l := range laps {
		ids[i], starts[i] = l.ID, l.StartedAt
		if l.EndedAt != nil {
			ends[i] = sql.NullTime{Time: *l.EndedAt, Valid: true}
		}
		if l.DurationMS != nil {
			durations[i] = sql.NullInt64{Int64: int64(*l.DurationMS), Valid: true}
		}
	}
	_, err := r.db.ExecContext(ctx, `
		UPDATE laps AS l
		SET started_at  = v.started_at,
		    ended_at    = v.ended_at,
		    duration_ms = v.duration_ms
		FROM unnest($1::uuid[], $2::timestamptz[], $3::timestamptz[], $4::integer[])
		     AS v(id, started_at, ended_at, duration_ms)
		WHERE l.id = v.id`,
		pq.Array(ids), pq.Array(starts), pq.Array(ends), pq.Array(durations),
	)
	if err != nil {
		return fmt.Errorf("set lap timings: %w", err)
	}
	return nil
}

// LapBoundsBySessionID returns the true first and last recorded_at per lap,
// computed from the samples already stored. Asking the database rather than the
// request body is what lets a lap split across two chunks come out with the
// duration it actually had.
func (r *telemetryRepository) LapBoundsBySessionID(ctx context.Context, sessionID uuid.UUID) (map[int]model.LapBounds, error) {
	rows, err := r.db.QueryxContext(ctx, `
		SELECT lap_number, MIN(recorded_at) AS started_at, MAX(recorded_at) AS ended_at
		FROM telemetry_samples
		WHERE session_id = $1 AND lap_number IS NOT NULL
		GROUP BY lap_number`,
		sessionID,
	)
	if err != nil {
		return nil, fmt.Errorf("lap bounds: %w", err)
	}
	defer rows.Close() //nolint:errcheck

	bounds := map[int]model.LapBounds{}
	for rows.Next() {
		var lapNumber int
		var b model.LapBounds
		if err := rows.Scan(&lapNumber, &b.StartedAt, &b.EndedAt); err != nil {
			return nil, fmt.Errorf("scan lap bounds: %w", err)
		}
		bounds[lapNumber] = b
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate lap bounds: %w", err)
	}
	return bounds, nil
}

func (r *telemetryRepository) ListLapsBySessionID(ctx context.Context, sessionID uuid.UUID) ([]model.Lap, error) {
	var laps []model.Lap
	err := r.db.SelectContext(ctx, &laps,
		`SELECT `+lapColumns+` FROM laps WHERE session_id = $1 ORDER BY lap_number ASC`,
		sessionID,
	)
	if err != nil {
		return nil, fmt.Errorf("list laps: %w", err)
	}
	return laps, nil
}

// GetLapByID fetches one lap by its own id, without needing the session it
// belongs to. The delta endpoint's personal-best reference is a lap in some
// earlier session the caller has never named.
func (r *telemetryRepository) GetLapByID(ctx context.Context, lapID uuid.UUID) (*model.Lap, error) {
	var l model.Lap
	err := r.db.QueryRowxContext(ctx,
		`SELECT `+lapColumns+` FROM laps WHERE id = $1`, lapID,
	).StructScan(&l)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, model.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get lap by id: %w", err)
	}
	return &l, nil
}

// ── Analysis (Phase 1 foundations) ────────────────────────────────────────────

// UpdateLapQualities writes the classifier's verdict for many laps at once.
//
// One statement rather than a loop: a long session is dozens of laps, and the
// round trips add up inside the summary worker's lock window. unnest turns the
// two arrays into a joinable table.
func (r *telemetryRepository) UpdateLapQualities(ctx context.Context, laps []model.Lap) error {
	if len(laps) == 0 {
		return nil
	}

	ids := make([]uuid.UUID, 0, len(laps))
	qualities := make([]string, 0, len(laps))
	reasons := make([]sql.NullString, 0, len(laps))
	codes := make([]sql.NullString, 0, len(laps))
	for _, l := range laps {
		ids = append(ids, l.ID)
		qualities = append(qualities, l.Quality)
		if l.QualityReason != nil {
			reasons = append(reasons, sql.NullString{String: *l.QualityReason, Valid: true})
		} else {
			reasons = append(reasons, sql.NullString{})
		}
		if l.QualityReasonCode != nil {
			codes = append(codes, sql.NullString{String: *l.QualityReasonCode, Valid: true})
		} else {
			codes = append(codes, sql.NullString{})
		}
	}

	_, err := r.db.ExecContext(ctx, `
		UPDATE laps AS l
		SET quality        = v.quality,
		    quality_reason = v.quality_reason,
		    quality_reason_code = v.quality_reason_code
		FROM (
			SELECT unnest($1::uuid[])  AS id,
			       unnest($2::text[])  AS quality,
			       unnest($3::text[])  AS quality_reason,
			       unnest($4::text[])  AS quality_reason_code
		) AS v
		WHERE l.id = v.id`,
		pq.Array(ids), pq.Array(qualities), pq.Array(reasons), pq.Array(codes),
	)
	if err != nil {
		return fmt.Errorf("update lap qualities: %w", err)
	}
	return nil
}

// UpdateSampleDistances writes distance_m for many samples at once. Samples
// with a nil DistanceM are skipped rather than written as NULL: the mapper
// leaves them nil precisely when it has nothing to say, and a session may be
// re-mapped later against better geometry.
func (r *telemetryRepository) UpdateSampleDistances(ctx context.Context, samples []model.TelemetrySample) error {
	ids := make([]uuid.UUID, 0, len(samples))
	distances := make([]float64, 0, len(samples))
	for _, s := range samples {
		if s.DistanceM == nil {
			continue
		}
		ids = append(ids, s.ID)
		distances = append(distances, *s.DistanceM)
	}
	if len(ids) == 0 {
		return nil
	}

	// Chunked: a 40-minute session at 20 Hz is ~48,000 samples, and a single
	// array parameter that size is worth neither the memory nor the risk of
	// exceeding the protocol's parameter limits.
	const chunkSize = 5000
	for start := 0; start < len(ids); start += chunkSize {
		end := min(start+chunkSize, len(ids))
		_, err := r.db.ExecContext(ctx, `
			UPDATE telemetry_samples AS t
			SET distance_m = v.distance_m
			FROM (
				SELECT unnest($1::uuid[])             AS id,
				       unnest($2::double precision[]) AS distance_m
			) AS v
			WHERE t.id = v.id
			  AND t.distance_m IS DISTINCT FROM v.distance_m`,
			pq.Array(ids[start:end]), pq.Array(distances[start:end]),
		)
		if err != nil {
			return fmt.Errorf("update sample distances: %w", err)
		}
	}
	return nil
}

// RescaleSessionAccel multiplies every stored acceleration of a session by
// factor and records the factor on the session. One statement, and only while
// no factor is recorded, so a retried or concurrent job cannot apply it twice.
func (r *telemetryRepository) RescaleSessionAccel(ctx context.Context, sessionID uuid.UUID, factor float64) error {
	_, err := r.db.ExecContext(ctx, `
		WITH claimed AS (
			UPDATE sessions
			SET accel_scale = $2, updated_at = NOW()
			WHERE id = $1 AND accel_scale IS NULL
			RETURNING id
		)
		UPDATE telemetry_samples AS t
		SET accel_x = t.accel_x * $2,
		    accel_y = t.accel_y * $2,
		    accel_z = t.accel_z * $2
		FROM claimed
		WHERE t.session_id = claimed.id`,
		sessionID, factor,
	)
	if err != nil {
		return fmt.Errorf("rescale session accel: %w", err)
	}
	return nil
}

// UpdateSessionFrameAlignment records the derived accelerometer rotation.
// Nil values clear it, which is the correct record of a session whose frame
// could not be established.
func (r *telemetryRepository) UpdateSessionFrameAlignment(ctx context.Context, sessionID uuid.UUID, rotationRad, confidence *float64) error {
	_, err := r.db.ExecContext(ctx, `
		UPDATE sessions
		SET accel_rotation_rad        = $2,
		    accel_rotation_confidence = $3,
		    updated_at                = NOW()
		WHERE id = $1`,
		sessionID, rotationRad, confidence,
	)
	if err != nil {
		return fmt.Errorf("update session frame alignment: %w", err)
	}
	return nil
}

// GetConfigGeometryForSession returns the geometry of the config the session
// was recorded against: the driving line distance mapping projects onto, and
// the split lines and corners segmentation is derived from.
//
// One query for all three because the summary pipeline needs them together and
// they come from the same row. Returns nil, nil when the session has no config
// at all; individual fields are nil when the config simply lacks that geometry.
// Both are ordinary — most seeded configs have none of it — and mean the
// dependent analysis is unavailable rather than broken.
func (r *telemetryRepository) GetConfigGeometryForSession(ctx context.Context, sessionID uuid.UUID) (*model.ConfigGeometry, error) {
	var geom model.ConfigGeometry
	err := r.db.QueryRowxContext(ctx, `
		SELECT tc.sample_driving_line, tc.split_lines, tc.corners, tc.start_line
		FROM sessions s
		JOIN track_configs tc ON tc.id = s.track_config_id
		WHERE s.id = $1`, sessionID,
	).StructScan(&geom)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get config geometry for session: %w", err)
	}
	return &geom, nil
}

// ── Samples ───────────────────────────────────────────────────────────────────

// Samples are inserted sampleInsertBatch rows to a statement. One statement per
// row made a 34,000-sample import cost 34,000 round trips; at this size it is
// seventeen. The cap is Postgres's limit of 65,535 bind parameters per
// statement: 2,000 rows of sampleInsertColumns parameters each stays well under.
const (
	sampleInsertBatch   = 2000
	sampleInsertColumns = 19
	sampleInsertHead    = `INSERT INTO telemetry_samples (
		id, session_id, lap_id, elapsed_s, lap_number,
		gps_update, gps_delay_s, accuracy_m, lat, lng, altitude_m,
		speed_mph, heading, accel_x, accel_y, accel_z,
		obd_update, obd, recorded_at
	) VALUES `
)

func (r *telemetryRepository) BulkInsertSamples(ctx context.Context, samples []model.TelemetrySample) error {
	if len(samples) == 0 {
		return nil
	}
	tx, err := r.db.BeginTxx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin transaction: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck

	if err := insertSamples(ctx, tx, samples); err != nil {
		return err
	}
	return tx.Commit()
}

// insertSamples writes samples in batches on the caller's transaction, so the
// caller decides what else commits or rolls back with them.
func insertSamples(ctx context.Context, tx *sqlx.Tx, samples []model.TelemetrySample) error {
	for from := 0; from < len(samples); from += sampleInsertBatch {
		to := min(from+sampleInsertBatch, len(samples))
		query, args := buildSampleInsert(samples[from:to])
		if _, err := tx.ExecContext(ctx, query, args...); err != nil {
			return fmt.Errorf("insert samples %d-%d: %w", from, to, err)
		}
	}
	return nil
}

// buildSampleInsert renders one multi-row INSERT for the samples.
func buildSampleInsert(samples []model.TelemetrySample) (string, []interface{}) {
	var sb strings.Builder
	sb.Grow(len(sampleInsertHead) + len(samples)*sampleInsertColumns*6)
	sb.WriteString(sampleInsertHead)
	args := make([]interface{}, 0, len(samples)*sampleInsertColumns)

	for i := range samples {
		s := &samples[i]
		if i > 0 {
			sb.WriteByte(',')
		}
		sb.WriteByte('(')
		for c := 1; c <= sampleInsertColumns; c++ {
			if c > 1 {
				sb.WriteByte(',')
			}
			sb.WriteByte('$')
			sb.WriteString(strconv.Itoa(i*sampleInsertColumns + c))
		}
		sb.WriteByte(')')
		args = append(args,
			s.ID, s.SessionID, s.LapID, s.ElapsedS, s.LapNumber,
			s.GPSUpdate, s.GPSDelayS, s.AccuracyM, s.Lat, s.Lng, s.AltitudeM,
			s.SpeedMPH, s.Heading, s.AccelX, s.AccelY, s.AccelZ,
			s.OBDUpdate, s.OBD, s.RecordedAt,
		)
	}
	return sb.String(), args
}

func (r *telemetryRepository) ListSamples(ctx context.Context, sessionID uuid.UUID, params model.TelemetryQueryParams) ([]model.TelemetrySample, *int, error) {
	lapFilter := ""
	selectArgs := []interface{}{sessionID}
	if params.Lap != nil {
		lapFilter = " AND lap_number = $2"
		selectArgs = append(selectArgs, *params.Lap)
	}
	countArgs := append([]interface{}{}, selectArgs...)

	limitIdx := len(selectArgs) + 1
	offsetIdx := len(selectArgs) + 2
	query := fmt.Sprintf(
		`SELECT `+sampleColumns+` FROM telemetry_samples WHERE session_id = $1`+lapFilter+
			` ORDER BY elapsed_s ASC LIMIT $%d OFFSET $%d`,
		limitIdx, offsetIdx,
	)
	selectArgs = append(selectArgs, params.Limit, params.Offset)

	var samples []model.TelemetrySample
	if err := r.db.SelectContext(ctx, &samples, query, selectArgs...); err != nil {
		return nil, nil, fmt.Errorf("list samples: %w", err)
	}

	// A short page is the last, so it carries the total; past the end it
	// says nothing, since the offset may overshoot by any amount.
	if len(samples) < params.Limit && (len(samples) > 0 || params.Offset == 0) {
		total := params.Offset + len(samples)
		return samples, &total, nil
	}
	if params.Offset != 0 {
		return samples, nil, nil
	}
	var total int
	if err := r.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM telemetry_samples WHERE session_id = $1`+lapFilter,
		countArgs...,
	).Scan(&total); err != nil {
		return nil, nil, fmt.Errorf("count samples: %w", err)
	}
	return samples, &total, nil
}

// GetSamplesForLap returns one lap's samples in recording order.
//
// Joined through laps so the lookup runs on (session_id, lap_number), which
// idx_telemetry_session_lap_elapsed covers; no index starts with lap_id.
//
// Unpaginated on purpose. Every consumer — the delta trace, a lap overlay —
// needs the whole lap or none of it, and a two-minute lap at 20 Hz is 2,400
// rows, past ListSamples's page cap and small enough that paging it would only
// force the caller to reassemble what the database already had in order.
func (r *telemetryRepository) GetSamplesForLap(ctx context.Context, lapID uuid.UUID) ([]model.TelemetrySample, error) {
	var samples []model.TelemetrySample
	err := r.db.SelectContext(ctx, &samples,
		`SELECT `+qualifiedSampleColumns+`
		FROM laps l
		JOIN telemetry_samples t ON t.session_id = l.session_id AND t.lap_number = l.lap_number
		WHERE l.id = $1 AND t.lap_id = l.id
		ORDER BY t.elapsed_s ASC`,
		lapID,
	)
	if err != nil {
		return nil, fmt.Errorf("get samples for lap: %w", err)
	}
	return samples, nil
}

// ── Summary ───────────────────────────────────────────────────────────────────

const summaryColumns = `id, session_id, best_lap_ms, avg_lap_ms, top_speed_mph,
	lap_count, total_time_ms, top_accel_g, sector_times_ms,
	score_consistency, score_handling, score_overall,
	score_version, score_reasons, theoretical_best_ms, clean_lap_count,
	segment_count, segment_source,
	score_pace, score_control, score_improvement, score_confidence,
	score_execution, control_grip_score, control_smooth_score,
	pace_reference_ms, pace_reference_source, total_distance_m,
	duration_ms, avg_speed_mph, corner_count, trace_channels, computed_at,
	max_lat_g, max_long_g, peak_g`

func (r *telemetryRepository) ListSummariesBySessionIDs(ctx context.Context, sessionIDs []uuid.UUID) (map[uuid.UUID]*model.SessionSummary, error) {
	out := make(map[uuid.UUID]*model.SessionSummary, len(sessionIDs))
	if len(sessionIDs) == 0 {
		return out, nil
	}
	var rows []model.SessionSummary
	if err := r.db.SelectContext(ctx, &rows,
		`SELECT `+summaryColumns+` FROM session_summaries WHERE session_id = ANY($1)`,
		pq.Array(sessionIDs)); err != nil {
		return nil, fmt.Errorf("list summaries: %w", err)
	}
	for i := range rows {
		out[rows[i].SessionID] = &rows[i]
	}
	return out, nil
}

func (r *telemetryRepository) GetSummaryBySessionID(ctx context.Context, sessionID uuid.UUID) (*model.SessionSummary, error) {
	var s model.SessionSummary
	err := r.db.QueryRowxContext(ctx,
		`SELECT `+summaryColumns+` FROM session_summaries WHERE session_id = $1`, sessionID,
	).StructScan(&s)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, model.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get summary: %w", err)
	}
	return &s, nil
}

func (r *telemetryRepository) UpsertSummary(ctx context.Context, s *model.SessionSummary) error {
	_, err := r.db.ExecContext(ctx, `
		INSERT INTO session_summaries (
			id, session_id, best_lap_ms, avg_lap_ms, top_speed_mph,
			lap_count, total_time_ms, top_accel_g, sector_times_ms,
			score_consistency, score_handling, score_overall,
			score_version, score_reasons, theoretical_best_ms, clean_lap_count,
			segment_count, segment_source,
			score_pace, score_control, score_improvement, score_confidence,
			score_execution, control_grip_score, control_smooth_score,
			pace_reference_ms, pace_reference_source, total_distance_m,
			duration_ms, avg_speed_mph, corner_count, trace_channels, computed_at,
			max_lat_g, max_long_g, peak_g, created_at, updated_at
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,
		          $20,$21,$22,$23,$24,$25,$26,$27,$28,$29,$30,$31,$32,$33,$34,$35,$36,NOW(),NOW())
		ON CONFLICT (session_id) DO UPDATE SET
			best_lap_ms       = EXCLUDED.best_lap_ms,
			avg_lap_ms        = EXCLUDED.avg_lap_ms,
			top_speed_mph     = EXCLUDED.top_speed_mph,
			lap_count         = EXCLUDED.lap_count,
			total_time_ms     = EXCLUDED.total_time_ms,
			top_accel_g       = EXCLUDED.top_accel_g,
			sector_times_ms   = EXCLUDED.sector_times_ms,
			score_consistency = EXCLUDED.score_consistency,
			score_handling    = EXCLUDED.score_handling,
			score_overall     = EXCLUDED.score_overall,
			score_version     = EXCLUDED.score_version,
			score_reasons     = EXCLUDED.score_reasons,
			theoretical_best_ms = EXCLUDED.theoretical_best_ms,
			clean_lap_count     = EXCLUDED.clean_lap_count,
			segment_count       = EXCLUDED.segment_count,
			segment_source      = EXCLUDED.segment_source,
			score_pace            = EXCLUDED.score_pace,
			score_control         = EXCLUDED.score_control,
			score_improvement     = EXCLUDED.score_improvement,
			score_confidence      = EXCLUDED.score_confidence,
			score_execution       = EXCLUDED.score_execution,
			control_grip_score    = EXCLUDED.control_grip_score,
			control_smooth_score  = EXCLUDED.control_smooth_score,
			pace_reference_ms     = EXCLUDED.pace_reference_ms,
			pace_reference_source = EXCLUDED.pace_reference_source,
			total_distance_m      = EXCLUDED.total_distance_m,
			duration_ms           = EXCLUDED.duration_ms,
			avg_speed_mph         = EXCLUDED.avg_speed_mph,
			corner_count          = EXCLUDED.corner_count,
			trace_channels        = EXCLUDED.trace_channels,
			max_lat_g             = EXCLUDED.max_lat_g,
			max_long_g            = EXCLUDED.max_long_g,
			peak_g                = EXCLUDED.peak_g,
			computed_at       = EXCLUDED.computed_at,
			updated_at        = NOW()`,
		s.ID, s.SessionID, s.BestLapMS, s.AvgLapMS, s.TopSpeedMPH,
		s.LapCount, s.TotalTimeMS, s.TopAccelG, s.SectorTimesMS,
		s.ScoreConsistency, s.ScoreHandling, s.ScoreOverall,
		s.ScoreVersion, s.ScoreReasons, s.TheoreticalBestMS, s.CleanLapCount,
		s.SegmentCount, s.SegmentSource,
		s.ScorePace, s.ScoreControl, s.ScoreImprovement, s.ScoreConfidence,
		s.ScoreExecution, s.ControlGripScore, s.ControlSmoothScore,
		s.PaceReferenceMS, s.PaceReferenceSource, s.TotalDistanceM,
		s.DurationMS, s.AvgSpeedMPH, s.CornerCount, s.TraceChannels, s.ComputedAt,
		s.MaxLatG, s.MaxLongG, s.PeakG,
	)
	if err != nil {
		return fmt.Errorf("upsert summary: %w", err)
	}
	return nil
}

func (r *telemetryRepository) GetAllSamplesForSession(ctx context.Context, sessionID uuid.UUID) ([]model.TelemetrySample, error) {
	var samples []model.TelemetrySample
	err := r.db.SelectContext(ctx, &samples,
		`SELECT `+sampleColumns+` FROM telemetry_samples WHERE session_id = $1 ORDER BY elapsed_s ASC`,
		sessionID,
	)
	if err != nil {
		return nil, fmt.Errorf("get all samples: %w", err)
	}
	return samples, nil
}

func (r *telemetryRepository) GetMotionSamples(ctx context.Context, sessionID uuid.UUID, lap *int) ([]model.TelemetrySample, error) {
	query := `SELECT ` + motionSampleColumns + ` FROM telemetry_samples WHERE session_id = $1`
	args := []interface{}{sessionID}
	if lap != nil {
		query += ` AND lap_number = $2`
		args = append(args, *lap)
	}
	var samples []model.TelemetrySample
	if err := r.db.SelectContext(ctx, &samples, query+` ORDER BY elapsed_s ASC`, args...); err != nil {
		return nil, fmt.Errorf("get motion samples: %w", err)
	}
	return samples, nil
}

// ListSessionChanges walks (updated_at, id) as a keyset. Deleted sessions are
// not here — their ids come from ListSessionDeletions, so nothing of a deleted
// session is ever sent again.
func (r *telemetryRepository) ListSessionChanges(ctx context.Context, userID uuid.UUID, afterUpdated time.Time, afterID uuid.UUID, limit int) ([]model.Session, error) {
	var out []model.Session
	err := r.db.SelectContext(ctx, &out, `
		SELECT `+sessionColumns+`
		FROM sessions
		WHERE user_id = $1 AND deleted = false AND (updated_at, id) > ($2, $3)
		ORDER BY updated_at, id
		LIMIT $4`,
		userID, afterUpdated, afterID, limit)
	if err != nil {
		return nil, fmt.Errorf("list session changes: %w", err)
	}
	return out, nil
}

func (r *telemetryRepository) ListSessionDeletions(ctx context.Context, userID uuid.UUID, after time.Time, limit int) ([]uuid.UUID, error) {
	var out []uuid.UUID
	err := r.db.SelectContext(ctx, &out, `
		SELECT session_id FROM session_deletions
		WHERE user_id = $1 AND deleted_at > $2
		ORDER BY deleted_at, session_id
		LIMIT $3`,
		userID, after, limit)
	if err != nil {
		return nil, fmt.Errorf("list session deletions: %w", err)
	}
	return out, nil
}

func (r *telemetryRepository) PurgeSessionDeletions(ctx context.Context, before time.Time) (int64, error) {
	res, err := r.db.ExecContext(ctx, `DELETE FROM session_deletions WHERE deleted_at < $1`, before)
	if err != nil {
		return 0, fmt.Errorf("purge session deletions: %w", err)
	}
	return res.RowsAffected()
}

func (r *telemetryRepository) ListSummaryBriefs(ctx context.Context, sessionIDs []uuid.UUID) ([]model.SessionSummaryBrief, error) {
	if len(sessionIDs) == 0 {
		return nil, nil
	}
	query, args, err := sqlx.In(`
		SELECT session_id, best_lap_ms, lap_count, total_time_ms, top_speed_mph,
		       score_overall, score_confidence,
		       score_reasons->>'score_overall' AS score_overall_reason, computed_at
		FROM session_summaries WHERE session_id IN (?)`, sessionIDs)
	if err != nil {
		return nil, fmt.Errorf("list summary briefs: %w", err)
	}
	var out []model.SessionSummaryBrief
	if err := r.db.SelectContext(ctx, &out, r.db.Rebind(query), args...); err != nil {
		return nil, fmt.Errorf("list summary briefs: %w", err)
	}
	return out, nil
}
