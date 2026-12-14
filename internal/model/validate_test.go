package model_test

import (
	"math"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"perseus/internal/model"
)

func goodSample() model.IngestSampleInput {
	return model.IngestSampleInput{
		ElapsedS: 12.5, LapNumber: 2,
		Lat: 36.58, Lng: -121.75, AltitudeM: 120, SpeedMPH: 88,
		Heading: 270, AccelX: 0.4, AccelY: -1.1, AccelZ: 1,
		OBD: map[string]float64{"rpm": 6200, "throttle": 74},
	}
}

func TestIngestSampleInput_Validate_AcceptsRealisticData(t *testing.T) {
	t.Parallel()
	assert.NoError(t, goodSample().Validate())

	// The first sample of a session is genuinely zero seconds in, and a sensor
	// with no fix reports zeros or -1 rather than omitting the field.
	first := model.IngestSampleInput{ElapsedS: 0, AccuracyM: -1, SpeedMPH: -1, Heading: -1}
	assert.NoError(t, first.Validate())
}

func TestIngestSampleInput_Validate_RejectsImpossibleValues(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		mutate func(*model.IngestSampleInput)
		field  string
	}{
		{"latitude too high", func(s *model.IngestSampleInput) { s.Lat = 91 }, "lat"},
		{"latitude too low", func(s *model.IngestSampleInput) { s.Lat = -90.1 }, "lat"},
		{"longitude too high", func(s *model.IngestSampleInput) { s.Lng = 181 }, "lng"},
		{"negative elapsed time", func(s *model.IngestSampleInput) { s.ElapsedS = -1 }, "elapsed_s"},
		{"absurd elapsed time", func(s *model.IngestSampleInput) { s.ElapsedS = 1e12 }, "elapsed_s"},
		{"negative lap number", func(s *model.IngestSampleInput) { s.LapNumber = -3 }, "lap_number"},
		{"huge lap number", func(s *model.IngestSampleInput) { s.LapNumber = 5_000_000 }, "lap_number"},
		{"supersonic speed", func(s *model.IngestSampleInput) { s.SpeedMPH = 5000 }, "speed_mph"},
		{"enormous acceleration", func(s *model.IngestSampleInput) { s.AccelZ = 1e9 }, "accel_z"},
		{"NaN latitude", func(s *model.IngestSampleInput) { s.Lat = math.NaN() }, "lat"},
		{"infinite altitude", func(s *model.IngestSampleInput) { s.AltitudeM = math.Inf(1) }, "altitude_m"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s := goodSample()
			tc.mutate(&s)

			err := s.Validate()

			require.Error(t, err)
			assert.ErrorIs(t, err, model.ErrBadRequest)
			assert.Contains(t, err.Error(), tc.field)
		})
	}
}

func TestIngestSampleInput_Validate_OBD(t *testing.T) {
	t.Parallel()

	tooMany := map[string]float64{}
	for i := 0; i < 257; i++ {
		tooMany["ch"+strconv.Itoa(i)] = 1
	}

	tests := []struct {
		name string
		obd  map[string]float64
	}{
		{"too many channels", tooMany},
		{"empty channel name", map[string]float64{"": 1}},
		{"channel name too long", map[string]float64{strings.Repeat("a", 65): 1}},
		{"NaN value", map[string]float64{"rpm": math.NaN()}},
		{"value out of range", map[string]float64{"rpm": 1e15}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s := goodSample()
			s.OBD = tc.obd
			assert.ErrorIs(t, s.Validate(), model.ErrBadRequest)
		})
	}
}

func TestBackfillSessionInput_Validate(t *testing.T) {
	t.Parallel()
	id := func(s string) *string { return &s }
	idx := func(i int) *int { return &i }

	t.Run("valid", func(t *testing.T) {
		in := model.BackfillSessionInput{
			UploadID: id("upload-1"), ChunkIndex: idx(0),
			Samples: []model.IngestSampleInput{goodSample()},
		}
		assert.NoError(t, in.Validate())
	})
	t.Run("oversized upload id", func(t *testing.T) {
		in := model.BackfillSessionInput{UploadID: id(strings.Repeat("u", 129))}
		assert.ErrorIs(t, in.Validate(), model.ErrBadRequest)
	})
	t.Run("negative chunk index", func(t *testing.T) {
		in := model.BackfillSessionInput{ChunkIndex: idx(-1)}
		assert.ErrorIs(t, in.Validate(), model.ErrBadRequest)
	})
	t.Run("names the bad sample's position", func(t *testing.T) {
		bad := goodSample()
		bad.Lat = 200
		in := model.BackfillSessionInput{
			Samples: []model.IngestSampleInput{goodSample(), goodSample(), bad},
		}

		err := in.Validate()

		require.ErrorIs(t, err, model.ErrBadRequest)
		assert.Contains(t, err.Error(), "sample 2")
	})
}
