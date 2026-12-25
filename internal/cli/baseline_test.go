package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const weakSuite = "variables:\n  name:\n    accept: [abc, zq]\n    reject: [ab]\n"

// record writes a baseline and checks that recording does not turn a run green.
func record(t *testing.T, want int, args ...string) {
	t.Helper()
	if code, out, stderr := run(t, "", append(args, "--write-baseline", "known.json")...); code != want || !strings.Contains(out, "to record in known.json") {
		t.Fatalf("recording: exit %d, want %d\n%s%s", code, want, out, stderr)
	}
}

func check(t *testing.T, want int, needle string, args ...string) string {
	t.Helper()
	code, out, stderr := run(t, "", append(args, "--baseline", "known.json")...)
	if code != want || !strings.Contains(out, needle) {
		t.Fatalf("%v: exit %d, want %d and %q\n%s%s", args, code, want, needle, out, stderr)
	}
	return out
}

func TestKnownFailureStaysVisibleInEveryFormat(t *testing.T) {
	t.Chdir(t.TempDir())
	module(t, "m", weakSuite)
	args := []string{"test", "inputs", "m"}
	record(t, 1, args...)

	out := check(t, 0, "FAIL mismatch m", append(args[:2:2], "m/...")...)
	if !strings.Contains(out, knownMark) || !strings.Contains(out, "3 total, 2 passed, 1 failed") || !strings.Contains(out, "Baseline: 1 known, 0 new, 0 no longer found") {
		t.Error(out)
	}
	out = check(t, 0, "KNOWN    test inputs: 1 known failure, 2 passed", append(args, "--format", "pretty")...)
	if !strings.Contains(out, "name case 2 accept: rejected") || strings.Contains(out, "\nNext") {
		t.Error(out)
	}
	out = check(t, 0, `skipped="1"`, append(args, "--format", "junit")...)
	if !strings.Contains(out, knownMark+`" type="FAIL"`) || strings.Contains(out, "<failure") {
		t.Error(out)
	}
	var doc struct {
		Results []struct{ Status, Message string }
		Counts  struct{ Pass, Fail int }
	}
	out = check(t, 0, "", append(args, "--format", "json")...)
	if err := json.Unmarshal([]byte(out), &doc); err != nil || doc.Counts.Fail != 1 || doc.Counts.Pass != 2 || !strings.HasSuffix(doc.Results[1].Message, knownMark) {
		t.Errorf("%v: %s", err, out)
	}

	module(t, "m", strings.Replace(weakSuite, "zq", "zq, xy", 1))
	var log struct {
		Runs []struct {
			Results []struct {
				Level        string
				Suppressions *[]struct{ Kind string }
			}
		}
	}
	out = check(t, 1, "", append(args, "--format", "sarif")...)
	if err := json.Unmarshal([]byte(out), &log); err != nil || len(log.Runs[0].Results) != 2 {
		t.Fatalf("%v: %s", err, out)
	}
	for i, want := range []int{1, 0} { // the second failure is new
		r := log.Runs[0].Results[i]
		if r.Level != "error" || r.Suppressions == nil || len(*r.Suppressions) != want {
			t.Errorf("result %d: %s", i, out)
		}
	}
	if _, _, stderr := run(t, "", append(args, "--format", "sarif", "--baseline", "known.json")...); !strings.Contains(stderr, "1 known, 1 new") {
		t.Errorf("machine formats report the counts on stderr: %q", stderr)
	}
}

// Each change leaves a failure with the same subject as a recorded one.
func TestLookalikeFailuresAreNew(t *testing.T) {
	three := rule("length(var.name) >= 3")
	for name, tt := range map[string]struct {
		cmd    string
		before []string
		after  []string
	}{
		"another reason for the same case": {
			"test inputs m",
			[]string{"m/tftest.yaml", "cases:\n  - {variable: name, value: ab, expect: reject, message: other}\n"},
			[]string{"m/main.tf", variable(rule("length(var.name) >= 1"))},
		},
		"another rule in the same place": {
			"coverage m",
			[]string{"m/tftest.yaml", "variables:\n  name:\n    accept: [abc]\n"},
			[]string{"m/main.tf", variable(rule(`var.name != "admin"`))},
		},
		"a rule inserted before a covered one": {
			"coverage m",
			[]string{"m/tftest.yaml", "variables:\n  name:\n    accept: [abc]\n"},
			[]string{"m/main.tf", variable(rule(`var.name != "admin"`), three), "m/tftest.yaml", goodSuite},
		},
		"another edge in the same rule": {
			"mutate m",
			[]string{"m/tftest.yaml", "variables:\n  name:\n    accept: [abcd]\n    reject: [ab]\n"},
			[]string{"m/main.tf", variable(rule("(\n      length(var.name) > 3)"))},
		},
		"another module for the same suite": {
			"test inputs m",
			[]string{"m/tftest.yaml", weakSuite},
			[]string{"n/main.tf", variable(three), "m/tftest.yaml", "module: ../n\n" + weakSuite},
		},
		"another value for the same case": {
			"test inputs m",
			[]string{"m/tftest.yaml", weakSuite},
			[]string{"m/tftest.yaml", strings.Replace(weakSuite, "zq", "xy", 1)},
		},
		"another value under coverage": {
			"coverage m",
			[]string{"m/tftest.yaml", "variables:\n  name:\n    accept: [zq, abc]\n    reject: [ab]\n"},
			[]string{"m/tftest.yaml", "variables:\n  name:\n    accept: [xy, abc]\n    reject: [ab]\n"},
		},
		"another type of the same value": {
			"test inputs m",
			[]string{"m/tftest.yaml", "cases:\n  - {variable: name, value: \"12\", expect: accept}\n"},
			[]string{"m/tftest.yaml", "cases:\n  - {variable: name, value: 12, expect: accept}\n"},
		},
		"another given value": {
			"test inputs m",
			[]string{"m/other.tf", "variable \"other\" {}\n", "m/tftest.yaml", "given: {other: 1}\n" + weakSuite},
			[]string{"m/tftest.yaml", "given: {other: 2}\n" + weakSuite},
		},
		"another expected message": {
			"test inputs m",
			[]string{"m/tftest.yaml", "cases:\n  - {variable: name, value: ab, expect: reject, message: one}\n"},
			[]string{"m/tftest.yaml", "cases:\n  - {variable: name, value: ab, expect: reject, message: two}\n"},
		},
		"another rejected default": {
			"lint m",
			[]string{"m/main.tf", strings.Replace(defaulted, "= 3", "= 0", 1)},
			[]string{"m/main.tf", strings.Replace(defaulted, "= 3", "= 1", 1)},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			module(t, "m", goodSuite)
			put(t, tt.before...)
			args := strings.Fields(tt.cmd)
			record(t, 1, args...)
			check(t, 0, " 0 new", args...)
			put(t, tt.after...)
			check(t, 1, " 1 new", args...)
		})
	}
}

func TestBaselineBelongsToOneSuiteAndCommand(t *testing.T) {
	t.Chdir(t.TempDir())
	module(t, "m", weakSuite)
	module(t, "n", weakSuite)
	put(t, "other.yaml", "module: m\n"+weakSuite)
	record(t, 1, "test", "inputs", "m")
	check(t, 0, "1 known", "test", "inputs", "m")
	check(t, 1, "0 known, 1 new", "test", "inputs", "n")
	check(t, 1, "0 known, 1 new", "test", "inputs", "--suite", "other.yaml")
	check(t, 1, "0 known, 1 new, 0 no longer", "coverage", "m")
	check(t, 1, "1 known, 1 new", "test", "inputs", "./...")

	// The same module by another route, and from another directory.
	abs, err := filepath.Abs("m")
	if err != nil {
		t.Fatal(err)
	}
	check(t, 0, "1 known", "test", "inputs", abs)
	check(t, 0, "1 known", "test", "inputs", "--suite", "n/../m/tftest.yaml")
	t.Chdir("m")
	if code, out, _ := run(t, "", "test", "inputs", "--baseline", "../known.json"); code != 0 {
		t.Errorf("exit %d\n%s", code, out)
	}
}

func TestMissingEvidenceIsNeverKnown(t *testing.T) {
	for name, tt := range map[string]struct {
		cmd, module, suite string
		code               int
	}{
		"broken pattern":  {"lint m", variable(rule(`can(regex("[", var.name))`)), goodSuite, 1},
		"broken module":   {"lint m", "variable {", goodSuite, 1},
		"broken suite":    {"test inputs m", variable(rule("length(var.name) >= 3")), "nope: [", 1},
		"undecided":       {"test inputs m", variable(rule("timestamp() != var.name")), goodSuite, 2},
		"mutate not run":  {"mutate m", variable(rule("length(var.name) >= 3")), weakSuite, 1},
		"no such case":    {"coverage m", variable(), goodSuite, 2},
		"empty directory": {"lint m/none/...", "", goodSuite, 1},
	} {
		t.Run(name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			put(t, "m/main.tf", tt.module, "m/tftest.yaml", tt.suite)
			args := strings.Fields(tt.cmd)
			code, out, _ := run(t, "", append(args, "--write-baseline", "known.json")...)
			if code != tt.code || !strings.Contains(out, "Baseline: 0 to record") || !strings.Contains(out, "not recorded") {
				t.Fatalf("exit %d\n%s", code, out)
			}
			check(t, tt.code, "Baseline: 0 known", args...)
		})
	}
}

func TestStaleEntriesAreReportedAndDoNotFail(t *testing.T) {
	t.Chdir(t.TempDir())
	module(t, "m/a", weakSuite)
	module(t, "m/b", weakSuite)
	tree := []string{"test", "inputs", "m/..."}
	record(t, 1, tree...)
	record(t, 1, "coverage", "m/...") // the file keeps the entries of test inputs
	check(t, 0, "2 known", tree...)

	module(t, "m/a", goodSuite)
	check(t, 0, "1 known, 0 new, 1 no longer found\n  no longer found: m/a/tftest.yaml name case 2 accept: mismatch\n", tree...)
	check(t, 0, "1 known, 0 new, 0 no longer", "test", "inputs", "m/b")

	put(t, "m/a/tftest.yaml", "nope: [")
	check(t, 1, "1 known, 0 new, 0 no longer", tree...) // it may still fail

	if err := os.RemoveAll("m/a"); err != nil {
		t.Fatal(err)
	}
	check(t, 0, "1 no longer found", tree...)
	record(t, 1, tree...)
	check(t, 0, "1 known, 0 new, 0 no longer", tree...)
}

func TestFixedDefaultLeavesAStaleEntry(t *testing.T) {
	t.Chdir(t.TempDir())
	put(t, "m/a/main.tf", defaulted, "m/b/main.tf", strings.Replace(defaulted, "= 3", "= 0", 1))
	record(t, 1, "lint", "m/...")
	check(t, 0, "1 known", "lint", "m/...")
	put(t, "m/b/main.tf", strings.Replace(defaulted, "  default = 3\n", "", 1)) // now nothing to check
	check(t, 0, "0 known, 0 new, 1 no longer found", "lint", "m/...")
}

func TestReorderingTheYAMLKeepsAKnownCase(t *testing.T) {
	t.Chdir(t.TempDir())
	module(t, "m", "given: {b: {x: 1, y: 2}, a: 1}\n"+weakSuite)
	put(t, "m/other.tf", "variable \"a\" {}\nvariable \"b\" {}\n")
	record(t, 1, "test", "inputs", "m")
	put(t, "m/tftest.yaml", "# why\n"+strings.Replace(weakSuite, "zq", "'zq'", 1)+"given: {a: 1, b: {y: 2, x: 1}}\n")
	check(t, 0, "1 known, 0 new", "test", "inputs", "m")
}

func TestBaselineFileHoldsNoValues(t *testing.T) {
	t.Chdir(t.TempDir())
	module(t, "m", weakSuite)
	record(t, 1, "test", "inputs", "m")
	data, err := os.ReadFile("known.json")
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{`"zq"`, "zq", "private", "condition"} {
		// A hash is hexadecimal, so none of these can appear by chance.
		if strings.Contains(string(data), secret) {
			t.Errorf("%q in %s", secret, data)
		}
	}
}

func TestBadBaselineStopsBeforeTheCheck(t *testing.T) {
	t.Chdir(t.TempDir())
	module(t, "m", weakSuite)
	put(t, "known.json", "{}", "notes.txt", "mine", "empty.json", "")
	for _, args := range [][]string{
		{"--baseline", "known.json"}, {"--baseline", "empty.json"}, {"--baseline", "."},
		{"--write-baseline", "notes.txt"}, {"--write-baseline", "m"}, {"--write-baseline", os.DevNull}, {"--write-baseline", "no/such/dir.json"},
	} {
		if code, out, stderr := run(t, "", append([]string{"test", "inputs", "m"}, args...)...); code != 1 || out != "" || !strings.Contains(stderr, "baseline") && !strings.Contains(stderr, "Baseline") {
			t.Errorf("%v: exit %d\n%s%s", args, code, out, stderr)
		}
	}
	if b, _ := os.ReadFile("notes.txt"); string(b) != "mine" {
		t.Error("another file was overwritten")
	}
	if code, _, stderr := run(t, "", "test", "inputs", "m", "--write-baseline", "empty.json"); code != 1 || stderr != "" {
		t.Errorf("an empty file may be filled: exit %d %s", code, stderr)
	}
}
