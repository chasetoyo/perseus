package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jmoiron/sqlx"
	"github.com/lib/pq"
	"go.uber.org/zap"

	"perseus/internal/model"
)

// TrackRepository defines data access functions related to tracks and configurations.
type TrackRepository interface {
	Create(ctx context.Context, userID uuid.UUID, input model.CreateTrackInput) (*model.Track, error)
	Update(ctx context.Context, id string, input model.UpdateTrackInput) (*model.Track, error)
	Delete(ctx context.Context, id string) error
	GetWithConfigs(ctx context.Context, callerID uuid.UUID, id string) (*model.TrackWithConfigs, error)
	ListWithConfigs(ctx context.Context, callerID uuid.UUID, filters model.TrackQueryParams) ([]model.TrackWithConfigs, error)
	// Count is how many tracks the caller can see under filters, ignoring
	// UpdatedAfter and paging.
	Count(ctx context.Context, callerID uuid.UUID, filters model.TrackQueryParams) (int, error)
	// ListIDs is the ids of the tracks Count counts.
	ListIDs(ctx context.Context, callerID uuid.UUID, filters model.TrackQueryParams) ([]uuid.UUID, error)
	CreateConfig(ctx context.Context, trackID string, createdBy uuid.UUID, input model.CreateTrackConfigInput) (*model.TrackConfig, error)
	UpdateConfig(ctx context.Context, trackID, configID string, input model.UpdateTrackConfigInput) (*model.TrackConfig, error)
	DeleteConfig(ctx context.Context, trackID, configID string) error
	// CandidateConfigsNear returns every layout the caller can see on a track
	// whose bounds, grown by padDeg, contain the point. It returns all layouts
	// rather than the default, because telling sibling layouts apart is the
	// caller's job.
	CandidateConfigsNear(ctx context.Context, callerID uuid.UUID, lat, lng, padDeg float64) ([]ConfigCandidate, error)
	// ConfigVisibleTo reports whether the caller may see the layout.
	ConfigVisibleTo(ctx context.Context, callerID, configID uuid.UUID) (bool, error)
	// Owner returns the parent track's owner (nil for an unowned/official row)
	// and its official flag, so the service can authorize a mutation before
	// touching Update/Delete/CreateConfig/etc. Returns model.ErrNotFound when
	// the track doesn't exist or is soft-deleted.
	Owner(ctx context.Context, trackID string) (ownerID *uuid.UUID, official bool, err error)
	// ConfigCreator returns a configuration's created_by (nil for a seeded,
	// nobody's-in-particular row) and its official flag, so the service can
	// authorize a mutation against the config itself rather than its track.
	// Returns model.ErrNotFound when the config doesn't exist, isn't on that
	// track, or is soft-deleted.
	ConfigCreator(ctx context.Context, trackID, configID string) (createdBy *uuid.UUID, official bool, err error)
	// ConfigHasSessions reports whether any non-deleted session was timed on
	// the configuration — the lock on editing it.
	ConfigHasSessions(ctx context.Context, configID string) (bool, error)
	// TrackHasSessions reports whether any non-deleted session was timed on
	// any configuration of the track, deleted layouts included: a session's
	// lap times outlive the layout row they were recorded against.
	TrackHasSessions(ctx context.Context, trackID string) (bool, error)
}

// trackRepository is a sqlx-backed TrackRepository implementation.
type trackRepository struct {
	db  *sqlx.DB
	log *zap.Logger
}

// NewTrackRepository constructs a new TrackRepository instance.
func NewTrackRepository(db *sqlx.DB, log *zap.Logger) TrackRepository {
	return &trackRepository{db: db, log: log}
}

// trackColumns is the standard SELECT column list for the tracks table.
const trackColumns = `
	id, name, length_m, altitude_m, country, official, track_type,
	bounds_north, bounds_east, bounds_south, bounds_west,
	center_lat, center_lng, types, user_id, deleted, deleted_at, created_at, updated_at`

// configColumns is the standard SELECT column list for the track_configs table.
const configColumns = `
	id, track_id, name, is_default, official, deleted, bridge_to_gate, hill_climb, hill_climb_without_start,
	length_m, start_line, split_lines, finish_line, corners, sample_driving_line, direction,
	geometry_source, geometry_verified_at, geometry_verified_by, created_by, created_at, updated_at`

// configHasSessionsColumn computes TrackConfig.HasSessions in any statement
// whose target is the bare track_configs table — a SELECT FROM it, or the
// RETURNING of an INSERT or UPDATE on it. Kept out of configColumns on
// purpose: qualifyColumns splits that list on commas, and this expression
// refers to the table by its own name, so neither survives an aliased join.
const configHasSessionsColumn = `
	EXISTS (
		SELECT 1 FROM sessions s
		WHERE s.track_config_id = track_configs.id AND s.deleted = false
	) AS has_sessions`

// configReadColumns is configColumns plus the computed lock flag, for every
// statement that reads a configuration back to a client.
const configReadColumns = configColumns + "," + configHasSessionsColumn

// qualifiedConfigColumns is configColumns with every name prefixed for a query
// that joins track_configs to tracks. The bare list cannot be used there: id,
// name, official, deleted, length_m and created_at all exist on both tables,
// so Postgres rejects the select as ambiguous. Derived from configColumns
// rather than written out so the two cannot drift.
var qualifiedConfigColumns = qualifyColumns("tc", configColumns)

func qualifyColumns(alias, columns string) string {
	parts := strings.Split(columns, ",")
	for i, p := range parts {
		parts[i] = alias + "." + strings.TrimSpace(p)
	}
	return strings.Join(parts, ", ")
}

func (r *trackRepository) Create(ctx context.Context, userID uuid.UUID, input model.CreateTrackInput) (*model.Track, error) {
	var boundsNorth, boundsEast, boundsSouth, boundsWest, centerLat, centerLng *float64
	if input.Bounds != nil {
		boundsNorth = &input.Bounds.North
		boundsEast = &input.Bounds.East
		boundsSouth = &input.Bounds.South
		boundsWest = &input.Bounds.West
	}
	if input.Center != nil {
		centerLat = &input.Center.Lat
		centerLng = &input.Center.Lng
	}

	official := false
	if input.Official != nil {
		official = *input.Official
	}

	query := fmt.Sprintf(`
		INSERT INTO tracks (
			name, length_m, altitude_m, country, official, track_type,
			bounds_north, bounds_east, bounds_south, bounds_west,
			center_lat, center_lng, types, user_id
		) VALUES (
			$1, $2, $3, $4, $5, $6,
			$7, $8, $9, $10, $11, $12, $13, $14
		)
		RETURNING %s`, trackColumns)

	var track model.Track
	if err := r.db.QueryRowxContext(
		ctx, query,
		input.Name, input.LengthM, input.AltitudeM, input.Country, official, input.TrackType,
		boundsNorth, boundsEast, boundsSouth, boundsWest,
		centerLat, centerLng, input.Types, userID,
	).StructScan(&track); err != nil {
		r.log.Error("failed to create track", zap.String("name", input.Name), zap.Error(err))
		return nil, err
	}

	r.log.Debug("track created", zap.String("track_id", track.ID.String()), zap.String("name", track.Name))
	track.PopulateComputed()
	return &track, nil
}

func (r *trackRepository) Update(ctx context.Context, id string, input model.UpdateTrackInput) (*model.Track, error) {
	setClauses := make([]string, 0)
	args := make([]interface{}, 0)
	idx := 1

	if input.Name != nil {
		setClauses = append(setClauses, fmt.Sprintf("name = $%d", idx))
		args = append(args, *input.Name)
		idx++
	}
	if input.LengthM != nil {
		setClauses = append(setClauses, fmt.Sprintf("length_m = $%d", idx))
		args = append(args, *input.LengthM)
		idx++
	}
	if input.AltitudeM != nil {
		setClauses = append(setClauses, fmt.Sprintf("altitude_m = $%d", idx))
		args = append(args, *input.AltitudeM)
		idx++
	}
	if input.Country != nil {
		setClauses = append(setClauses, fmt.Sprintf("country = $%d", idx))
		args = append(args, *input.Country)
		idx++
	}
	if input.Official != nil {
		setClauses = append(setClauses, fmt.Sprintf("official = $%d", idx))
		args = append(args, *input.Official)
		idx++
	}
	if input.TrackType != nil {
		setClauses = append(setClauses, fmt.Sprintf("track_type = $%d", idx))
		args = append(args, *input.TrackType)
		idx++
	}
	if input.Bounds != nil {
		setClauses = append(setClauses,
			fmt.Sprintf("bounds_north = $%d, bounds_east = $%d, bounds_south = $%d, bounds_west = $%d",
				idx, idx+1, idx+2, idx+3))
		args = append(args, input.Bounds.North, input.Bounds.East, input.Bounds.South, input.Bounds.West)
		idx += 4
	}
	if input.Center != nil {
		setClauses = append(setClauses,
			fmt.Sprintf("center_lat = $%d, center_lng = $%d", idx, idx+1))
		args = append(args, input.Center.Lat, input.Center.Lng)
		idx += 2
	}
	if input.Types != nil {
		setClauses = append(setClauses, fmt.Sprintf("types = $%d", idx))
		args = append(args, input.Types)
		idx++
	}

	setClauses = append(setClauses, "updated_at = NOW()")

	query := fmt.Sprintf(`
		UPDATE tracks SET %s WHERE id = $%d
		RETURNING %s`,
		strings.Join(setClauses, ", "), idx, trackColumns)

	args = append(args, id)

	var track model.Track
	if err := r.db.QueryRowxContext(ctx, query, args...).StructScan(&track); err != nil {
		if err == sql.ErrNoRows {
			return nil, model.ErrNotFound
		}
		r.log.Error("failed to update track", zap.String("track_id", id), zap.Error(err))
		return nil, err
	}

	r.log.Debug("track updated", zap.String("track_id", id))
	track.PopulateComputed()
	return &track, nil
}

// Delete soft-deletes a track. Sessions reference track_config_id with
// ON DELETE SET NULL, so a hard delete would silently strip the track from
// every session ever recorded there; flipping deleted/deleted_at instead
// keeps that link intact while the read paths (see Owner) filter the row
// out of everything else. ErasureRepository removes it once no session needs it.
func (r *trackRepository) Delete(ctx context.Context, id string) error {
	res, err := r.db.ExecContext(ctx,
		"UPDATE tracks SET deleted = true, deleted_at = NOW() WHERE id = $1 AND deleted = false", id)
	if err != nil {
		r.log.Error("failed to delete track", zap.String("track_id", id), zap.Error(err))
		return err
	}

	affected, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return model.ErrNotFound
	}

	r.log.Debug("track deleted", zap.String("track_id", id))
	return nil
}

func (r *trackRepository) Owner(ctx context.Context, trackID string) (*uuid.UUID, bool, error) {
	var row struct {
		UserID   *uuid.UUID `db:"user_id"`
		Official bool       `db:"official"`
	}
	query := `SELECT user_id, official FROM tracks WHERE id = $1 AND deleted = false`
	if err := r.db.GetContext(ctx, &row, query, trackID); err != nil {
		if err == sql.ErrNoRows {
			return nil, false, model.ErrNotFound
		}
		r.log.Error("failed to look up track owner", zap.String("track_id", trackID), zap.Error(err))
		return nil, false, err
	}
	return row.UserID, row.Official, nil
}

// ConfigCreator reports who created a configuration and whether it is
// official, for authorizing a mutation against the config itself rather than
// against its track — a driver's private layout at a seeded circuit is theirs
// to edit even though the track never will be.
func (r *trackRepository) ConfigCreator(ctx context.Context, trackID, configID string) (*uuid.UUID, bool, error) {
	var row struct {
		CreatedBy *uuid.UUID `db:"created_by"`
		Official  bool       `db:"official"`
	}
	query := `SELECT created_by, official FROM track_configs
	          WHERE id = $1 AND track_id = $2 AND deleted = false`
	if err := r.db.GetContext(ctx, &row, query, configID, trackID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, false, model.ErrNotFound
		}
		r.log.Error("failed to look up track config creator",
			zap.String("track_id", trackID), zap.String("config_id", configID), zap.Error(err))
		return nil, false, err
	}
	return row.CreatedBy, row.Official, nil
}

func (r *trackRepository) ConfigHasSessions(ctx context.Context, configID string) (bool, error) {
	var has bool
	query := `SELECT EXISTS (
		SELECT 1 FROM sessions WHERE track_config_id = $1 AND deleted = false
	)`
	if err := r.db.GetContext(ctx, &has, query, configID); err != nil {
		r.log.Error("failed to check sessions on track config",
			zap.String("config_id", configID), zap.Error(err))
		return false, err
	}
	return has, nil
}

func (r *trackRepository) TrackHasSessions(ctx context.Context, trackID string) (bool, error) {
	var has bool
	query := `SELECT EXISTS (
		SELECT 1 FROM sessions s
		JOIN track_configs tc ON tc.id = s.track_config_id
		WHERE tc.track_id = $1 AND s.deleted = false
	)`
	if err := r.db.GetContext(ctx, &has, query, trackID); err != nil {
		r.log.Error("failed to check sessions on track",
			zap.String("track_id", trackID), zap.Error(err))
		return false, err
	}
	return has, nil
}

func (r *trackRepository) GetWithConfigs(ctx context.Context, callerID uuid.UUID, id string) (*model.TrackWithConfigs, error) {
	// A caller must not be able to fetch someone else's track by guessing its
	// UUID: official tracks are visible to everyone, anything else only to
	// the user who owns it.
	trackQuery := fmt.Sprintf(
		`SELECT %s FROM tracks WHERE id = $1 AND deleted = false AND (official = true OR user_id = $2)`,
		trackColumns)

	var track model.Track
	if err := r.db.GetContext(ctx, &track, trackQuery, id, callerID); err != nil {
		if err == sql.ErrNoRows {
			return nil, model.ErrNotFound
		}
		r.log.Error("failed to retrieve track", zap.String("track_id", id), zap.Error(err))
		return nil, err
	}
	track.PopulateComputed()

	// Same visibility rule as the track itself: official layouts are for
	// everyone, anything else only for the driver who created it — even on a
	// track this caller owns, since a track owner does not automatically see
	// another driver's private layout on their circuit.
	configQuery := fmt.Sprintf(`
		SELECT %s FROM track_configs
		WHERE track_id = $1 AND deleted = false
		  AND (official = true OR created_by = $2)
		ORDER BY created_at ASC`, configReadColumns)

	configs := make([]model.TrackConfig, 0)
	if err := r.db.SelectContext(ctx, &configs, configQuery, id, callerID); err != nil {
		r.log.Error("failed to retrieve track configs", zap.String("track_id", id), zap.Error(err))
		return nil, err
	}

	return &model.TrackWithConfigs{Track: track, Configs: configs}, nil
}

// trackListWhere is the predicate for the tracks a caller can see under filters.
// The list, its count and the id list all use it, because a client compares
// them: were they to disagree, it would drop tracks it should keep. The count
// and the ids leave UpdatedAfter unset.
func trackListWhere(callerID uuid.UUID, filters model.TrackQueryParams) (string, []interface{}) {
	var sb strings.Builder
	// Official tracks are world-visible; anything else only to its owner.
	sb.WriteString("deleted = false AND (official = true OR user_id = $1)")
	args := []interface{}{callerID}
	and := func(format string, value interface{}) {
		args = append(args, value)
		sb.WriteString(" AND " + fmt.Sprintf(format, len(args)))
	}

	if filters.Country != nil && *filters.Country != "" {
		and("country = $%d", *filters.Country)
	}
	if filters.TrackType != nil && *filters.TrackType != "" {
		and("track_type = $%d", *filters.TrackType)
	}
	if filters.ExcludeKartOnly {
		// types is the full set and track_type the fallback when it is empty.
		// A track with neither says nothing about karts, so it stays.
		sb.WriteString(` AND NOT COALESCE(NULLIF(types, '{}'), ARRAY[track_type]) <@ ARRAY['kart']::track_type[]`)
	}
	if filters.Name != nil && *filters.Name != "" {
		and("name ILIKE $%d", containsPattern(*filters.Name))
	}
	if filters.UpdatedAfter != nil {
		and("updated_at > $%d", *filters.UpdatedAfter)
	}
	return sb.String(), args
}

func (r *trackRepository) Count(ctx context.Context, callerID uuid.UUID, filters model.TrackQueryParams) (int, error) {
	filters.UpdatedAfter = nil
	where, args := trackListWhere(callerID, filters)
	var count int
	if err := r.db.GetContext(ctx, &count, "SELECT count(*) FROM tracks WHERE "+where, args...); err != nil {
		r.log.Error("failed to count tracks", zap.Error(err))
		return 0, err
	}
	return count, nil
}

func (r *trackRepository) ListIDs(ctx context.Context, callerID uuid.UUID, filters model.TrackQueryParams) ([]uuid.UUID, error) {
	filters.UpdatedAfter = nil
	where, args := trackListWhere(callerID, filters)
	ids := make([]uuid.UUID, 0)
	if err := r.db.SelectContext(ctx, &ids, "SELECT id FROM tracks WHERE "+where+" ORDER BY id", args...); err != nil {
		r.log.Error("failed to list track ids", zap.Error(err))
		return nil, err
	}
	return ids, nil
}

func (r *trackRepository) ListWithConfigs(ctx context.Context, callerID uuid.UUID, filters model.TrackQueryParams) ([]model.TrackWithConfigs, error) {
	where, args := trackListWhere(callerID, filters)

	limit := filters.Limit
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
	offset := filters.Offset
	if offset < 0 {
		offset = 0
	}

	query := fmt.Sprintf(
		`SELECT %s FROM tracks WHERE %s ORDER BY official DESC, name ASC LIMIT $%d OFFSET $%d`,
		trackColumns, where, len(args)+1, len(args)+2)
	args = append(args, limit, offset)

	rows, err := r.db.QueryxContext(ctx, query, args...)
	if err != nil {
		r.log.Error("failed to list tracks", zap.Error(err))
		return nil, err
	}
	defer rows.Close()

	tracks := make([]model.Track, 0)
	for rows.Next() {
		var track model.Track
		if err := rows.StructScan(&track); err != nil {
			r.log.Error("failed scanning track row", zap.Error(err))
			return nil, err
		}
		track.PopulateComputed()
		tracks = append(tracks, track)
	}

	if len(tracks) == 0 {
		return []model.TrackWithConfigs{}, nil
	}

	trackIDs := make([]string, len(tracks))
	for i, t := range tracks {
		trackIDs[i] = t.ID.String()
	}

	configQuery := fmt.Sprintf(`
		SELECT %s FROM track_configs
		WHERE track_id = ANY($1) AND deleted = false
		  AND (official = true OR created_by = $2)
		ORDER BY created_at ASC`, configReadColumns)

	var allConfigs []model.TrackConfig
	if err := r.db.SelectContext(ctx, &allConfigs, configQuery, pq.Array(trackIDs), callerID); err != nil {
		r.log.Error("failed to batch-fetch track configs", zap.Error(err))
		return nil, err
	}

	configsByTrack := make(map[string][]model.TrackConfig, len(tracks))
	for _, cfg := range allConfigs {
		id := cfg.TrackID.String()
		configsByTrack[id] = append(configsByTrack[id], cfg)
	}

	result := make([]model.TrackWithConfigs, len(tracks))
	for i, t := range tracks {
		configs := configsByTrack[t.ID.String()]
		if configs == nil {
			configs = []model.TrackConfig{}
		}
		result[i] = model.TrackWithConfigs{Track: t, Configs: configs}
	}

	return result, nil
}

func (r *trackRepository) CreateConfig(ctx context.Context, trackID string, createdBy uuid.UUID, input model.CreateTrackConfigInput) (*model.TrackConfig, error) {
	query := fmt.Sprintf(`
		INSERT INTO track_configs (
			track_id, name, is_default, official, deleted, bridge_to_gate, hill_climb, hill_climb_without_start,
			length_m, start_line, split_lines, finish_line, corners, sample_driving_line, geometry_source, created_by
		) VALUES (
			$1, $2, COALESCE($3, false), COALESCE($4, false), false, COALESCE($5, false), COALESCE($6, false), COALESCE($7, false),
			$8, $9, $10, $11, $12, $13, $14, $15
		)
		RETURNING %s`, configReadColumns)

	var config model.TrackConfig
	err := r.db.QueryRowxContext(
		ctx, query,
		trackID, input.Name,
		input.IsDefault, input.Official, input.BridgeToGate, input.HillClimb, input.HillClimbWithoutStart,
		input.LengthM,
		nullableJSON(input.StartLine),
		nullableJSON(input.SplitLines),
		nullableJSON(input.FinishLine),
		nullableJSON(input.Corners),
		nullableJSON(input.SampleDrivingLine),
		// Server-assigned, never taken from the payload: a client that could
		// declare its own geometry "seed" or "derived" would make the column
		// worthless for deciding what an importer may overwrite.
		model.GeometrySourceUser,
		createdBy,
	).StructScan(&config)
	if err != nil {
		if pgErr := pgErrCode(err); pgErr != "" {
			switch pgErr {
			case "23505": // unique_violation
				r.log.Warn("track config conflict", zap.String("track_id", trackID), zap.String("name", input.Name))
				return nil, model.ErrConflict
			case "23503": // foreign_key_violation
				return nil, model.ErrNotFound
			}
		}
		r.log.Error("failed to create track config", zap.String("track_id", trackID), zap.Error(err))
		return nil, err
	}

	if _, err := r.db.ExecContext(ctx, "UPDATE tracks SET updated_at = NOW() WHERE id = $1", trackID); err != nil {
		r.log.Warn("failed to touch track updated_at after config create", zap.String("track_id", trackID), zap.Error(err))
	}

	r.log.Debug("track config created", zap.String("config_id", config.ID.String()), zap.String("track_id", trackID))
	return &config, nil
}

func (r *trackRepository) UpdateConfig(ctx context.Context, trackID, configID string, input model.UpdateTrackConfigInput) (*model.TrackConfig, error) {
	setClauses := make([]string, 0)
	args := make([]interface{}, 0)
	idx := 1

	if input.Name != nil {
		setClauses = append(setClauses, fmt.Sprintf("name = $%d", idx))
		args = append(args, *input.Name)
		idx++
	}
	if input.IsDefault != nil {
		setClauses = append(setClauses, fmt.Sprintf("is_default = $%d", idx))
		args = append(args, *input.IsDefault)
		idx++
	}
	if input.Official != nil {
		setClauses = append(setClauses, fmt.Sprintf("official = $%d", idx))
		args = append(args, *input.Official)
		idx++
	}
	if input.Deleted != nil {
		setClauses = append(setClauses, fmt.Sprintf("deleted = $%d", idx))
		args = append(args, *input.Deleted)
		idx++
	}
	if input.BridgeToGate != nil {
		setClauses = append(setClauses, fmt.Sprintf("bridge_to_gate = $%d", idx))
		args = append(args, *input.BridgeToGate)
		idx++
	}
	if input.HillClimb != nil {
		setClauses = append(setClauses, fmt.Sprintf("hill_climb = $%d", idx))
		args = append(args, *input.HillClimb)
		idx++
	}
	if input.HillClimbWithoutStart != nil {
		setClauses = append(setClauses, fmt.Sprintf("hill_climb_without_start = $%d", idx))
		args = append(args, *input.HillClimbWithoutStart)
		idx++
	}
	if input.LengthM != nil {
		setClauses = append(setClauses, fmt.Sprintf("length_m = $%d", idx))
		args = append(args, *input.LengthM)
		idx++
	}
	if input.StartLine != nil {
		setClauses = append(setClauses, fmt.Sprintf("start_line = $%d", idx))
		args = append(args, nullableJSON(input.StartLine))
		idx++
	}
	if input.SplitLines != nil {
		setClauses = append(setClauses, fmt.Sprintf("split_lines = $%d", idx))
		args = append(args, nullableJSON(input.SplitLines))
		idx++
	}
	if input.FinishLine != nil {
		setClauses = append(setClauses, fmt.Sprintf("finish_line = $%d", idx))
		args = append(args, nullableJSON(input.FinishLine))
		idx++
	}
	if input.Corners != nil {
		setClauses = append(setClauses, fmt.Sprintf("corners = $%d", idx))
		args = append(args, nullableJSON(input.Corners))
		idx++
	}
	if input.SampleDrivingLine != nil {
		setClauses = append(setClauses, fmt.Sprintf("sample_driving_line = $%d", idx))
		args = append(args, nullableJSON(input.SampleDrivingLine))
		idx++
	}

	// Any geometry edit makes this a user-supplied config again, and voids
	// whatever verification the previous geometry carried — the tick was for
	// the old lines, not these.
	if input.StartLine != nil || input.SplitLines != nil || input.FinishLine != nil ||
		input.Corners != nil || input.SampleDrivingLine != nil {
		setClauses = append(setClauses, fmt.Sprintf("geometry_source = $%d", idx))
		args = append(args, model.GeometrySourceUser)
		idx++
		setClauses = append(setClauses, "geometry_verified_at = NULL", "geometry_verified_by = NULL")
	}

	setClauses = append(setClauses, "updated_at = NOW()")

	query := fmt.Sprintf(`
		UPDATE track_configs SET %s
		WHERE id = $%d AND track_id = $%d
		RETURNING %s`,
		strings.Join(setClauses, ", "), idx, idx+1, configReadColumns)

	args = append(args, configID, trackID)

	var config model.TrackConfig
	if err := r.db.QueryRowxContext(ctx, query, args...).StructScan(&config); err != nil {
		if err == sql.ErrNoRows {
			return nil, model.ErrNotFound
		}
		r.log.Error("failed to update track config", zap.String("config_id", configID), zap.Error(err))
		return nil, err
	}

	if _, err := r.db.ExecContext(ctx, "UPDATE tracks SET updated_at = NOW() WHERE id = $1", trackID); err != nil {
		r.log.Warn("failed to touch track updated_at after config update", zap.String("track_id", trackID), zap.Error(err))
	}

	r.log.Debug("track config updated", zap.String("config_id", configID))
	return &config, nil
}

func (r *trackRepository) DeleteConfig(ctx context.Context, trackID, configID string) error {
	res, err := r.db.ExecContext(ctx, "DELETE FROM track_configs WHERE id = $1 AND track_id = $2", configID, trackID)
	if err != nil {
		r.log.Error("failed to delete track config", zap.String("config_id", configID), zap.Error(err))
		return err
	}

	affected, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return model.ErrNotFound
	}

	if _, err := r.db.ExecContext(ctx, "UPDATE tracks SET updated_at = NOW() WHERE id = $1", trackID); err != nil {
		r.log.Warn("failed to touch track updated_at after config delete", zap.String("track_id", trackID), zap.Error(err))
	}

	r.log.Debug("track config deleted", zap.String("config_id", configID))
	return nil
}

// pgErrCode extracts the PostgreSQL error code from pgconn errors returned by pgx.
// Returns an empty string if err is not a postgres error.
func pgErrCode(err error) string {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.Code
	}
	return ""
}

// pgErrConstraint returns the index or constraint a Postgres error names, or
// "" if the error is not one. A table with more than one unique index needs
// this: the SQLSTATE alone says a uniqueness rule was broken, never which.
func pgErrConstraint(err error) string {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.ConstraintName
	}
	return ""
}

// ConfigCandidate is a layout together with the track it belongs to.
type ConfigCandidate struct {
	model.TrackConfig
	TrackName string `db:"track_name"`
}

// ConfigVisibleTo implements TrackRepository.
func (r *trackRepository) ConfigVisibleTo(ctx context.Context, callerID, configID uuid.UUID) (bool, error) {
	return (&telemetryRepository{db: r.db, log: r.log}).configVisibleTo(ctx, callerID, configID)
}

// maxCandidateConfigs bounds the result: a point inside many overlapping
// bounds is a crowded metro area, and scoring more than this adds cost without
// finding a better match.
const maxCandidateConfigs = 100

// CandidateConfigsNear implements TrackRepository.
func (r *trackRepository) CandidateConfigsNear(ctx context.Context, callerID uuid.UUID, lat, lng, padDeg float64) ([]ConfigCandidate, error) {
	var out []ConfigCandidate
	err := r.db.SelectContext(ctx, &out, `
		SELECT `+qualifiedConfigColumns+`, t.name AS track_name
		FROM track_configs tc
		JOIN tracks t ON t.id = tc.track_id
		-- The pad is applied to the parameters, not the columns, so the bounds
		-- indexes stay usable.
		WHERE t.bounds_north >= $1::float8 - $4::float8
		  AND t.bounds_south <= $1::float8 + $4::float8
		  AND t.bounds_east  >= $2::float8 - $4::float8
		  AND t.bounds_west  <= $2::float8 + $4::float8
		  AND t.deleted  = false
		  AND tc.deleted = false
		  AND (t.official  = true OR t.user_id    = $3)
		  AND (tc.official = true OR tc.created_by = $3)
		ORDER BY t.official DESC, t.id, tc.is_default DESC, tc.id
		LIMIT `+fmt.Sprint(maxCandidateConfigs),
		lat, lng, callerID, padDeg)
	if err != nil {
		return nil, fmt.Errorf("candidate configs near point: %w", err)
	}
	return out, nil
}

func nullableJSON(raw interface{}) interface{} {
	switch v := raw.(type) {
	case nil:
		return nil
	case json.RawMessage:
		if len(v) == 0 {
			return nil
		}
		return []byte(v)
	case *json.RawMessage:
		if v == nil || len(*v) == 0 {
			return nil
		}
		return []byte(*v)
	case []byte:
		if len(v) == 0 {
			return nil
		}
		return v
	default:
		return v
	}
}
