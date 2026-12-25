package cli

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// put writes files given as path, content pairs.
func put(t *testing.T, files ...string) {
	t.Helper()
	for i := 0; i < len(files); i += 2 {
		if err := os.MkdirAll(filepath.Dir(files[i]), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(files[i], []byte(files[i+1]), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func rule(condition string) string {
	return "  validation {\n    condition     = " + condition + "\n    error_message = \"private words\"\n  }\n"
}

func variable(rules ...string) string {
	return "variable \"name\" {\n  type = string\n" + strings.Join(rules, "") + "}\n"
}

const goodSuite = "variables:\n  name:\n    accept: [abc]\n    reject: [ab]\n"

func module(t *testing.T, dir, suite string) {
	t.Helper()
	put(t, dir+"/main.tf", variable(rule("length(var.name) >= 3")), dir+"/tftest.yaml", suite)
}

func TestEveryModuleIsReported(t *testing.T) {
	t.Chdir(t.TempDir())
	for i := range 40 {
		module(t, fmt.Sprintf("m/%02d", i), goodSuite)
	}
	code, out, _ := run(t, "", "test", "inputs", "m/...")
	if code != 0 || !strings.Contains(out, "Modules: 40 total, 40 passed\n") {
		t.Fatalf("control: exit %d\n%s", code, out)
	}
	for name, tt := range map[string]struct {
		file, content string
		code          int
		want          string
	}{
		"broken module":   {"m/17/main.tf", "variable {", 1, "ERROR parse m/17 module"},
		"broken suite":    {"m/17/tftest.yaml", "nope: [", 1, "ERROR suite m/17 "},
		"moved module":    {"m/17/tftest.yaml", "module: gone\n" + goodSuite, 1, "ERROR load m/17 module"},
		"undecided":       {"m/17/main.tf", variable(rule("timestamp() != var.name")), 2, "UNKNOWN expression m/17 name case 1 accept"},
		"no rules at all": {"m/17/main.tf", variable(), 2, "UNKNOWN no_rules m/17 "},
	} {
		t.Run(name, func(t *testing.T) {
			module(t, "m/17", goodSuite)
			put(t, tt.file, tt.content)
			for _, format := range []string{"text", "json", "junit", "sarif", "pretty"} {
				code, out, stderr := run(t, "", "test", "inputs", "m/...", "--format", format)
				if code != tt.code || !strings.Contains(out, "m/17") || (stderr != "") != (format != "text" && format != "pretty") {
					t.Errorf("%s: exit %d, want %d\n%s%s", format, code, tt.code, out, stderr)
				}
				if format == "text" && (!strings.Contains(out, tt.want) || !strings.Contains(out, "40 total, 39 passed, 1 ")) {
					t.Errorf("want %q in\n%s", tt.want, out)
				}
			}
		})
	}
}

func TestUnreadableDirectoryFailsTheRun(t *testing.T) {
	t.Chdir(t.TempDir())
	module(t, "m/a", goodSuite)
	put(t, "m/a/main.tf", strings.Replace(variable(rule("length(var.name) >= 3")), "string", "string\n  default = \"abc\"", 1)) // for lint
	module(t, "m/b/deep", goodSuite)
	if err := os.Chmod("m/b", 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod("m/b", 0o700) })
	if _, err := os.ReadDir("m/b"); err == nil {
		t.Skip("permissions do not bind this user")
	}
	for _, cmd := range []string{"lint", "test inputs", "coverage", "mutate"} {
		code, out, _ := run(t, "", append(strings.Fields(cmd), "m/...")...)
		if code != 1 || !strings.Contains(out, "ERROR load m/b ") || !strings.Contains(out, "Modules: 2 total, 1 passed, 1 error") {
			t.Errorf("%s: exit %d\n%s", cmd, code, out)
		}
	}
}

func TestTreeFindsModulesInOrder(t *testing.T) {
	t.Chdir(t.TempDir())
	for _, dir := range []string{"m", "m/b", "m/a/deep", "m/.hidden", "m/b/.terraform/modules/x", "m/b/.terragrunt-cache/x/y", "m/.git/x", "elsewhere"} {
		module(t, dir, goodSuite)
	}
	put(t, "m/json/main.tf.json", "{}", "m/docs/readme.md", "")
	if err := os.Symlink("../elsewhere", "m/link"); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if err := os.Symlink("m", "alias"); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct{ cmd, want string }{
		{"test inputs m/...", "m m/.hidden m/a/deep m/b"},
		{"test inputs alias/...", "alias alias/.hidden alias/a/deep alias/b"},
		{"lint m/...", "m m/.hidden m/a/deep m/b m/json"}, // JSON is unsupported, not absent
	} {
		c, rest, err := lookup(strings.Fields(tt.cmd))
		if err != nil {
			t.Fatal(err)
		}
		q, err := parse(c, rest)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, v := range q.tour(t.Context(), nil).visits {
			got = append(got, filepath.ToSlash(v.dir))
		}
		if strings.Join(got, " ") != tt.want {
			t.Errorf("%s: %v", tt.cmd, got)
		}
	}
	if code, out, _ := run(t, "", "lint", "m/json/..."); code != 2 || !strings.Contains(out, "unsupported_file m/json") {
		t.Errorf("exit %d\n%s", code, out)
	}
	t.Chdir("m/b")
	if _, out, _ := run(t, "", "test", "inputs", "..."); !strings.Contains(out, "PASS match . name case 1 accept") {
		t.Errorf("a bare ... means the working directory:\n%s", out)
	}
}

func TestInterruptedTreeIsNotAPass(t *testing.T) {
	t.Chdir(t.TempDir())
	module(t, "m/a", goodSuite)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	var out strings.Builder
	if code := Run(ctx, []string{"test", "inputs", "m/..."}, nil, &out, &out); code != 1 || !strings.Contains(out.String(), "Interrupted") {
		t.Fatalf("exit %d\n%s", code, &out)
	}
}

const defaulted = "variable \"size\" {\n  default = 3\n  validation {\n    condition     = var.size > 1\n    error_message = \"m\"\n  }\n}\n"

func TestModuleWithNothingToCheckIsNamedAndDoesNotDecide(t *testing.T) {
	t.Chdir(t.TempDir())
	put(t, "m/a/main.tf", defaulted, "m/b/main.tf", "output \"x\" {\n  value = 1\n}\n", "m/c/main.tf", "")
	const counts, names = "Modules: 3 total, 1 passed, 2 with nothing to check", "Nothing to check: m/b, m/c"
	for _, format := range []string{"text", "pretty", "json", "junit", "sarif"} {
		code, out, stderr := run(t, "", "lint", "m/...", "--format", format)
		notes := out
		if format != "text" && format != "pretty" {
			notes = stderr
			if strings.Contains(out, "Modules:") {
				t.Errorf("%s: a note is in the document:\n%s", format, out)
			}
		}
		if code != 0 || !strings.Contains(notes, counts) || !strings.Contains(notes, names) {
			t.Errorf("%s: exit %d\n%s%s", format, code, out, stderr)
		}
	}
	// Any other unknown, and any failure, still decides.
	for file, want := range map[string]int{"timestamp() != var.name": 2, `can(regex("[", var.name))`: 1} {
		put(t, "m/d/main.tf", variable(rule(file)))
		if code, out, _ := run(t, "", "lint", "m/..."); code != want {
			t.Errorf("%s: exit %d, want %d\n%s", file, code, want, out)
		}
	}
	if code, out, _ := run(t, "", "lint", "m/b/..."); code != 2 || !strings.Contains(out, "UNKNOWN empty m/b") || !strings.Contains(out, "1 with nothing to check") {
		t.Errorf("nothing was checked at all: exit %d\n%s", code, out)
	}
	if code, _, _ := run(t, "", "lint", "m/b"); code != 2 {
		t.Errorf("a single module: exit %d", code)
	}
}

func TestModulesWithoutASuiteAreNamed(t *testing.T) {
	t.Chdir(t.TempDir())
	rules := variable(rule("length(var.name) >= 3"))
	module(t, "m/a", goodSuite)
	put(t,
		"m/bare/main.tf", rules,
		"m/plain/main.tf", variable(),
		"m/json/main.tf.json", "{}",
		"m/shared/main.tf", rules,
		"m/tests/tftest.yaml", "module: ../shared\n"+goodSuite,
	)
	const counts = "Modules: 2 total, 2 passed; 2 more without a suite"
	const names = "Validations without a suite: m/bare, m/json (has files that are not supported)\n"
	for _, cmd := range []string{"test inputs", "coverage", "mutate"} {
		for _, format := range []string{"text", "pretty", "json"} {
			code, out, stderr := run(t, "", append(strings.Fields(cmd), "m/...", "--format", format)...)
			notes := out
			if format == "json" {
				notes = stderr
			}
			if code != 0 || !strings.Contains(notes, counts) || !strings.Contains(notes, names) {
				t.Errorf("%s %s: exit %d\n%s%s", cmd, format, code, out, stderr)
			}
		}
	}
	put(t, "m/torn/main.tf", "variable {")
	for _, cmd := range []string{"test inputs", "coverage", "mutate"} {
		code, out, _ := run(t, "", append(strings.Fields(cmd), "m/...")...)
		if code != 1 || !strings.Contains(out, "ERROR parse m/torn module") || !strings.Contains(out, "Modules: 3 total, 2 passed, 1 error; 2 more") {
			t.Errorf("%s: exit %d\n%s", cmd, code, out)
		}
	}
	if code, out, _ := run(t, "", "test", "inputs", "m/bare/..."); code != 2 || !strings.Contains(out, "1 more without a suite") {
		t.Errorf("exit %d\n%s", code, out)
	}
	if _, out, _ := run(t, "", "lint", "m/..."); strings.Contains(out, "without a suite") {
		t.Errorf("lint needs no suite:\n%s", out)
	}
}

// pipe makes a named pipe. Opening it for reading waits for a writer.
func pipe(t *testing.T, name string) {
	t.Helper()
	if out, err := exec.Command("mkfifo", name).CombinedOutput(); err != nil {
		t.Skipf("no named pipes here: %v %s", err, out)
	}
}

func TestSuitePipeInAModuleIsAnError(t *testing.T) {
	t.Chdir(t.TempDir())
	module(t, "m", goodSuite)
	if err := os.Remove("m/tftest.yaml"); err != nil {
		t.Fatal(err)
	}
	pipe(t, "m/tftest.yaml")
	for _, line := range []string{"test inputs m/...", "test inputs m", "coverage m/...", "generate m"} {
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		var out, stderr strings.Builder
		code := Run(ctx, strings.Fields(line), nil, &out, &stderr)
		if all := out.String() + stderr.String(); code != 1 || ctx.Err() != nil || !strings.Contains(all, "not a regular file") {
			t.Errorf("%s: exit %d, %v: %s", line, code, ctx.Err(), all)
		}
		cancel()
	}
}

// A shell passes --suite <(command) as a pipe.
func TestSuiteFlagReadsAPipe(t *testing.T) {
	t.Chdir(t.TempDir())
	module(t, "m", goodSuite)
	pipe(t, "m/given.yaml")
	go func() { _ = os.WriteFile("m/given.yaml", []byte(goodSuite), 0o600) }()
	if code, out, stderr := run(t, "", "test", "inputs", "--suite", "m/given.yaml"); code != 0 {
		t.Errorf("exit %d: %s%s", code, out, stderr)
	}
}
