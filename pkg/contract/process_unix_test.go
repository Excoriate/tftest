//go:build darwin || linux

package contract

import (
	"bufio"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// guardedRun runs a program beside a watcher that waits on a pipe from this
// process. When this process ends, however it ends, the pipe closes and the
// watcher kills the whole group: a version manager starts the engine as a child.
const guardedRun = `{ read -r _ <&3; kill -9 0; } >/dev/null 2>&1 &
watcher=$!
exec 3<&-
"$@"
status=$?
kill -9 $watcher
exit $status`

// engineCommand is exec.Command for an engine. It ends with this process, with the
// test, or shortly before go test would give up.
func engineCommand(t *testing.T, name string, args ...string) *exec.Cmd {
	t.Helper()
	ctx := t.Context()
	if deadline, ok := t.Deadline(); ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, deadline.Add(-5*time.Second))
		t.Cleanup(cancel)
	}
	alive, held, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = alive.Close(), held.Close() })
	cmd := exec.CommandContext(ctx, "/bin/sh", append([]string{"-c", guardedRun, "sh", name}, args...)...)
	cmd.ExtraFiles = []*os.File{alive}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	return cmd
}

// The test starts itself again, which starts a stand-in for an engine behind a
// version manager, and is then killed without a chance to clean up.
func TestStoppedRunLeavesNoEngine(t *testing.T) {
	manager := filepath.Join(t.TempDir(), "manager")
	if os.Getenv("TFTEST_STOPPED_RUN") != "" {
		cmd := engineCommand(t, os.Getenv("TFTEST_STOPPED_RUN"))
		cmd.Stdout = os.Stdout
		_ = cmd.Run()
		return
	}
	if err := os.WriteFile(manager, []byte("#!/bin/sh\nsleep 300 &\necho engine $!\nwait\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	run := exec.Command(os.Args[0], "-test.run=^TestStoppedRunLeavesNoEngine$")
	run.Env = append(os.Environ(), "TFTEST_STOPPED_RUN="+manager)
	out, err := run.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := run.Start(); err != nil {
		t.Fatal(err)
	}
	line, _ := bufio.NewReader(out).ReadString('\n')
	engine, err := strconv.Atoi(strings.TrimPrefix(strings.TrimSpace(line), "engine "))
	if err != nil {
		t.Fatalf("no process number in %q", line)
	}
	if err := syscall.Kill(engine, 0); err != nil {
		t.Fatalf("the engine does not run: %v", err)
	}
	if err := run.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = run.Wait()
	for start := time.Now(); syscall.Kill(engine, 0) == nil; time.Sleep(10 * time.Millisecond) {
		if time.Since(start) > 20*time.Second {
			_ = syscall.Kill(engine, syscall.SIGKILL)
			t.Fatal("the engine outlived the test run")
		}
	}
}

func TestEngineCommandKeepsTheResult(t *testing.T) {
	out, err := engineCommand(t, "/bin/sh", "-c", "cat; echo problem >&2; exit 3").CombinedOutput()
	if err == nil || err.Error() != "exit status 3" || string(out) != "problem\n" {
		t.Errorf("%v %q", err, out)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- engineCommand(t, "true").Run() }()
	select {
	case err := <-done:
		if err != nil {
			t.Error(err)
		}
	case <-ctx.Done():
		t.Error("the watcher keeps the command waiting")
	}
}
