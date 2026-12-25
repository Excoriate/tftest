package cli

import (
	"context"
	"io"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/Excoriate/tftest/pkg/diagnostic"
	"github.com/hashicorp/hcl/v2"
)

// The laws of verification/models/Outcome.tla, observed on the real code. The
// expected code is written from the law; it must not call the product.

// lawKinds are the statuses a check can give, plus a failure the baseline knows.
var lawKinds = []string{"pass", "fail", "known", "error", "unknown"}

func lawExit(kinds []string) int {
	switch {
	case slices.Contains(kinds, "fail"), slices.Contains(kinds, "error"):
		return 1
	case slices.Contains(kinds, "unknown"), len(kinds) == 0:
		return 2
	}
	return 0
}

// TestLawEveryCombinationOfThreeModules gives each of three modules every subset
// of the kinds; an empty one has nothing to check.
func TestLawEveryCombinationOfThreeModules(t *testing.T) {
	status := map[string]diagnostic.Status{
		"pass": diagnostic.Pass, "fail": diagnostic.Fail, "known": diagnostic.Fail,
		"error": diagnostic.Error, "unknown": diagnostic.Unknown,
	}
	sets := 1 << len(lawKinds)
	runs := 0
	for n := range sets * sets * sets {
		var tested tour
		var marks [][]bool
		var all []string
		for m, rest := 0, n; m < 3; m, rest = m+1, rest/sets {
			v := visit{dir: string(rune('a' + m))}
			var known []bool
			for i, kind := range lawKinds {
				if rest%sets&(1<<i) == 0 {
					continue
				}
				all = append(all, kind)
				v.results = append(v.results, diagnostic.New(status[kind], kind, "s", "m", hcl.Range{}))
				known = append(known, kind == "known")
			}
			if len(v.results) == 0 {
				v.idle = true
				v.results = []diagnostic.Result{diagnostic.New(diagnostic.Unknown, "empty", "s", "m", hcl.Range{})}
				known = []bool{false}
			}
			tested.visits = append(tested.visits, v)
			marks = append(marks, known)
		}
		if got, want := collect(tested, marks).exitCode(), lawExit(all); got != want {
			t.Fatalf("%v: exit %d, want %d", all, got, want)
		}
		runs++
	}
	if runs != 32768 {
		t.Fatalf("checked %d combinations", runs)
	}
}

// TestLawTreesOnDisk runs lint over real trees: each of three directories takes
// every kind a directory can have, in every format.
func TestLawTreesOnDisk(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can read every directory")
	}
	withDefault := func(value, condition string) string {
		return "variable \"name\" {\n  type    = string\n  default = \"" + value + "\"\n" + rule(condition) + "}\n"
	}
	const long = "length(var.name) >= 3"
	content := map[string]string{
		"pass": withDefault("abc", long), "fail": withDefault("ab", long), "known": withDefault("x", long),
		"error": "variable {", "unknown": withDefault("abc", "timestamp() != var.name"), "idle": variable(), "unreadable": variable(),
	}
	kinds := []string{"pass", "fail", "known", "error", "unknown", "idle", "unreadable"}
	formats := []string{"text", "pretty", "json", "junit", "sarif"}
	runs := 0
	for n := range len(kinds) * len(kinds) * len(kinds) {
		t.Chdir(t.TempDir())
		var all []string
		var tree []string
		for m, rest := 0, n; m < 3; m, rest = m+1, rest/len(kinds) {
			kind, dir := kinds[rest%len(kinds)], "m/"+string(rune('a'+m))
			tree = append(tree, kind)
			if kind == "known" {
				put(t, dir+"/main.tf", content[kind])
			}
			switch kind {
			case "idle":
			case "unreadable":
				all = append(all, "error")
			default:
				all = append(all, kind)
			}
		}
		if slices.Contains(tree, "known") {
			if code := lawRun("lint", "m/...", "--write-baseline", "known.json"); code != 1 {
				t.Fatalf("%v: recording exits %d", tree, code)
			}
		}
		for m, kind := range tree {
			dir := "m/" + string(rune('a'+m))
			put(t, dir+"/main.tf", content[kind])
			if kind == "unreadable" {
				if err := os.Chmod(dir, 0); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = os.Chmod(dir, 0o700) }) //nolint:gosec // lets TempDir remove it
			}
		}
		for _, format := range formats {
			args := []string{"lint", "m/...", "--format", format}
			if slices.Contains(tree, "known") {
				args = append(args, "--baseline", "known.json")
			}
			if got, want := lawRun(args...), lawExit(all); got != want {
				t.Fatalf("%v as %s: exit %d, want %d", tree, format, got, want)
			}
			runs++
		}
		for m, kind := range tree {
			if kind == "unreadable" {
				_ = os.Chmod("m/"+string(rune('a'+m)), 0o700) //nolint:gosec // restored for the next tree
			}
		}
	}
	if runs != 1715 {
		t.Fatalf("checked %d runs", runs)
	}
}

func lawRun(args ...string) int {
	return Run(context.Background(), args, strings.NewReader(""), io.Discard, io.Discard)
}

// TestLawInterruptedRunNeverPasses cancels before each number of modules.
func TestLawInterruptedRunNeverPasses(t *testing.T) {
	t.Chdir(t.TempDir())
	for _, dir := range []string{"m/a", "m/b", "m/c"} {
		module(t, dir, goodSuite)
	}
	args := []string{"test", "inputs", "m/..."}
	if code := lawRun(args...); code != 0 {
		t.Fatalf("control: exit %d", code)
	}
	// The root and three modules poll once each, then the walk and the run do.
	for polls := range 6 {
		ctx := &lawContext{Context: context.Background(), left: polls}
		var out strings.Builder
		if code := Run(ctx, append(args, "--format", "json"), strings.NewReader(""), &out, io.Discard); code != 1 {
			t.Errorf("interrupted after %d polls: exit %d", polls, code)
		}
		// Whoever reads the report alone must see that modules are missing.
		if partial := strings.Contains(out.String(), `"code":"interrupted"`); partial != (polls < 5) {
			t.Errorf("interrupted after %d polls: the report says so %v", polls, partial)
		}
	}
	cancelled, stop := context.WithCancel(context.Background())
	stop()
	for _, one := range [][]string{{"test", "inputs", "m/a"}, {"coverage", "m/a"}, {"mutate", "m/a"}, {"lint", "m/a"}, {"inspect", "m/a"}} {
		if code := lawRun(one...); code == 1 {
			t.Fatalf("control: %v exits 1", one)
		}
		if code := Run(cancelled, one, strings.NewReader(""), io.Discard, io.Discard); code != 1 {
			t.Errorf("%v interrupted: exit %d", one, code)
		}
	}
}

// TestLawUnreadableModuleWithoutSuite covers a module that only a note could
// mention: nobody can tell whether it needs a suite.
func TestLawUnreadableModuleWithoutSuite(t *testing.T) {
	ran := 0
	for name, broken := range map[string]func(string) error{
		"malformed": func(file string) error { return os.WriteFile(file, []byte("variable {"), 0o600) },
		"no permission": func(file string) error {
			if os.Geteuid() == 0 {
				return os.WriteFile(file, []byte("variable {"), 0o600) // root can read every file
			}
			return os.Chmod(file, 0)
		},
	} {
		t.Run(name, func(t *testing.T) {
			ran++
			t.Chdir(t.TempDir())
			module(t, "m/a", goodSuite)
			put(t, "m/b/main.tf", variable())
			for _, command := range [][]string{{"test", "inputs"}, {"coverage"}, {"mutate"}} {
				if code := lawRun(append(command, "m/...")...); code == 1 {
					t.Fatalf("control: %v exits 1", command)
				}
			}
			if err := broken("m/b/main.tf"); err != nil {
				t.Fatal(err)
			}
			for _, command := range [][]string{{"test", "inputs"}, {"coverage"}, {"mutate"}} {
				if code := lawRun(append(command, "m/...")...); code != 1 {
					t.Errorf("%v: exit %d", command, code)
				}
			}
		})
	}
	if ran != 2 { // a -skip flag leaves out subtests without a word
		t.Fatalf("observed %d of 2 kinds", ran)
	}
}

// lawContext is cancelled after its error was read a number of times.
type lawContext struct {
	context.Context //nolint:containedctx // it is a context
	left            int
}

func (c *lawContext) Err() error {
	if c.left == 0 {
		return context.Canceled
	}
	c.left--
	return nil
}

// TestLawBoundaries pins the owner's own cases, one allowed and one forbidden
// for each law, so that a weaker lawExit fails.
func TestLawBoundaries(t *testing.T) {
	for _, tt := range []struct {
		kinds []string
		want  int
	}{
		{[]string{"pass"}, 0}, {[]string{"pass", "known"}, 0}, {[]string{"known"}, 0},
		{nil, 2}, {[]string{"pass", "unknown"}, 2}, {[]string{"known", "unknown"}, 2},
		{[]string{"pass", "fail"}, 1}, {[]string{"unknown", "error"}, 1}, {[]string{"known", "fail"}, 1},
	} {
		if got := lawExit(tt.kinds); got != tt.want {
			t.Errorf("%v: %d, want %d", tt.kinds, got, tt.want)
		}
	}
}
