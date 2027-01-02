package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/lib/pq"

	"perseus/internal/model"
)

// SharingRepository reads and writes who can see whom.
//
// Every read of another driver goes through driverFrom or viewableSession
// below, so the rules are written once. Every method takes the caller first.
type SharingRepository interface {
	// Driver returns another driver, or ErrNotFound if there is none, the
	// account was deleted, it has no profile, or either has blocked the other.
	Driver(ctx context.Context, caller, driver uuid.UUID) (*model.DriverRow, error)
	// SearchDrivers finds a public profile by how its username starts, and a
	// private one only by the whole of it.
	SearchDrivers(ctx context.Context, caller uuid.UUID, username string, limit int) ([]model.DriverRow, error)
	DriverStats(ctx context.Context, caller, driver uuid.UUID) (*model.SharedStats, error)
	// DriverPhoto returns the photo if the caller can see the profile.
	DriverPhoto(ctx context.Context, caller, driver uuid.UUID) ([]byte, error)

	// Follow follows a public profile, or asks to follow a private one.
	Follow(ctx context.Context, caller, driver uuid.UUID) error
	// Unfollow also takes back a request.
	Unfollow(ctx context.Context, caller, driver uuid.UUID) error
	AcceptFollower(ctx context.Context, caller, follower uuid.UUID) error
	// RemoveFollower also declines a request.
	RemoveFollower(ctx context.Context, caller, follower uuid.UUID) error
	// Followers lists accepted followers, or the requests still waiting.
	Followers(ctx context.Context, caller uuid.UUID, waiting bool, page model.PageParams) ([]model.DriverRow, int, error)
	// Following lists who the caller follows or has asked to.
	Following(ctx context.Context, caller uuid.UUID, page model.PageParams) ([]model.DriverRow, int, error)
	Counts(ctx context.Context, caller uuid.UUID) (*model.SocialCounts, error)

	// Block also ends following and named shares in both directions.
	Block(ctx context.Context, caller, driver uuid.UUID) error
	Unblock(ctx context.Context, caller, driver uuid.UUID) error
	Blocked(ctx context.Context, caller uuid.UUID) ([]model.DriverRow, error)

	// SetSessionVisibility and the share methods act on the caller's own
	// sessions and answer ErrNotFound for anyone else's.
	SetSessionVisibility(ctx context.Context, caller, session uuid.UUID, visibility string) (*model.Session, error)
	SessionShares(ctx context.Context, caller, session uuid.UUID) ([]model.DriverRow, error)
	ShareSession(ctx context.Context, caller, session, driver uuid.UUID) error
	UnshareSession(ctx context.Context, caller, session, driver uuid.UUID) error
	// LeaveSession takes a session shared with the caller off their list.
	LeaveSession(ctx context.Context, caller, session uuid.UUID) error

	// SharedSession returns another driver's session if the caller can open
	// it, and ErrNotFound otherwise.
	SharedSession(ctx context.Context, caller, session uuid.UUID) (*SharedSessionRow, error)
	// DriverSessions lists one driver's sessions that the caller can open.
	DriverSessions(ctx context.Context, caller, driver uuid.UUID, page model.PageParams) ([]SharedSessionRow, int, error)
	// Feed lists sessions by drivers the caller follows and those shared with
	// them by name.
	Feed(ctx context.Context, caller uuid.UUID, page model.PageParams) ([]SharedSessionRow, int, error)
	Layouts(ctx context.Context, ids []uuid.UUID) ([]model.SharedLayout, error)
	// SessionEnds returns where a session's first and last fixes were, or
	// nothing when it has none.
	SessionEnds(ctx context.Context, session uuid.UUID) ([]model.GeoPoint, error)
}

// SharedSessionRow is another driver's session as read.
type SharedSessionRow struct {
	ID            uuid.UUID           `db:"id"`
	TrackConfigID *uuid.UUID          `db:"track_config_id"`
	SessionType   model.SessionType   `db:"session_type"`
	Status        model.SessionStatus `db:"status"`
	StartedAt     time.Time           `db:"started_at"`
	EndedAt       *time.Time          `db:"ended_at"`
	SummaryStatus string              `db:"summary_status"`
	SharedByName  bool                `db:"shared_by_name"`
	Driver        model.DriverRow     `db:"driver"`
}

type sharingRepository struct {
	db *sqlx.DB
}

// NewSharingRepository constructs a SharingRepository backed by sqlx.
func NewSharingRepository(db *sqlx.DB) SharingRepository {
	return &sharingRepository{db: db}
}

// notBlocked is true when neither the caller, $1, nor the driver p has blocked
// the other.
const notBlocked = `NOT EXISTS (
	SELECT 1 FROM blocks k
	WHERE (k.blocker_id = $1 AND k.blocked_id = p.user_id)
	   OR (k.blocker_id = p.user_id AND k.blocked_id = $1))`

// callerExists refuses an account deleted moments ago, which the auth layer
// can go on recognising for up to a minute.
const callerExists = `EXISTS (SELECT 1 FROM users c WHERE c.id = $1 AND c.deleted = false)`

// driverColumns reads a model.DriverRow from driverFrom.
var driverColumns = []struct{ name, expr string }{
	{"id", "p.user_id"},
	{"username", "p.username"},
	{"first_name", "p.first_name"},
	{"last_name", "p.last_name"},
	{"has_photo", "p.profile_photo_url IS NOT NULL"},
	{"photo_tag", `COALESCE(substring(p.profile_photo_url FROM '\?v=.*$'), '')`},
	{"visibility", "p.visibility"},
	{"outgoing", "COALESCE(f.status, '')"},
	{"incoming", "COALESCE(b.status, '')"},
}

// selectDriver lists driverColumns, each name behind prefix.
func selectDriver(prefix string) string {
	out := make([]string, len(driverColumns))
	for i, c := range driverColumns {
		out[i] = fmt.Sprintf(`%s AS "%s%s"`, c.expr, prefix, c.name)
	}
	return strings.Join(out, ", ")
}

// driverJoins adds the account behind profile p, and where it and the caller,
// $1, stand with each other.
const driverJoins = `
	JOIN users u ON u.id = p.user_id AND u.deleted = false
	LEFT JOIN follows f ON f.follower_id = $1 AND f.followee_id = p.user_id
	LEFT JOIN follows b ON b.follower_id = p.user_id AND b.followee_id = $1`

// driverFrom is every other driver the caller, $1, may know exists.
const driverFrom = ` FROM profiles p` + driverJoins + `
	WHERE p.user_id <> $1 AND ` + callerExists + ` AND ` + notBlocked

// viewableSession is the one rule for opening another driver's session. It is
// finished, its driver's account exists, nobody is blocked, and then either it
// was shared with the caller by name, or it goes with a profile the caller can
// see.
const viewableSession = ` FROM sessions s JOIN profiles p ON p.user_id = s.user_id` + driverJoins + `
	LEFT JOIN session_shares h ON h.session_id = s.id AND h.user_id = $1
	WHERE s.user_id <> $1 AND s.deleted = false AND s.status IN ('closed', 'historical')
	  AND ` + callerExists + ` AND ` + notBlocked + `
	  AND (h.user_id IS NOT NULL
	       OR (s.visibility = 'profile' AND (p.visibility = 'public' OR f.status = 'accepted')))`

func selectSharedSession() string {
	return `SELECT s.id, s.track_config_id, s.session_type, s.status, s.started_at, s.ended_at,
		s.summary_status, h.user_id IS NOT NULL AS shared_by_name, ` + selectDriver("driver.")
}

func (r *sharingRepository) Driver(ctx context.Context, caller, driver uuid.UUID) (*model.DriverRow, error) {
	var d model.DriverRow
	err := r.db.GetContext(ctx, &d,
		`SELECT `+selectDriver("")+driverFrom+` AND p.user_id = $2`, caller, driver)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, model.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get driver: %w", err)
	}
	return &d, nil
}

func (r *sharingRepository) SearchDrivers(ctx context.Context, caller uuid.UUID, username string, limit int) ([]model.DriverRow, error) {
	var out []model.DriverRow
	if err := r.db.SelectContext(ctx, &out, `SELECT `+selectDriver("")+driverFrom+`
		AND (lower(p.username) = lower($2)
		     OR (lower(p.username) LIKE lower($3) AND p.visibility = 'public'))
		ORDER BY lower(p.username) <> lower($2), lower(p.username), p.user_id
		LIMIT $4`, caller, username, likeEscaper.Replace(username)+"%", limit); err != nil {
		return nil, fmt.Errorf("search drivers: %w", err)
	}
	return out, nil
}

func (r *sharingRepository) DriverStats(ctx context.Context, caller, driver uuid.UUID) (*model.SharedStats, error) {
	var out model.SharedStats
	if err := r.db.GetContext(ctx, &out, `
		SELECT count(*) AS sessions,
		       count(DISTINCT tc.track_id) AS tracks,
		       COALESCE(sum(y.lap_count), 0) AS laps,
		       COALESCE(sum(y.total_distance_m), 0) AS distance_m,
		       (SELECT count(*) FROM follows x JOIN users xu ON xu.id = x.follower_id AND xu.deleted = false
		        WHERE x.followee_id = $2 AND x.status = 'accepted') AS followers,
		       (SELECT count(*) FROM follows x JOIN users xu ON xu.id = x.followee_id AND xu.deleted = false
		        WHERE x.follower_id = $2 AND x.status = 'accepted') AS following
		FROM (SELECT s.id, s.track_config_id`+viewableSession+` AND s.user_id = $2) v
		LEFT JOIN session_summaries y ON y.session_id = v.id
		LEFT JOIN track_configs tc ON tc.id = v.track_config_id`, caller, driver); err != nil {
		return nil, fmt.Errorf("add up shared sessions: %w", err)
	}
	return &out, nil
}

func (r *sharingRepository) DriverPhoto(ctx context.Context, caller, driver uuid.UUID) ([]byte, error) {
	var photo []byte
	err := r.db.QueryRowxContext(ctx, `SELECT pp.data FROM profile_photos pp WHERE pp.user_id = (
		SELECT p.user_id`+driverFrom+` AND p.user_id = $2
		   AND (p.visibility = 'public' OR f.status = 'accepted'))`, caller, driver).Scan(&photo)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, model.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get driver photo: %w", err)
	}
	return photo, nil
}

// ── Following ────────────────────────────────────────────────────────────────

func (r *sharingRepository) Follow(ctx context.Context, caller, driver uuid.UUID) error {
	// Locked so the profile can't turn public between being read as private and
	// the request landing, which would leave it waiting for nobody.
	res, err := r.db.ExecContext(ctx, `
		INSERT INTO follows (follower_id, followee_id, status)
		SELECT $1, d.user_id, CASE WHEN d.visibility = 'public' THEN 'accepted' ELSE 'pending' END
		FROM (SELECT p.user_id, p.visibility`+driverFrom+` AND p.user_id = $2 FOR SHARE OF p) d
		ON CONFLICT (follower_id, followee_id) DO UPDATE
			SET status = CASE WHEN follows.status = 'accepted' THEN 'accepted' ELSE EXCLUDED.status END`,
		caller, driver)
	return changedOne(res, err, "follow")
}

func (r *sharingRepository) Unfollow(ctx context.Context, caller, driver uuid.UUID) error {
	return r.exec(ctx, "unfollow",
		`DELETE FROM follows WHERE follower_id = $1 AND followee_id = $2`, caller, driver)
}

func (r *sharingRepository) AcceptFollower(ctx context.Context, caller, follower uuid.UUID) error {
	// A request that was taken back is gone, and accepting it must not bring
	// it back. One already accepted is fine to accept again.
	res, err := r.db.ExecContext(ctx, `
		UPDATE follows SET status = 'accepted' WHERE followee_id = $1 AND follower_id = $2
		   AND EXISTS (SELECT 1 FROM users u WHERE u.id = $2 AND u.deleted = false)`, caller, follower)
	return changedOne(res, err, "accept follower")
}

func (r *sharingRepository) RemoveFollower(ctx context.Context, caller, follower uuid.UUID) error {
	return r.exec(ctx, "remove follower",
		`DELETE FROM follows WHERE followee_id = $1 AND follower_id = $2`, caller, follower)
}

func (r *sharingRepository) Followers(ctx context.Context, caller uuid.UUID, waiting bool, page model.PageParams) ([]model.DriverRow, int, error) {
	status := "accepted"
	if waiting {
		status = "pending"
	}
	return r.driverPage(ctx, driverFrom+` AND b.status = $2`,
		`ORDER BY b.created_at DESC, p.user_id`, page, caller, status)
}

func (r *sharingRepository) Following(ctx context.Context, caller uuid.UUID, page model.PageParams) ([]model.DriverRow, int, error) {
	return r.driverPage(ctx, driverFrom+` AND f.status IS NOT NULL`,
		`ORDER BY lower(p.username), p.user_id`, page, caller)
}

func (r *sharingRepository) driverPage(ctx context.Context, from, order string, page model.PageParams, args ...any) ([]model.DriverRow, int, error) {
	var total int
	if err := r.db.GetContext(ctx, &total, `SELECT count(*)`+from, args...); err != nil {
		return nil, 0, fmt.Errorf("count drivers: %w", err)
	}
	var out []model.DriverRow
	query := fmt.Sprintf(`SELECT %s%s %s LIMIT $%d OFFSET $%d`,
		selectDriver(""), from, order, len(args)+1, len(args)+2)
	if err := r.db.SelectContext(ctx, &out, query, append(args, page.Limit, page.Offset)...); err != nil {
		return nil, 0, fmt.Errorf("list drivers: %w", err)
	}
	return out, total, nil
}

func (r *sharingRepository) Counts(ctx context.Context, caller uuid.UUID) (*model.SocialCounts, error) {
	var out model.SocialCounts
	if err := r.db.GetContext(ctx, &out, `
		SELECT count(*) FILTER (WHERE b.status = 'accepted') AS followers,
		       count(*) FILTER (WHERE f.status IS NOT NULL) AS following,
		       count(*) FILTER (WHERE b.status = 'pending')  AS requests`+driverFrom+`
		  AND p.user_id IN (SELECT follower_id FROM follows WHERE followee_id = $1
		                    UNION SELECT followee_id FROM follows WHERE follower_id = $1)`, caller); err != nil {
		return nil, fmt.Errorf("count follows: %w", err)
	}
	return &out, nil
}

// ── Blocking ─────────────────────────────────────────────────────────────────

func (r *sharingRepository) Block(ctx context.Context, caller, driver uuid.UUID) error {
	tx, err := r.db.BeginTxx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin transaction: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck

	// Not through driverFrom: someone who blocked the caller can be blocked
	// back, and the answer must not say that they did.
	res, err := tx.ExecContext(ctx, `
		INSERT INTO blocks (blocker_id, blocked_id)
		SELECT $1, u.id FROM users u JOIN profiles p ON p.user_id = u.id
		WHERE u.id = $2 AND u.id <> $1 AND u.deleted = false
		ON CONFLICT (blocker_id, blocked_id) DO UPDATE SET created_at = blocks.created_at`, caller, driver)
	if err := changedOne(res, err, "block"); err != nil {
		return err
	}
	for _, query := range []string{
		`DELETE FROM follows WHERE (follower_id = $1 AND followee_id = $2)
		                        OR (follower_id = $2 AND followee_id = $1)`,
		`DELETE FROM session_shares h USING sessions s WHERE s.id = h.session_id
		   AND ((h.user_id = $1 AND s.user_id = $2) OR (h.user_id = $2 AND s.user_id = $1))`,
	} {
		if _, err := tx.ExecContext(ctx, query, caller, driver); err != nil {
			return fmt.Errorf("end sharing with blocked driver: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit block: %w", err)
	}
	return nil
}

func (r *sharingRepository) Unblock(ctx context.Context, caller, driver uuid.UUID) error {
	return r.exec(ctx, "unblock",
		`DELETE FROM blocks WHERE blocker_id = $1 AND blocked_id = $2`, caller, driver)
}

func (r *sharingRepository) Blocked(ctx context.Context, caller uuid.UUID) ([]model.DriverRow, error) {
	var out []model.DriverRow
	if err := r.db.SelectContext(ctx, &out, `SELECT `+selectDriver("")+`
		FROM blocks k JOIN profiles p ON p.user_id = k.blocked_id`+driverJoins+`
		WHERE k.blocker_id = $1 ORDER BY lower(p.username), p.user_id`, caller); err != nil {
		return nil, fmt.Errorf("list blocked drivers: %w", err)
	}
	return out, nil
}

// ── The caller's own sessions ────────────────────────────────────────────────

func (r *sharingRepository) SetSessionVisibility(ctx context.Context, caller, session uuid.UUID, visibility string) (*model.Session, error) {
	var s model.Session
	err := r.db.QueryRowxContext(ctx, `
		UPDATE sessions SET visibility = $3, updated_at = NOW()
		WHERE id = $2 AND user_id = $1 AND deleted = false
		RETURNING `+sessionColumns, caller, session, visibility).StructScan(&s)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, model.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("set session visibility: %w", err)
	}
	return &s, nil
}

// requireOwn answers ErrNotFound unless the session is the caller's.
func (r *sharingRepository) requireOwn(ctx context.Context, caller, session uuid.UUID) error {
	var own bool
	if err := r.db.GetContext(ctx, &own, `
		SELECT EXISTS (SELECT 1 FROM sessions WHERE id = $2 AND user_id = $1 AND deleted = false)`,
		caller, session); err != nil {
		return fmt.Errorf("check session owner: %w", err)
	}
	if !own {
		return model.ErrNotFound
	}
	return nil
}

func (r *sharingRepository) SessionShares(ctx context.Context, caller, session uuid.UUID) ([]model.DriverRow, error) {
	if err := r.requireOwn(ctx, caller, session); err != nil {
		return nil, err
	}
	var out []model.DriverRow
	if err := r.db.SelectContext(ctx, &out, `SELECT `+selectDriver("")+driverFrom+`
		AND p.user_id IN (SELECT user_id FROM session_shares WHERE session_id = $2 AND NOT via_link)
		ORDER BY lower(p.username), p.user_id`, caller, session); err != nil {
		return nil, fmt.Errorf("list session shares: %w", err)
	}
	return out, nil
}

func (r *sharingRepository) ShareSession(ctx context.Context, caller, session, driver uuid.UUID) error {
	tx, err := r.db.BeginTxx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin transaction: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck

	// The row lock puts shares of one session in order, so the limit holds.
	var id uuid.UUID
	if err := tx.GetContext(ctx, &id,
		`SELECT id FROM sessions WHERE id = $2 AND user_id = $1 AND deleted = false FOR UPDATE`,
		caller, session); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return model.ErrNotFound
		}
		return fmt.Errorf("lock session: %w", err)
	}
	var others int
	if err := tx.GetContext(ctx, &others,
		`SELECT count(*) FROM session_shares WHERE session_id = $1 AND user_id <> $2 AND NOT via_link`, session, driver); err != nil {
		return fmt.Errorf("count session shares: %w", err)
	}
	if others >= model.MaxSessionShares {
		return fmt.Errorf("a session can be shared with %d drivers: %w", model.MaxSessionShares, model.ErrBadRequest)
	}
	res, err := tx.ExecContext(ctx, `
		INSERT INTO session_shares (session_id, user_id)
		SELECT $3, p.user_id`+driverFrom+` AND p.user_id = $2
		ON CONFLICT (session_id, user_id) DO UPDATE SET via_link = false`,
		caller, driver, session)
	if err := changedOne(res, err, "share session"); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit share: %w", err)
	}
	return nil
}

func (r *sharingRepository) UnshareSession(ctx context.Context, caller, session, driver uuid.UUID) error {
	if err := r.requireOwn(ctx, caller, session); err != nil {
		return err
	}
	return r.exec(ctx, "unshare session",
		`DELETE FROM session_shares WHERE session_id = $1 AND user_id = $2`, session, driver)
}

func (r *sharingRepository) LeaveSession(ctx context.Context, caller, session uuid.UUID) error {
	return r.exec(ctx, "leave session",
		`DELETE FROM session_shares WHERE user_id = $1 AND session_id = $2`, caller, session)
}

// ── Other drivers' sessions ──────────────────────────────────────────────────

func (r *sharingRepository) SharedSession(ctx context.Context, caller, session uuid.UUID) (*SharedSessionRow, error) {
	var s SharedSessionRow
	err := r.db.GetContext(ctx, &s, selectSharedSession()+viewableSession+` AND s.id = $2`, caller, session)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, model.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get shared session: %w", err)
	}
	return &s, nil
}

func (r *sharingRepository) DriverSessions(ctx context.Context, caller, driver uuid.UUID, page model.PageParams) ([]SharedSessionRow, int, error) {
	return r.sessionPage(ctx, viewableSession+` AND s.user_id = $2`, page, caller, driver)
}

func (r *sharingRepository) Feed(ctx context.Context, caller uuid.UUID, page model.PageParams) ([]SharedSessionRow, int, error) {
	return r.sessionPage(ctx, viewableSession+` AND s.id IN (
		SELECT x.id FROM sessions x JOIN follows y ON y.followee_id = x.user_id
		WHERE y.follower_id = $1 AND y.status = 'accepted'
		UNION SELECT session_id FROM session_shares WHERE user_id = $1)`, page, caller)
}

func (r *sharingRepository) sessionPage(ctx context.Context, from string, page model.PageParams, args ...any) ([]SharedSessionRow, int, error) {
	var total int
	if err := r.db.GetContext(ctx, &total, `SELECT count(*)`+from, args...); err != nil {
		return nil, 0, fmt.Errorf("count shared sessions: %w", err)
	}
	var out []SharedSessionRow
	query := fmt.Sprintf(`%s%s ORDER BY s.started_at DESC, s.id LIMIT $%d OFFSET $%d`,
		selectSharedSession(), from, len(args)+1, len(args)+2)
	if err := r.db.SelectContext(ctx, &out, query, append(args, page.Limit, page.Offset)...); err != nil {
		return nil, 0, fmt.Errorf("list shared sessions: %w", err)
	}
	return out, total, nil
}

func (r *sharingRepository) Layouts(ctx context.Context, ids []uuid.UUID) ([]model.SharedLayout, error) {
	out := []model.SharedLayout{}
	if len(ids) == 0 {
		return out, nil
	}
	// Deleted ones too: a session outlives the layout it was driven on.
	if err := r.db.SelectContext(ctx, &out, `
		SELECT tc.id, tc.track_id, t.name AS track_name, tc.name, tc.length_m, tc.direction,
		       tc.start_line, tc.split_lines, tc.finish_line, tc.corners, tc.sample_driving_line
		FROM track_configs tc JOIN tracks t ON t.id = tc.track_id
		WHERE tc.id = ANY($1::uuid[])`, pq.Array(ids)); err != nil {
		return nil, fmt.Errorf("list shared layouts: %w", err)
	}
	return out, nil
}

func (r *sharingRepository) SessionEnds(ctx context.Context, session uuid.UUID) ([]model.GeoPoint, error) {
	rows, err := r.db.QueryContext(ctx, `
		(SELECT lat, lng FROM telemetry_samples WHERE session_id = $1 AND (lat <> 0 OR lng <> 0)
		 ORDER BY elapsed_s LIMIT 1)
		UNION ALL
		(SELECT lat, lng FROM telemetry_samples WHERE session_id = $1 AND (lat <> 0 OR lng <> 0)
		 ORDER BY elapsed_s DESC LIMIT 1)`, session)
	if err != nil {
		return nil, fmt.Errorf("read session ends: %w", err)
	}
	defer rows.Close() //nolint:errcheck
	var out []model.GeoPoint
	for rows.Next() {
		var p model.GeoPoint
		if err := rows.Scan(&p.Lat, &p.Lng); err != nil {
			return nil, fmt.Errorf("read session ends: %w", err)
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// exec runs a change that is just as done when there was nothing to change.
func (r *sharingRepository) exec(ctx context.Context, what, query string, args ...any) error {
	if _, err := r.db.ExecContext(ctx, query, args...); err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	return nil
}

// changedOne turns a change that matched nothing into ErrNotFound.
func changedOne(res sql.Result, err error, what string) error {
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	if n == 0 {
		return model.ErrNotFound
	}
	return nil
}
