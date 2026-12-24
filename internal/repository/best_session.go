package repository

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
)

// lockBests serialises changes to a driver's bests at one layout until the
// transaction ends. Take it before writing any session row: two transactions
// that each hold a row the other must flag would otherwise deadlock.
func lockBests(ctx context.Context, tx *sqlx.Tx, userID, trackConfigID uuid.UUID) error {
	if _, err := tx.ExecContext(ctx,
		`SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`,
		userID.String()+trackConfigID.String()); err != nil {
		return fmt.Errorf("lock bests: %w", err)
	}
	return nil
}

// flagBestSession moves is_personal_best to the driver's best live session at a
// layout: the one with the quickest personal best in any vehicle, or the
// earliest session when none has a clean lap, so a layout with a session always
// has a best. Only rows whose flag changes are written, and their updated_at
// moves so the change feed tells devices about both the old and new holder.
//
// The caller must hold lockBests.
func flagBestSession(ctx context.Context, tx *sqlx.Tx, userID, trackConfigID uuid.UUID) error {
	if _, err := tx.ExecContext(ctx, `
		WITH best AS (
			SELECT s.id
			FROM sessions s
			LEFT JOIN personal_bests pb ON pb.session_id = s.id
			                           AND pb.track_config_id = s.track_config_id
			WHERE s.user_id = $1 AND s.track_config_id = $2 AND s.deleted = false
			ORDER BY pb.duration_ms ASC NULLS LAST, pb.achieved_at, s.started_at, s.id
			LIMIT 1
		)
		UPDATE sessions s
		SET is_personal_best = (s.id = best.id), updated_at = NOW()
		FROM best
		WHERE s.user_id = $1 AND s.track_config_id = $2 AND s.deleted = false
		  AND s.is_personal_best <> (s.id = best.id)`,
		userID, trackConfigID); err != nil {
		return fmt.Errorf("flag best session: %w", err)
	}
	return nil
}
