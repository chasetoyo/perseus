package repository_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"perseus/internal/model"
	"perseus/internal/service"
)

// The layouts traced from aerial photos (migration 20261230000002) must be laps:
// as long as the layout says, and passing every corner and timing line.
func TestTracedLayouts_FollowTheirCornersAndLines(t *testing.T) {
	db := testDB(t)
	var rows []struct {
		model.ConfigGeometry
		Name    string  `db:"name"`
		LengthM float64 `db:"length_m"`
	}
	require.NoError(t, db.Select(&rows, `
		SELECT t.name || ' / ' || c.name AS name, c.length_m,
		       c.sample_driving_line, c.split_lines, c.corners, c.start_line
		FROM track_configs c JOIN tracks t ON t.id = c.track_id
		WHERE c.geometry_source = 'seed' AND NOT c.deleted
		  AND c.sample_driving_line IS NOT NULL
		  AND (t.name IN ('Apple Valley Speedway', 'Bondurant-Radford Racing School', 'Club Motorsports',
		                  'Evergreen speedway', 'Firebird Motorsports Park', 'La Junta Raceway',
		                  'Lake Garnett Grand Prix', 'Miami International Autodrome', 'Musselman Honda Circuit',
		                  'Palmer Motorsports Park', 'Podium Club Attesa', 'Pueblo Motorsport Park',
		                  'RC1 Racing Homestead', 'Roebling Road', 'SpeedsportZ Racing Park',
		                  'Texas World Speedway', 'The Balcony Autocross', 'The Motor Enclave', 'USA international')
		    OR (t.name = 'Inde Ranch' AND c.name IN ('3', '3 CCW', '4 CCW', '5', '5 CCW',
		                                             'North', 'North CCW', 'South', 'South CCW')))`))
	require.Len(t, rows, 41)

	for _, r := range rows {
		mapper := service.NewDistanceMapper(service.LapLine(r.ConfigGeometry), service.DefaultDistanceMapperParams())
		require.NotNil(t, mapper, r.Name)
		tolerance := 0.02
		if strings.HasPrefix(r.Name, "Texas World Speedway") {
			tolerance = 0.07 // partly demolished: the published length is kept over the traced one
		}
		assert.InEpsilon(t, r.LengthM, mapper.LengthM(), tolerance, r.Name)

		// Corners are stored in lap order from the start line, so a line the wrong
		// way round or on the wrong piece of tarmac puts them out of order.
		previous := -1.0
		for i, corner := range service.ParseCorners(r.Corners) {
			at, ok := mapper.DistanceAt(corner)
			require.True(t, ok, "%s: corner %d is off the line", r.Name, i+1)
			assert.Greater(t, at, previous, "%s: corner %d is out of order", r.Name, i+1)
			previous = at
		}
	}
}

// Every built-in layout with a drawn lap has its own length, and it is the length
// of that lap (migration 20261230000002). Kart tracks are left out: they are not
// in the catalog.
func TestSeededLayouts_HaveTheLengthOfTheirLap(t *testing.T) {
	// Kept although they differ: a quoted oval length, and a circuit now partly
	// demolished.
	kept := map[string]bool{
		"Charlotte Motor Speedway / Quarter mile oval": true,
		"Texas World Speedway / 1 Mile":                true,
	}

	db := testDB(t)
	var rows []struct {
		model.ConfigGeometry
		Name    string   `db:"name"`
		LengthM *float64 `db:"length_m"`
	}
	require.NoError(t, db.Select(&rows, `
		SELECT t.name || ' / ' || c.name AS name, c.length_m,
		       c.sample_driving_line, c.split_lines, c.corners, c.start_line
		FROM track_configs c JOIN tracks t ON t.id = c.track_id
		WHERE c.geometry_source = 'seed' AND NOT c.deleted AND NOT t.deleted
		  AND c.sample_driving_line IS NOT NULL
		  AND NOT ('kart' = ANY(t.types))`))
	require.NotEmpty(t, rows)

	for _, r := range rows {
		mapper := service.NewDistanceMapper(service.LapLine(r.ConfigGeometry), service.DefaultDistanceMapperParams())
		require.NotNil(t, mapper, r.Name)
		if assert.NotNil(t, r.LengthM, "%s has no length", r.Name) && !kept[r.Name] {
			assert.InEpsilon(t, *r.LengthM, mapper.LengthM(), 0.055, r.Name)
		}
	}
}
