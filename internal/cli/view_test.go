package cli

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Excoriate/tftest/internal/tui"
)

// watch replaces the view and returns the options of every start.
func watch(t *testing.T, answer error) *[]tui.Options {
	t.Helper()
	var seen []tui.Options
	previous := showView
	t.Cleanup(func() { showView = previous })
	showView = func(_ context.Context, opt tui.Options) error {
		seen = append(seen, opt)
		return answer
	}
	return &seen
}

func files(t *testing.T) (in, out *os.File) {
	t.Helper()
	for _, f := range []**os.File{&in, &out} {
		var err error
		if *f, err = os.Create(filepath.Join(t.TempDir(), "f")); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = (*f).Close() })
	}
	return in, out
}

var screen = Terminal{Input: true, Output: true, Color: true, Width: 80}

func TestTuiGetsTheRealTerminal(t *testing.T) {
	in, out := files(t)
	for _, tt := range []struct {
		args string
		term Terminal
		want tui.Options
	}{
		{"tui m", screen, tui.Options{Path: "m", In: in, Out: out, Color: true}},
		{"tui", screen, tui.Options{Path: ".", In: in, Out: out, Color: true}},
		{"tui --suite s.yaml", Terminal{Input: true, Output: true}, tui.Options{Path: ".", Suite: "s.yaml", In: in, Out: out}},
		{"tui m --older-engines", screen, tui.Options{Path: "m", In: in, Out: out, Color: true, OlderEngines: true}},
		{"tui m", Terminal{Input: true}, tui.Options{Path: "m"}},
		{"tui m", Terminal{Output: true, Color: true}, tui.Options{Path: "m", Color: true}},
		{"tui m", Terminal{}, tui.Options{Path: "m"}},
	} {
		seen := watch(t, nil)
		var stderr strings.Builder
		if code := RunTerminal(t.Context(), strings.Fields(tt.args), in, out, &stderr, tt.term); code != 0 || stderr.Len() > 0 {
			t.Errorf("%s: exit %d %s", tt.args, code, &stderr)
		}
		if len(*seen) != 1 || (*seen)[0] != tt.want {
			t.Errorf("%s: %+v, want %+v", tt.args, *seen, tt.want)
		}
	}
}

func TestTuiErrorsAreNotSuccess(t *testing.T) {
	in, out := files(t)
	for _, err := range []error{tui.ErrInterrupted, tui.ErrNoTerminal, os.ErrPermission} {
		watch(t, err)
		var stderr strings.Builder
		if code := RunTerminal(t.Context(), []string{"tui"}, in, out, &stderr, screen); code != 1 || !strings.Contains(stderr.String(), err.Error()) {
			t.Errorf("%v: exit %d %q", err, code, &stderr)
		}
	}
}

func TestTuiInAPipeNamesThePlainCommands(t *testing.T) {
	t.Chdir("../../examples")
	code, out, stderr := run(t, "", "tui", "names")
	if code != 1 || out != "" || !strings.Contains(stderr, "tftest coverage names") || !strings.Contains(stderr, "tftest suggest names") {
		t.Errorf("exit %d %q %q", code, out, stderr)
	}
}

func TestOnlyTuiOpensTheView(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	t.Chdir("../..")
	seen := watch(t, nil)
	in, out := files(t)
	lines := []string{"", "--help", "help tui", "tui --help", "tiu examples/names", "test"}
	for _, c := range commands {
		if c.name != tuiCmd {
			lines = append(lines, strings.TrimPrefix(c.example, "tftest "))
		}
	}
	for _, line := range lines {
		var stderr strings.Builder
		RunTerminal(t.Context(), strings.Fields(line), in, out, &stderr, screen)
		if len(*seen) > 0 {
			t.Fatalf("%q opened the view", line)
		}
	}
}
