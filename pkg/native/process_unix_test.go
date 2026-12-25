//go:build unix

package native

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestInterruptEndsTheChildOfALauncher(t *testing.T) {
	bin, note := t.TempDir(), filepath.Join(t.TempDir(), "child")
	script := "#!/bin/sh\nsleep 60 &\necho $! > '" + note + ".new'\nmv '" + note + ".new' '" + note + "'\nwait\n"
	if err := os.WriteFile(filepath.Join(bin, "terraform"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	ended := make(chan error, 1)
	go func() {
		b := &sandbox{dir: t.TempDir(), engine: Terraform, env: []string{"PATH=" + os.Getenv("PATH")}}
		_, err := b.run(ctx, "version")
		ended <- err
	}()
	var child int
	for start := time.Now(); child == 0; time.Sleep(10 * time.Millisecond) {
		text, _ := os.ReadFile(note)
		child, _ = strconv.Atoi(strings.TrimSpace(string(text)))
		if time.Since(start) > 20*time.Second {
			t.Fatal("the stand-in did not start")
		}
	}
	defer func() { _ = syscall.Kill(child, syscall.SIGKILL) }()
	cancel()
	select {
	case err := <-ended:
		if err == nil {
			t.Error("an interrupted program is no success")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("still waiting for the child")
	}
	for start := time.Now(); syscall.Kill(child, 0) == nil; time.Sleep(10 * time.Millisecond) {
		if time.Since(start) > 5*time.Second {
			t.Fatal("the child goes on")
		}
	}
}
