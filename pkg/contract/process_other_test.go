//go:build !darwin && !linux

package contract

import (
	"os/exec"
	"testing"
)

func engineCommand(t *testing.T, name string, args ...string) *exec.Cmd {
	t.Helper()
	return exec.CommandContext(t.Context(), name, args...)
}
