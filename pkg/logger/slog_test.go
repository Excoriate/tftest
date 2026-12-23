package logger

import (
	"log/slog"
	"reflect"
	"testing"
)

func TestGetLogLevelFromEnv(t *testing.T) {
	testCases := []struct {
		envValue string
		expected slog.Level
	}{
		{"DEBUG", slog.LevelDebug},
		{"INFO", slog.LevelInfo},
		{"WARN", slog.LevelWarn},
		{"ERROR", slog.LevelError},
		{"", slog.LevelInfo}, // Default case
	}

	for _, tc := range testCases {
		t.Run(tc.envValue, func(t *testing.T) {
			t.Setenv("LOG_LEVEL", tc.envValue)

			level := getLogLevelFromEnv()

			if level != tc.expected {
				t.Errorf("Expected log level %v for env value '%s', but got %v", tc.expected, tc.envValue, level)
			}
		})
	}
}

func TestNewLogger(t *testing.T) {
	testCases := []struct {
		format   string
		expected string
	}{
		{"json", "json"},
		{"", "text"}, // Default case should create a text logger
	}

	for _, tc := range testCases {
		t.Run(tc.format, func(t *testing.T) {
			t.Setenv("LOG_FORMAT", tc.format)

			logger := NewLogger()

			slogLogger, ok := logger.Logger.(*slog.Logger)
			if !ok {
				t.Fatalf("Expected SlogAdapter.Logger to be *slog.Logger, but it's not")
			}

			switch tc.expected {
			case "json":
				if reflect.TypeOf(slogLogger.Handler()) != reflect.TypeOf(slog.NewJSONHandler(nil, nil)) {
					t.Errorf("Expected logger format to be %s, but it was not", tc.expected)
				}
			case "text":
				if reflect.TypeOf(slogLogger.Handler()) != reflect.TypeOf(slog.NewTextHandler(nil, nil)) {
					t.Errorf("Expected logger format to be %s, but it was not", tc.expected)
				}
			}
		})
	}
}
