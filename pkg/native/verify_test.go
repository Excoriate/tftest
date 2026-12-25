package native

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Excoriate/tftest/pkg/contract"
	"github.com/Excoriate/tftest/pkg/diagnostic"
	"github.com/zclconf/go-cty/cty"
)

const crossModule = `variable "mode" {
  type    = string
  default = "a"
  validation {
    condition     = contains(["a", "b"], var.mode)
    error_message = "mode"
  }
}
variable "key" {
  type    = string
  default = "arn"
  validation {
    condition     = var.mode != "b" || startswith(var.key, "arn")
    error_message = "key only with mode b"
  }
}
variable "opaque" {
  type    = string
  default = "10.0.0.0/8"
  validation {
    condition     = cidrhost(var.opaque, 1) != ""
    error_message = "opaque"
  }
}
resource "terraform_data" "this" { input = var.key }
`

func writeModule(t *testing.T, src string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "main.tf"), []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

// fakeEngine puts a program on an otherwise empty PATH. It answers a run that
// expects acceptance or a rejection with the given status.
func fakeEngine(t *testing.T, engine Engine, accept, reject string) {
	t.Helper()
	bin := t.TempDir()
	event := func(status string) string {
		e := eventRun(1, status)
		if engine == Tofu {
			e = strings.Replace(e, `"progress":"complete",`, "", 1)
		}
		counts := map[string][4]int{"pass": {1, 0, 0, 0}, "fail": {0, 1, 0, 0}, "error": {0, 0, 1, 0}}[status]
		code := 1
		if status == "pass" {
			code = 0
		}
		return fmt.Sprintf("printf '%%s\\n' '%s' '%s'; exit %d", strings.TrimSpace(e), strings.TrimSpace(summary(status, counts[0], counts[1], counts[2], counts[3])), code)
	}
	script := fmt.Sprintf(`#!/bin/sh
[ "$1" = init ] && exit 0
[ -n "$TF_VAR_mode" ] && exit 9
while read -r line; do case "$line" in *expect_failures*) %s;; esac; done < %s
%s
`, event(reject), testFile, event(accept))
	if err := os.WriteFile(filepath.Join(bin, string(engine)), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	t.Setenv("TF_VAR_mode", "secret")
}

func TestVerifyComparesVerdicts(t *testing.T) {
	dir := writeModule(t, crossModule)
	modeB := map[string]cty.Value{"mode": cty.StringVal("b")}
	accepted := contract.Case{Variable: "key", Value: cty.StringVal("secret"), Accept: true}
	rejected := contract.Case{Variable: "key", Value: cty.StringVal("secret"), Given: modeB}
	wrong, texted, invalid := rejected, rejected, rejected
	wrong.Accept = true
	texted.Message = "secret text"
	invalid.Given = map[string]cty.Value{"mode": cty.StringVal("secret")}
	opaque := contract.Case{Variable: "opaque", Value: cty.StringVal("secret"), Accept: true}
	for _, engine := range []Engine{Terraform, Tofu} {
		for _, tt := range []struct {
			name           string
			c              contract.Case
			accept, reject string // the engine's status for each question
			status         diagnostic.Status
			code, message  string
		}{
			{"both accept", accepted, "pass", "fail", diagnostic.Pass, "agree", "both accept"},
			{"both reject", rejected, "error", "pass", diagnostic.Pass, "agree", "both reject"},
			{"both say the suite is wrong", wrong, "error", "pass", diagnostic.Pass, "agree", "both reject"},
			{"message text", texted, "error", "pass", diagnostic.Pass, "agree", "message text not compared"},
			{"engine rejects", accepted, "error", "pass", diagnostic.Error, "disagree", "offline accepts this value; " + string(engine) + " rejects it"},
			{"engine accepts", rejected, "pass", "fail", diagnostic.Error, "disagree", "offline rejects this value; " + string(engine) + " accepts it"},
			{"engine undecided", accepted, "error", "error", diagnostic.Unknown, "engine", "could not run it either way"},
			{"offline undecided", opaque, "pass", "error", diagnostic.Unknown, "expression", "function cidrhost"},
			{"both refuse the given value", invalid, "error", "error", diagnostic.Error, "given", "mode is rejected"},
			{"only offline refuses the given value", invalid, "pass", "error", diagnostic.Error, "disagree", "offline cannot run this case"},
		} {
			t.Run(string(engine)+"/"+tt.name, func(t *testing.T) {
				fakeEngine(t, engine, tt.accept, tt.reject)
				got := Verify(context.Background(), dir, contract.Suite{Cases: []contract.Case{tt.c}}, engine)
				if len(got) != 1 || got[0].Status != tt.status || got[0].Code != tt.code || !strings.Contains(got[0].Message, tt.message) {
					t.Fatalf("got %#v", got)
				}
				if strings.Contains(got[0].Message+got[0].Subject, "secret") {
					t.Fatalf("leaked: %#v", got)
				}
				if got[0].Range.Filename != filepath.Join(dir, "main.tf") {
					t.Fatalf("location is not in the user's module: %v", got[0].Range)
				}
			})
		}
	}
}

func TestVerifyReportsEveryCase(t *testing.T) {
	dir := writeModule(t, crossModule)
	fakeEngine(t, Terraform, "error", "pass") // rejects everything
	c := contract.Case{Variable: "key", Value: cty.StringVal("x"), Accept: true}
	r := contract.Case{Variable: "key", Value: cty.StringVal("x"), Given: map[string]cty.Value{"mode": cty.StringVal("b")}}
	got := Verify(context.Background(), dir, contract.Suite{Cases: []contract.Case{c, r}}, Terraform)
	if len(got) != 2 || got[0].Code != "disagree" || got[1].Code != "agree" || got[1].Subject != "key case 2 reject" {
		t.Fatalf("a failing case hid a later one: %v", got)
	}
}

func TestVerifyNeedsAnEngineAndCases(t *testing.T) {
	dir := writeModule(t, crossModule)
	t.Setenv("PATH", t.TempDir())
	s := contract.Suite{Cases: []contract.Case{{Variable: "key", Value: cty.StringVal("x"), Accept: true}}}
	if got := Verify(context.Background(), dir, s, Tofu); len(got) != 1 || got[0].Code != "init" || !strings.Contains(got[0].Message, "OpenTofu") {
		t.Errorf("missing engine: %v", got)
	}
	if got := Verify(context.Background(), dir, contract.Suite{}, Terraform); diagnostic.ExitCode(got) != 1 {
		t.Errorf("empty suite: %v", got)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if got := Verify(ctx, dir, s, Terraform); diagnostic.ExitCode(got) == 0 {
		t.Errorf("cancelled run passed: %v", got)
	}
}

func TestEngineIsNeverAPath(t *testing.T) {
	bin := t.TempDir()
	marker := filepath.Join(bin, "ran")
	program := filepath.Join(bin, "evil")
	if err := os.WriteFile(program, []byte("#!/bin/sh\n: > "+marker+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	s := contract.Suite{Cases: []contract.Case{{Variable: "key", Value: cty.StringVal("x"), Accept: true}}}
	for _, engine := range []Engine{"", "evil", Engine(program)} {
		for _, got := range [][]diagnostic.Result{PlanWith(context.Background(), writeModule(t, crossModule), s, engine), Verify(context.Background(), writeModule(t, crossModule), s, engine)} {
			if len(got) != 1 || got[0].Status != diagnostic.Error || got[0].Code != "engine" {
				t.Errorf("engine %q: %v", engine, got)
			}
		}
	}
	if _, err := os.Stat(marker); err == nil {
		t.Error("an unknown engine was started")
	}
}

func TestPlanWithTofu(t *testing.T) {
	dir := writeModule(t, crossModule)
	fakeEngine(t, Tofu, "pass", "error")
	s := contract.Suite{Cases: []contract.Case{{Variable: "key", Value: cty.StringVal("x"), Accept: true}}}
	if got := PlanWith(context.Background(), dir, s, Tofu); len(got) != 1 || got[0].Status != diagnostic.Pass {
		t.Fatalf("got %v", got)
	}
	// OpenTofu would read this file instead of main.tf; the offline checks would not.
	if err := os.WriteFile(filepath.Join(dir, "main.tofu"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := PlanWith(context.Background(), dir, s, Tofu); len(got) != 1 || got[0].Code != "isolation" {
		t.Fatalf("a different module was tested: %v", got)
	}
}

func TestPlanRejectsUndeclaredGiven(t *testing.T) {
	fakeEngine(t, Terraform, "pass", "pass") // the engine only warns
	s := contract.Suite{Cases: []contract.Case{{Variable: "key", Value: cty.StringVal("x"), Accept: true, Given: map[string]cty.Value{"nope": cty.StringVal("secret")}}}}
	got := Plan(context.Background(), writeModule(t, crossModule), s)
	if len(got) != 1 || got[0].Code != "given" || got[0].Status != diagnostic.Error || strings.Contains(got[0].Message, "secret") {
		t.Fatalf("got %v", got)
	}
}

func TestParseTofuEvents(t *testing.T) {
	run := func(i int, status string) string {
		return strings.Replace(eventRun(i, status), `"progress":"complete",`, "", 1)
	}
	got, ok := parseResults([]byte(run(1, "pass")+run(2, "error")+summary("error", 1, 0, 1, 0)), 2)
	if !ok || got[0].Status != diagnostic.Pass || got[1].Status != diagnostic.Error {
		t.Fatalf("got %v %v", got, ok)
	}
	starting := strings.Replace(eventRun(1, "pass"), "complete", "starting", 1)
	for _, bad := range []string{
		run(1, "") + summary("pass", 1, 0, 0, 0),
		run(1, "pending") + summary("pass", 1, 0, 0, 0),
		run(1, "pass") + run(1, "pass") + summary("pass", 1, 0, 0, 0),
		run(1, "pass") + summary("fail", 0, 1, 0, 0),
		starting + summary("pass", 1, 0, 0, 0),
	} {
		if _, ok := parseResults([]byte(bad), 1); ok {
			t.Errorf("accepted invalid protocol: %s", bad)
		}
	}
}

func TestGenerateGiven(t *testing.T) {
	c := contract.Case{Variable: "key", Value: cty.StringVal("x"), Accept: true, Given: map[string]cty.Value{"zone": cty.NumberIntVal(1), "mode": cty.StringVal("${b}"), "alpha": cty.NullVal(cty.DynamicPseudoType)}}
	b, err := Generate(contract.Suite{Cases: []contract.Case{c}})
	if err != nil {
		t.Fatal(err)
	}
	want := "run \"case_1\" {\n  command = plan\n  variables {\n    key   = \"x\"\n    alpha = null\n    mode  = \"$${b}\"\n    zone  = 1\n  }\n}\n\n"
	if string(b) != want {
		t.Fatalf("got\n%s", b)
	}
	for name, value := range map[string]cty.Value{"key": cty.StringVal("secret"), "not a name": cty.StringVal("secret"), "mode": cty.UnknownVal(cty.String)} {
		c.Given = map[string]cty.Value{name: value}
		if _, err := Generate(contract.Suite{Cases: []contract.Case{c}}); err == nil || strings.Contains(err.Error(), "secret") {
			t.Errorf("given %q: %v", name, err)
		}
	}
}

// Real engines decide what the offline evaluator must answer. The module uses
// only terraform_data, which is built in.
func TestVerifyRealEngines(t *testing.T) {
	str := cty.StringVal
	var cases []contract.Case
	for _, value := range []string{"arn:1", "x", ""} {
		for _, mode := range []cty.Value{cty.NilVal, str("a"), str("b")} {
			c := contract.Case{Variable: "key", Value: str(value), Accept: true}
			if mode != cty.NilVal {
				c.Given = map[string]cty.Value{"mode": mode}
			}
			cases = append(cases, c)
		}
	}
	for _, engine := range []Engine{Terraform, Tofu} {
		t.Run(string(engine), func(t *testing.T) {
			got := Verify(context.Background(), writeModule(t, crossModule), contract.Suite{Cases: cases}, engine)
			if len(got) == 1 && got[0].Code == "init" {
				t.Skip("no standalone binary on PATH")
			}
			if len(got) != len(cases) || diagnostic.ExitCode(got) != 0 {
				t.Fatalf("got %v", got)
			}
		})
	}
}

const requiredModule = `variable "size" {
  type    = number
  default = 3
  validation {
    condition     = var.size > 1
    error_message = "m"
  }
}
variable "l" {
  type = list(string)
  validation {
    condition     = length(var.l) > 0
    error_message = "m"
  }
}
variable "none" { default = null }
`

func requiredCases() (lacks, given, tests contract.Case) {
	list := cty.TupleVal([]cty.Value{cty.StringVal("secret")})
	lacks = contract.Case{Variable: "size", Value: cty.NumberIntVal(271828), Accept: true}
	given = contract.Case{Variable: "size", Value: cty.NumberIntVal(5), Accept: true, Given: map[string]cty.Value{"l": list}}
	tests = contract.Case{Variable: "l", Value: list, Accept: true}
	return lacks, given, tests
}

func statuses(rs []diagnostic.Result) string {
	var out []string
	for _, r := range rs {
		out = append(out, string(r.Status)+" "+r.Code)
	}
	return strings.Join(out, ", ")
}

// The statuses are those v0.1.1 gave with Terraform 1.14.6. PATH is empty, so
// starting an engine would report a failed initialization instead.
func TestPlanNamesMissingInputsBeforeStarting(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	lacks, given, _ := requiredCases()
	for _, engine := range []Engine{Terraform, Tofu} {
		got := PlanWith(context.Background(), writeModule(t, requiredModule), contract.Suite{Cases: []contract.Case{lacks, given, lacks}}, engine)
		if s := statuses(got); s != "ERROR native_error, UNKNOWN native_skip, UNKNOWN native_skip" || diagnostic.ExitCode(got) != 1 {
			t.Fatal(s)
		}
		want := engine.title() + " needs a value for each variable without a default. Add under given: l."
		if got[0].Message != want || got[2].Message != want || strings.Contains(got[1].Message, "given") {
			t.Errorf("%v", got)
		}
	}
	got := Plan(context.Background(), writeModule(t, requiredModule), contract.Suite{Cases: []contract.Case{given}})
	if len(got) != 1 || got[0].Code != "init" {
		t.Errorf("a complete case must reach the engine: %v", got)
	}
}

// Earlier cases still run, so their results are not lost.
func TestPlanExplainsALaterMissingInput(t *testing.T) {
	lacks, given, tests := requiredCases()
	run := func(cases []contract.Case, counts string, states ...string) []diagnostic.Result {
		bin := t.TempDir()
		script := "#!/bin/sh\n[ \"$1\" = init ] && exit 0\ncat <<'EOF'\n"
		for i, s := range states {
			script += eventRun(i+1, s)
		}
		if err := os.WriteFile(filepath.Join(bin, "terraform"), []byte(script+counts+"EOF\nexit 1\n"), 0o700); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", bin+":/bin:/usr/bin")
		return Plan(context.Background(), writeModule(t, requiredModule), contract.Suite{Cases: cases})
	}
	got := run([]contract.Case{tests, lacks, given}, summary("error", 1, 0, 1, 1), "pass", "error", "skip")
	if s := statuses(got); s != "PASS match, ERROR native_error, UNKNOWN native_skip" {
		t.Fatal(s)
	}
	if !strings.Contains(got[1].Message, "given: l.") || strings.Contains(got[2].Message, "given") {
		t.Errorf("%v", got)
	}
	// An engine that plans without the value keeps its verdict.
	got = run([]contract.Case{tests, lacks, given}, summary("error", 2, 0, 1, 0), "pass", "pass", "error")
	if s := statuses(got); s != "PASS match, PASS match, ERROR native_error" || got[1].Message != "Native plan matched the expected outcome." || got[2].Message != "Native plan could not be evaluated." {
		t.Errorf("%v", got)
	}
}

func TestVerifyNamesMissingInputs(t *testing.T) {
	lacks, given, _ := requiredCases()
	bad := contract.Case{Variable: "size", Value: cty.NumberIntVal(5), Accept: true, Given: map[string]cty.Value{"none": cty.True}}
	t.Setenv("PATH", t.TempDir())
	got := Verify(context.Background(), writeModule(t, requiredModule), contract.Suite{Cases: []contract.Case{lacks, bad}}, Tofu)
	if statuses(got) != "UNKNOWN engine, UNKNOWN engine" || !strings.Contains(got[0].Message, "offline accepts this value; not run: OpenTofu needs a value") || !strings.HasSuffix(got[0].Message, "given: l.") {
		t.Fatalf("%v", got)
	}
	fakeEngine(t, Terraform, "pass", "fail")
	got = Verify(context.Background(), writeModule(t, requiredModule), contract.Suite{Cases: []contract.Case{lacks, given}}, Terraform)
	if statuses(got) != "UNKNOWN engine, PASS agree" {
		t.Errorf("%v", got)
	}
	for _, r := range got {
		if strings.Contains(r.Message, "271828") || strings.Contains(r.Message, "secret") {
			t.Errorf("a value is in %q", r.Message)
		}
	}
	// What the offline check refuses keeps its own explanation.
	refused := contract.Case{Variable: "size", Value: cty.NumberIntVal(5), Accept: true, Given: map[string]cty.Value{"mode": cty.StringVal("zz")}}
	module := requiredModule + "variable \"mode\" {\n  default = \"a\"\n  validation {\n    condition     = var.mode == \"a\"\n    error_message = \"m\"\n  }\n}\n"
	got = Verify(context.Background(), writeModule(t, module), contract.Suite{Cases: []contract.Case{refused}}, Terraform)
	if statuses(got) != "ERROR given" {
		t.Errorf("%v", got)
	}
}

// The premise of MissingInputs: an engine stops although nothing reads l.
func TestRealEnginesNeedEveryRequiredInput(t *testing.T) {
	lacks, _, _ := requiredCases()
	src, err := Generate(contract.Suite{Cases: []contract.Case{lacks}})
	if err != nil {
		t.Fatal(err)
	}
	for _, engine := range []Engine{Terraform, Tofu} {
		t.Run(string(engine), func(t *testing.T) {
			box, issues := isolate(writeModule(t, "variable \"size\" {}\nvariable \"l\" {}\n"), contract.Suite{Cases: []contract.Case{lacks}}, engine)
			if box == nil {
				t.Fatal(issues)
			}
			defer box.remove()
			if len(box.init(t.Context())) > 0 {
				t.Skip("no standalone binary on PATH")
			}
			if got := box.test(t.Context(), src, 1); statuses(got) != "ERROR native_error" {
				t.Errorf("%v", got)
			}
		})
	}
}

// An older engine fails such a rule whatever the run expects.
func TestVerifyNamesOlderEnginesAsACause(t *testing.T) {
	const module = `variable "x" {
  type    = string
  default = null
  validation {
    condition     = var.x == null || length(var.x) > 3
    error_message = "m"
  }
}
`
	null := contract.Case{Variable: "x", Value: cty.NullVal(cty.DynamicPseudoType), Accept: true}
	plain := contract.Case{Variable: "x", Value: cty.StringVal("secret"), Accept: true}
	fakeEngine(t, Tofu, "error", "error")
	got := Verify(context.Background(), writeModule(t, module), contract.Suite{Cases: []contract.Case{null, plain}}, Tofu)
	if statuses(got) != "UNKNOWN engine, UNKNOWN engine" {
		t.Fatal(got)
	}
	for _, want := range []string{"tofu could not run it either way", "Possible cause", "before Terraform 1.12 and OpenTofu 1.10", "--older-engines"} {
		if !strings.Contains(got[0].Message, want) {
			t.Errorf("no %q in %q", want, got[0].Message)
		}
	}
	if strings.Contains(got[1].Message, "cause") || strings.Contains(got[1].Message, "secret") {
		t.Errorf("this case holds on every engine, so the cause is another: %q", got[1].Message)
	}
	fakeEngine(t, Tofu, "pass", "error")
	if got := Verify(context.Background(), writeModule(t, module), contract.Suite{Cases: []contract.Case{null}}, Tofu); statuses(got) != "PASS agree" {
		t.Errorf("a current engine agrees: %v", got)
	}
}

// The file name is the one contract.Load gives, also where taking out ".." as text
// would name another file.
func TestVerifyNamesTheFileThatWasJudged(t *testing.T) {
	fakeEngine(t, Terraform, "pass", "fail")
	src := "variable \"x\" {\n  type = string\n  validation {\n    condition = %s\n    error_message = \"m\"\n  }\n}\n"
	suite := contract.Suite{Cases: []contract.Case{{Variable: "x", Value: cty.StringVal("a"), Accept: true}}}
	for condition, code := range map[string]string{
		`var.x == "a"`:                   "agree",
		`can(regex(timestamp(), var.x))`: "pattern",
	} {
		t.Chdir(t.TempDir())
		if err := os.MkdirAll("real/tests", 0o700); err != nil {
			t.Fatal(err)
		}
		for _, file := range []string{"main.tf", "real/main.tf"} {
			if err := os.WriteFile(file, fmt.Appendf(nil, src, condition), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.Symlink("real/tests", "tests"); err != nil {
			t.Skip(err)
		}
		for _, dir := range []string{"tests/..", "real", "./real/"} {
			r := Verify(t.Context(), dir, suite, Terraform)[0]
			if r.Range.Filename != "real/main.tf" || r.Code != code {
				t.Errorf("%s in %s: %v", condition, dir, r)
			}
		}
	}
}
