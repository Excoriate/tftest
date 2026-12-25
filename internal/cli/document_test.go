package cli

import (
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/Excoriate/tftest/pkg/contract"
	"github.com/Excoriate/tftest/pkg/diagnostic"
)

// printed runs a YAML command and parses what it printed.
func printed(t *testing.T, want int, needle string, args ...string) (contract.Suite, string) {
	t.Helper()
	code, out, stderr := run(t, "", args...)
	if code != want || !strings.Contains(stderr, needle) {
		t.Fatalf("%v: exit %d, want %d and %q\n%s%s", args, code, want, needle, out, stderr)
	}
	if out == "" {
		return contract.Suite{}, ""
	}
	s, err := contract.ParseSuite([]byte(out))
	if err != nil {
		t.Fatalf("%v: %v\n%s", args, err, out)
	}
	return s, out
}

func save(t *testing.T, name, text string) {
	t.Helper()
	if err := os.WriteFile(name, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestSuggestedCasesCloseTheGap(t *testing.T) {
	t.Chdir(t.TempDir())
	put(t, "m/main.tf", variable(rule("length(var.name) >= 3 && length(var.name) <= 8")), "m/tftest.yaml", "variables:\n  name:\n    accept: [demo]\n    reject: [a]\n")
	if code, _, _ := run(t, "", "mutate", "m", "--thorough"); code != 1 {
		t.Fatalf("control: exit %d", code)
	}
	s, out := printed(t, 0, "decide whether each expect is right", "suggest", "m")
	if len(s.Cases) == 0 || strings.Count(out, "\n  # name rule 1") < len(s.Cases) || !strings.Contains(out, "may be a bug") {
		t.Fatal(out)
	}
	_, list, _ := strings.Cut(out, "cases:\n")
	save(t, "m/tftest.yaml", "variables:\n  name:\n    accept: [demo]\n    reject: [a]\ncases:\n"+list)
	if code, report, _ := run(t, "", "mutate", "m", "--thorough"); code != 0 {
		t.Errorf("exit %d\n%s", code, report)
	}
	if s, _ := printed(t, 0, "nothing to suggest", "suggest", "m"); len(s.Cases) != 0 {
		t.Error("a complete suite needs no suggestion")
	}
}

func TestSuggestSaysWhatItCannotDo(t *testing.T) {
	t.Chdir(t.TempDir())
	// Replacing > 0 by >= 0 changes nothing: a length is never negative.
	put(t, "m/main.tf", variable(rule("length(var.name) >= 0")), "m/tftest.yaml", "variables:\n  name:\n    accept: [demo]\n")
	_, _ = printed(t, 2, "without a suggestion", "suggest", "m")
	_, _, stderr := run(t, "", "suggest", "m")
	if strings.Contains(strings.ToLower(stderr), "equivalent") || !strings.Contains(stderr, "may still exist") {
		t.Error(stderr)
	}
	put(t, "m/tftest.yaml", "variables:\n  name:\n    reject: [hunter2]\n")
	if s, _ := printed(t, 1, "the suite must pass", "suggest", "m"); len(s.Cases) != 0 {
		t.Error("a failing suite must print nothing")
	}
	put(t, "m/main.tf", variable(rule("timestamp() != var.name")))
	_, _ = printed(t, 2, "the suite must pass", "suggest", "m")
}

func TestSuggestKeepsTheModuleOfTheSuite(t *testing.T) {
	t.Chdir(t.TempDir())
	put(t, "m/main.tf", variable(rule("length(var.name) >= 3")), "suites/weak.yaml", "module: ../m\nvariables:\n  name:\n    accept: [demo]\n")
	s, out := printed(t, 0, "suggested", "suggest", "--suite", "suites/weak.yaml")
	if s.Module != "../m" {
		t.Fatalf("module %q", s.Module)
	}
	save(t, "suites/more.yaml", out)
	if code, report, _ := run(t, "", "test", "inputs", "--suite", "suites/more.yaml"); code != 0 {
		t.Errorf("exit %d\n%s", code, report)
	}
}

func TestInitDraftPassesOnItsModule(t *testing.T) {
	t.Chdir(t.TempDir())
	put(t, "m/main.tf", variable(rule("length(var.name) >= 3")))
	_, out := printed(t, 0, "review each one", "init", "m")
	if !strings.HasPrefix(out, "# Drafted by tftest init.") || !strings.Contains(strings.ReplaceAll(out, "\n# ", " "), "bugs included") {
		t.Fatal(out)
	}
	save(t, "m/tftest.yaml", out)
	for _, cmd := range []string{"test inputs", "coverage", "mutate"} {
		if code, report, _ := run(t, "", append(strings.Fields(cmd), "m")...); code != 0 {
			t.Errorf("%s: exit %d\n%s", cmd, code, report)
		}
	}
	put(t, "none/main.tf", variable(), "torn/main.tf", "variable {")
	if _, out := printed(t, 2, "no variable has a validation rule", "init", "none"); out != "" {
		t.Error(out)
	}
	if _, out := printed(t, 1, "ERROR module: Malformed", "init", "torn"); out != "" {
		t.Error(out)
	}
}

func TestReleaseCasesPassOnTheOldVersionOnly(t *testing.T) {
	t.Chdir(t.TempDir())
	put(t, "old/main.tf", variable(rule("length(var.name) >= 3")), "new/main.tf", variable(rule("length(var.name) >= 5")))
	code, report, _ := run(t, "", "release", "old", "--against", "new")
	if code != 1 || !strings.Contains(report, "FAIL break-rule name rule 1") || !strings.Contains(report, releaseCaveat) {
		t.Fatalf("exit %d\n%s", code, report)
	}
	s, out := printed(t, 0, releaseCaveat, "release", "old", "--against", "new", "--cases")
	for _, c := range s.Cases {
		if strings.Contains(report, c.Value.AsString()) {
			t.Error("the report shows a value")
		}
	}
	save(t, "old/tftest.yaml", out)
	save(t, "new/tftest.yaml", out)
	for dir, want := range map[string]int{"old": 0, "new": 1} {
		if code, report, _ := run(t, "", "test", "inputs", dir); code != want {
			t.Errorf("%s: exit %d\n%s", dir, code, report)
		}
	}
}

func TestReleaseNeverOverclaims(t *testing.T) {
	t.Chdir(t.TempDir())
	put(t, "old/main.tf", variable(rule("length(var.name) >= 3")), "gone/main.tf", "", "odd/main.tf", variable(rule("timestamp() != var.name")), "loose/main.tf", variable(rule("length(var.name) >= 2")))
	for _, tt := range []struct {
		against, needle string
		code            int
	}{
		{"old", "PASS no_break", 0},
		{"gone", "FAIL break-removed name", 1},
		{"odd", "UNKNOWN unchecked", 2},
		{"loose", "PASS loosened", 2}, // the engine also lists the changed rule
		{"missing", "Cannot read module", 1},
	} {
		for _, format := range []string{"text", "pretty", "json", "junit", "sarif"} {
			code, out, stderr := run(t, "", "release", "old", "--against", tt.against, "--format", format)
			all := out + stderr
			if code != tt.code || (format == "text" && !strings.Contains(out, tt.needle)) || !strings.Contains(all, "Not checked: resources") {
				t.Errorf("%s %s: exit %d, want %d\n%s", tt.against, format, code, tt.code, all)
			}
			for _, word := range []string{"compatible", " safe"} {
				if strings.Contains(strings.ToLower(all), word) {
					t.Errorf("%s says %q", format, word)
				}
			}
		}
	}
	if _, out := printed(t, 2, "without a call to show", "release", "old", "--against", "gone", "--cases"); out != "" {
		t.Error(out)
	}
	// What concerns the whole module has the same name in the report and beside cases.
	put(t, "cycle/main.tf", variable(rule("length(var.name) >= 3"))+"locals {\n  a = local.b\n  b = local.a\n}\n")
	if code, out, _ := run(t, "", "release", "cycle", "--against", "old"); code != 2 || !strings.Contains(out, "UNKNOWN unchecked module: ") {
		t.Errorf("exit %d\n%s", code, out)
	}
	printed(t, 2, "unchecked module: no plan of the old version works", "release", "cycle", "--against", "old", "--cases")
	// A broken suite must not be ignored, and both flags may be given together.
	put(t, "old/tftest.yaml", "nope: [")
	if code, _, _ := run(t, "", "release", "old", "--against", "old"); code != 1 {
		t.Errorf("broken suite: exit %d", code)
	}
	put(t, "other.yaml", "module: gone\n"+goodSuite)
	if code, out, _ := run(t, "", "release", "old", "--suite", "other.yaml", "--against", "old"); code != 0 {
		t.Errorf("OLD_DIR must win over the suite's module: exit %d\n%s", code, out)
	}
	if code, out, _ := run(t, "", "release", "--suite", "other.yaml", "--against", "gone"); code != 0 {
		t.Errorf("without OLD_DIR the suite names the module: exit %d\n%s", code, out)
	}
}

func TestComputedAnswers(t *testing.T) {
	t.Chdir(t.TempDir())
	put(t, "m/main.tf", variable(rule("length(var.name) >= 3"))+"variable \"n\" {\n  type = number\n}\nvariable \"free\" {}\nresource \"null_resource\" \"x\" {\n  count = var.n\n}\n", "m/tftest.yaml", goodSuite)
	code, out, _ := run(t, "", "computed", "m")
	if code != 2 || !strings.Contains(out, "UNKNOWN no_case var.n: No accepted case") || strings.Contains(out, "free") || strings.Contains(out, " will ") {
		t.Fatalf("exit %d\n%s", code, out)
	}
	put(t, "m/tftest.yaml", goodSuite+"  n:\n    accept: [1]\n")
	code, out, _ = run(t, "", "computed", "m")
	if code != 0 || !strings.Contains(out, "PASS must-be-known var.n count: must be known at plan") || !strings.Contains(out, "PASS can-wait var.name rule 1") || !strings.Contains(out, "the caller's value decides") {
		t.Fatalf("exit %d\n%s", code, out)
	}
	put(t, "m/tftest.yaml", "variables:\n  name:\n    accept: [a]\n")
	if code, out, _ := run(t, "", "computed", "m"); code != 1 || !strings.Contains(out, "FAIL mismatch") || strings.Contains(out, "can-wait") {
		t.Errorf("a wrong suite: exit %d\n%s", code, out)
	}
	// An engine evaluates the message at plan too, whatever it knows of the input.
	put(t, "m/tftest.yaml", goodSuite)
	for _, message := range []string{"abs(null)", `upper("ɤ") == "ɤ" ? [][0] : "Bad."`} {
		put(t, "m/main.tf", "variable \"name\" {\n  type = string\n  validation {\n    condition     = length(var.name) >= 3\n    error_message = "+message+"\n  }\n}\n")
		if code, out, _ := run(t, "", "computed", "m"); code != 2 || !strings.Contains(out, "UNKNOWN undecided var.name rule 1") || strings.Contains(out, "PASS") {
			t.Errorf("%s: exit %d\n%s", message, code, out)
		}
	}
	// No case shows that one input is infinite, so this must not end in a crash.
	put(t, "m/main.tf", "variable \"name\" {\n  type = string\n  validation {\n    condition     = length(var.name) >= 3 && length(var.name) < 1/0\n    error_message = \"Bad.\"\n  }\n}\n")
	if code, out, _ := run(t, "", "computed", "m", "--format", "json"); code != 0 || !strings.Contains(out, `"can-wait"`) {
		t.Errorf("an infinite limit: exit %d\n%s", code, out)
	}
}

func TestComputedNamesTheOwnerOfARule(t *testing.T) {
	t.Chdir(t.TempDir())
	put(t, "m/main.tf", "variable \"a\" {\n  type = string\n"+rule("var.a != var.b.c")+"}\nvariable \"b\" {\n  type = object({ c = string })\n}\n",
		"m/tftest.yaml", "variables:\n  a:\n    accept: [x]\n  b:\n    accept: [{c: y}]\ngiven: {}\n")
	_, out, _ := run(t, "", "computed", "m")
	if !strings.Contains(out, "var.b.c rule 1 of var.a: ") || strings.Contains(out, "var.a rule 1 of") || !strings.Contains(out, computedCaveat) {
		t.Error(out)
	}
	m, _ := contract.Parse("a.tf", []byte(variable(rule("length(var.name) >= 3"))))
	for part, want := range map[string]string{"var.a": "a", "var.a.b[*]": "a", "var.a[*].b": "a", "var.a-b": "a-b"} {
		if got := inputName(part); got != want {
			t.Errorf("%s: %s", part, got)
		}
	}
	if got := ruleOwner(m, contract.InputTiming{Rule: 1, Where: m.Variables["name"].Rules[0].Range}); got != "name" {
		t.Error(got)
	}
}

// Every undecided answer that the caller settles must say so.
func TestComputedSaysWhenTheCallerDecides(t *testing.T) {
	t.Chdir(t.TempDir())
	put(t, "m/main.tf", variable(rule(`var.name == null || length(var.name) >= 3`), rule(`var.name != null`), rule(`can(regex("^app-", var.name))`)), "m/tftest.yaml", "variables:\n  name:\n    accept: [app-x]\n")
	q := request{path: "m", command: commandNamed("computed")}
	s, err := q.readSuite(nil)
	if err != nil {
		t.Fatal(err)
	}
	m, _ := contract.Load("m")
	results, open := computed(m, s, q), 0
	for i, a := range contract.ComputedInputs(m, s) {
		says := strings.Contains(results[i].Message, "the caller's value decides")
		if says != a.CallerDecides {
			t.Errorf("%s rule %d: %q", a.Input, a.Rule, results[i].Message)
		}
		if a.CallerDecides {
			open++
		}
	}
	if open == 0 {
		t.Fatal("control: no answer depends on the caller")
	}
}

const nativeRuns = `run "ok" {
  command = plan
  variables {
    name = "abc"
    free = "x"
  }
}
run "bad" {
  command         = plan
  expect_failures = [var.name]
  variables {
    name = "ab"
    free = "x"
  }
}
`

func TestImport(t *testing.T) {
	t.Chdir(t.TempDir())
	put(t, "m/main.tf", variable(rule("length(var.name) >= 3"))+"variable \"free\" {}\n", "m/tests/a.tftest.hcl", nativeRuns)
	s, out := printed(t, 0, "assumed the module is m;", "import", "m/tests/a.tftest.hcl")
	if s.Module != "." || len(s.Cases) != 2 || len(s.Cases[0].Given) != 1 {
		t.Fatal(out)
	}
	_, _ = printed(t, 0, "variables without rules: free", "import", "m/tests/a.tftest.hcl")
	save(t, "m/tftest.yaml", out)
	if code, report, _ := run(t, "", "test", "inputs", "m"); code != 0 {
		t.Errorf("exit %d\n%s", code, report)
	}
	if _, viaStdin, stderr := run(t, nativeRuns, "import", "-", "--module", "m"); !strings.Contains(viaStdin, "abc") || strings.Contains(stderr, "assumed") {
		t.Errorf("%s%s", viaStdin, stderr)
	}

	put(t, "m/x.auto.tfvars", "name = \"hunter2\"\n", "m/tests/y.tfvars", "")
	_, _ = printed(t, 0, "m/tests/y.tfvars", "import", "m/tests/a.tftest.hcl")
	_, _ = printed(t, 0, "m/x.auto.tfvars", "import", "m/tests/a.tftest.hcl")

	skip := "run \"other\" {\n  module {\n    source = \"./x\"\n  }\n}\n"
	put(t, "m/some.tftest.hcl", nativeRuns+skip, "m/none.tftest.hcl", skip, "m/torn.tftest.hcl", "run {\n  x = \"hunter2")
	_, _ = printed(t, 2, `run "other": it tests another module`, "import", "m/some.tftest.hcl")
	if _, out := printed(t, 2, "no case to write", "import", "m/none.tftest.hcl"); out != "" {
		t.Error(out)
	}
	if code, out, stderr := run(t, "", "import", "m/torn.tftest.hcl"); code != 1 || out != "" || strings.Contains(stderr, "hunter2") {
		t.Errorf("exit %d %s%s", code, out, stderr)
	}
	put(t, "alone/a.tftest.hcl", nativeRuns)
	_, _ = printed(t, 0, "no readable module", "import", "alone/a.tftest.hcl")
	_, _ = printed(t, 1, "cannot read the module gone", "import", "alone/a.tftest.hcl", "--module", "gone")
}

// Reports are shared in CI logs. Values, invented or not, are not.
func TestReportsNeverShowAValue(t *testing.T) {
	t.Chdir(t.TempDir())
	const src = `variable "name" {
  type      = any
  default   = "hunter2default"
  validation {
    condition     = var.name != "x" && var.peer != "y"
    error_message = "hunter2message"
  }
}
variable "peer" {
  type    = any
  default = "z"
}
variable "tags" {
  type = map(string)
  validation {
    condition     = length(var.tags) <= 2
    error_message = "m"
  }
}
`
	put(t, "m/main.tf", src, "n/main.tf", strings.Replace(src, `"y"`, `"y" && length(jsonencode(var.name)) > 30`, 1), "m/tftest.yaml", `given: {peer: hunter2given}
variables:
  name:
    accept: [hunter2value, {hunter2key: 1}]
  tags:
    accept: [{hunter2tag: hunter2inner}]
`)
	for _, cmd := range []string{"mutate m --thorough", "mutate m", "computed m", "release m --against n", "release m --against m"} {
		for _, format := range []string{"text", "json", "junit", "sarif", "pretty"} {
			code, out, stderr := run(t, "", append(strings.Fields(cmd), "--format", format)...)
			if out == "" || strings.Contains(out+stderr, "hunter2") {
				t.Errorf("%s %s: exit %d\n%s%s", cmd, format, code, out, stderr)
			}
		}
	}
	if _, out, _ := run(t, "", "generate", "m"); !strings.Contains(out, "hunter2value") {
		t.Error("control: a YAML or HCL command does print values")
	}
}

func TestThoroughBaselineIsItsOwn(t *testing.T) {
	t.Chdir(t.TempDir())
	list := "locals {\n  allowed = [\"abc\", \"def\"]\n}\n"
	put(t, "m/main.tf", list+variable(rule("contains(local.allowed, var.name)")), "m/tftest.yaml", goodSuite)
	record(t, 1, "mutate", "m", "--thorough")
	check(t, 0, " 0 new, 0 no longer", "mutate", "m", "--thorough")
	check(t, 0, "0 known, 0 new, 0 no longer", "mutate", "m")
	// One more case changes how far the search went, not which edits survive.
	put(t, "m/tftest.yaml", goodSuite+"    message: \"private words\"\n")
	check(t, 0, " 0 new", "mutate", "m", "--thorough")
	put(t, "m/main.tf", list+variable(rule(`contains(local.allowed, var.name) && var.name != "zz"`)))
	check(t, 1, "0 known", "mutate", "m", "--thorough")
}

func TestCommentsCannotBreakOut(t *testing.T) {
	if got := comment("  ", "a\nmodule: evil\r\nb"); strings.Count(got, "\n") != 1 || !strings.HasPrefix(got, "  # a") {
		t.Errorf("%q", got)
	}
}

func TestOnlyASettledTimingPasses(t *testing.T) {
	t.Chdir(t.TempDir())
	put(t, "m/main.tf", variable(rule("timestamp() != var.name")), "m/tftest.yaml", goodSuite)
	if code, out, _ := run(t, "", "computed", "m"); code != 2 || !strings.Contains(out, "UNKNOWN undecided var.name rule 1") {
		t.Errorf("exit %d\n%s", code, out)
	}
	for timing, want := range map[contract.Timing]diagnostic.Status{
		contract.TimingPlan: diagnostic.Pass, contract.TimingCanWait: diagnostic.Pass, contract.TimingMustBeKnown: diagnostic.Pass,
		contract.TimingEngineDependent: diagnostic.Pass, contract.TimingUndecided: diagnostic.Unknown,
	} {
		if got := timings[timing].status; got != want {
			t.Errorf("%s: %s", timing, got)
		}
	}
}

// How far a search went is not part of what a team knows about an edit.
func TestSearchEffortDoesNotMakeAnEditNew(t *testing.T) {
	t.Chdir(t.TempDir())
	module(t, "m", goodSuite)
	q := request{path: "m", command: commandNamed(mutateCmd), thorough: true, writeBaseline: "known.json"}
	l, err := q.openLedger()
	if err != nil {
		t.Fatal(err)
	}
	read, _ := q.load("m")
	at := read.module.Variables["name"].Rules[0].Condition.Range()
	entry := func(message string) string {
		r := diagnostic.New(diagnostic.Fail, "mutation", "name rule 1 edge 1", message, at)
		e, ok := l.entry(visit{place: "m/tftest.yaml", read: read}, r)
		if !ok {
			t.Fatal("not recordable")
		}
		return e.Fingerprint
	}
	if entry("survived; no input found in 4 tries") != entry("survived; no input found in 5 tries") {
		t.Error("the number of tries is in the fingerprint")
	}
}

func TestDraftsNameWhatAnEngineNeeds(t *testing.T) {
	t.Chdir(t.TempDir())
	const need = "add a value under given where a case has none for: l, m"
	src := variable(rule("length(var.name) >= 3"))
	put(t,
		"m/main.tf", src+"variable \"m\" {}\nvariable \"l\" {}\nvariable \"o\" {\n  default = 1\n}\n",
		"m/tftest.yaml", "variables:\n  name:\n    accept: [demo]\n    reject: [a]\n",
		"m/a.tftest.hcl", "run \"ok\" {\n  command = plan\n  variables {\n    name = \"abc\"\n  }\n}\n",
		"n/main.tf", src, "n/tftest.yaml", "variables:\n  name:\n    accept: [demo]\n    reject: [a]\n",
		"full/main.tf", src+"variable \"l\" {}\n", "full/a.tftest.hcl", strings.ReplaceAll(nativeRuns, "free", "l"),
	)
	for _, args := range [][]string{{"init", "m"}, {"suggest", "m"}, {"import", "m/a.tftest.hcl"}} {
		_, _ = printed(t, 0, need, args...)
	}
	for _, args := range [][]string{{"init", "n"}, {"suggest", "n"}, {"import", "full/a.tftest.hcl"}} {
		if code, _, stderr := run(t, "", args...); code != 0 || strings.Contains(stderr, "under given") {
			t.Errorf("%v: exit %d\n%s", args, code, stderr)
		}
	}
}

// From the native file through the saved YAML to the verdict.
func TestImportReviewedFindings(t *testing.T) {
	t.Chdir(t.TempDir())
	const y = "variable \"y\" {\n  type = number\n}\n"
	above := strings.Replace(variable(rule("var.name > var.y")), "string", "number", 1)
	runs := func(second string) string {
		return "variables { name = 1 }\nrun \"a\" {\n command = plan\n variables { y = 0 }\n}\nrun \"b\" {\n command = plan\n variables { y = " + second + " }\n}\n"
	}
	put(t, "m/main.tf", above+y, "m/a.tftest.hcl", runs("2"))
	s, out := printed(t, 0, "as variables without rules: y", "import", "m/a.tftest.hcl")
	if len(s.Cases) != 2 {
		t.Fatal(out)
	}
	save(t, "m/tftest.yaml", out)
	if code, report, _ := run(t, "", "test", "inputs", "m"); code != 1 || !strings.Contains(report, "1 passed, 1 failed") {
		t.Errorf("run b must still fail: exit %d\n%s", code, report)
	}
	put(t, "m/a.tftest.hcl", runs("0"))
	if s, out := printed(t, 0, "", "import", "m/a.tftest.hcl"); len(s.Cases) != 1 {
		t.Errorf("equal runs need one case:\n%s", out)
	}

	put(t, "free/main.tf", y, "free/a.tftest.hcl", "run \"a\" {\n command = plan\n variables { y = 0 }\n}\n")
	if _, out := printed(t, 2, `run "a": it sets only variables without rules`, "import", "free/a.tftest.hcl"); out != "" {
		t.Error(out)
	}
	put(t, "m/a.tftest.hcl", "run \"a\" {\n command = plan\n variables {\n  name = 1\n  y = 0\n  ghost = 3\n }\n}\n")
	if s, out := printed(t, 0, "does not declare them: ghost", "import", "m/a.tftest.hcl"); len(s.Cases) != 1 || strings.Contains(out, "ghost") {
		t.Error(out)
	}

	put(t, "any/main.tf", strings.Replace(variable(rule("var.name != [1]")), "string", "any", 1), "any/a.tftest.hcl", "run \"a\" {\n command = plan\n variables { name = true ? [1] : [] }\n}\n")
	if _, out := printed(t, 2, `run "a": the value of name would have another value or type in a suite`, "import", "any/a.tftest.hcl"); out != "" {
		t.Error(out)
	}
}

// The kinds are not exported, so they come from the source that declares them.
func TestEveryBreakKindHasItsOwnWords(t *testing.T) {
	src, err := os.ReadFile("../../pkg/contract/release.go")
	if err != nil {
		t.Fatal(err)
	}
	kinds := regexp.MustCompile(`(?m)^\tbreak[A-Z]\w*\s*= "([a-z-]+)"`).FindAllStringSubmatch(string(src), -1)
	if len(kinds) < 11 {
		t.Fatalf("control: only %d kinds found", len(kinds))
	}
	said := map[string]string{}
	for _, k := range kinds {
		words := breaks[k[1]]
		if words == "" || said[words] != "" {
			t.Errorf("%s: %q is missing or also used for %q", k[1], words, said[words])
		}
		said[words] = k[1]
	}
	if len(breaks) != len(kinds) {
		t.Errorf("%d wordings for %d kinds", len(breaks), len(kinds))
	}
}

func TestNewBreakKindsFromTheModule(t *testing.T) {
	t.Chdir(t.TempDir())
	good := variable(rule("length(var.name) >= 3"))
	put(t, "old/main.tf", strings.Replace(good, "string", "string\n  ephemeral = true", 1), "plain/main.tf", good)
	for name, tt := range map[string]struct{ old, src, want string }{
		"ephemeral": {"old", good, "FAIL break-ephemeral name: Input no longer ephemeral"},
		"message":   {"plain", strings.Replace(good, `"private words"`, `split("-", "private")[1]`, 1), "FAIL break-message name rule 1: The error message of this rule fails"},
		"value":     {"plain", good + "output \"o\" {\n  value = [\"private\"][3]\n}\n", "FAIL break-value "},
		"module":    {"plain", good + "variable \"a\" {\n  default = 1\n" + rule("var.a < var.b") + "}\nvariable \"b\" {\n  default = 2\n" + rule("var.b > var.a") + "}\n", "FAIL break-module module: No call works"},
	} {
		put(t, name+"/main.tf", tt.src)
		code, out, _ := run(t, "", "release", tt.old, "--against", name)
		if code != 1 || !strings.Contains(out, tt.want) || strings.Contains(out, "The versions differ") || strings.Contains(out, "private") {
			t.Errorf("%s: exit %d\n%s", name, code, out)
		}
	}
}
