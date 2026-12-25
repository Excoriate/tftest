package contract

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Excoriate/tftest/pkg/diagnostic"
	"github.com/zclconf/go-cty/cty"
)

func TestParseAndInspect(t *testing.T) {
	src := []byte(`variable "config" {
 type = object({ name = optional(string, "secret-default") })
 default = {}
 validation {
   condition = length(var.config.name) > 0
   error_message = "secret-message"
 }
}
variable "required" { type = string }
locals { answer = "secret-local" }
output "result" { value = local.answer }
`)
	m, ds := Parse("main.tf", src)
	if len(ds) != 0 {
		t.Fatalf("parse: %#v", ds)
	}
	v := m.Variables["config"]
	if !v.Default.GetAttr("name").RawEquals(cty.StringVal("secret-default")) || len(v.Rules) != 1 {
		t.Fatalf("bad variable: %#v", v)
	}
	if m.Variables["required"].Default != cty.NilVal {
		t.Fatal("required variable has default")
	}
	results := Inspect(m)
	if len(results) != 4 {
		t.Fatalf("inspect: %#v", results)
	}
	for _, r := range results {
		if strings.Contains(r.Message, "secret") {
			t.Fatal("leaked value")
		}
	}
}
func TestParseFailures(t *testing.T) {
	tests := []struct{ src, code string }{
		{`variable "x" { type = nonsense }`, "type"},
		{`variable "x" { default = var.y }`, "default"},
		{`variable "x" { validation { condition = var.y != "" error_message = "x" } }`, "parse"},
		{"variable \"x\" {\n validation {\n condition = var.y != \"\"\n error_message = \"x\"\n }\n}", "reference"},
		{"variable \"x\" {}\nvariable \"x\" {}", "duplicate"},
		{"locals { x = 1 }\nlocals { x = 2 }", "duplicate"},
	}
	for _, tt := range tests {
		_, ds := Parse("main.tf", []byte(tt.src))
		found := false
		for _, d := range ds {
			if d.Code == tt.code && d.Status == diagnostic.Error {
				found = true
			}
		}
		if !found {
			t.Errorf("%s: %#v", tt.code, ds)
		}
	}
}
func TestLoadFiles(t *testing.T) {
	dir := t.TempDir()
	for n, s := range map[string]string{"a.tf": "variable \"x\" {}", "b.tf": "variable \"x\" {}", "override.tf": "", "extra.tf.json": "{}", ".hidden.tf": "variable \"z\" {}", "ignored.tf~": ""} {
		if err := os.WriteFile(filepath.Join(dir, n), []byte(s), 0600); err != nil {
			t.Fatal(err)
		}
	}
	m, ds := Load(dir)
	if len(m.Variables) != 1 || len(ds) != 3 || ds[0].Code != "duplicate" || ds[1].Status != diagnostic.Unknown || ds[2].Status != diagnostic.Unknown {
		t.Fatalf("module %#v diagnostics %#v", m, ds)
	}
	_, ds = Parse("x.tf.json", []byte(`{}`))
	if len(ds) != 1 || ds[0].Status != diagnostic.Unknown {
		t.Fatal(ds)
	}
}

func TestParseReadsCountAndForEach(t *testing.T) {
	m, issues := Parse("main.tf", []byte(`resource "a" "b" { count = 2 }
data "a" "b" { for_each = nope(data.x.y) }
module "m" {
  source   = "./m"
  count    = 1
  for_each = {}
}
output "count" { value = 1 }
provider "p" { for_each = {} }
resource "a" { count = 3 }
`))
	if len(issues) != 0 {
		t.Fatalf("reading count and for_each reported %v", issues)
	}
	var got []string
	for _, r := range m.repeats {
		got = append(got, fmt.Sprintf("%s:%d:%t", r.name, r.expr.Range().Start.Line, r.both))
	}
	if want := "[count:1:false for_each:2:false count:5:true for_each:6:true count:10:false]"; fmt.Sprint(got) != want {
		t.Errorf("got %v, want %s", got, want)
	}
}

// Planned by Terraform 1.14.6 and OpenTofu 1.9.1, which agree on every row. OpenTofu
// 1.9 has no ephemeral, and deprecated was asked of Terraform 1.16.5.
func TestVariableSettings(t *testing.T) {
	read := map[string]func(*Variable) bool{
		"nullable": func(v *Variable) bool { return v.Nullable }, "sensitive": func(v *Variable) bool { return v.sensitive }, "ephemeral": func(v *Variable) bool { return v.ephemeral },
	}
	never := []string{"null", "[]", "{}", `upper("a")`, "var.x", "local.l", "other", `"${var.x}"`}
	refuses := func(name, value string) {
		_, issues := Parse("main.tf", []byte("variable \"x\" {\n  "+name+" = "+value+"\n}\n"))
		if len(issues) != 1 || issues[0].Status != diagnostic.Error || issues[0].Code != name || issues[0].Range.Start.Line != 2 {
			t.Errorf("%s = %s: %v", name, value, issues)
		}
	}
	for name, get := range read {
		for value, want := range map[string]bool{
			"true": true, "false": false, `"true"`: true, `"false"`: false, `"1"`: true, `"0"`: false, "!true": false, "(true)": true, `"${"tr"}ue"`: true, "[false][0]": false, "1 == 1": true,
		} {
			if v := parsed(t, "variable \"x\" {\n  "+name+" = "+value+"\n}\n").Variables["x"]; get(v) != want {
				t.Errorf("%s = %s: got %t", name, value, !want)
			}
		}
		for _, value := range append([]string{"1", "0", `"yes"`, `"TRUE"`, `"True"`, `" true"`, `""`, "<<E\ntrue\nE", "tobool(1)"}, never...) {
			refuses(name, value)
		}
	}
	for _, name := range []string{"description", "deprecated"} {
		for _, value := range []string{`"a"`, `""`, "5", "true", "1/0", `"${1 + 1}"`, "<<E\nhi\nE", `["a"][0]`} {
			parsed(t, "variable \"x\" {\n  "+name+" = "+value+"\n}\n")
		}
		for _, value := range never {
			refuses(name, value)
		}
	}
	if v := parsed(t, `variable "x" {}`).Variables["x"]; !v.Nullable || v.sensitive || v.ephemeral {
		t.Errorf("without settings: %+v", v)
	}
	_, issues := Parse("main.tf", []byte("variable \"x\" {\n  nullable = \"false\"\n  default = null\n}\n"))
	if len(issues) != 1 || issues[0].Code != "default" {
		t.Errorf("a null default of a variable that is not nullable: %v", issues)
	}
}

// Both engines keep these names for the arguments of a module block.
func TestReservedVariableNames(t *testing.T) {
	for _, name := range []string{"source", "version", "providers", "count", "for_each", "depends_on", "lifecycle", "locals", "provider", "_"} {
		if _, issues := Parse("main.tf", []byte(`variable "`+name+`" {}`)); len(issues) != 1 || issues[0].Status != diagnostic.Error || issues[0].Code != "declaration" {
			t.Errorf("%s: %v", name, issues)
		}
	}
	for _, name := range []string{"var", "local", "each", "enabled", "self", "module", "terraform", "path", "data", "versions", "_a"} {
		parsed(t, `variable "`+name+`" {}`)
	}
}

func TestShortTypeConstraints(t *testing.T) {
	declaration := func(ty, value string) string {
		return "variable \"x\" {\n  type = " + ty + "\n  default = " + value + "\n}\n"
	}
	for _, tt := range [][3]string{
		{"list", "[]", "list(any)"}, {"list", `[1, "a"]`, "list(any)"}, {"list", "null", "list(any)"}, {"map", "{}", "map(any)"}, {"map", `{ a = 1, b = "c" }`, "map(any)"},
	} {
		short, long := parsed(t, declaration(tt[0], tt[1])).Variables["x"], parsed(t, declaration(tt[2], tt[1])).Variables["x"]
		if !sameDeclaration(short, long) || !short.Default.RawEquals(long.Default) {
			t.Errorf("%s with %s: %#v %#v", tt[0], tt[1], short, long)
		}
	}
	for _, tt := range [][3]string{
		{"list", "[1, []]", "default"}, {"list", `"a"`, "default"}, {"map", "[]", "default"}, {"list", "[1e-9999999]", "number"}, {"map", "{ a = 1e1000 * 10 }", "number"}, {"set", "[]", "type"}, {"object", "{}", "type"}, {"tuple", "[]", "type"},
		{"(list)", "[]", "type"}, {`"list"`, "[]", "type"}, {`"string"`, `"a"`, "type"}, {"list(list)", "[]", "type"}, {"object({ a = list })", "{ a = [] }", "type"}, {"list()", "[]", "type"}, {"null", "null", "type"},
	} {
		if _, issues := Parse("main.tf", []byte(declaration(tt[0], tt[1]))); len(issues) != 1 || issues[0].Code != tt[2] {
			t.Errorf("%s with %s: %v, want %s", tt[0], tt[1], issues, tt[2])
		}
	}
}

// Both engines accept the value beside any of these messages. When the rule rejects,
// they show their own text for the first group and refuse to print the second.
func TestConstantMessages(t *testing.T) {
	for message, rejects := range map[string]diagnostic.Status{
		`""`: diagnostic.Pass, `"   "`: diagnostic.Pass, "null": diagnostic.Pass, "42": diagnostic.Pass, "false": diagnostic.Pass, `"${null}"`: diagnostic.Pass, "1/0": diagnostic.Pass, "<<E\nE\n": diagnostic.Pass,
		"[]": diagnostic.Error, "{}": diagnostic.Error, `["a"]`: diagnostic.Error,
	} {
		m := parsed(t, "variable \"x\" {\n  validation {\n    condition = var.x != \"b\"\n    error_message = "+message+"\n  }\n}\n")
		r := TestInputs(m, suiteOf(t, "variables: {x: {accept: [a], reject: [b]}}"))
		if r[0].Status != diagnostic.Pass || r[1].Status != rejects {
			t.Errorf("%s: %v", message, r)
		}
		found := emptyMessages(m.Variables["x"])
		if len(found) != 1 || found[0].Status != diagnostic.Error || found[0].Code != "message" || found[0].Message != "Expected a non-empty error message" || found[0].Range.Start.Line != 4 || found[0].Range.Start.Column != 5 {
			t.Errorf("%s: %v", message, found)
		}
	}
	for _, message := range []string{`"no"`, `"${var.x}"`, "local.gone", "[][0]"} {
		if found := emptyMessages(parsed(t, "variable \"x\" {\n  validation {\n    condition = var.x != \"b\"\n    error_message = "+message+"\n  }\n}\n").Variables["x"]); len(found) != 0 {
			t.Errorf("%s: %v", message, found)
		}
	}
	if found := emptyMessages(&Variable{Rules: []Rule{{}}}); len(found) != 0 {
		t.Errorf("a rule without a message: %v", found)
	}
}

// A number is as long as its token, not as its longest run of digits.
func TestLongNumbersInAnySpelling(t *testing.T) {
	zeros := strings.Repeat("0", maxNumberLength)
	for _, n := range []string{"1e" + zeros, "1E" + zeros, "1e+" + zeros, "1e-" + zeros, "1." + zeros[:6000] + "e" + zeros[:6000], "0" + zeros, "1." + zeros} {
		for _, src := range []string{declare("x", "number", n), declare("x", "number", "", "var.x == -"+n), "output \"o\" {\n  value = " + n + "\n}\n"} {
			_, issues := Parse("main.tf", []byte(src))
			if len(issues) != 1 || issues[0].Status != diagnostic.Unknown || issues[0].Code != numberCode || issues[0].Range.Start.Line < 2 {
				t.Errorf("%.12s of %d characters: %.200v", n, len(n), issues)
			}
		}
	}
	for _, src := range []string{
		declare("x", "number", "1e"+zeros[:maxNumberLength-2]), declare("x", "string", `"a1e`+zeros+`"`), "# 1e" + zeros + "\n" + declare("x", "number", "1"),
	} {
		parsed(t, src)
	}
}

// Both engines read such a literal as zero, so the answer about zero would be theirs,
// but it is not what the module says.
func TestModuleRefusesNumbersThatVanish(t *testing.T) {
	for _, n := range []string{"1e-1000000000", "1E-1000000000", "0.5e-1000000000", "123.4e-2000000000"} {
		for _, src := range []string{
			declare("x", "number", n), declare("x", "number", "-"+n), declare("x", "number", "", "var.x == "+n), declare("x", "list(number)", "[1, "+n+"]"),
			"variable \"x\" { type = object({ a = optional(number, " + n + ") }) }", "locals {\n  a = \"${" + n + "}\"\n}\n", "resource \"r\" \"r\" { count = " + n + " }",
		} {
			_, issues := Parse("main.tf", []byte(src))
			if len(issues) != 1 || issues[0].Status != diagnostic.Unknown || issues[0].Code != numberCode || issues[0].Range.Start.Line == 0 || strings.Contains(issues[0].Message, n) {
				t.Errorf("%s: %v", src, issues)
			}
		}
	}
	// HCL cannot read this exponent at all, so no engine loads the file.
	if _, issues := Parse("main.tf", []byte(declare("x", "number", "1e-99999999999"))); len(issues) != 1 || issues[0].Status != diagnostic.Error || issues[0].Code != "parse" {
		t.Errorf("an exponent that is too long: %v", issues)
	}
	for _, n := range []string{"0", "0.0", "0e-1000000000", "0.000E-1000000000", "1e-1000", "1e-7"} {
		parsed(t, declare("x", "number", n, "var.x == "+n))
	}
	parsed(t, "# 1e-1000000000\n"+declare("x", "string", `"1e-1000000000"`, `var.x != "a 1e-1000000000"`))
}

// Turning such a number into text takes minutes, so every row that calculates with it
// before it is refused runs into the limit of the test.
func TestExtremeNumbersAreFoundBeforeTheyAreUsed(t *testing.T) {
	const far = `-"1e-9999999"`
	x := func(more, condition string) string {
		return "variable \"x\" {\n" + more + "  validation {\n    condition = " + condition + "\n    error_message = \"no\"\n  }\n}\n"
	}
	block := func(head, body string) string { return head + " {\n  " + body + "\n}\n" }
	refused := map[string]string{
		"two templates": x("", `var.x > "a${"b${`+far+`}"}"`), "a product": x("", `var.x > "a${"1e-9999999" * 1}"`), "a conditional": x("", `var.x > "a${true ? `+far+` : 1}"`),
		"an index": x("", `var.x > "a${[`+far+`][0]}"`), "an object": x("", `var.x > "a${{ a = `+far+` }.a}"`), "text in parts": x("", `var.x > "a${-"1e-99${"99999"}"}"`),
		"the left side": x("", `"a${`+far+`}" > var.x`), "both sides": x("", `"a${`+far+`}" > "b${`+far+`}" && var.x > 1`),
		"a for": x("", `var.x > "a${[for n in ["1e-9999999"] : -n][0]}"`), "a for in a for": x("", `var.x > "a${[for l in [["1e-9999999"]] : [for n in l : -n]][0][0]}"`),
		"a default": x("  default = \"a${"+far+"}\"\n", "var.x != 0"), "a for in a default": x("  default = \"a${[for n in [\"1e-9999999\"] : n * 1][0]}\"\n", "var.x != 0"),
		"a description": x("  description = \"a${"+far+"}\"\n", "var.x != 0"), "a type": x("  type = object({ a = optional(string, \"a${"+far+"}\") })\n", "var.x != 0"),
		"a local": block("locals", `l = "a${`+far+`}"`), "a count": block(`resource "r" "r"`, `count = "a${`+far+`}" > 1`),
		"a number that a for builds": "variable \"x\" {\n  default = [for n in [9999999] : \"v${-\"1e-${n}\"}\"]\n}\n", "one beside the limit": "variable \"x\" {\n  default = [for n in [1001] : \"v${-\"1e-${n}\"}\"]\n}\n",
		"a product beyond the limit": block("locals", `l = "a${1e1000 * 1e1000 * 2}"`), "a product in a for": block("locals", `l = [for n in ["1e600"] : "a${n * n * n}"]`),
		"a dependency": block(`resource "r" "r"`, `depends_on = ["a${`+far+`}"]`), "a dependency of an output": block(`output "o"`, "value = 1\n  depends_on = [\"a${"+far+"}\"]"),
		"a dependency in a check": block(`check "c"`, "data \"r\" \"r\" {\n    depends_on = [\"a${"+far+"}\"]\n  }"),
		"a provider":              block(`resource "r" "r"`, `provider = "a${`+far+`}"`), "a provider's alias": block(`provider "p"`, `alias = "a${`+far+`}"`),
	}
	for name, src := range refused {
		_, issues := Parse("main.tf", []byte(src))
		if len(issues) != 1 || issues[0].Status != diagnostic.Unknown || issues[0].Code != numberCode || issues[0].Range.Start.Line == 0 {
			t.Errorf("%s: %v", name, issues)
		}
	}
	for name, src := range map[string]string{
		"text beside arithmetic in a for": block("locals", `ids = [for i, s in ["1e23456"] : { id = s, n = i + 1 }]`), "text that a for joins": block("locals", `ids = [for i, s in ["1e-9999999"] : "${s}-${i * 2}"]`),
		"text beside a sum": x("", `var.x != "1e-9999999" && -1 < 0`), "text beside a for": x("", `alltrue([for n in [1, 2] : n > 0]) && var.x != "1e-9999999"`),
		"numbers in a for": x("", `contains([for n in ["1", "2"] : n * 1], var.x)`), "text in a for that only compares": x("", `alltrue([for n in ["1e-9999999"] : n != var.x])`),
		"text in a for over an input": x("", `alltrue([for n in var.x : n > 1 || n == "1e-9999999"])`), "a sum in a template": x("", `"a${1 + 1}" == var.x`),
		"an output": block(`output "o"`, `value = "a${`+far+`}"`),
	} {
		if _, issues := Parse("main.tf", []byte(src)); len(issues) > 0 {
			t.Errorf("%s: %v", name, issues)
		}
	}
}

func TestModuleRefusesExtremeNumbers(t *testing.T) {
	const n = "1e-9999999"
	long := strings.Repeat("7", maxNumberLength+1)
	for _, src := range []string{
		declare("x", "number", n), declare("x", "set(number)", "["+n+", 1]"), declare("x", "number", `"`+n+`"`),
		"variable \"x\" { type = object({ a = optional(number, " + n + ") }) }", declare("x", "number", "", "var.x != "+n), declare("x", "number", "", `var.x * 1 > "`+n+`"`),
		"locals { a = [-" + n + "] }", "resource \"r\" \"r\" { count = " + n + " }", declare("x", "number", long), "locals { a = 1." + long + " }",
	} {
		_, issues := Parse("main.tf", []byte(src))
		if len(issues) != 1 || issues[0].Status != diagnostic.Unknown || issues[0].Code != "number" || issues[0].Range.Start.Line == 0 || strings.Contains(issues[0].Message, "9999999") {
			t.Errorf("%.80s: %v", src, issues)
		}
	}
	for _, src := range []string{
		declare("x", "number", "1e1000", "var.x > 1e-1000"), "# " + long + "\nlocals { a = 1 }",
		"output \"o\" { value = " + n + " }", "resource \"r\" \"r\" { size = " + n + " }",
	} {
		if _, issues := Parse("main.tf", []byte(src)); len(issues) > 0 {
			t.Errorf("%.80s: %v", src, issues)
		}
	}
}
