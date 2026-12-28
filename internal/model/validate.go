package model

import (
	"fmt"
	"math"
	"strings"
	"unicode"
)

// Limits for telemetry uploads. They sit well outside anything a real device
// reports, so they only catch values that are impossible or hostile, and they
// leave headroom for sensors that report -1 for "unknown".
const (
	maxLapNumber    = 100_000
	maxElapsedS     = 7 * 24 * 3600 // a week-long session is not a track day
	maxOBDChannels  = 256
	maxOBDKeyLength = 64
	maxUploadIDLen  = 128
	maxChunkIndex   = 100_000
)

// inRange reports whether v is within [lo, hi]. It is false for NaN, which
// compares false against everything, so NaN can never slip through a range check.
func inRange(v, lo, hi float64) bool { return v >= lo && v <= hi }

// Validate checks one telemetry sample. The number of samples per request is
// capped separately by the binding tag on BackfillSessionInput.Samples.
func (s IngestSampleInput) Validate() error {
	checks := []struct {
		name   string
		ok     bool
		bounds string
	}{
		{"elapsed_s", inRange(s.ElapsedS, 0, maxElapsedS), "0 to 604800"},
		{"lap_number", s.LapNumber >= 0 && s.LapNumber <= maxLapNumber, "0 to 100000"},
		{"gps_delay_s", inRange(s.GPSDelayS, -86_400, 86_400), "-86400 to 86400"},
		{"accuracy_m", inRange(s.AccuracyM, -1, 1_000_000), "-1 to 1000000"},
		{"lat", inRange(s.Lat, -90, 90), "-90 to 90"},
		{"lng", inRange(s.Lng, -180, 180), "-180 to 180"},
		{"altitude_m", inRange(s.AltitudeM, -10_000, 100_000), "-10000 to 100000"},
		{"speed_mph", inRange(s.SpeedMPH, -1, 1_000), "-1 to 1000"},
		{"heading", inRange(s.Heading, -360, 720), "-360 to 720"},
		{"accel_x", inRange(s.AccelX, -1_000, 1_000), "-1000 to 1000"},
		{"accel_y", inRange(s.AccelY, -1_000, 1_000), "-1000 to 1000"},
		{"accel_z", inRange(s.AccelZ, -1_000, 1_000), "-1000 to 1000"},
	}
	for _, c := range checks {
		if !c.ok {
			return fmt.Errorf("%s is out of range (%s): %w", c.name, c.bounds, ErrBadRequest)
		}
	}

	if len(s.OBD) > maxOBDChannels {
		return fmt.Errorf("obd has %d channels, the limit is %d: %w", len(s.OBD), maxOBDChannels, ErrBadRequest)
	}
	for key, v := range s.OBD {
		if key == "" || len(key) > maxOBDKeyLength {
			return fmt.Errorf("obd channel names must be 1 to %d characters: %w", maxOBDKeyLength, ErrBadRequest)
		}
		if math.IsNaN(v) || math.IsInf(v, 0) || math.Abs(v) > 1e12 {
			return fmt.Errorf("obd channel %q has an out-of-range value: %w", key, ErrBadRequest)
		}
	}
	return nil
}

// CleanText makes text from a file or form safe to store and show: valid UTF-8
// with no control characters, trimmed, and at most max bytes. Postgres refuses a
// NUL or a broken character, and would answer the whole upload with a 500.
func CleanText(s string, max int) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, strings.ToValidUTF8(s, ""))
	if len(s) > max {
		s = strings.ToValidUTF8(s[:max], "")
	}
	return strings.TrimSpace(s)
}

// Validate checks the upload's bookkeeping fields and every sample, and names
// the first bad sample by position so the client can find it.
func (b BackfillSessionInput) Validate() error {
	if b.UploadID != nil && len(*b.UploadID) > maxUploadIDLen {
		return fmt.Errorf("upload_id must be at most %d characters: %w", maxUploadIDLen, ErrBadRequest)
	}
	if b.ChunkIndex != nil && (*b.ChunkIndex < 0 || *b.ChunkIndex > maxChunkIndex) {
		return fmt.Errorf("chunk_index must be between 0 and %d: %w", maxChunkIndex, ErrBadRequest)
	}
	for i, s := range b.Samples {
		if err := s.Validate(); err != nil {
			return fmt.Errorf("sample %d: %w", i, err)
		}
	}
	return nil
}
