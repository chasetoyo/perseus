package repository

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"go.uber.org/zap"

	"perseus/internal/model"
)

// GeometryRepository reads the laps a config has accumulated and writes back
// what they imply about its shape.
type GeometryRepository interface {
	// DerivableConfigs lists configs a derivation job may act on: live,
	// never edited by a driver, never verified, and still missing something.
	DerivableConfigs(ctx context.Context) ([]DerivableConfig, error)

	// LapPaths loads completed racing laps for a config, newest sessions
	// first, capped at maxLaps.
	LapPaths(ctx context.Context, configID uuid.UUID, maxLaps int) ([]model.LapPath, error)

	// SaveDerived writes geometry back, filling only the columns the config
	// is missing.
	SaveDerived(ctx context.Context, configID uuid.UUID, geometry *model.DerivedGeometry) error
}

// DerivableConfig is one candidate and what it still needs.
type DerivableConfig struct {
	ID                uuid.UUID `db:"id"`
	TrackName         string    `db:"track_name"`
	ConfigName        string    `db:"config_name"`
	NeedsLength       bool      `db:"needs_length"`
	NeedsDrivingLine  bool      `db:"needs_driving_line"`
	NeedsCorners      bool      `db:"needs_corners"`
	AvailableSessions int       `db:"available_sessions"`
}

type geometryRepository struct {
	db  *sqlx.DB
	log *zap.Logger
}

// NewGeometryRepository constructs a GeometryRepository.
func NewGeometryRepository(db *sqlx.DB, log *zap.Logger) GeometryRepository {
	if log == nil {
		log = zap.NewNop()
	}
	return &geometryRepository{db: db, log: log}
}

func (r *geometryRepository) DerivableConfigs(ctx context.Context) ([]DerivableConfig, error) {
	// Soft-deleted configs are included on purpose: the 26 retired by
	// 20260802000003 are exactly the ones missing corners and a driving line,
	// and supplying those is what earns them their way back into the catalog.
	const query = `
		SELECT c.id,
		       t.name AS track_name,
		       c.name AS config_name,
		       (c.length_m IS NULL)            AS needs_length,
		       (c.sample_driving_line IS NULL) AS needs_driving_line,
		       (c.corners IS NULL)             AS needs_corners,
		       (SELECT count(*) FROM sessions s WHERE s.track_config_id = c.id) AS available_sessions
		FROM track_configs c
		JOIN tracks t ON t.id = c.track_id
		WHERE c.geometry_source IN ('seed', 'osm')
		  AND c.geometry_verified_at IS NULL
		  AND (c.length_m IS NULL OR c.sample_driving_line IS NULL OR c.corners IS NULL)
		ORDER BY available_sessions DESC, t.name, c.name`

	var out []DerivableConfig
	if err := r.db.SelectContext(ctx, &out, query); err != nil {
		r.log.Error("failed to list derivable configs", zap.Error(err))
		return nil, err
	}
	return out, nil
}

func (r *geometryRepository) LapPaths(ctx context.Context, configID uuid.UUID, maxLaps int) ([]model.LapPath, error) {
	// One row per sample, ordered so a single pass can cut it into laps.
	//
	// accuracy_m is filtered rather than averaged away: a fix the phone
	// itself reports as poor is not evidence about where the track is, and a
	// handful of them can bend a corner. Zero is allowed because a device
	// that never reports accuracy stores it as the column default.
	const query = `
		WITH candidate_laps AS (
			SELECT l.id, l.session_id, l.lap_number
			FROM laps l
			JOIN sessions s ON s.id = l.session_id
			WHERE s.track_config_id = $1
			  AND l.lap_number > 0
			  AND l.duration_ms IS NOT NULL
			  AND l.ended_at IS NOT NULL
			ORDER BY l.created_at DESC
			LIMIT $2
		)
		SELECT cl.session_id, cl.lap_number, ts.lat, ts.lng
		FROM candidate_laps cl
		JOIN telemetry_samples ts ON ts.lap_id = cl.id
		WHERE ts.gps_update = true
		  AND ts.accuracy_m >= 0
		  AND ts.accuracy_m <= 15
		ORDER BY cl.session_id, cl.lap_number, ts.elapsed_s`

	rows, err := r.db.QueryxContext(ctx, query, configID, maxLaps)
	if err != nil {
		r.log.Error("failed to load lap paths", zap.String("config_id", configID.String()), zap.Error(err))
		return nil, err
	}
	defer rows.Close() //nolint:errcheck

	var (
		laps    []model.LapPath
		current *model.LapPath
	)
	for rows.Next() {
		var (
			sessionID uuid.UUID
			lapNumber int
			lat, lng  float64
		)
		if err := rows.Scan(&sessionID, &lapNumber, &lat, &lng); err != nil {
			return nil, err
		}
		if current == nil || current.SessionID != sessionID.String() || current.LapNumber != lapNumber {
			laps = append(laps, model.LapPath{SessionID: sessionID.String(), LapNumber: lapNumber})
			current = &laps[len(laps)-1]
		}
		current.Points = append(current.Points, model.GeoPoint{Lat: lat, Lng: lng})
	}
	return laps, rows.Err()
}

func (r *geometryRepository) SaveDerived(ctx context.Context, configID uuid.UUID, geometry *model.DerivedGeometry) error {
	if geometry == nil {
		return fmt.Errorf("no geometry to save for %s", configID)
	}

	// The client parses sample_driving_line as {"points": [...]}, so that
	// shape is a contract rather than an implementation detail — see the
	// track-geometry note in Orion's CLAUDE.md.
	line, err := json.Marshal(map[string]any{"points": geometry.DrivingLine})
	if err != nil {
		return err
	}

	corners := make([][2]float64, 0, len(geometry.Corners))
	for _, c := range geometry.Corners {
		corners = append(corners, [2]float64{c.Lat, c.Lng})
	}
	cornersJSON, err := json.Marshal(corners)
	if err != nil {
		return err
	}

	// COALESCE, not assignment: a config that already has a good driving line
	// keeps it. This job fills gaps, and its own confidence is not a reason
	// to replace data someone else put there. The WHERE clause is the second
	// guard — a row edited or verified between listing and writing is left
	// alone rather than raced over.
	const query = `
		UPDATE track_configs
		SET length_m            = COALESCE(length_m, $2),
		    sample_driving_line = COALESCE(sample_driving_line, $3::jsonb),
		    corners             = COALESCE(corners, $4::jsonb),
		    geometry_source     = 'derived',
		    updated_at          = NOW()
		WHERE id = $1
		  AND geometry_source IN ('seed', 'osm')
		  AND geometry_verified_at IS NULL`

	res, err := r.db.ExecContext(ctx, query, configID, geometry.LengthM, line, cornersJSON)
	if err != nil {
		r.log.Error("failed to save derived geometry", zap.String("config_id", configID.String()), zap.Error(err))
		return err
	}
	if affected, _ := res.RowsAffected(); affected == 0 {
		r.log.Info("config changed hands before the write; skipped",
			zap.String("config_id", configID.String()))
	}
	return nil
}
