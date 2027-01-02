package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"

	"perseus/internal/model"
)

// SessionLinkRepository stores the links that open a session for anyone who
// has one.
type SessionLinkRepository interface {
	// Save makes the session's link, or keeps the one it has and replaces the
	// picture. Only for the caller's own finished session.
	Save(ctx context.Context, caller, session uuid.UUID, token string, picture []byte) (*model.SessionLinkRow, error)
	// Get answers ErrNotFound when the session has no link or isn't the caller's.
	Get(ctx context.Context, caller, session uuid.UUID) (*model.SessionLinkRow, error)
	// Stop ends the link and takes the session back from everyone it let in.
	Stop(ctx context.Context, caller, session uuid.UUID) error
	// Open lets the caller into the session the link leads to.
	Open(ctx context.Context, caller uuid.UUID, token string) (*model.OpenedLink, error)

	// Preview and Picture are for anyone, signed in or not.
	Preview(ctx context.Context, token string) (*model.LinkPreview, error)
	Picture(ctx context.Context, token string) ([]byte, error)
}

type sessionLinkRepository struct {
	db *sqlx.DB
}

// NewSessionLinkRepository constructs a SessionLinkRepository backed by sqlx.
func NewSessionLinkRepository(db *sqlx.DB) SessionLinkRepository {
	return &sessionLinkRepository{db: db}
}

// liveLink is every link that still leads somewhere: its session is finished,
// and neither that nor its driver's account was deleted.
const liveLink = ` FROM session_links l
	JOIN sessions s ON s.id = l.session_id AND s.deleted = false AND s.status IN ('closed', 'historical')
	JOIN profiles p ON p.user_id = s.user_id
	JOIN users u ON u.id = s.user_id AND u.deleted = false`

const linkColumns = `l.token, l.created_at, (
	SELECT count(*) FROM session_shares h JOIN users hu ON hu.id = h.user_id AND hu.deleted = false
	WHERE h.session_id = l.session_id AND h.via_link) AS opened_by`

func (r *sessionLinkRepository) Save(ctx context.Context, caller, session uuid.UUID, token string, picture []byte) (*model.SessionLinkRow, error) {
	res, err := r.db.ExecContext(ctx, `
		INSERT INTO session_links (session_id, token, picture)
		SELECT s.id, $3, $4 FROM sessions s
		WHERE s.id = $2 AND s.user_id = $1 AND s.deleted = false AND s.status IN ('closed', 'historical')
		  AND `+callerExists+`
		ON CONFLICT (session_id) DO UPDATE SET picture = EXCLUDED.picture, updated_at = NOW()`,
		caller, session, token, picture)
	if err := changedOne(res, err, "save session link"); err != nil {
		return nil, err
	}
	return r.Get(ctx, caller, session)
}

func (r *sessionLinkRepository) Get(ctx context.Context, caller, session uuid.UUID) (*model.SessionLinkRow, error) {
	var out model.SessionLinkRow
	err := r.db.GetContext(ctx, &out,
		`SELECT `+linkColumns+liveLink+` WHERE s.id = $2 AND s.user_id = $1`, caller, session)
	return found(&out, err, "get session link")
}

func (r *sessionLinkRepository) Stop(ctx context.Context, caller, session uuid.UUID) error {
	tx, err := r.db.BeginTxx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin transaction: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck

	// The link goes first. That waits for anyone opening it at this moment, so
	// the next statement sees the share they were given.
	for _, query := range []string{
		`DELETE FROM session_links l USING sessions s
		 WHERE s.id = l.session_id AND s.id = $2 AND s.user_id = $1`,
		`DELETE FROM session_shares h USING sessions s
		 WHERE s.id = h.session_id AND s.id = $2 AND s.user_id = $1 AND h.via_link`,
	} {
		if _, err := tx.ExecContext(ctx, query, caller, session); err != nil {
			return fmt.Errorf("stop session link: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit stopped link: %w", err)
	}
	return nil
}

func (r *sessionLinkRepository) Open(ctx context.Context, caller uuid.UUID, token string) (*model.OpenedLink, error) {
	tx, err := r.db.BeginTxx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin transaction: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck

	// Locked against Stop. A driver who is blocked gets the answer a dead link
	// gives, like everywhere else.
	var out model.OpenedLink
	err = tx.GetContext(ctx, &out, `
		SELECT s.id AS session_id, s.user_id = $1 AS is_own`+liveLink+`
		WHERE l.token = $2 AND `+callerExists+` AND `+notBlocked+` FOR SHARE OF l`, caller, token)
	if _, err := found(&out, err, "open session link"); err != nil {
		return nil, err
	}
	if !out.IsOwn {
		// One shared by name already stays that way, and outlives the link.
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO session_shares (session_id, user_id, via_link) VALUES ($1, $2, true)
			ON CONFLICT (session_id, user_id) DO NOTHING`, out.SessionID, caller); err != nil {
			return nil, fmt.Errorf("open session link: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit opened link: %w", err)
	}
	return &out, nil
}

func (r *sessionLinkRepository) Preview(ctx context.Context, token string) (*model.LinkPreview, error) {
	var out model.LinkPreview
	err := r.db.GetContext(ctx, &out, `
		SELECT s.session_type, t.name AS track_name, y.best_lap_ms, l.updated_at`+liveLink+`
		LEFT JOIN track_configs tc ON tc.id = s.track_config_id
		LEFT JOIN tracks t ON t.id = tc.track_id
		LEFT JOIN session_summaries y ON y.session_id = s.id
		WHERE l.token = $1`, token)
	return found(&out, err, "preview session link")
}

func (r *sessionLinkRepository) Picture(ctx context.Context, token string) ([]byte, error) {
	var picture []byte
	err := r.db.QueryRowxContext(ctx, `SELECT l.picture`+liveLink+` WHERE l.token = $1`, token).Scan(&picture)
	_, err = found(&picture, err, "get link picture")
	return picture, err
}

// found turns an empty answer into ErrNotFound.
func found[T any](out *T, err error, what string) (*T, error) {
	if errors.Is(err, sql.ErrNoRows) {
		return nil, model.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	return out, nil
}
