package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/jmoiron/sqlx"
	"github.com/lib/pq"
	"go.uber.org/zap"

	"perseus/model"
)

// TrackRepository defines data access functions related to tracks and configurations.
type TrackRepository interface {
	Create(ctx context.Context, input model.CreateTrackInput) (*model.Track, error)
	Update(ctx context.Context, id string, input model.UpdateTrackInput) (*model.Track, error)
	Delete(ctx context.Context, id string) error
	GetWithConfigs(ctx context.Context, id string) (*model.TrackWithConfigs, error)
	List(ctx context.Context, filters model.TrackQueryParams) ([]model.Track, error)
	GetConfigs(ctx context.Context, trackID string) ([]model.TrackConfig, error)
	CreateConfig(ctx context.Context, trackID string, input model.CreateTrackConfigInput) (*model.TrackConfig, error)
	UpdateConfig(ctx context.Context, trackID, configID string, input model.UpdateTrackConfigInput) (*model.TrackConfig, error)
	DeleteConfig(ctx context.Context, trackID, configID string) error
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

func (r *trackRepository) Create(ctx context.Context, input model.CreateTrackInput) (*model.Track, error) {
	query := `
		INSERT INTO tracks (
			name, length_m, altitude_m, country, official, track_type, bounds, center, types
		) VALUES (
			$1, $2, $3, $4, COALESCE($5, false), $6, $7, $8, $9
		)
		RETURNING id, name, length_m, altitude_m, country, official, track_type, bounds, center, types, created_at, updated_at
	`

	var track model.Track
	official := false
	if input.Official != nil {
		official = *input.Official
	}

	if err := r.db.QueryRowxContext(
		ctx,
		query,
		input.Name,
		input.LengthM,
		input.AltitudeM,
		input.Country,
		official,
		input.TrackType,
		nullableJSON(input.Bounds),
		nullableJSON(input.Center),
		input.Types,
	).StructScan(&track); err != nil {
		r.log.Error("failed to create track", zap.Error(err))
		return nil, err
	}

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
		setClauses = append(setClauses, fmt.Sprintf("bounds = $%d", idx))
		args = append(args, nullableJSON(input.Bounds))
		idx++
	}
	if input.Center != nil {
		setClauses = append(setClauses, fmt.Sprintf("center = $%d", idx))
		args = append(args, nullableJSON(input.Center))
		idx++
	}
	if input.Types != nil {
		setClauses = append(setClauses, fmt.Sprintf("types = $%d", idx))
		args = append(args, input.Types)
		idx++
	}

	if len(setClauses) == 0 {
		return nil, model.ErrBadRequest
	}

	setClauses = append(setClauses, "updated_at = NOW()")

	query := fmt.Sprintf(`
		UPDATE tracks
		SET %s
		WHERE id = $%d
		RETURNING id, name, length_m, altitude_m, country, official, track_type, bounds, center, types, created_at, updated_at
	`, strings.Join(setClauses, ", "), idx)

	args = append(args, id)

	var track model.Track
	if err := r.db.QueryRowxContext(ctx, query, args...).StructScan(&track); err != nil {
		if err == sql.ErrNoRows {
			return nil, model.ErrNotFound
		}
		r.log.Error("failed to update track", zap.Error(err))
		return nil, err
	}

	return &track, nil
}

func (r *trackRepository) Delete(ctx context.Context, id string) error {
	res, err := r.db.ExecContext(ctx, "DELETE FROM tracks WHERE id = $1", id)
	if err != nil {
		r.log.Error("failed to delete track", zap.Error(err))
		return err
	}

	affected, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return model.ErrNotFound
	}
	return nil
}

func (r *trackRepository) GetWithConfigs(ctx context.Context, id string) (*model.TrackWithConfigs, error) {
	const trackQuery = `
		SELECT id, name, length_m, altitude_m, country, official, track_type, bounds, center, types, created_at, updated_at
		FROM tracks
		WHERE id = $1
	`

	var track model.Track
	if err := r.db.GetContext(ctx, &track, trackQuery, id); err != nil {
		if err == sql.ErrNoRows {
			return nil, model.ErrNotFound
		}
		r.log.Error("failed to retrieve track", zap.Error(err))
		return nil, err
	}

	const configQuery = `
		SELECT id, track_id, name, is_default, official, deleted, bridge_to_gate, hill_climb, hill_climb_without_start,
		       length_m, start_line, split_lines, finish_line, corners, sample_driving_line, created_at, updated_at
		FROM track_configs
		WHERE track_id = $1 AND deleted = false
		ORDER BY created_at ASC
	`

	configs := make([]model.TrackConfig, 0)
	if err := r.db.SelectContext(ctx, &configs, configQuery, id); err != nil {
		r.log.Error("failed to retrieve track configs", zap.Error(err))
		return nil, err
	}

	return &model.TrackWithConfigs{Track: track, Configs: configs}, nil
}

func (r *trackRepository) List(ctx context.Context, filters model.TrackQueryParams) ([]model.Track, error) {
	queryBuilder := strings.Builder{}
	queryBuilder.WriteString(`
		SELECT id, name, length_m, altitude_m, country, official, track_type, bounds, center, types, created_at, updated_at
		FROM tracks
		WHERE 1=1
	`)

	args := make([]interface{}, 0)
	idx := 1

	if filters.Country != nil && *filters.Country != "" {
		queryBuilder.WriteString(fmt.Sprintf(" AND country = $%d", idx))
		args = append(args, *filters.Country)
		idx++
	}
	if filters.TrackType != nil && *filters.TrackType != "" {
		queryBuilder.WriteString(fmt.Sprintf(" AND track_type = $%d", idx))
		args = append(args, *filters.TrackType)
		idx++
	}

	limit := filters.Limit
	if limit <= 0 {
		limit = 10
	}
	if limit > 100 {
		limit = 100
	}
	offset := filters.Offset
	if offset < 0 {
		offset = 0
	}

	queryBuilder.WriteString(fmt.Sprintf(" ORDER BY name ASC LIMIT $%d OFFSET $%d", idx, idx+1))
	args = append(args, limit, offset)

	rows, err := r.db.QueryxContext(ctx, queryBuilder.String(), args...)
	if err != nil {
		r.log.Error("failed to list tracks", zap.Error(err))
		return nil, err
	}
	defer rows.Close()

	tracks := make([]model.Track, 0)
	for rows.Next() {
		var track model.Track
		if err := rows.StructScan(&track); err != nil {
			r.log.Error("failed scanning track", zap.Error(err))
			return nil, err
		}
		tracks = append(tracks, track)
	}

	return tracks, nil
}

func (r *trackRepository) GetConfigs(ctx context.Context, trackID string) ([]model.TrackConfig, error) {
	query := `
		SELECT id, track_id, name, is_default, official, deleted, bridge_to_gate, hill_climb, hill_climb_without_start,
		       length_m, start_line, split_lines, finish_line, corners, sample_driving_line, created_at, updated_at
		FROM track_configs
		WHERE track_id = $1 AND deleted = false
		ORDER BY created_at ASC
	`

	configs := make([]model.TrackConfig, 0)
	if err := r.db.SelectContext(ctx, &configs, query, trackID); err != nil {
		r.log.Error("failed to retrieve track configs", zap.Error(err))
		return nil, err
	}

	return configs, nil
}

func (r *trackRepository) CreateConfig(ctx context.Context, trackID string, input model.CreateTrackConfigInput) (*model.TrackConfig, error) {
	query := `
		INSERT INTO track_configs (
			track_id, name, is_default, official, deleted, bridge_to_gate, hill_climb, hill_climb_without_start,
			length_m, start_line, split_lines, finish_line, corners, sample_driving_line
		) VALUES (
			$1, $2, COALESCE($3, false), COALESCE($4, false), false, COALESCE($5, false), COALESCE($6, false), COALESCE($7, false),
			$8, $9, $10, $11, $12, $13
		)
		RETURNING id, track_id, name, is_default, official, deleted, bridge_to_gate, hill_climb, hill_climb_without_start,
		       length_m, start_line, split_lines, finish_line, corners, sample_driving_line, created_at, updated_at
	`

	var config model.TrackConfig
	err := r.db.QueryRowxContext(
		ctx,
		query,
		trackID,
		input.Name,
		input.IsDefault,
		input.Official,
		input.BridgeToGate,
		input.HillClimb,
		input.HillClimbWithoutStart,
		input.LengthM,
		nullableJSON(input.StartLine),
		nullableJSON(input.SplitLines),
		nullableJSON(input.FinishLine),
		nullableJSON(input.Corners),
		nullableJSON(input.SampleDrivingLine),
	).StructScan(&config)
	if err != nil {
		if pqErr, ok := err.(*pq.Error); ok {
			switch pqErr.Code {
			case "23505":
				r.log.Warn("track config conflict", zap.Error(err))
				return nil, model.ErrConflict
			case "23503":
				return nil, model.ErrNotFound
			}
		}
		r.log.Error("failed to create track config", zap.Error(err))
		return nil, err
	}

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

	if len(setClauses) == 0 {
		return nil, model.ErrBadRequest
	}

	setClauses = append(setClauses, "updated_at = NOW()")

	query := fmt.Sprintf(`
		UPDATE track_configs
		SET %s
		WHERE id = $%d AND track_id = $%d
		RETURNING id, track_id, name, is_default, official, deleted, bridge_to_gate, hill_climb, hill_climb_without_start,
		       length_m, start_line, split_lines, finish_line, corners, sample_driving_line, created_at, updated_at
	`, strings.Join(setClauses, ", "), idx, idx+1)

	args = append(args, configID, trackID)

	var config model.TrackConfig
	if err := r.db.QueryRowxContext(ctx, query, args...).StructScan(&config); err != nil {
		if err == sql.ErrNoRows {
			return nil, model.ErrNotFound
		}
		r.log.Error("failed to update track config", zap.Error(err))
		return nil, err
	}

	return &config, nil
}

func (r *trackRepository) DeleteConfig(ctx context.Context, trackID, configID string) error {
	res, err := r.db.ExecContext(ctx, "DELETE FROM track_configs WHERE id = $1 AND track_id = $2", configID, trackID)
	if err != nil {
		r.log.Error("failed to delete track config", zap.Error(err))
		return err
	}

	affected, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return model.ErrNotFound
	}

	return nil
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
