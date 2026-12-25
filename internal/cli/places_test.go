//go:build unix

package cli

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Excoriate/tftest/pkg/contract"
	"github.com/Excoriate/tftest/pkg/diagnostic"
)

const (
	atLeast3 = "length(var.name) >= 3"
	atLeast2 = "length(var.name) >= 2"
	okSuite  = "variables: {name: {accept: [abc]}}\n"
	badSuite = "variables: {name: {accept: [ab]}}\n" // fails under atLeast3 only
)

func symlink(t *testing.T, target, name string) {
	t.Helper()
	if err := os.Symlink(target, name); err != nil {
		t.Fatal(err)
	}
}

// links has two modules: "." accepts ab, and real, the parent of what the link
// tests is, does not.
func links(t *testing.T) {
	t.Helper()
	t.Chdir(t.TempDir())
	put(t, "main.tf", variable(rule(atLeast2)), "tftest.yaml", okSuite, "real/main.tf", variable(rule(atLeast3)), "real/tftest.yaml", badSuite,
		"real/tests/tftest.yaml", "module: ..\n"+badSuite, "real/tests/file.yaml", "module: ../main.tf\n"+badSuite)
	symlink(t, "real/tests", "tests")
}

// Taking out ".." as text would read the module in ".", where all of these pass.
func TestTheParentOfALinkIsWhereItLeads(t *testing.T) {
	links(t)
	abs, err := filepath.Abs("tests")
	if err != nil {
		t.Fatal(err)
	}
	put(t, "abs.yaml", "module: "+abs+"/..\n"+badSuite, "deep.yaml", "module: tests/../tests/..\n"+badSuite)
	for _, line := range []string{
		"test inputs real/tests", // the control
		"test inputs tests", "test inputs --suite tests/tftest.yaml", "test inputs --suite tests/file.yaml", "test inputs --suite abs.yaml", "test inputs --suite deep.yaml",
		"test inputs tests/..", "test inputs tests/../...", "test inputs --suite tests/../tftest.yaml", "coverage tests/..", "mutate tests/..",
	} {
		if code, all := within(t, line); code != 1 || !strings.Contains(all, "real/main.tf") {
			t.Errorf("%s: exit %d\n%s", line, code, all)
		}
	}
	put(t, "real/main.tf", "variable {")
	for _, line := range []string{
		"lint tests/..", "lint tests/../...", "lint tests/../main.tf", "inspect tests/..", "init tests/..", "suggest tests", "computed tests",
		"compare real --against tests/..", "release . --against tests/..", "release tests/.. --against .", "compare . --against tests/..",
	} {
		if code, all := within(t, line); code != 1 || !strings.Contains(all, "Malformed") {
			t.Errorf("%s: exit %d\n%s", line, code, all)
		}
	}
	// What is not there is not somewhere else. A broken link could lead anywhere.
	symlink(t, "nowhere", "broken")
	put(t, "broken.yaml", "module: broken/..\n"+okSuite)
	for _, line := range []string{"lint gone/..", "test inputs --suite broken.yaml", "test inputs --suite gone/../tftest.yaml", "test inputs . --write-baseline gone/../k", "test inputs . --baseline main.tf/../k"} {
		if code, all := within(t, line); code != 1 || strings.Contains(all, "PASS") {
			t.Errorf("%s: exit %d\n%s", line, code, all)
		}
	}
}

func TestOrdinaryPathsArePrintedAsBefore(t *testing.T) {
	links(t)
	put(t, "s/a.yaml", "module: ../real\n"+okSuite)
	for line, want := range map[string]string{
		"test inputs --suite s/a.yaml":        "(real/main.tf:1:1)",
		"test inputs --suite ./s/../s/a.yaml": "(real/main.tf:1:1)",
		"test inputs real/../s/..":            "(main.tf:1:1)",
		"inspect ./real/../real/main.tf":      "(./real/../real/main.tf:1:1)",
		"inspect ./real/":                     "(real/main.tf:1:1)",
		"inspect tests/../main.tf":            "(tests/../main.tf:1:1)",
	} {
		if code, all := within(t, line); code != 0 || !strings.Contains(all, want) {
			t.Errorf("%s: exit %d, want %q\n%s", line, code, want, all)
		}
	}
	if _, all := within(t, "test inputs real/../s/../..."); !strings.Contains(all, "real/../s/.. name case 1 accept") {
		t.Errorf("the root is named as it was typed:\n%s", all)
	}
}

// A Go caller hands contract.Load a path as it is.
func TestLoadReadsAPathAsTheSystemDoes(t *testing.T) {
	links(t)
	put(t, "real/other.tf", "variable \"other\" {}\n")
	undeclared := variable(rule("var.name != var.other"))
	put(t, "real/main.tf", undeclared)
	m, issues := contract.Load("tests/..")
	if len(issues) > 0 || m.Variables["other"] == nil || m.Variables["name"].Range.Filename != "real/main.tf" {
		t.Errorf("the directory: %v, %v", m.Variables, issues)
	}
	// One file of several: what another file declares is not known here.
	m, _ = contract.Load("tests/../main.tf")
	for _, r := range contract.Lint(m) {
		if r.Status == diagnostic.Error {
			t.Errorf("the file: %v", r)
		}
	}
}

func recorded(t *testing.T) int {
	t.Helper()
	data, err := os.ReadFile("known.json")
	if err != nil {
		t.Fatal(err)
	}
	return strings.Count(string(data), `"fingerprint"`)
}

// Two modules share one suite file, and only one of them fails it.
func TestModulesThatShareASuiteKeepTheirOwnFailures(t *testing.T) {
	t.Chdir(t.TempDir())
	put(t, "m/a/main.tf", variable(rule(atLeast3)), "m/b/main.tf", variable(rule(atLeast2)), "common.yaml", badSuite)
	symlink(t, "../../common.yaml", "m/a/tftest.yaml")
	symlink(t, "../../common.yaml", "m/b/tftest.yaml")
	record(t, 1, "test", "inputs", "m/a")
	check(t, 0, "0 known, 0 new, 0 no longer found", "test", "inputs", "m/b")
	record(t, 0, "test", "inputs", "m/b")
	check(t, 0, "1 known, 0 new", "test", "inputs", "m/a")
	check(t, 0, "1 known, 0 new", "test", "inputs", "m/...")

	put(t, "common.yaml", okSuite) // fixed: a refresh must forget it
	check(t, 0, "0 known, 0 new, 1 no longer found", "test", "inputs", "m/a/...")
	record(t, 0, "test", "inputs", "m/a/...")
	if n := recorded(t); n != 0 {
		t.Errorf("%d entries left", n)
	}
	put(t, "common.yaml", badSuite)
	check(t, 1, "0 known, 1 new", "test", "inputs", "m/...")

	// Another suite for the same module is another place.
	put(t, "m/a/other.yaml", badSuite)
	record(t, 1, "test", "inputs", "m/a")
	record(t, 1, "test", "inputs", "--suite", "m/a/other.yaml")
	if n := recorded(t); n != 2 {
		t.Errorf("%d entries, want 2", n)
	}
}

func TestEverySpellingOfAPlaceFindsItsEntries(t *testing.T) {
	links(t)
	put(t, "real/tests/main.tf", variable(rule(atLeast3)), "real/tests/tftest.yaml", badSuite)
	put(t, "real/tests/lint.tf", strings.Replace(strings.Replace(defaulted, "= 3", "= 0", 1), "size", "other", 2))
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(t.TempDir(), "alias")
	symlink(t, wd, alias)
	places := []string{"tests", "real/tests", "./tests/", "real/../tests", "tests/../tests", "real/tests/../tests", alias + "/tests", wd + "/real/tests"}
	for _, command := range []string{"test inputs", "lint"} {
		for _, written := range places {
			_ = os.Remove("known.json")
			record(t, 1, append(strings.Fields(command), written)...)
			for _, read := range places {
				check(t, 0, "1 known, 0 new, 0 no longer found", append(strings.Fields(command), read)...)
				check(t, 0, "1 known, 0 new, 0 no longer found", append(strings.Fields(command), read+"/...")...)
			}
		}
	}
	for _, place := range places {
		check(t, 1, "0 known, 1 new", "test", "inputs", "--suite", place+"/../tftest.yaml")
	}
	// The shell's name of the directory it is in can hold a link too.
	record(t, 1, "test", "inputs", "tests")
	t.Chdir(alias + "/tests") // sets PWD to this name
	for _, place := range []string{".", "../tests", alias + "/tests"} {
		code, out, stderr := run(t, "", "test", "inputs", place, "--baseline", wd+"/known.json")
		if code != 0 || !strings.Contains(out, "1 known, 0 new, 0 no longer") {
			t.Errorf("%s from a linked directory: exit %d\n%s%s", place, code, out, stderr)
		}
	}
}

// Every flag with a value, given as "" by an unset variable.
func TestNoFlagTakesAnEmptyValue(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("PATH", t.TempDir())
	module(t, ".", goodSuite)
	tried := 0
	for _, c := range commands {
		if c.name == skillsCmd {
			continue // its own parser, below
		}
		base := strings.Fields(c.name)
		for _, f := range c.flags {
			if f.required {
				value := map[string]string{"against": ".", "var": "name", "min": "3", "max": "4"}[f.name]
				base = append(base, "--"+f.name, value)
			}
		}
		for _, f := range c.flags {
			if f.value == "" {
				continue
			}
			tried++
			for _, given := range [][]string{{"--" + f.name, ""}, {"--" + f.name + "="}, {"--" + f.name, "x", "--" + f.name, ""}, {".", "--" + f.name, ""}} {
				args := append(append([]string{}, base...), given...)
				if code, out, stderr := run(t, "", args...); code != 1 || strings.Contains(out, "PASS") || out+stderr == "" {
					t.Errorf("%q: exit %d\n%s%s", args, code, out, stderr)
				}
			}
		}
	}
	if tried < 30 {
		t.Errorf("tried only %d flags", tried)
	}
	if code, _, _ := run(t, "", "skills", "install", "--dry-run", "--agent", ""); code != 1 {
		t.Errorf("skills: exit %d", code)
	}
}

// replacing ends as soon as the new baseline is written beside the old one.
type replacing struct {
	context.Context //nolint:containedctx // it is a context
	ended           bool
}

func (c *replacing) Err() error {
	if begun, _ := filepath.Glob(".known.json.*"); len(begun) > 0 {
		c.ended = true
	}
	if c.ended {
		return context.Canceled
	}
	return nil
}

func TestInterruptedReplacementLeavesTheBaselineAlone(t *testing.T) {
	t.Chdir(t.TempDir())
	module(t, "m", badSuite)
	record(t, 1, "test", "inputs", "m")
	before, _ := os.ReadFile("known.json")
	put(t, "m/tftest.yaml", okSuite)
	args := []string{"test", "inputs", "m", "--write-baseline", "known.json"}
	var out, stderr strings.Builder
	code := Run(&replacing{Context: t.Context()}, args, nil, &out, &stderr)
	after, _ := os.ReadFile("known.json")
	if code != 1 || string(after) != string(before) || !strings.Contains(stderr.String(), "interrupted") || !strings.Contains(out.String(), "PASS") {
		t.Errorf("exit %d, %s%s\n%s", code, &out, &stderr, after)
	}
	if left, _ := filepath.Glob(".known.json.*"); len(left) > 0 {
		t.Error(left)
	}
	if code := Run(t.Context(), args, nil, io.Discard, io.Discard); code != 0 || recorded(t) != 0 {
		t.Errorf("control: exit %d, %d entries", code, recorded(t))
	}
}

func TestNotesThatCannotBeWrittenAreNoReport(t *testing.T) {
	t.Chdir(t.TempDir())
	module(t, "m", goodSuite)
	put(t, "n/main.tf", variable(rule(atLeast3)))
	broken := writer(func([]byte) (int, error) { return 0, errors.New("closed") })
	for line, want := range map[string]int{
		"test inputs ./... --format json":                              1,
		"test inputs ./... --format sarif --write-baseline known.json": 1,
		"test inputs m --format json --write-baseline known.json":      1, // it says what it recorded
		"suggest m":                       1,
		"test inputs ./... --format text": 0, // nothing goes to stderr
		"test inputs m --format json":     0,
	} {
		var out strings.Builder
		if code := Run(t.Context(), strings.Fields(line), nil, &out, broken); code != want {
			t.Errorf("%s: exit %d, want %d", line, code, want)
		}
		if code := Run(t.Context(), strings.Fields(line), nil, io.Discard, io.Discard); code != 0 {
			t.Errorf("control, %s: exit %d", line, code)
		}
		_ = os.Remove("known.json")
		_ = Run(t.Context(), strings.Fields(line), nil, &out, broken)
		if _, err := os.Stat("known.json"); err == nil {
			t.Errorf("%s: recorded without a report", line)
		}
	}
}

// A script that passes an unset variable must not check another directory.
func TestAnEmptyArgumentIsAnError(t *testing.T) {
	t.Chdir(t.TempDir())
	module(t, ".", goodSuite)
	for _, c := range commands {
		if c.arg.name == "" || c.name == skillsCmd || c.name == helpCmd {
			continue
		}
		args := append(strings.Fields(c.name), "")
		if code, out, stderr := run(t, "", args...); code != 1 || out != "" || !strings.Contains(stderr, "is empty") {
			t.Errorf("%q: exit %d, %q, %q", args, code, out, stderr)
		}
	}
	if code, _, stderr := run(t, "", "test", "inputs"); code != 0 {
		t.Errorf("without an argument: exit %d, %s", code, stderr)
	}
}

// Terraform and OpenTofu run where the link is and judge that module, not the one
// beside the link's target.
func TestImportTakesTheModuleThatHoldsALinkedTestsDirectory(t *testing.T) {
	t.Chdir(t.TempDir())
	put(t, "main.tf", variable(rule("var.name == \"a\"")), "real/main.tf", variable(rule("var.name == \"b\"")),
		"real/tests/a.tftest.hcl", "run \"a\" {\n  command = plan\n  variables {\n    name = \"a\"\n  }\n}\n")
	if err := os.Symlink("real/tests", "tests"); err != nil {
		t.Skip(err)
	}
	for file, want := range map[string]string{"real/tests/a.tftest.hcl": "module is real;", "tests/a.tftest.hcl": "module is .;"} {
		if code, out, stderr := run(t, "", "import", file); code != 0 || !strings.Contains(stderr, want) {
			t.Errorf("%s: exit %d, %s%s", file, code, out, stderr)
		}
	}
}
