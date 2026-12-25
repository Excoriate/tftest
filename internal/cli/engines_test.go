package cli

import (
	"slices"
	"strings"
	"testing"
)

// Both forms accept null and anything longer than three. Engines before
// Terraform 1.12 and OpenTofu 1.10 refuse null in the first one only.
const (
	guarded    = "var.name == null || length(var.name) > 3"
	portable   = "var.name == null ? true : length(var.name) > 3"
	refuses    = "var.name != null && length(var.name) > 3"
	refusesToo = "var.name == null ? false : length(var.name) > 3"
	refusal    = "which versions before Terraform 1.12 and OpenTofu 1.10 refuse"
)

const nullSuite = "variables:\n  name:\n    accept: [null, abcd]\n    reject: [abc]\n"

func nullable(condition string) string {
	return strings.Replace(variable(rule(condition)), "type = string", "type = string\n  default = null", 1)
}

// limits reads another variable whose default is null.
const limits = "variable \"n\" {\n  type = number\n  validation {\n    condition     = var.n >= 1 && var.n <= 9 && (var.m == null || var.n < var.m)\n    error_message = \"m\"\n  }\n}\nvariable \"m\" {\n  type    = number\n  default = null\n}\n"

// Each row is right by default and must notice the older engines with the flag.
// A command that loads two modules has a row for each of them.
var olderRows = []struct {
	name, cmd   string
	files       []string
	code, older int
}{
	{"lint", "lint m", []string{"m/main.tf", nullable(guarded)}, 0, 2},
	{"test inputs", "test inputs m", []string{"m/main.tf", nullable(guarded), "m/tftest.yaml", nullSuite}, 0, 2},
	{"coverage", "coverage m", []string{"m/main.tf", nullable(guarded), "m/tftest.yaml", nullSuite}, 0, 2},
	{"mutate", "mutate m", []string{"m/main.tf", nullable(guarded), "m/tftest.yaml", nullSuite}, 0, 2},
	{"mutate thorough", "mutate m --thorough", []string{"m/main.tf", nullable(guarded), "m/tftest.yaml", nullSuite}, 0, 2},
	{"suggest", "suggest m", []string{"m/main.tf", nullable(guarded), "m/tftest.yaml", nullSuite}, 0, 2},
	{"boundaries", "boundaries m", []string{"m/main.tf", limits}, 0, 2},
	{"property", "property m --var n --min 1 --max 9", []string{"m/main.tf", limits}, 0, 2},
	{"init", "init m", []string{"m/main.tf", nullable("var.name == null || length(var.name) < 0")}, 0, 2},
	{"computed", "computed m", []string{"m/main.tf", nullable(guarded), "m/tftest.yaml", nullSuite}, 0, 2},
	{"compare, old module", "compare m --against n", []string{"m/main.tf", nullable(guarded), "n/main.tf", nullable(portable), "m/tftest.yaml", nullSuite}, 0, 2},
	{"compare, new module", "compare m --against n", []string{"m/main.tf", nullable(portable), "n/main.tf", nullable(guarded), "m/tftest.yaml", nullSuite}, 0, 2},
	{"release, old module", "release m --against n", []string{"m/main.tf", variable(rule(guarded)), "n/main.tf", variable(rule(refusesToo))}, 1, 2},
	{"release, new module", "release m --against n", []string{"m/main.tf", variable(rule(portable)), "n/main.tf", variable(rule(refuses))}, 1, 2},
	{"release cases, old module", "release m --against n --cases", []string{"m/main.tf", nullable(guarded), "n/main.tf", nullable(refusesToo)}, 0, 2},
	{"release cases, new module", "release m --against n --cases", []string{"m/main.tf", nullable(portable), "n/main.tf", nullable(refuses)}, 0, 2},
	{"tree, first module", "lint t/...", []string{"t/a/main.tf", nullable(guarded), "t/b/main.tf", nullable(portable)}, 0, 2},
	{"tree, last module", "test inputs t/...", []string{"t/a/main.tf", nullable(portable), "t/a/tftest.yaml", nullSuite, "t/b/main.tf", nullable(guarded), "t/b/tftest.yaml", nullSuite}, 0, 2},
}

func TestOlderEnginesReachEveryModule(t *testing.T) {
	covered := map[string]bool{}
	for _, tt := range olderRows {
		t.Run(tt.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			put(t, tt.files...)
			args := strings.Fields(tt.cmd)
			c, _, err := lookup(args)
			if err != nil {
				t.Fatal(err)
			}
			covered[c.name] = true
			if code, out, stderr := run(t, "", args...); code != tt.code {
				t.Errorf("default: exit %d, want %d\n%s%s", code, tt.code, out, stderr)
			}
			if code, out, stderr := run(t, "", append(args, "--older-engines")...); code != tt.older {
				t.Errorf("--older-engines: exit %d, want %d\n%s%s", code, tt.older, out, stderr)
			}
		})
	}
	covered[tuiCmd] = true // TestTuiGetsTheRealTerminal: the view needs a terminal
	for _, c := range commands {
		if _, takes := c.flag(olderFlag.name); takes != covered[c.name] {
			t.Errorf("%s: takes the flag %v, tested %v", c.name, takes, covered[c.name])
		}
	}
	for _, name := range []string{"inspect", generateCmd, "import", reportCmd, "test plan", "verify"} {
		if covered[name] || slices.ContainsFunc(commandNamed(name).flags, func(f flagSpec) bool { return f.name == olderFlag.name }) {
			t.Errorf("%s must not take the flag", name)
		}
	}
}

func TestOlderEnginesFromStdin(t *testing.T) {
	src := nullable(guarded)
	if code, out, _ := run(t, src, "lint", "-"); code != 0 {
		t.Errorf("exit %d\n%s", code, out)
	}
	if code, out, _ := run(t, src, "lint", "-", "--older-engines"); code != 2 || !strings.Contains(out, refusal) {
		t.Errorf("exit %d\n%s", code, out)
	}
}

func TestEngineDependentTiming(t *testing.T) {
	t.Chdir(t.TempDir())
	src := "variable \"on\" {\n  type = bool\n  validation {\n    condition     = var.on || !var.on\n    error_message = \"m\"\n  }\n}\n" +
		"variable \"peer\" {\n  type = string\n  validation {\n    condition     = var.on || var.peer != \"q\"\n    error_message = \"m\"\n  }\n}\n" +
		"resource \"terraform_data\" \"x\" {\n  count = var.on || var.peer == \"z\" ? 1 : 0\n}\n"
	put(t, "m/main.tf", src, "m/tftest.yaml", "given: {}\ncases:\n  - {variable: on, value: true, given: {peer: a}, expect: accept}\n  - {variable: peer, value: a, given: {on: true}, expect: accept}\n")
	code, out, _ := run(t, "", "computed", "m")
	const rest = "depends on the version: before Terraform 1.12 and OpenTofu 1.10, plan "
	if code != 0 || !strings.Contains(out, "PASS engine-dependent var.peer rule 1: "+rest+"can leave this rule open or fail; the caller's value decides") || !strings.Contains(out, "PASS engine-dependent var.peer count: "+rest+"can fail to settle this count; the caller's value decides") {
		t.Fatalf("exit %d\n%s", code, out)
	}
	// Here the older engines settle the count, since try catches the failing operand.
	put(t, "r/main.tf", "variable \"x\" {\n  type = string\n}\nlocals {\n  config = null\n}\nresource \"terraform_data\" \"b\" {\n  count = try(var.x != \"\" || local.config.enabled, false) ? 1 : 0\n}\n", "r/tftest.yaml", "variables:\n  x:\n    accept: [app]\n")
	if code, out, _ := run(t, "", "computed", "r"); code != 0 || !strings.Contains(out, "PASS engine-dependent var.x count: depends on the version: Terraform 1.12 and OpenTofu 1.10 changed what && and || make of an unknown or failed operand") || strings.Contains(out, "fails") {
		t.Fatalf("exit %d\n%s", code, out)
	}
	code, out, _ = run(t, "", "computed", "m", "--older-engines")
	if code != 2 || !strings.Contains(out, "UNKNOWN engine-dependent var.peer rule 1") || !strings.Contains(out, "UNKNOWN engine-dependent var.peer count") {
		t.Fatalf("exit %d\n%s", code, out)
	}
}

// The setting is not part of a check's name. A decided failure is the same
// failure under both, and what only one of them decides was never recorded.
func TestBaselineAcrossEngines(t *testing.T) {
	const cases = "variables:\n  name:\n    accept: [abc, null]\n"
	args := []string{"test", "inputs", "m"}
	older := append(slices.Clone(args), "--older-engines")

	t.Chdir(t.TempDir())
	put(t, "m/main.tf", nullable(refuses), "m/tftest.yaml", cases)
	record(t, 1, older...) // abc fails; null is unknown, so not recorded
	check(t, 1, "1 known, 1 new", args...)
	check(t, 2, "1 known, 0 new", older...)

	record(t, 1, args...) // both fail
	check(t, 0, "2 known, 0 new", args...)
	check(t, 2, "1 known, 0 new, 0 no longer", older...) // null is unknown, not stale

	put(t, "m/tftest.yaml", "variables:\n  name:\n    accept: [abc, null, ab]\n")
	check(t, 1, "2 known, 1 new", args...)
	check(t, 1, "1 known, 1 new", older...)
}
