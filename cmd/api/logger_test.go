package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"go.uber.org/zap/zapcore"
)

func TestEncodeSeverity_UsesCloudLoggingNames(t *testing.T) {
	for level, want := range map[zapcore.Level]string{
		zapcore.DebugLevel: "DEBUG",
		zapcore.InfoLevel:  "INFO",
		zapcore.WarnLevel:  "WARNING",
		zapcore.ErrorLevel: "ERROR",
		zapcore.PanicLevel: "CRITICAL",
		zapcore.FatalLevel: "CRITICAL",
	} {
		enc := zapcore.NewMapObjectEncoder()
		assert.NoError(t, enc.AddArray("s", zapcore.ArrayMarshalerFunc(func(a zapcore.ArrayEncoder) error {
			encodeSeverity(level, a)
			return nil
		})))
		assert.Equal(t, []any{want}, enc.Fields["s"])
	}
}
