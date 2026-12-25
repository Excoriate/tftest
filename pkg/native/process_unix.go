//go:build unix

package native

import (
	"os/exec"
	"syscall"
)

// stopTogether makes an interruption end the program and whatever it started. A
// version manager starts the engine as a child, which would otherwise go on alone.
func stopTogether(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
}
