package tui

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func put(t *testing.T, path, data string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
}

func holds(t *testing.T, path, want string) {
	t.Helper()
	if got, err := os.ReadFile(path); err != nil || string(got) != want {
		t.Fatalf("%s holds %q, %v; want %q", path, got, err, want)
	}
}

func onlyFiles(t *testing.T, dir string, want int) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != want {
		t.Fatalf("%d files, %v; want %d", len(entries), err, want)
	}
}

func TestLoadRefusesAPipe(t *testing.T) {
	path := filepath.Join(t.TempDir(), suiteName)
	if out, err := exec.Command("mkfifo", path).CombinedOutput(); err != nil {
		t.Skipf("no named pipes here: %v %s", err, out)
	}
	read := make(chan *notice, 1)
	go func() { _, _, blocked := load(path, false); read <- blocked }()
	select {
	case blocked := <-read:
		if blocked == nil {
			t.Error("a pipe was read as a suite")
		}
	case <-time.After(5 * time.Second):
		t.Error("still waiting for a writer")
	}
}

// Beside the link is a module that accepts everything; the suite tests the other.
func TestLoadFollowsALinkBeforeItsParent(t *testing.T) {
	t.Chdir(t.TempDir())
	const rules = "variable \"a\" {\n  type = string\n  validation {\n    condition = length(var.a) > 3\n    error_message = \"x\"\n  }\n}\n"
	if err := errors.Join(os.MkdirAll("real/tests", 0o700), os.Symlink("real/tests", "tests")); err != nil {
		t.Fatal(err)
	}
	put(t, "main.tf", "variable \"a\" {}\n")
	put(t, "real/main.tf", rules)
	put(t, "real/tests/"+suiteName, "module: ..\nvariables: {a: {accept: [abcd]}}\n")
	f, vars, blocked := load("tests/"+suiteName, false)
	if blocked != nil || len(vars) != 1 || len(vars[0].rules) != 1 || f.parsed.Module != "real" {
		t.Errorf("module %q, %v, %v", f.parsed.Module, vars, blocked)
	}
}
