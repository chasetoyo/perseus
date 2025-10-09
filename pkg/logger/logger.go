package logger

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/sirupsen/logrus"
)

type Logger struct {
	*logrus.Logger
}

var instance *Logger

func InitLogger() *Logger {
	if instance != nil {
		return instance
	}

	logger := logrus.New()
	logger.SetFormatter(&logrus.JSONFormatter{
		TimestampFormat: time.RFC3339,
		CallerPrettyfier: func(f *runtime.Frame) (string, string) {
			// Get the file name and line number
			file := filepath.Base(f.File)
			return "", fmt.Sprintf("%s:%d", file, f.Line)
		},
	})

	// Set log level based on environment
	env := os.Getenv("ENV")
	if env == "production" {
		logger.SetLevel(logrus.InfoLevel)
	} else {
		logger.SetLevel(logrus.DebugLevel)
	}

	// Add caller info
	logger.SetReportCaller(true)

	// Set output to stdout
	logger.SetOutput(os.Stdout)

	// Add hooks if needed (e.g., for log aggregation)

	instance = &Logger{logger}
	return instance
}

// Helper function to get the function name for logging
func getCaller() string {
	pc, _, _, ok := runtime.Caller(2) // 2 because we want the caller of the log function
	if !ok {
		return ""
	}

	// Get the function name
	funcName := runtime.FuncForPC(pc).Name()
	// Get only the package and function name, not the full path
	parts := strings.Split(funcName, "/")
	if len(parts) > 0 {
		funcName = parts[len(parts)-1]
	}

	return funcName
}

// Debug logs a debug message
func (l *Logger) Debug(args ...interface{}) {
	l.WithField("func", getCaller()).Debug(args...)
}

// Info logs an info message
func (l *Logger) Info(args ...interface{}) {
	l.WithField("func", getCaller()).Info(args...)
}

// Warn logs a warning message
func (l *Logger) Warn(args ...interface{}) {
	l.WithField("func", getCaller()).Warn(args...)
}

// Error logs an error message
func (l *Logger) Error(args ...interface{}) {
	l.WithField("func", getCaller()).Error(args...)
}

// Fatal logs a fatal message and exits
func (l *Logger) Fatal(args ...interface{}) {
	l.WithField("func", getCaller()).Fatal(args...)
}

// WithError adds an error as a field to the log entry
func (l *Logger) WithError(err error) *logrus.Entry {
	return l.WithField("error", err.Error())
}

// WithRequestID adds a request ID to the log entry
func (l *Logger) WithRequestID(requestID string) *logrus.Entry {
	return l.WithField("request_id", requestID)
}
