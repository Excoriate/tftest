package native

import (
	"context"
	"fmt"
	"maps"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Excoriate/tftest/pkg/contract"
	"github.com/Excoriate/tftest/pkg/diagnostic"
	"github.com/hashicorp/hcl/v2/hclwrite"
	"github.com/zclconf/go-cty/cty"
)

func importFor(m *contract.Module, src string) (contract.Suite, []Skipped, error) {
	got, err := Import("t.tftest.hcl", []byte(src), m)
	return got.Suite, got.Skipped, err
}

func mustImport(t *testing.T, src string) (contract.Suite, []Skipped) {
	t.Helper()
	suite, skipped, err := importFor(nil, src)
	if err != nil {
		t.Fatal(err)
	}
	return suite, skipped
}

// describe writes a case so that any lost or changed part shows.
func describe(c contract.Case) string {
	text := fmt.Sprintf("%s=%#v accept=%v message=%q", c.Variable, c.Value, c.Accept, c.Message)
	for _, name := range slices.Sorted(maps.Keys(c.Given)) {
		text += fmt.Sprintf(" given %s=%#v", name, c.Given[name])
	}
	return text
}

func sameCases(t *testing.T, got, want []contract.Case) {
	t.Helper()
	for i := range max(len(got), len(want)) {
		g, w := "nothing", "nothing"
		if i < len(got) {
			g = describe(got[i])
		}
		if i < len(want) {
			w = describe(want[i])
		}
		if g != w {
			t.Errorf("case %d:\n got %s\nwant %s", i+1, g, w)
		}
	}
}

func roundTrip(t *testing.T, s contract.Suite) {
	t.Helper()
	src, err := Generate(s)
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range [][]byte{src, hclwrite.Format(src)} {
		got, skipped := mustImport(t, string(text))
		if len(skipped) != 0 {
			t.Errorf("skipped %v", skipped)
		}
		sameCases(t, got.Cases, s.Cases)
	}
}

func TestImportInvertsGenerate(t *testing.T) {
	number := func(s string) cty.Value {
		v, err := cty.ParseNumberVal(s)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	values := []cty.Value{
		cty.StringVal(""), cty.StringVal("${a} %{b} $${c}"), cty.StringVal("line\n\ttab \"quoted\" \\ \x00"), cty.StringVal("é 日本 🙂"),
		cty.True, cty.NullVal(cty.DynamicPseudoType),
		number("0"), number("-7"), number("0.1"), number("18446744073709551616"), number("1e-30"), number("123456789.123456789123456789"),
		cty.EmptyTupleVal, cty.EmptyObjectVal,
		cty.TupleVal([]cty.Value{cty.StringVal("x"), number("1"), cty.EmptyTupleVal, cty.NullVal(cty.DynamicPseudoType)}),
		cty.ObjectVal(map[string]cty.Value{"a b": cty.True, "a-b": cty.False, "1": number("1"), "": cty.EmptyObjectVal, "null": cty.StringVal("${x}"), "${k}": cty.True}),
	}
	var s contract.Suite
	for i, v := range values {
		s.Cases = append(s.Cases,
			contract.Case{Variable: "zone", Value: v, Accept: i%2 == 0},
			// Sorting puts alpha before the tested variable, and zulu after it.
			contract.Case{Variable: "name", Value: v, Accept: true, Given: map[string]cty.Value{"alpha": v, "zulu": cty.True}},
			contract.Case{Variable: "name", Value: v, Given: map[string]cty.Value{"alpha": cty.True, "for": v}})
	}
	roundTrip(t, s)
	for _, c := range s.Cases {
		roundTrip(t, contract.Suite{Cases: []contract.Case{c}})
	}
}

func TestImportInvertsGenerateForExamples(t *testing.T) {
	files, err := filepath.Glob("../../examples/*.yaml")
	if err != nil {
		t.Fatal(err)
	}
	nested, err := filepath.Glob("../../examples/*/tftest.yaml")
	if err != nil {
		t.Fatal(err)
	}
	tested := 0
	for _, path := range append(files, nested...) {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		s, err := contract.ParseSuite(data)
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		if _, err := Generate(s); err != nil {
			continue // it pins message text
		}
		tested++
		t.Run(path, func(t *testing.T) { roundTrip(t, s) })
	}
	if tested < 4 {
		t.Fatalf("only %d example suites were tested", tested)
	}
}

func TestImportHandwrittenRuns(t *testing.T) {
	str := cty.StringVal
	given := func(pairs ...string) map[string]cty.Value {
		m := map[string]cty.Value{}
		for i := 0; i < len(pairs); i += 2 {
			m[pairs[i]] = str(pairs[i+1])
		}
		return m
	}
	// The file-level values come last: Terraform applies them to every run anyway.
	got, skipped := mustImport(t, `
run "both" {
  command = plan
  variables {
    name = "dev"
    mode = "a"
  }
}
run "rejected" {
  command         = plan
  expect_failures = [var.name]
  variables {
    mode = "a"
    name = "BAD"
  }
}
run "overrides" {
  command         = plan
  expect_failures = []
  variables { region = "us" }
}
run "rejects_file_level" {
  command         = plan
  expect_failures = [var.region]
  variables { name = "dev" }
}
run "defaults" { command = plan }
run "defaults_again" { command = plan }
variables {
  region = "eu"
}
`)
	if len(skipped) != 0 {
		t.Errorf("skipped %v", skipped)
	}
	sameCases(t, got.Cases, []contract.Case{
		{Variable: "name", Value: str("dev"), Accept: true, Given: given("mode", "a", "region", "eu")},
		{Variable: "mode", Value: str("a"), Accept: true, Given: given("name", "dev", "region", "eu")},
		{Variable: "region", Value: str("eu"), Accept: true, Given: given("name", "dev", "mode", "a")},
		{Variable: "name", Value: str("BAD"), Given: given("mode", "a", "region", "eu")},
		{Variable: "region", Value: str("us"), Accept: true},
		{Variable: "region", Value: str("eu"), Given: given("name", "dev")},
		{Variable: "region", Value: str("eu"), Accept: true}, // both runs say the same
	})
	if got.Module != "" {
		t.Errorf("guessed module %q", got.Module)
	}
}

func TestImportConstantExpressions(t *testing.T) {
	got, skipped := mustImport(t, `run "a" {
  command = plan
  variables {
    sum  = 1 + 2
    text = "a${"b"}"
    list = [for x in ["a"] : "${x}c"]
  }
}`)
	if len(skipped) != 0 || len(got.Cases) != 3 {
		t.Fatalf("got %v, skipped %v", got, skipped)
	}
	for i, want := range []cty.Value{cty.NumberIntVal(3), cty.StringVal("ab"), cty.TupleVal([]cty.Value{cty.StringVal("ac")})} {
		if !got.Cases[i].Value.RawEquals(want) {
			t.Errorf("case %d: %#v", i+1, got.Cases[i].Value)
		}
	}
}

func TestImportSkipsRunsItCannotExpress(t *testing.T) {
	const values = "\n variables { name = \"secret\" }\n"
	for _, tt := range []struct{ body, reason string }{
		{"command = apply\n expect_failures = [var.name]" + values, "it applies, and an engine fails a run that applies and expects name to fail"},
		{"expect_failures = [var.name]" + values, "it applies, and an engine fails a run that applies and expects name to fail"},
		{"assert {\n condition = secret\n}\nexpect_failures = [check.name]" + values, "it expects something other than an input variable to fail"},
		{`command = "plan"` + values, "its command is neither plan nor apply"},
		{"command = plan", "it sets no variables"},
		{"command = plan\n variables {}", "it sets no variables"},
		{"command = plan" + values + "module {\n source = \"./secret\"\n}", "it tests another module"},
		{"command = plan" + values + "plan_options {\n refresh = false\n}", "it has a block of type plan_options"},
		{"command = plan" + values + "plan_options {\n target = [a.secret]\n}", "it has a block of type plan_options"},
		{"command = plan\n skip_cleanup = \"secret\"" + values, "it sets skip_cleanup"},
		{"command = plan" + values + values, "it has several variables blocks"},
		{"command = plan\n variables {\n name = \"secret\"\n nested {}\n}", "it has an invalid variables block"},
		{"command = plan\n variables { name = run.first.secret }", "the value of name is not a constant a suite can hold"},
		{"command = plan\n variables { name = upper(\"secret\") }", "the value of name is not a constant a suite can hold"},
		{"command = plan\n variables { name = [\"secret\", var.x] }", "the value of name is not a constant a suite can hold"},
		{"command = plan\n variables { name = true ? \"secret\" : var.x }", "the value of name is not a constant a suite can hold"},
		{"command = plan\n variables { name = false ? upper(\"secret\") : 1 }", "the value of name is not a constant a suite can hold"},
		{"command = plan\n variables { name = [{ deep = -1 / 0 }] }", "the value of name is not a constant a suite can hold"},
		{"command = plan\n variables { name = \"secret\" + 1 }", "the value of name is not a constant a suite can hold"},
		{"command = plan\n variables { name = 1 / 0 }", "the value of name is not a constant a suite can hold"},
		{"command = plan\n expect_failures = [var.name, var.mode]" + values, "it expects several failures"},
		{"command = plan\n expect_failures = var.name" + values, "its expect_failures is not a list"},
		{"command = plan\n expect_failures = [check.name]" + values, "it expects something other than an input variable to fail"},
		{"command = plan\n expect_failures = [var.name.part]" + values, "it expects something other than an input variable to fail"},
		{"command = plan\n expect_failures = [var.name[0]]" + values, "it expects something other than an input variable to fail"},
		{"command = plan\n expect_failures = [\"var.name\"]" + values, "it expects something other than an input variable to fail"},
		{"command = plan\n expect_failures = [var.mode]" + values, "it expects mode to fail but sets no value for it"},
	} {
		got, skipped := mustImport(t, "run \"odd\" {\n"+tt.body+"\n}\nrun \"good\" {\n command = plan\n variables { name = \"dev\" }\n}\n")
		if len(skipped) != 1 || skipped[0] != (Skipped{Run: "odd", Reason: tt.reason}) {
			t.Errorf("%s\nskipped %v, want %q", tt.body, skipped, tt.reason)
		}
		if len(got.Cases) != 1 || got.Cases[0].Value != cty.StringVal("dev") {
			t.Errorf("%s\nimported %v", tt.body, got.Cases)
		}
	}
}

func TestImportReadsInputsOfRunsThatDoMore(t *testing.T) {
	const values = "\n variables { name = \"dev\" }\n"
	const assert = "assert {\n condition = output.x == \"secret\"\n error_message = \"secret\"\n}\n"
	const partly = "its inputs were imported but its assertions were not"
	settings := "provider \"aws\" {\n region = \"secret\"\n}\nmock_provider \"aws\" {\n alias = \"fake\"\n}\n" +
		"override_resource {\n target = a.b\n}\noverride_data {\n target = data.a.b\n}\noverride_module {\n target = module.a\n}\n"
	for _, tt := range []struct {
		body   string
		accept bool
		reason string
	}{
		{values, true, ""},
		{"command = apply" + values, true, ""},
		{"command = plan\n providers = { aws = aws.fake }" + values, true, ""},
		{"command = plan\n state_key = \"secret\"" + values, true, ""},
		{"command = plan\n parallel = true" + values, true, ""},
		{"command = apply\n expect_failures = []" + values, true, ""},
		{"command = plan" + values + settings, true, ""},
		{"command = plan" + values + assert + assert, true, partly},
		{values + assert, true, partly},
		{"command = plan\n expect_failures = [var.name]" + values + assert, false, partly},
	} {
		got, skipped := mustImport(t, settings+"test {}\nrun \"a\" {\n"+tt.body+"\n}\n")
		sameCases(t, got.Cases, []contract.Case{{Variable: "name", Value: cty.StringVal("dev"), Accept: tt.accept}})
		var want []Skipped
		if tt.reason != "" {
			want = []Skipped{{"a", tt.reason}}
		}
		if !slices.Equal(skipped, want) {
			t.Errorf("%s\nskipped %v, want %v", tt.body, skipped, want)
		}
	}
}

func TestImportListsMisnamedRuns(t *testing.T) {
	const body = " {\n command = plan\n variables { name = \"dev\" }\n}\n"
	got, skipped := mustImport(t, "run"+body+"run \"a\" \"b\""+body)
	const reason = "it needs exactly one name"
	if len(got.Cases) != 0 || !slices.Equal(skipped, []Skipped{{"", reason}, {"a b", reason}}) {
		t.Errorf("imported %v, skipped %v", got.Cases, skipped)
	}
}

func TestImportFileLevelSettingsReachEveryRun(t *testing.T) {
	const runs = `
run "one" {
  command = plan
  variables { name = "dev" }
}
run "two" {
  command = plan
  module { source = "./x" }
}
`
	for setting, reason := range map[string]string{
		"backend \"secret\" {}":            "the file has a block of type backend",
		"stray = \"secret\"":               "the file sets stray",
		"variables {}\nvariables {}":       "the file has several variables blocks",
		"variables {\n secret_block {}\n}": "the file has an invalid variables block",
	} {
		got, skipped := mustImport(t, setting+runs)
		if len(got.Cases) != 0 || !slices.Equal(skipped, []Skipped{{"one", reason}, {"two", reason}}) {
			t.Errorf("%s: imported %v, skipped %v", setting, got.Cases, skipped)
		}
	}
	got, skipped := mustImport(t, "variables { name = file(\"secret\") }\nrun \"inherits\" { command = plan }"+runs)
	want := []Skipped{{"inherits", "the value of name is not a constant a suite can hold"}, {"two", "it tests another module"}}
	if len(got.Cases) != 1 || !slices.Equal(skipped, want) {
		t.Errorf("imported %v, skipped %v", got.Cases, skipped)
	}
}

func TestImportErrorsHideTheSource(t *testing.T) {
	for src, want := range map[string]string{
		"run \"a\" {\n command = plan\n secret secret\n}": "t.tftest.hcl: line 3: not valid HCL",
		"run \"a\" {\n variables { x = \"secret":          "t.tftest.hcl: line 2: not valid HCL",
		"":                                                "t.tftest.hcl: no run blocks",
		"variables { x = \"secret\" }":                    "t.tftest.hcl: no run blocks",
	} {
		_, _, err := importFor(nil, src)
		if err == nil || err.Error() != want {
			t.Errorf("got %v, want %s", err, want)
		}
	}
}

// Each run is tested alone: an engine skips the runs after an unexpected failure.
// The module uses only terraform_data, which is built in.
func TestImportAgreesWithRealEngines(t *testing.T) {
	const shared = "variables { mode = \"b\" }\n"
	runs := []struct {
		body string
		want diagnostic.Status
	}{
		{`variables { key = "arn:1" }`, diagnostic.Pass},
		// Two cases: key fails, and mode is given a key that its rule rejects.
		{`variables { key = "x" }`, diagnostic.Error},
		{"variables { key = \"x\" }\n expect_failures = [var.key]", diagnostic.Pass},
		{"variables { key = \"arn:1\" }\n expect_failures = [var.key]", diagnostic.Fail},
		{"variables {\n key = \"x\"\n mode = \"a\"\n}", diagnostic.Pass},
		{"variables {\n key = \"x\"\n mode = \"c\"\n}\n expect_failures = [var.key]", diagnostic.Error},
		{"variables { mode = \"c\" }\n expect_failures = [var.mode]", diagnostic.Pass},
		{"expect_failures = [var.mode]", diagnostic.Fail},
		{"", diagnostic.Pass},
		{"command = apply\n variables { key = \"arn:1\" }", diagnostic.Pass},
		{"command = apply\n variables { mode = \"c\" }", diagnostic.Fail},
		{"command = apply\n override_resource { target = terraform_data.this }", diagnostic.Pass},
		// The second value breaks its rule in a function TFTest cannot evaluate.
		{"variables {\n key = \"arn:1\"\n opaque = \"junk\"\n}", diagnostic.Unknown},
	}
	dir := writeModule(t, crossModule)
	module, _ := contract.Load(dir)
	for _, engine := range []Engine{Terraform, Tofu} {
		t.Run(string(engine), func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			box, issues := isolate(dir, contract.Suite{}, engine)
			if box == nil {
				t.Fatal(issues)
			}
			defer box.remove()
			if len(box.init(ctx)) > 0 {
				t.Skip("no standalone binary on PATH")
			}
			for i, run := range runs {
				body := run.body
				if !strings.Contains(body, "command") {
					body = "command = plan\n" + body
				}
				src := shared + "run \"case_1\" {\n" + body + "\n}\n"
				suite, skipped := mustImport(t, src)
				if len(skipped) != 0 {
					t.Fatalf("run %d: skipped %v", i+1, skipped)
				}
				offline := worst(contract.TestInputs(module, suite))
				if offline != run.want {
					t.Errorf("run %d: offline %v, want %v", i+1, offline, run.want)
				}
				original := box.test(ctx, []byte(src), 1)
				if original[0].Code == protocolCode {
					t.Fatalf("run %d: %v", i+1, original)
				}
				generated, err := Generate(suite)
				if err != nil {
					t.Fatal(err)
				}
				imported := box.test(ctx, generated, len(suite.Cases))
				accepted := diagnostic.ExitCode(original) == 0
				if accepted != (diagnostic.ExitCode(imported) == 0) {
					t.Errorf("run %d: original %v, imported %v", i+1, original, imported)
				}
				if offline != diagnostic.Unknown && accepted != (offline == diagnostic.Pass) {
					t.Errorf("run %d: original %v, offline %v", i+1, original, offline)
				}
			}
		})
	}
}

func worst(results []diagnostic.Result) diagnostic.Status {
	for _, status := range []diagnostic.Status{diagnostic.Error, diagnostic.Fail, diagnostic.Unknown} {
		if slices.ContainsFunc(results, func(r diagnostic.Result) bool { return r.Status == status }) {
			return status
		}
	}
	return diagnostic.Pass
}

func TestImportReasonsNeverQuoteValues(t *testing.T) {
	_, skipped := mustImport(t, "run \"a\" {\n command = secret\n}\nrun \"b\" {\n command = plan\n variables { x = [secret] }\n}\nrun \"c\" {\n command = plan\n variables { x = 1 }\n expect_failures = [secret.x]\n}")
	if len(skipped) != 3 {
		t.Fatalf("got %v", skipped)
	}
	for _, s := range skipped {
		if strings.Contains(s.Reason, "secret") {
			t.Errorf("leaked: %v", s)
		}
	}
}

// law is a rule with an independent statement of what it accepts.
type law struct {
	text  string
	holds func(v [3]int) bool
	on    int // variables up to this one may have it: rules in a circle are an error
	// opaque rules use a function that cannot be evaluated offline.
	opaque bool
	reads  []int // other variables
}

var laws = []law{
	{"var.x > var.y", func(v [3]int) bool { return v[0] > v[1] }, 0, false, []int{1}},
	{"var.y != var.z", func(v [3]int) bool { return v[1] != v[2] }, 1, false, []int{1, 2}},
	{"local.sum < 4", func(v [3]int) bool { return v[1]+v[2] < 4 }, 0, false, []int{1, 2}},
	{"abs(var.x - var.y) >= 1", func(v [3]int) bool { return v[0] != v[1] }, 0, true, []int{1}},
	{"var.%s >= 1", nil, 2, false, nil}, // reads only its own variable
	{"abs(var.%s) >= 1", nil, 2, true, nil},
}

type nativeRun struct {
	set     map[int]int // the run's own values
	rejects int         // -1 when it accepts
}

type nativeFile struct {
	module   string
	rules    [3][]law
	defaults [3]int
	shared   map[int]int
	runs     []nativeRun
	names    [3]string // of the runs
	// generated files look as Generate writes them.
	generated bool
}

var letters = [3]string{"x", "y", "z"}

func assignments(set map[int]int) string {
	var b strings.Builder
	for i, name := range letters {
		if v, ok := set[i]; ok {
			fmt.Fprintf(&b, "    %s = %d\n", name, v)
		}
	}
	return b.String()
}

func (f nativeFile) text(runs ...int) string {
	var b strings.Builder
	if len(f.shared) > 0 {
		b.WriteString("variables {\n" + assignments(f.shared) + "}\n")
	}
	for _, i := range runs {
		r := f.runs[i]
		fmt.Fprintf(&b, "run %q {\n  command = plan\n  variables {\n%s  }\n", f.names[i], assignments(r.set))
		if r.rejects >= 0 {
			fmt.Fprintf(&b, "  expect_failures = [var.%s]\n", letters[r.rejects])
		}
		b.WriteString("}\n")
		if f.generated {
			b.WriteString("\n")
		}
	}
	return b.String()
}

func (f nativeFile) values(run nativeRun) (all [3]int, set map[int]int) {
	all, set = f.defaults, maps.Clone(f.shared)
	if set == nil {
		set = map[int]int{}
	}
	maps.Copy(set, run.set)
	for i, v := range set {
		all[i] = v
	}
	return all, set
}

// outcome states what an engine does with each variable, set or not. It does not
// check one whose rules read a variable that failed or was not checked.
func (f nativeFile) outcome(run nativeRun) (failed, unchecked [3]bool) {
	v, _ := f.values(run)
	for i := len(letters) - 1; i >= 0; i-- { // rules read only later variables
		for _, l := range f.rules[i] {
			unchecked[i] = unchecked[i] || slices.ContainsFunc(l.reads, func(j int) bool { return j != i && (failed[j] || unchecked[j]) })
		}
		failed[i] = !unchecked[i] && slices.ContainsFunc(f.rules[i], func(l law) bool { return !l.holds(v) })
	}
	return failed, unchecked
}

// passes: an expected failure must be the only one.
func (f nativeFile) passes(run nativeRun) bool {
	failed, _ := f.outcome(run)
	var expected [3]bool
	if run.rejects >= 0 {
		expected[run.rejects] = true
	}
	return failed == expected
}

func (f nativeFile) opaque() bool {
	return slices.ContainsFunc(f.rules[:], func(own []law) bool {
		return slices.ContainsFunc(own, func(l law) bool { return l.opaque })
	})
}

func generateFile(r *rand.Rand) nativeFile {
	f := nativeFile{shared: map[int]int{}, generated: r.IntN(2) == 0, names: [3]string{"case_1", "case_2", "case_3"}}
	if !f.generated && r.IntN(2) == 0 {
		f.names = [3]string{"p", "case_1", "a b"}
	}
	b := "locals {\n  sum = var.y + var.z\n}\n"
	for i, name := range letters {
		f.defaults[i] = r.IntN(4)
		b += fmt.Sprintf("variable %q {\n  type    = number\n  default = %d\n", name, f.defaults[i])
		for _, l := range laws {
			if i > l.on || r.IntN(2) == 0 || l.opaque && r.IntN(3) > 0 {
				continue
			}
			if l.holds == nil {
				l = law{fmt.Sprintf(l.text, name), func(v [3]int) bool { return v[i] >= 1 }, l.on, l.opaque, nil}
			}
			f.rules[i] = append(f.rules[i], l)
			own := l.text
			if !strings.Contains(own, "var."+name) { // a rule must name its variable
				own = "(" + own + ") && var." + name + " > -9"
			}
			b += "  validation {\n    condition     = " + own + "\n    error_message = \"Bad.\"\n  }\n"
		}
		b += "}\n"
		if r.IntN(3) == 0 && !f.generated {
			f.shared[i] = r.IntN(4)
		}
	}
	f.module = b
	for range 3 {
		run := nativeRun{set: map[int]int{}, rejects: -1}
		for i := range letters {
			if r.IntN(2) == 0 {
				run.set[i] = r.IntN(4)
			}
		}
		if _, set := f.values(run); len(set) == 0 {
			run.set[r.IntN(3)] = 1
		}
		if _, set := f.values(run); r.IntN(3) == 0 {
			run.rejects = slices.Sorted(maps.Keys(set))[0]
		}
		f.runs = append(f.runs, run)
	}
	return f
}

// casesOf finds the imported cases that carry all values of a run.
func (f nativeFile) casesOf(run nativeRun, cases []contract.Case) []contract.Case {
	all, set := f.values(run)
	return slices.DeleteFunc(slices.Clone(cases), func(c contract.Case) bool {
		if c.Accept != (run.rejects < 0) || (!c.Accept && c.Variable != letters[run.rejects]) {
			return true
		}
		has := maps.Clone(c.Given)
		if has == nil {
			has = map[string]cty.Value{}
		}
		has[c.Variable] = c.Value
		for i, name := range letters {
			v, given := has[name]
			if _, wanted := set[i]; (wanted && !given) || (given && !v.RawEquals(cty.NumberIntVal(int64(all[i])))) {
				return true
			}
		}
		return false
	})
}

func (f nativeFile) importInto(t *testing.T, m *contract.Module) (suite contract.Suite, skipped map[string]bool) {
	t.Helper()
	s, left, err := importFor(m, f.text(0, 1, 2))
	if err != nil {
		t.Fatal(err)
	}
	skipped = map[string]bool{}
	for _, k := range left {
		skipped[k.Run] = true
	}
	if len(s.Cases) == 0 {
		return s, skipped
	}
	// Judge what a person would save, not the values in memory.
	text, err := contract.FormatSuite(s)
	if err != nil {
		t.Fatal(err)
	}
	if s, err = contract.ParseSuite(text); err != nil {
		t.Fatal(err)
	}
	return s, skipped
}

// Every run of a file keeps its verdict or is listed. The oracle is arithmetic
// written here, so it cannot repeat a mistake of the import or the evaluator.
func TestImportKeepsTheVerdictOfEveryRun(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	counts := map[string]int{}
	for n := range 1500 {
		f := generateFile(r)
		m, issues := contract.Parse("main.tf", []byte(f.module))
		if len(issues) > 0 {
			t.Fatal(issues)
		}
		suite, skipped := f.importInto(t, m)
		for i, run := range f.runs {
			want := f.passes(run)
			_, unchecked := f.outcome(run)
			if skipped[f.names[i]] {
				counts[fmt.Sprint("skipped, opaque ", f.opaque())]++
				if run.rejects < 0 && slices.ContainsFunc(f.rules[:], func(l []law) bool { return len(l) > 0 }) || run.rejects >= 0 && want && !f.opaque() && !slices.Contains(unchecked[:], true) {
					t.Fatalf("file %d: run %d could be imported\n%s\n%s", n, i+1, f.module, f.text(0, 1, 2))
				}
				continue
			}
			cases := f.casesOf(run, suite.Cases)
			if len(cases) == 0 {
				t.Fatalf("file %d: run %d vanished\n%s\n%s", n, i+1, f.module, f.text(0, 1, 2))
			}
			if run.rejects >= 0 && len(f.rules[run.rejects]) == 0 {
				continue // no rule can fail: undecided offline, a failure in an engine
			}
			got := worst(contract.TestInputs(m, contract.Suite{Cases: cases}))
			if got == diagnostic.Unknown && f.opaque() {
				counts["undecided"]++
				continue
			}
			counts[fmt.Sprint("passes ", want, ", rejects ", run.rejects >= 0)]++
			counts[fmt.Sprint("passes ", want, ", generated ", f.generated)]++
			if got == diagnostic.Unknown || (got == diagnostic.Pass) != want {
				t.Fatalf("file %d: run %d passes %v, its cases %v\n%s\n%s\n%v", n, i+1, want, got, f.module, f.text(0, 1, 2), cases)
			}
		}
	}
	for _, kind := range []string{"skipped, opaque false", "skipped, opaque true", "undecided", "passes true, generated true", "passes false, generated true", "passes true, rejects false", "passes false, rejects false", "passes true, rejects true", "passes false, rejects true"} {
		if counts[kind] < 50 {
			t.Errorf("only %d of kind %q: %v", counts[kind], kind, counts)
		}
	}
}

// The same with real engines, one native run at a time: they skip what follows an
// error.
func TestImportKeepsTheVerdictInRealEngines(t *testing.T) {
	r := rand.New(rand.NewPCG(3, 4))
	for n := range 4 {
		f := generateFile(r)
		for _, engine := range []Engine{Terraform, Tofu} {
			t.Run(fmt.Sprintf("%d %s", n, engine), func(t *testing.T) {
				t.Parallel()
				box, issues := isolate(writeModule(t, f.module), contract.Suite{}, engine)
				if box == nil {
					t.Fatal(issues)
				}
				defer box.remove()
				if len(box.init(t.Context())) > 0 {
					t.Skip("no standalone binary on PATH")
				}
				suite, skipped := f.importInto(t, box.module)
				for i, run := range f.runs {
					alone := f
					alone.names[i] = "case_1" // what box.test looks for
					native := diagnostic.ExitCode(box.test(t.Context(), []byte(alone.text(i)), 1)) == 0
					if native != f.passes(run) {
						t.Fatalf("the oracle is wrong about run %d\n%s\n%s", i+1, f.module, f.text(i))
					}
					if skipped[f.names[i]] {
						continue
					}
					cases := f.casesOf(run, suite.Cases)
					if len(cases) == 0 {
						t.Fatalf("run %d vanished", i+1)
					}
					src, err := Generate(contract.Suite{Cases: cases})
					if err != nil {
						t.Fatal(err)
					}
					if imported := diagnostic.ExitCode(box.test(t.Context(), src, len(cases))) == 0; imported != native {
						t.Errorf("run %d passes %v, its cases %v\n%s\n%s", i+1, native, imported, f.module, f.text(i))
					}
				}
			})
		}
	}
}

// Each file goes from the native text through a suite to both engines.
func TestImportReviewedFiles(t *testing.T) {
	const number = "variable \"%s\" {\n  type = number\n%s}\n"
	const above = "  validation {\n    condition = var.x > var.y\n    error_message = \"Bad.\"\n  }\n"
	const list = "variable \"x\" {\n  type = any\n  validation {\n    condition = var.x != [1]\n    error_message = \"Bad.\"\n  }\n}\n"
	one := func(value string) string {
		return "run \"case_1\" {\n  command = plan\n  variables { x = " + value + " }\n}\n"
	}
	for _, tt := range []struct {
		name, module, src string
		runs              int // 0 when it must be listed
		fails             bool
	}{
		{"shared input", fmt.Sprintf(number, "x", above) + fmt.Sprintf(number, "y", ""),
			"variables { x = 1 }\nrun \"case_1\" {\n  command = plan\n  variables { y = 0 }\n}\nrun \"case_2\" {\n  command = plan\n  variables { y = 2 }\n}\n", 2, true},
		{"rule of an unset variable", fmt.Sprintf(number, "x", "  default = 1\n"+above) + fmt.Sprintf(number, "y", ""),
			"run \"case_1\" {\n  command = plan\n  variables { y = 2 }\n}\n", 1, true},
		{"undeclared variable", fmt.Sprintf(number, "x", strings.Replace(above, "var.y", "0", 1)),
			"run \"case_1\" {\n  command = plan\n  variables {\n    x     = 1\n    ghost = 2\n  }\n}\n", 1, false},
		{"list in any", list, one("true ? [1] : []"), 0, false},
		{"map in any", list, one("true ? { a = 1 } : { b = 2 }"), 0, false},
		{"tuple in any", list, one("[1]"), 1, true},
		{"other tuple in any", list, one("[1, \"a\", null, { b = [true] }]"), 1, false},
		{"number beyond a float", list, one("1e400"), 1, false},
		{"rule of an unset variable in a generated file", fmt.Sprintf(number, "x", strings.Replace(above, "var.y", "0", 1)) + fmt.Sprintf(number, "y", "  default = 1\n"+strings.Replace(above, "var.x > var.y", "var.y > var.x", 1)),
			one("1") + "\n", 2, true},
		{"another input fails too", fmt.Sprintf(number, "x", strings.Replace(above, "var.y", "0", 1)) +
			fmt.Sprintf(number, "y", strings.NewReplacer("var.x", "var.y", "> var.y", "> 0").Replace(above)) +
			fmt.Sprintf(number, "z", "  default = 1\n"+strings.NewReplacer("var.x", "var.z", "var.y", "0").Replace(above)),
			"run \"case_1\" {\n  command = plan\n  variables {\n    x = 0\n    y = 0\n  }\n  expect_failures = [var.x]\n}\n", 1, true},
	} {
		dir := writeModule(t, tt.module)
		m, issues := contract.Load(dir)
		if len(issues) > 0 {
			t.Fatal(tt.name, issues)
		}
		suite, skipped, err := importFor(m, tt.src)
		if err != nil {
			t.Fatal(tt.name, err)
		}
		if tt.name == "number beyond a float" && len(skipped) == 1 {
			continue // listed is right too: it depends on what a suite can read back
		}
		if tt.runs == 0 {
			if len(suite.Cases) != 0 || len(skipped) != 1 || skipped[0].Reason != "the value of x would have another value or type in a suite" {
				t.Errorf("%s: %v, %v", tt.name, suite, skipped)
			}
			continue
		}
		if len(suite.Cases) != tt.runs || len(skipped) != 0 {
			t.Fatalf("%s: %v, %v", tt.name, suite.Cases, skipped)
		}
		text, err := contract.FormatSuite(suite)
		if err != nil {
			t.Fatal(tt.name, err)
		}
		saved, err := contract.ParseSuite(text)
		if err != nil {
			t.Fatal(tt.name, err)
		}
		if failed := worst(contract.TestInputs(m, saved)) != diagnostic.Pass; failed != tt.fails {
			t.Errorf("%s: offline fails %v\n%s", tt.name, failed, text)
		}
		for _, engine := range []Engine{Terraform, Tofu} {
			got := PlanWith(t.Context(), dir, saved, engine)
			if len(got) == 1 && got[0].Code == "init" {
				continue
			}
			if failed := diagnostic.ExitCode(got) != 0; failed != tt.fails {
				t.Errorf("%s: %s fails %v: %v", tt.name, engine, failed, got)
			}
			box, _ := isolate(dir, contract.Suite{}, engine)
			if box == nil {
				t.Fatal(tt.name)
			}
			if issues := box.init(t.Context()); len(issues) > 0 {
				t.Fatal(tt.name, issues)
			}
			original := box.test(t.Context(), []byte(tt.src), strings.Count(tt.src, "run \""))
			box.remove()
			if failed := diagnostic.ExitCode(original) != 0; failed != tt.fails {
				t.Errorf("%s: the native file fails %v in %s: %v", tt.name, failed, engine, original)
			}
		}
	}
}

// A rule that reads the run's values gets its case although it passes: the native
// run would notice when that rule changes.
func TestImportKeepsEveryRuleThatReadsTheRun(t *testing.T) {
	own := "  validation {\n    condition = var.y > 0\n    error_message = \"Bad.\"\n  }\n"
	for _, condition := range []string{"var.x > var.y", "var.x > local.floor"} {
		m, issues := contract.Parse("a.tf", []byte("locals {\n  floor = local.low\n  low   = var.y\n}\nvariable \"y\" {\n"+own+"}\nvariable \"x\" {\n  default = 5\n"+strings.Replace(own, "var.y > 0", condition, 1)+"}\nvariable \"other\" {\n  default = 5\n"+strings.Replace(own, "var.y", "var.other", 1)+"}\n"))
		if len(issues) > 0 {
			t.Fatal(issues)
		}
		s, skipped, err := importFor(m, "run \"a\" {\n  command = plan\n  variables { y = 2 }\n}\nrun \"b\" {\n  command = plan\n  variables { y = 3 }\n}\n")
		if err != nil || len(skipped) > 0 {
			t.Fatal(skipped, err)
		}
		var names []string
		for _, c := range s.Cases {
			names = append(names, c.Variable)
		}
		if got := strings.Join(names, " "); got != "y x y x" {
			t.Errorf("%s: %s", condition, got)
		}
	}
}

// A rejected case shows one failure. That no other rule fails must be known.
func TestImportListsRejectionsItCannotProve(t *testing.T) {
	const module = "variable \"x\" {\n  validation {\n    condition = var.x > 0\n    error_message = \"Bad.\"\n  }\n}\n" +
		"variable \"y\" {\n  default = 1\n  validation {\n    condition = %s\n    error_message = %s\n  }\n}\n" +
		"locals {\n  opaque = abs(1)\n}\n"
	const unproven = "whether y passes in this run could not be checked, which a rejected case for x cannot show"
	const fails = "y does not pass in this run either, which a rejected case for x cannot show"
	for _, tt := range []struct{ condition, message, reason string }{
		{"abs(var.y) > 2", `"Bad."`, unproven},
		{"abs(var.y) > 0", `"Bad."`, unproven}, // passes in an engine, which is not known here
		{"var.y > 0 && local.opaque > 2", `"Bad."`, unproven},
		{"var.y > 0 || can(abs(var.x))", `"Bad."`, unproven},
		{"var.y > 0", `format("%s", abs(var.y))`, unproven},
		{"var.y > 0", "tostring([])", unproven},
		{"var.y > 2", `"Bad."`, fails},
		{"var.y > var.x", `"Bad."`, ""},
		{"var.y > 0", `"Bad."`, ""},
	} {
		m, issues := contract.Parse("a.tf", fmt.Appendf(nil, module, tt.condition, tt.message))
		if len(issues) > 0 {
			t.Fatal(issues)
		}
		s, skipped, err := importFor(m, "run \"case_1\" {\n  command = plan\n  variables {\n    x = 0\n  }\n  expect_failures = [var.x]\n}\n\n")
		if err != nil {
			t.Fatal(err)
		}
		if tt.reason == "" {
			if len(s.Cases) != 1 || len(skipped) != 0 {
				t.Errorf("%s: %v, %v", tt.condition, s, skipped)
			}
		} else if len(s.Cases) != 0 || !slices.Equal(skipped, []Skipped{{"case_1", tt.reason}}) {
			t.Errorf("%s, %s: %v, %v", tt.condition, tt.message, s, skipped)
		}
	}
}

// A given value that its own rule rejects is no fault of a default. The case shows it.
func TestImportKeepsRunsWithABadGivenValue(t *testing.T) {
	var src string
	for name, rest := range map[string]string{"x": "", "y": "", "z": "  default = 1\n"} {
		src += fmt.Sprintf("variable %q {\n%s  validation {\n    condition = var.%s > 0\n    error_message = \"Bad.\"\n  }\n}\n", name, rest, name)
	}
	m, issues := contract.Parse("a.tf", []byte(src))
	if len(issues) > 0 {
		t.Fatal(issues)
	}
	s, skipped, err := importFor(m, "run \"a\" {\n  command = plan\n  variables {\n    x = 0\n    y = 0\n  }\n  expect_failures = [var.x]\n}\n")
	if err != nil || len(skipped) != 0 || len(s.Cases) != 1 || worst(contract.TestInputs(m, s)) != diagnostic.Error {
		t.Errorf("%v, %v, %v", s, skipped, err)
	}
}

// A value left out is named, whatever its expression is.
func TestImportNamesWhatNoCaseTests(t *testing.T) {
	m, issues := contract.Parse("a.tf", []byte("variable \"x\" {\n  validation {\n    condition = var.x == 0\n    error_message = \"Bad.\"\n  }\n}\nvariable \"region\" {}\nvariable \"zone\" {}\nvariable \"size\" {\n  validation {\n    condition = var.size > 0\n    error_message = \"Bad.\"\n  }\n}\n"))
	if len(issues) > 0 {
		t.Fatal(issues)
	}
	const region, both = "region", "ghost unused"
	for _, tt := range []struct {
		name, src            string
		cases, skipped       int
		untested, undeclared string
	}{
		{"computed", "run \"a\" {\n command = plan\n variables {\n x = 0\n region = 1\n unused = abs(-1)\n ghost = 1\n }\n}", 1, 0, region, both},
		{"reference", "run \"a\" {\n command = plan\n variables {\n x = 0\n unused = run.b.out\n ghost = [var.x]\n }\n}", 1, 0, "", both},
		{"infinite", "run \"a\" {\n command = plan\n variables {\n x = 0\n unused = 1 / 0\n }\n}", 1, 0, "", "unused"},
		{"in the file", "variables {\n unused = abs(-1)\n region = 1\n}\nrun \"a\" {\n command = plan\n variables {\n x = 0\n ghost = 1\n }\n}", 1, 0, region, both},
		{"in several runs", "run \"a\" {\n command = plan\n variables {\n x = 0\n unused = 1\n }\n}\nrun \"b\" {\n command = plan\n variables {\n x = 0\n unused = abs(1)\n ghost = 1\n }\n}", 1, 0, "", both},
		{"generated", "run \"case_1\" {\n  command = plan\n  variables {\n    x      = 0\n    region = 1\n  }\n}\n\n", 1, 0, region, ""},
		{"beside a value that is refused", "run \"a\" {\n command = plan\n variables {\n x = abs(0)\n region = 1\n unused = 1\n }\n}", 0, 1, "", "unused"},
		{"nothing else", "run \"a\" {\n command = plan\n variables {\n unused = abs(0)\n }\n}", 0, 1, "", "unused"},
		{"expected to fail", "run \"a\" {\n command = plan\n variables {\n x = 0\n region = 1\n }\n}\nrun \"b\" {\n command = plan\n variables {\n x = 0\n region = 1\n }\n expect_failures = [var.region]\n}", 2, 0, "", ""},
		{"beside a rejection", "run \"a\" {\n command = plan\n variables {\n x = 1\n size = 1\n region = 1\n }\n expect_failures = [var.x]\n}", 1, 0, region, ""},
		// No case holds what only a skipped run sets.
		{"only a setup run", "run \"a\" {\n command = plan\n variables {\n region = 1\n }\n}", 0, 1, "", ""},
		{"beside a setup run", "run \"a\" {\n command = plan\n variables {\n region = 1\n ghost = 1\n }\n}\nrun \"b\" {\n command = plan\n variables {\n x = 0\n zone = 1\n }\n}", 1, 1, "zone", "ghost"},
		{"in both", "run \"a\" {\n command = plan\n variables {\n region = 1\n }\n}\nrun \"b\" {\n command = plan\n variables {\n x = 0\n region = 1\n }\n}", 1, 1, region, ""},
		{"its value cannot be written", "run \"a\" {\n command = plan\n variables {\n x = 0\n region = true ? [1] : []\n }\n}", 0, 1, "", ""},
		{"from the file in a setup run", "variables {\n region = 1\n}\nrun \"a\" {\n command = plan\n}\nrun \"b\" {\n command = plan\n variables {\n x = 0\n }\n module {\n source = \"./b\"\n }\n}", 0, 2, "", ""},
		// Its variables belong to the other module.
		{"another module", "run \"a\" {\n command = plan\n variables {\n unused = 1\n }\n module {\n source = \"./b\"\n }\n}", 0, 1, "", ""},
	} {
		got, err := Import("t", []byte(tt.src), m)
		if err != nil {
			t.Fatal(tt.name, err)
		}
		if len(got.Suite.Cases) != tt.cases || len(got.Skipped) != tt.skipped || strings.Join(got.Untested, " ") != tt.untested || strings.Join(got.Undeclared, " ") != tt.undeclared {
			t.Errorf("%s: %+v", tt.name, got)
		}
	}
}

// HCL reads the first of these as zero.
func TestImportListsNumbersThatVanish(t *testing.T) {
	const run = "run \"a\" {\n  command = plan\n  variables { x = %s }\n}\n"
	for _, value := range []string{"1e-1000000000", "-1e-1000000000", "[{ a = 0.01e-999999999 }]", "true ? 1 : 1e-1000000000"} {
		got, skipped := mustImport(t, fmt.Sprintf(run, value))
		if len(got.Cases) != 0 || !slices.Equal(skipped, []Skipped{{"a", "the value of x is not a constant a suite can hold"}}) {
			t.Errorf("%s: %v, %v", value, got, skipped)
		}
	}
	for _, value := range []string{"0", "-0", "0.000", "0e-1000000000", "\"1e-1000000000\"", "1e-1000"} {
		if got, skipped := mustImport(t, fmt.Sprintf(run, value)); len(got.Cases) != 1 || len(skipped) != 0 {
			t.Errorf("%s: %v, %v", value, got, skipped)
		}
	}
}

func TestImportListsNamesThatNormalizeAlike(t *testing.T) {
	src := "variables {\n  e\u0301 = 1\n}\nrun \"a\" {\n  command = plan\n  variables {\n    \u00e9 = 2\n  }\n}\nrun \"b\" {\n  command = plan\n}\n"
	got, skipped := mustImport(t, src)
	if len(got.Cases) != 1 || !slices.Equal(skipped, []Skipped{{"a", "it sets two variables whose names are the same text after Unicode normalization"}}) {
		t.Errorf("imported %v, skipped %v", got.Cases, skipped)
	}
}
