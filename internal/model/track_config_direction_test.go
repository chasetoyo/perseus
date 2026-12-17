package model_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"perseus/internal/model"
)

// Unknown must not look like an answer: with fewer than three corners the field
// is absent, not null and not a default, so a client cannot mistake it for cw.
func TestTrackConfigJSON_DirectionIsAbsentWhenUnknown(t *testing.T) {
	unknown, err := json.Marshal(model.TrackConfig{})
	require.NoError(t, err)
	assert.NotContains(t, string(unknown), `"direction"`)

	cw := model.DirectionClockwise
	known, err := json.Marshal(model.TrackConfig{Direction: &cw})
	require.NoError(t, err)
	assert.Contains(t, string(known), `"direction":"cw"`)
}

// Direction is derived by the database; a client must not be able to supply it.
func TestTrackConfigInputs_HaveNoDirectionField(t *testing.T) {
	for name, in := range map[string]any{"create": model.CreateTrackConfigInput{}, "update": model.UpdateTrackConfigInput{}} {
		raw, err := json.Marshal(in)
		require.NoError(t, err)
		assert.NotContains(t, string(raw), "direction", name)
	}
}
