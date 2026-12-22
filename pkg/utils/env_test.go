package utils

import (
	"testing"
)

func TestCleanValue(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		expected string
	}{
		{"No quotes or escape chars", "value", "value"},
		{"Quotes around", "\"value\"", "value"},
		{"Escaped newline", "\\n", "\n"},
		{"Escaped tab", "\\t", "\t"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := cleanValue(tt.input); got != tt.expected {
				t.Errorf("cleanValue() = %v, want %v", got, tt.expected)
			}
		})
	}
}

func TestGetAllEnvVarsFromHost(t *testing.T) {
	t.Setenv("TEST_VAR", `"value"`)
	t.Setenv("TEST_NEWLINE", `\n`)

	got := GetAllEnvVarsFromHost()
	if got["TEST_VAR"] != "value" || got["TEST_NEWLINE"] != "\n" {
		t.Errorf("GetAllEnvVarsFromHost() did not clean TEST_VAR or TEST_NEWLINE")
	}
}
