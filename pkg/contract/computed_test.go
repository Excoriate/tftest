package contract

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"
	"go.yaml.in/yaml/v3"
)

// unknownInputs declares one input per kind of unknown value. The caller side
// builds the same values from terraform_data, which needs no provider download.
const unknownInputs = `
variable "u" { type = string }
variable "n" { type = string }
variable "p" { type = string }
variable "ub" { type = bool }
variable "num" { type = number }
variable "uo" { type = object({ a = string }) }
variable "ul" { type = list(string) }
variable "ul2" { type = list(bool) }
variable "um" { type = map(string) }
variable "dyn" { type = any }
variable "rn" { type = number }
variable "rl" { type = list(string) }
variable "el" { type = list(string) }
variable "rm" { type = map(string) }
variable "u2" {
  type     = string
  nullable = false
}
`

const unknownCaller = `
resource "terraform_data" "up" {}
resource "terraform_data" "dyn" { input = terraform_data.up.id }
module "m" {
  source = "./m"
  u      = terraform_data.dyn.output
  n      = terraform_data.up.id
  p      = "x-${terraform_data.dyn.output}"
  ub     = terraform_data.dyn.output
  num    = terraform_data.dyn.output
  uo     = jsondecode(terraform_data.dyn.output)
  ul     = jsondecode(terraform_data.dyn.output)
  ul2    = jsondecode(terraform_data.dyn.output)
  um     = jsondecode(terraform_data.dyn.output)
  dyn    = jsondecode(terraform_data.dyn.output)
  u2     = terraform_data.dyn.output
  rn     = terraform_data.up.id == "x" ? 1 : 2
  rl     = terraform_data.up.id == "x" ? tolist(["a"]) : tolist(["a", "b"])
  el     = terraform_data.up.id == "x" ? tolist(["a", "b"]) : tolist(["c", "d"])
  rm     = terraform_data.up.id == "x" ? tomap({ a = "x" }) : tomap({ b = "y" })
}
output "r" { value = module.m.r }
`

func unknownValues() map[string]cty.Value {
	text := cty.UnknownVal(cty.String)
	refine := func(ty cty.Type) *cty.RefinementBuilder { return cty.UnknownVal(ty).Refine().NotNull() }
	return map[string]cty.Value{
		"rn": refine(cty.Number).NumberRangeInclusive(cty.NumberIntVal(1), cty.NumberIntVal(2)).NewValue(),
		"rl": refine(cty.List(cty.String)).CollectionLengthLowerBound(1).CollectionLengthUpperBound(2).NewValue(),
		"el": refine(cty.List(cty.String)).CollectionLength(2).NewValue(),
		"rm": refine(cty.Map(cty.String)).CollectionLength(1).NewValue(),
		"u":  text, "n": text.RefineNotNull(), "u2": text, "p": text.Refine().NotNull().StringPrefixFull("x-").NewValue(),
		"ub": cty.UnknownVal(cty.Bool), "num": cty.UnknownVal(cty.Number), "uo": cty.UnknownVal(cty.Object(map[string]cty.Type{"a": cty.String})),
		"ul": cty.UnknownVal(cty.List(cty.String)), "ul2": cty.UnknownVal(cty.List(cty.Bool)), "um": cty.UnknownVal(cty.Map(cty.String)), "dyn": cty.DynamicVal,
	}
}

// planUnknown runs a plan of files in a fresh directory.
func planUnknown(t *testing.T, engine, caller, module string) (dir, output string, passed bool) {
	t.Helper()
	dir = t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "m"), 0o700); err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{"main.tf": caller, "m/main.tf": module} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	run := func(args ...string) (string, error) {
		cmd := engineCommand(t, engine, args...)
		cmd.Dir, cmd.Env = dir, append(os.Environ(), "CHECKPOINT_DISABLE=1")
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	if out, err := run("init", "-input=false", "-no-color"); err != nil {
		return dir, out, false
	}
	out, err := run("plan", "-input=false", "-no-color", "-out=p")
	return dir, out, err == nil
}

// unknownRecord is what one engine family does with an expression in a plan.
type unknownRecord struct{ now, earlier, expr string }

func unknownRecords(t *testing.T) []unknownRecord {
	t.Helper()
	var out []unknownRecord
	for _, name := range []string{"expressions.tsv", "refinements.tsv", "functions.tsv"} {
		src, err := os.ReadFile(filepath.Join("testdata/computed", name))
		if err != nil {
			t.Fatal(err)
		}
		for _, line := range strings.Split(strings.TrimSpace(string(src)), "\n")[1:] {
			f := strings.SplitN(line, "\t", 3)
			out = append(out, unknownRecord{f[0], f[1], f[2]})
		}
	}
	return out
}

func TestUnknownValuesRecordedAnswers(t *testing.T) {
	records := unknownRecords(t)
	src := unknownInputs + "locals {\n"
	for i, r := range records {
		src += fmt.Sprintf("  e%d = (%s)\n", i, r.expr)
	}
	m, issues := Parse("main.tf", []byte(src+"}\n"))
	if len(issues) != 0 {
		t.Fatal(issues)
	}
	logic := newTimingLogic()
	current, earlier := logic.module(m, true), logic.module(m, false)
	for i, r := range records {
		for _, version := range []struct {
			name string
			m    *Module
			want string
		}{{"current", current, r.now}, {"earlier", earlier, r.earlier}} {
			expr := version.m.Locals[fmt.Sprintf("e%d", i)]
			if !canRead(m, []hclsyntax.Expression{expr}, nil, nil) {
				t.Fatalf("%s is not supported", r.expr)
			}
			x, ok := timingView{module: version.m, logic: logic}.value(expr, unknownValues())
			got := "waits"
			if !ok {
				got = "failed"
			} else if x.IsWhollyKnown() {
				got = "settled"
			}
			if got != version.want {
				t.Errorf("%s: %s logic gives %s, recorded %s", r.expr, version.name, got, version.want)
			}
		}
	}
}

// computedFixture is one module, the caller that computes one part of an input,
// and whether plan passes. Unless a rule is n/a, the final value breaks it, so a
// passing plan proves that the rule waited.
type computedFixture struct {
	Name, Module, Suite, Caller string
	Input, Meta                 string
	Want                        Timing
	CallerDecides               bool `yaml:"caller_decides"`
	Now, Earlier                string
	Later                       string // with newer Unicode tables, where that differs
}

func computedFixtures(t *testing.T) []computedFixture {
	t.Helper()
	var out []computedFixture
	for _, name := range []string{"fixtures.yaml", "refinements.yaml", "review.yaml"} {
		src, err := os.ReadFile(filepath.Join("testdata/computed", name))
		if err != nil {
			t.Fatal(err)
		}
		var some []computedFixture
		if err := yaml.Unmarshal(src, &some); err != nil {
			t.Fatal(err)
		}
		out = append(out, some...)
	}
	return out
}

func TestComputedInputsFixtures(t *testing.T) {
	for _, f := range computedFixtures(t) {
		t.Run(f.Name, func(t *testing.T) {
			m, issues := Parse("main.tf", []byte(f.Module))
			s, err := ParseSuite([]byte(f.Suite))
			if len(issues) != 0 || err != nil {
				t.Fatal(issues, err)
			}
			found := false
			for _, r := range ComputedInputs(m, s) {
				if r.Input != f.Input || r.Meta != f.Meta {
					continue
				}
				found = true
				if r.Timing != f.Want || r.CallerDecides != f.CallerDecides {
					t.Errorf("got %s, caller decides %t; want %s, %t", r.Timing, r.CallerDecides, f.Want, f.CallerDecides)
				}
				for _, plan := range []string{f.Now, f.Earlier} {
					if contradicts(r, plan == "passes") {
						t.Errorf("%s, but plan %s", r.Timing, plan)
					}
				}
			}
			if !found {
				t.Errorf("no answer for %s %s", f.Input, f.Meta)
			}
		})
	}
}

// contradicts reports a decided answer that the plan disproves.
func contradicts(r InputTiming, passes bool) bool {
	switch r.Timing {
	case TimingPlan:
		return passes == (r.Meta == "")
	case TimingMustBeKnown:
		return passes
	}
	return false
}

// A function added to the evaluator says nothing about its unknown result until
// somebody measures what the engines say.
func TestEveryFunctionIsMeasured(t *testing.T) {
	src, err := os.ReadFile("testdata/computed/functions.tsv")
	if err != nil {
		t.Fatal(err)
	}
	for name := range newTimingLogic().functions {
		if !strings.Contains(string(src), "\t"+name+"(") {
			t.Errorf("no row for %s in functions.tsv", name)
		}
	}
}

// Every recorded question about one plain unknown input, asked through a module:
// TestComputedInputsMatchEngines compares the same rows with the engines.
func TestComputedInputsAgreeWithRecords(t *testing.T) {
	values := map[string]cty.Value{
		"u": cty.StringVal("a"), "ub": cty.True, "num": cty.NumberIntVal(3),
		"ul": cty.ListVal([]cty.Value{cty.StringVal("a")}), "ul2": cty.ListVal([]cty.Value{cty.True}),
		"um": cty.MapVal(map[string]cty.Value{"a": cty.StringVal("b")}), "uo": cty.ObjectVal(map[string]cty.Value{"a": cty.StringVal("b")}),
	}
	declaration := map[string]string{"u": "string", "ub": "bool", "num": "number", "ul": "list(string)", "ul2": "list(bool)", "um": "map(string)", "uo": "object({ a = string })"}
	asked := 0
	for _, r := range unknownRecords(t) {
		m, issues := Parse("e.tf", []byte("locals { e = ("+r.expr+") }\n"))
		if len(issues) != 0 {
			t.Fatal(issues)
		}
		vars, _, _ := references(m, []hclsyntax.Expression{m.Locals["e"]})
		for name, value := range values {
			if len(vars) != 1 || !vars[name] {
				continue
			}
			module := fmt.Sprintf("variable %q { type = %s }\nresource \"terraform_data\" \"x\" { count = (%s) ? 1 : 0 }\n", name, declaration[name], r.expr)
			m, issues := Parse("main.tf", []byte(module))
			if len(issues) != 0 {
				t.Fatal(issues)
			}
			for _, answer := range ComputedInputs(m, Suite{Cases: []Case{{Variable: name, Value: value, Accept: true}}}) {
				if answer.Input != "var."+name || answer.Timing == TimingUndecided {
					continue
				}
				asked++
				for _, record := range []string{r.now, r.earlier} {
					if contradicts(answer, record == "settled") {
						t.Errorf("count = (%s) ? 1 : 0 says %s, but the engines: %s", r.expr, answer.Timing, record)
					}
				}
			}
		}
	}
	if asked < 60 {
		t.Errorf("only %d decided answers; the rows no longer reach ComputedInputs", asked)
	}
}

// Any number a suite or module may hold can become a size or a range.
func TestComputedInputsNumberLimits(t *testing.T) {
	numbers := []string{
		"0", "-1", "0.5", "1e-1000", "-1e-1000", "1e1000", "-1e1000", "1e200", "1e20", "-1e20",
		"1023", "1024", "1025", "65534", "65535", "65536", "65537", "1048576", "2147483647", "2147483648", "4294967296",
		"9007199254740993", "9223372036854775806", "9223372036854775807", "9223372036854775808", "-9223372036854775808", "-9223372036854775809", "18446744073709551616",
	}
	shapes := []string{"%[1]s < %[2]s ? 1 : 0", "%[1]s == %[2]s ? 1 : 0", "%[1]s > %[2]s ? 1 : 0", "alltrue([for i in [%[2]s] : %[1]s < i]) ? 1 : 0", "%[1]s > %[2]s && %[1]s < 10 ? 1 : 0"}
	// Every number meets the first shape. The others are tried beside the sizes at
	// which the analysis itself changes, since they reach the same limits.
	thresholds := map[string]bool{"1023": true, "1024": true, "1025": true, "65535": true, "65536": true, "65537": true, "9223372036854775807": true, "9223372036854775808": true}
	inputs := map[string]struct{ kind, size, value string }{
		"text": {"string", "length(var.x)", "abc"}, "number": {"number", "var.x", "3"}, "list": {"list(string)", "length(var.x)", "[abc]"},
		"set": {"set(string)", "length(var.x)", "[abc]"}, "map": {"map(string)", "length(var.x)", "{a: abc}"}, "any": {"any", "length(var.x)", "abc"},
	}
	for name, in := range inputs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			suite, err := ParseSuite([]byte("variables: {x: {accept: [" + in.value + "]}}"))
			if err != nil {
				t.Fatal(err)
			}
			for _, n := range numbers {
				for i, shape := range shapes {
					if i > 0 && !thresholds[n] {
						continue
					}
					count := fmt.Sprintf(shape, in.size, n)
					m, issues := Parse("main.tf", []byte("variable \"x\" { type = "+in.kind+" }\nresource \"terraform_data\" \"r\" { count = "+count+" }\n"))
					if len(issues) != 0 {
						t.Fatal(count, issues)
					}
					start := time.Now()
					for _, r := range ComputedInputs(m, suite) {
						// A caller can always hold a number, text or collection far on one
						// side of a limit, so nothing here fails for every caller.
						if r.Input == "var.x" && r.Timing == TimingMustBeKnown {
							t.Errorf("count = %s: %s", count, r.Timing)
						}
					}
					if took := time.Since(start); took > 5*time.Second {
						t.Errorf("count = %s took %s", count, took)
					}
				}
			}
		})
	}
}

// Set TFTEST_COMPUTED_ENGINES to a list of paths, separated as PATH is, to compare
// with more versions.
func TestComputedInputsMatchEngines(t *testing.T) {
	for _, engine := range append([]string{"terraform", "tofu"}, filepath.SplitList(os.Getenv("TFTEST_COMPUTED_ENGINES"))...) {
		t.Run(engine, func(t *testing.T) {
			if engineCommand(t, engine, "version").Run() != nil {
				t.Skip("not available")
			}
			t.Parallel()
			records := unknownRecords(t)
			module := unknownInputs + "output \"r\" {\n  value = [\n    var.ub && false,\n    length(\"क्त\") == 1,\n"
			for _, r := range records {
				module += "    (" + r.expr + "),\n"
			}
			dir, out, passed := planUnknown(t, engine, unknownCaller, module+"  ]\n}\n")
			if !passed {
				t.Fatal(out)
			}
			show := engineCommand(t, engine, "show", "-json", "p")
			show.Dir = dir
			text, err := show.Output()
			if err != nil {
				t.Fatal(err)
			}
			var plan struct {
				Outputs map[string]struct {
					After   []any
					Unknown []any `json:"after_unknown"`
				} `json:"output_changes"`
			}
			if err := json.Unmarshal(text, &plan); err != nil {
				t.Fatal(err)
			}
			after, unknown := plan.Outputs["r"].After, plan.Outputs["r"].Unknown
			if len(unknown) != len(records)+2 || len(after) < 2 {
				t.Fatalf("%d answers for %d expressions", len(unknown), len(records)+2)
			}
			earlier, laterUnicode := unknown[0] == true, after[1] == true
			for i, r := range records {
				want, got := r.now, "settled"
				if earlier {
					want = r.earlier
				}
				if unknown[i+2] == true {
					got = "waits"
				}
				if got != want {
					t.Errorf("%s: %s, recorded %s", r.expr, got, want)
				}
			}
			for _, f := range computedFixtures(t) {
				caller := "resource \"terraform_data\" \"up\" {}\nresource \"terraform_data\" \"dyn\" { input = terraform_data.up.id }\nmodule \"m\" {\n  source = \"./m\"\n" + f.Caller + "}\n"
				_, out, passed := planUnknown(t, engine, caller, f.Module)
				want := f.Now
				if earlier {
					want = f.Earlier
				}
				if laterUnicode && f.Later != "" {
					want = f.Later
				}
				if passed != (want == "passes") {
					t.Errorf("%s: plan passed %t, recorded %s\n%s", f.Name, passed, want, out)
				}
				refused := strings.Contains(out, "Invalid "+f.Meta+" argument") || strings.Contains(out, "Invalid "+f.Meta+" set argument")
				if !passed && f.Meta != "" && !refused {
					t.Errorf("%s: plan failed for another reason\n%s", f.Name, out)
				}
				t.Logf("%-28s %-9s passed=%t", f.Name, engine, passed)
			}
		})
	}
}

// Values from separate cases need not go together, so the module's other rules
// must accept them before one case can stand in for a missing input.
func TestComputedInputsOtherInputs(t *testing.T) {
	const module = `variable "size" { type = number }
variable "mode" {
  type = string
  validation {
    condition     = %s
    error_message = "x"
  }
}
resource "x" "y" { count = var.mode == "a" ? var.size : 0 }`
	size := Case{Variable: "size", Value: cty.NumberIntVal(1), Accept: true}
	mode := func(v string) Case { return Case{Variable: "mode", Value: cty.StringVal(v), Accept: true} }
	given := size
	given.Given = map[string]cty.Value{"mode": cty.StringVal("a")}
	for name, tt := range map[string]struct {
		rule  string
		cases []Case
		want  Timing
	}{
		"no case for the other input": {`var.mode != ""`, []Case{size}, TimingUndecided},
		"first accepted case":         {`var.mode != ""`, []Case{size, mode("a"), mode("b")}, TimingMustBeKnown},
		"not a later case":            {`var.mode != ""`, []Case{size, mode("b"), mode("a")}, TimingPlan},
		"given value wins":            {`var.mode != ""`, []Case{given, mode("b")}, TimingMustBeKnown},
		"rejected combination":        {`var.mode != "a" || var.size > 5`, []Case{size, mode("a")}, TimingUndecided},
		"rule that cannot be checked": {`var.mode != "" && can(tonumber(var.size))`, []Case{size, mode("a")}, TimingUndecided},
	} {
		t.Run(name, func(t *testing.T) {
			m, issues := Parse("main.tf", fmt.Appendf(nil, module, tt.rule))
			if len(issues) != 0 {
				t.Fatal(issues)
			}
			found := false
			for _, r := range ComputedInputs(m, Suite{Cases: tt.cases}) {
				if r.Input != "var.size" || r.Meta == "" {
					continue
				}
				found = true
				if r.Timing != tt.want {
					t.Errorf("got %s, want %s", r.Timing, tt.want)
				}
			}
			if !found {
				t.Error("no answer")
			}
		})
	}
}

// OlderFails names a direction only if every difference that was found goes that way.
func TestDirectionOfAnEngineDifference(t *testing.T) {
	x := func(v string) Case { return Case{Variable: "x", Value: cty.StringVal(v), Accept: true} }
	first, second, null, one := x("a"), x("a"), x("a"), x("1")
	first.Given, second.Given, null.Given, one.Given = given("y", cty.True), given("y", cty.False), given("y", cty.NullVal(cty.Bool)), given("y", cty.NullVal(cty.Bool))
	for _, tt := range []struct {
		name, count string
		cases       []Case
		want        Timing
		older       bool
	}{
		{"newer engines settle it", `true || var.x == "b" ? 1 : 0`, []Case{x("a")}, TimingEngineDependent, true},
		{"older engines fail for the value itself", `var.y == null || var.y ? length([var.x]) : 0`, []Case{null}, TimingEngineDependent, true},
		{"and newer ones cannot settle the count either", `var.y == null || var.y ? var.x : 0`, []Case{one}, TimingMustBeKnown, false},
		{"older engines settle it", `try(var.x != "" || [][0], false) ? 1 : 0`, []Case{x("a")}, TimingEngineDependent, false},
		{"both ways, by the case", `(var.y ? true || var.x == "b" : try(var.x != "" || [][0], false)) ? 1 : 0`, []Case{first, second}, TimingEngineDependent, false},
		{"one of them alone", `(var.y ? true || var.x == "b" : try(var.x != "" || [][0], false)) ? 1 : 0`, []Case{first}, TimingEngineDependent, true},
	} {
		m := parsed(t, "variable \"x\" { type = string }\nvariable \"y\" { type = bool }\nresource \"r\" \"r\" { count = "+tt.count+" }\n")
		for _, cases := range [][]Case{tt.cases, {tt.cases[len(tt.cases)-1], tt.cases[0]}} {
			got := slices.DeleteFunc(ComputedInputs(m, Suite{Cases: cases}), func(r InputTiming) bool { return r.Input != "var.x" })
			if len(got) != 1 || got[0].Timing != tt.want || got[0].OlderFails != tt.older {
				t.Errorf("%s: %+v", tt.name, got)
			}
		}
	}
	guard := parsed(t, declare("x", "string", "", `var.x == null || length(var.x) > 0`))
	got := ComputedInputs(guard, Suite{Cases: []Case{{Variable: "x", Value: cty.NullVal(cty.String), Accept: true}}})
	if len(got) != 1 || got[0].Timing != TimingEngineDependent || !got[0].OlderFails {
		t.Errorf("a rule that older engines fail for the value itself: %+v", got)
	}
}

// A message has inputs of its own, which can be missing or go wrong together.
func TestComputedInputsOtherMessages(t *testing.T) {
	rule := func(condition, message string) string {
		return strings.Replace(declare("x", "string", "", condition), `"private text"`, message, 1)
	}
	const z, sum = "variable \"z\" { type = string }\n", "resource \"r\" \"r\" { count = length(\"${var.x}${var.z}\") }\n"
	a, null := Case{Variable: "x", Value: cty.StringVal("a"), Accept: true}, Case{Variable: "z", Value: cty.NullVal(cty.String), Accept: true}
	b := Case{Variable: "z", Value: cty.StringVal("b"), Accept: true}
	for _, tt := range []struct {
		name, src string
		cases     []Case
		meta      string
		want      Timing
	}{
		{"nobody knows the text, which x does not change", rule("length(var.x) != null", `"v ${var.z}"`) + z, []Case{a}, "", TimingPlan},
		{"nobody knows the text, and x decides", rule(`var.x != ""`, `"v ${var.z}"`) + z, []Case{a}, "", TimingCanWait},
		{"two cases go together", rule(`var.x != ""`, `"v ${var.z}"`) + z + sum, []Case{a, b}, metaCount, TimingMustBeKnown},
		{"two cases whose message fails", rule(`var.x != ""`, `"v ${var.z}"`) + z + strings.Replace(sum, `"${var.x}${var.z}"`, `var.z == null ? var.x : "b"`, 1), []Case{a, null}, metaCount, TimingUndecided},
	} {
		found := false
		for _, r := range ComputedInputs(parsed(t, tt.src), Suite{Cases: tt.cases}) {
			if r.Input != "var.x" || r.Meta != tt.meta {
				continue
			}
			found = true
			if r.Timing != tt.want {
				t.Errorf("%s: %s, want %s", tt.name, r.Timing, tt.want)
			}
		}
		if !found {
			t.Errorf("%s: no answer", tt.name)
		}
	}
}

func TestComputedInputsHidesCaseKeys(t *testing.T) {
	m, issues := Parse("main.tf", []byte(`variable "d" { type = any }
variable "tags" { type = map(string) }
resource "x" "y" { for_each = merge(var.d, var.tags) }
resource "x" "z" { for_each = var.d }
resource "x" "w" { for_each = var.tags }`))
	if len(issues) != 0 {
		t.Fatal(issues)
	}
	secret := cty.ObjectVal(map[string]cty.Value{"hunter2": cty.StringVal("v")})
	got := ComputedInputs(m, Suite{Cases: []Case{{Variable: "d", Value: secret, Accept: true}, {Variable: "tags", Value: secret, Accept: true}}})
	inputs := map[string]Timing{}
	for _, r := range got {
		if strings.Contains(fmt.Sprintf("%+v", r), "hunter2") {
			t.Errorf("case key in %+v", r)
		}
		if r.Where.Start.Line == 3 && r.Timing != TimingUndecided {
			t.Errorf("claim about an unsupported function: %+v", r)
		}
		if r.Where.Start.Line != 3 {
			inputs[r.Input] = r.Timing
		}
	}
	want := map[string]Timing{"var.d": TimingMustBeKnown, "var.d[*]": TimingPlan, "var.tags": TimingMustBeKnown, "var.tags[*]": TimingPlan}
	if fmt.Sprint(inputs) != fmt.Sprint(want) {
		t.Errorf("got %v, want %v", inputs, want)
	}
}

// Every input here is one the engines refuse, or one this package cannot check,
// so any decided answer would be a guess.
func TestComputedInputsMakesNoClaim(t *testing.T) {
	for name, tt := range map[string]struct {
		module string
		c      Case
	}{
		"sensitive for_each":  {`variable "v" { sensitive = true }` + "\n" + `resource "x" "y" { for_each = var.v }`, Case{Value: cty.MapValEmpty(cty.String)}},
		"ephemeral count":     {`variable "v" { ephemeral = true }` + "\n" + `resource "x" "y" { count = var.v }`, Case{Value: cty.Zero}},
		"negative count":      {`variable "v" { type = number }` + "\n" + `resource "x" "y" { count = var.v }`, Case{Value: cty.NumberIntVal(-1)}},
		"list for_each":       {`variable "v" { type = list(string) }` + "\n" + `resource "x" "y" { for_each = var.v }`, Case{Value: cty.ListValEmpty(cty.String)}},
		"both arguments":      {`variable "v" { type = map(string) }` + "\nresource \"x\" \"y\" {\ncount = 1\nfor_each = var.v\n}", Case{Value: cty.MapValEmpty(cty.String)}},
		"misfit value":        {`variable "v" { type = number }` + "\n" + `resource "x" "y" { count = var.v }`, Case{Value: cty.StringVal("x")}},
		"other input missing": {"variable \"v\" { type = number }\nvariable \"o\" { type = number }\nresource \"x\" \"y\" { count = var.o > 0 ? var.v : 0 }", Case{Value: cty.Zero}},
		"unsupported in can":  {"variable \"v\" { type = string }\nresource \"x\" \"y\" { count = can(tonumber(var.v)) ? 1 : 0 }", Case{Value: cty.StringVal("5")}},
		"object comparison":   {"variable \"v\" { type = object({ a = string, b = string, c = string }) }\nlocals { same = var.v == { a = \"x\", b = \"y\", c = \"z\" } }\nresource \"x\" \"y\" { count = local.same ? 1 : 0 }", Case{Value: cty.ObjectVal(map[string]cty.Value{"a": cty.StringVal("1"), "b": cty.StringVal("2"), "c": cty.StringVal("3")})}},
		"null set item":       {"variable \"v\" { type = list(string) }\nresource \"x\" \"y\" { for_each = toset(var.v) }", Case{Value: cty.ListVal([]cty.Value{cty.StringVal("a"), cty.NullVal(cty.String)})}},
		"set of numbers":      {"variable \"v\" { type = list(number) }\nresource \"x\" \"y\" { for_each = toset(var.v) }", Case{Value: cty.ListVal([]cty.Value{cty.Zero})}},
		"toset arguments":     {"variable \"v\" { type = list(string) }\nresource \"x\" \"y\" { count = can(toset(var.v, 1)) ? 1 : 0 }", Case{Value: cty.ListVal([]cty.Value{cty.StringVal("a")})}},
		"rejected default":    {"variable \"v\" { type = number }\n" + declare("o", "number", "0", "var.o > 0") + "resource \"x\" \"y\" { count = var.v + var.o }", Case{Value: cty.Zero}},
		"cycle elsewhere":     {"variable \"v\" { type = number }\nlocals {\n  a = local.b\n  b = local.a\n}\nresource \"x\" \"y\" { count = var.v }", Case{Value: cty.Zero}},
		"a doubt inside try":  {"variable \"v\" { type = string }\nresource \"x\" \"y\" { count = try(upper(\"ɤ\"), \"a\") == \"a\" ? 1 : length(var.v) }", Case{Value: cty.StringVal("a")}},
		"failing local":       {"variable \"v\" { type = string }\nlocals { bad = regex(\"^z\", var.v) }\nresource \"x\" \"y\" { count = length([local.bad]) }", Case{Value: cty.StringVal("a")}},
	} {
		t.Run(name, func(t *testing.T) {
			m, issues := Parse("main.tf", []byte(tt.module))
			if len(issues) != 0 {
				t.Fatal(issues)
			}
			tt.c.Variable, tt.c.Accept = "v", true
			got := ComputedInputs(m, Suite{Cases: []Case{tt.c}})
			if len(got) == 0 {
				t.Fatal("no answer")
			}
			for _, r := range got {
				if name == "object comparison" && r.Input == "var.v" {
					continue // wholly unknown, so there is nothing to compare in a random order
				}
				if r.Timing != TimingUndecided {
					t.Errorf("%s %s %s", r.Input, r.Meta, r.Timing)
				}
			}
		})
	}
}
