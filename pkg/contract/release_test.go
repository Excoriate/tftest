package contract

import (
	"fmt"
	"strings"
	"testing"

	"github.com/Excoriate/tftest/pkg/diagnostic"
	"github.com/zclconf/go-cty/cty"
)

// summary writes breaks as "x rule 1", loosened as "+x rule 1" and unchecked as
// "?x 1".
func summary(r ReleaseReport) string {
	var out []string
	for _, b := range r.Breaks {
		out = append(out, fmt.Sprintf("%s %s %d", b.Variable, b.Kind, b.Rule))
	}
	for _, b := range r.Loosened {
		out = append(out, fmt.Sprintf("+%s %s %d", b.Variable, b.Kind, b.Rule))
	}
	for _, u := range r.Unchecked {
		out = append(out, fmt.Sprintf("?%s %d", u.Variable, u.Rule))
	}
	return strings.Join(out, ", ")
}

func checkWitnesses(t *testing.T, old, new *Module, r ReleaseReport) {
	t.Helper()
	for i, b := range append(append([]Break{}, r.Breaks...), r.Loosened...) {
		if b.Witness == nil {
			continue
		}
		from, to := old, new
		if i >= len(r.Breaks) {
			from, to = new, old
		}
		if b.Witness.Accept != (i < len(r.Breaks)) {
			t.Errorf("%s %s: the witness does not state the old verdict", b.Variable, b.Kind)
		}
		if !newEvaluator(from).acceptsCall(*b.Witness) {
			t.Errorf("%s %s: the witness is not accepted by the looser version", b.Variable, b.Kind)
		}
		there := *b.Witness
		there.Given = declaredIn(to, there.Given)
		if newEvaluator(to).acceptsCall(there) {
			t.Errorf("%s %s: the witness is accepted by both", b.Variable, b.Kind)
		}
	}
}

// Every labelled pair of the compatibility study, by number. The verdicts were
// compared with terraform plan 1.14.6 on calls that pass each witness.
func TestCheckReleaseLabelledPairs(t *testing.T) {
	rx := func(p string) string { return strVar(`can(regex("` + p + `", var.x))`) }
	typed := func(typ string, conditions ...string) string { return declare("x", typ, "", conditions...) }
	optional := func(conditions ...string) string { return declare("x", "string", `"a"`, conditions...) }
	y := declare("y", "string", `"p"`)
	each := func(p string) string {
		return typed("list(string)", `alltrue([for s in var.x : can(regex("`+p+`", s))])`)
	}
	for _, tt := range []struct{ name, old, new, want string }{
		{"01 pattern tightened", rx("^[a-z]+$"), rx("^[a-z]{3,8}$"), "x rule 1"},
		{"02 leading letter", rx("^[a-z0-9-]+$"), rx("^[a-z][a-z0-9-]*$"), "x rule 1"},
		{"03 pattern loosened", rx("^[a-z]{3,8}$"), rx("^[a-z]+$"), "+x rule 1, ?x 1"},
		{"04 equal patterns", rx("^[a-z]+$"), rx("^[a-z]{1,}$"), "?x 1"},
		{"05 length", strVar(`length(var.x) <= 63`), strVar(`length(var.x) <= 32`), "x rule 1"},
		{"06 number range", typed("number", `var.x >= 1 && var.x <= 10`), typed("number", `var.x >= 2 && var.x <= 10`), "x rule 1"},
		{"07 fraction", typed("number", `var.x >= 1`), typed("number", `var.x > 0`), "+x rule 1, ?x 1"},
		{"08 step", typed("number", `var.x >= 1`), typed("number", `var.x >= 1`, `var.x % 2 == 0`), "x rule 2"},
		{"09 list narrowed", strVar(`contains(["a", "b", "c"], var.x)`), strVar(`contains(["a", "b"], var.x)`), "x rule 1"},
		{"10 list widened", strVar(`contains(["a", "b"], var.x)`), strVar(`contains(["a", "b", "c"], var.x)`), "+x rule 1, ?x 1"},
		{"11 rewritten", strVar(`contains(["a", "b"], var.x)`), strVar(`var.x == "a" || var.x == "b"`), "?x 1"},
		{"12 rule removed", rx("^[a-z]+$"), strVar(), "+x rule 1"},
		{"13 rule added", strVar(), rx("^[a-z]+$"), "x rule 1"},
		{"14 required input", optional(), optional() + declare("y", "string", ""), "y required 0"},
		{"15 optional input", optional(), optional() + y, ""},
		{"16 default removed", optional(), strVar(), "x default-removed 0"},
		{"17 default changed", optional(), declare("x", "string", `"b"`), "?x 0"},
		{"18 default now invalid", declare("x", "string", `"ab"`), declare("x", "string", `"ab"`, `length(var.x) >= 3`), "x rule 1"},
		{"19 not nullable", optional(), strings.Replace(optional(), "  type", "  nullable = false\n  type", 1), "?x 0"},
		{"20 nullable", strings.Replace(optional(), "  type", "  nullable = false\n  type", 1), optional(), "?x 0"},
		{"21 string to number", strVar(), typed("number"), "x type 0"},
		{"22 number to string", typed("number"), strVar(), "+x type 0, ?x 0"},
		{"23 list to set", typed("list(string)"), typed("set(string)"), "?x 0"},
		{"24 list items", typed("list(string)"), typed("list(number)"), "x type 0"},
		{"25 map items", typed("map(string)"), typed("map(number)"), "x type 0"},
		{"26 attribute required", typed("object({ a = string })"), typed("object({ a = string, b = string })"), "x type 0"},
		{"27 attribute optional", typed("object({ a = string })"), typed("object({ a = string, b = optional(string) })"), "?x 0"},
		{"28 attribute removed", typed("object({ a = string, b = string })"), typed("object({ a = string })"), "+x type 0, ?x 0"},
		{"29 attribute default", typed(`object({ a = optional(string, "x") })`), typed(`object({ a = optional(string, "y") })`), "?x 0"},
		{"30 map keys", typed("map(string)"), typed("map(string)", `alltrue([for k, v in var.x : can(regex("^[a-z]+$", k))])`), "x rule 1"},
		{"31 list items tightened", each("^[a-z]+$"), each("^[a-z]{3,}$"), "x rule 1"},
		{"32 list length", typed("list(string)"), typed("list(string)", `length(var.x) <= 3`), "x rule 1"},
		{"33 reads another input", optional() + y, optional(`var.x != var.y`) + y, "x rule 1"},
		{"34 compared lengths", optional(`length(var.x) <= length(var.y)`) + y, optional(`length(var.x) < length(var.y)`) + y, "x rule 1"},
		{"35 prefix", strVar(`startswith(var.x, "prod-")`), strVar(`startswith(var.x, "prd-")`), "x rule 1, +x rule 1"},
		{"36 unsupported", strVar(`can(cidrnetmask(var.x)) && endswith(var.x, "/24")`), strVar(`can(cidrnetmask(var.x)) && endswith(var.x, "/28")`), "?x 1"},
		{"37 removed", optional() + y, y, "x removed 0"},
		{"38 renamed", optional(), declare("x2", "string", `"a"`), "x removed 0"},
		{"40 message", rx("^[a-z]+$"), strings.Replace(rx("^[a-z]+$"), "private", "other", 1), ""},
		{"42 output removed", optional() + "output \"id\" {\n  value = var.x\n}\n", optional(), "id output 0"},
		{"43 any to string", "variable \"x\" {}\n", strVar(), "x type 0"},
		{"44 first item", typed("list(string)"), typed("list(string)", `length(var.x) == 0 || var.x[0] != ""`), "x rule 1"},
		{"45 two switches", declare("x", "bool", "false") + declare("y", "bool", "false"), declare("x", "bool", "false", `!(var.x && var.y)`) + declare("y", "bool", "false"), "x rule 1"},
		{"46 type and rule", strVar(`length(var.x) > 0`), typed("number", `var.x >= 0`), "x type 0, x rule 1"},
		{"47 branch dropped", rx("^(dev|stg|prd)-[a-z]{2,4}-[0-9]{2}$"), rx("^(dev|prd)-[a-z]{2,4}-[0-9]{2}$"), "x rule 1"},
		{"48 modulus", typed("number", `var.x % 3 == 0 && var.x <= 100`), typed("number", `var.x % 6 == 0 && var.x <= 100`), "x rule 1"},
		{"49 list in a default", optional(`contains(var.y, var.x)`) + declare("y", "list(string)", `["a", "b"]`), optional(`contains(var.y, var.x)`) + declare("y", "list(string)", `["a"]`), "x rule 1, ?y 0"},
		{"50 minimum raised", strVar(`length(var.x) >= 3`, `can(regex("^[a-z]+$", var.x))`), strVar(`length(var.x) >= 5`, `can(regex("^[a-z]+$", var.x))`), "x rule 1"},
		{"51 hole in a class", rx("^[a-z]+$"), rx("^[a-km-z]+$"), "x rule 1"},
		{"52 end of a class", rx("^[a-z]+$"), rx("^[a-y]+$"), "x rule 1"},
		{"53 negated class", rx("^[^ ]+$"), rx("^[^ _]+$"), "x rule 1"},
		{"54 reserved prefix", rx("^[a-z]+$"), strVar(`can(regex("^[a-z]+$", var.x))`, `!can(regex("^aws", var.x))`), "x rule 2"},
		{"55 odd length", strVar(`length(var.x) >= 1 && length(var.x) <= 63`), strVar(`length(var.x) >= 1 && length(var.x) <= 63 && length(var.x) % 2 == 1`), "x rule 1"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			old, new := parsed(t, tt.old), parsed(t, tt.new)
			got := CheckRelease(old, new, Suite{})
			if s := summary(got); s != tt.want {
				t.Errorf("got %q, want %q", s, tt.want)
			}
			checkWitnesses(t, old, new, got)
		})
	}
}

func TestCheckReleaseAcrossVariables(t *testing.T) {
	env := declare("env", "string", "", `contains(["dev", "prd"], var.env)`)
	strict := declare("strict", "bool", "false")
	local := func(n string) string {
		return "locals { least = var.strict ? " + n + " : 2 }\n" + strict + strVar(`length(var.x) >= local.least`)
	}
	size := func(n string) string { return strVar(`length(var.x) <= ` + n) }
	guard := declare("y", "string", `"strict"`, `var.y != "strict" || length(var.x) >= 3`)
	three := declare("x", "bool", "false", `!(var.x && var.y && var.z)`)
	switches := declare("y", "bool", "false") + declare("z", "bool", "false")
	for _, tt := range []struct{ name, old, new, want string }{
		{"a required input is filled in", size("10") + env, size("8") + env, "x rule 1"},
		{"a late input beside a required one", strVar(`var.env != "" && can(regex("^[a-z]{2,60}[0-9]{2}$", var.x))`) + env, strVar(`var.env != "" && can(regex("^[a-z]{2,60}[0-46-9]{2}$", var.x))`) + env, "x rule 1"},
		{"a value for the other input", strVar() + env, strVar(`var.env != "prd" || length(var.x) >= 5`) + env, "x rule 1"},
		{"through a local", local("5"), local("6"), "x rule 1"},
		{"three switches", declare("x", "bool", "false") + switches, three + switches, "x rule 1"},
		{"new input rejects old calls", strVar(), strVar() + guard, "y rule 1, ?y 0"},
		{"new input with a bad default", strVar(), strVar() + declare("y", "number", "5", `var.y >= 10`), "y default 1"},
		{"another rule already rejects them", declare("x", "string", `"abc"`, `length(var.x) >= 1`) + declare("y", "string", `"q"`, `length(var.x) >= 3 && var.y != ""`),
			declare("x", "string", `"abc"`, `length(var.x) >= 2`) + declare("y", "string", `"q"`, `length(var.x) >= 3 && var.y != ""`), "?x 1"},
		{"a required input nobody can decide", size("10") + declare("n", "string", "", `can(cidrhost(var.n, 0))`), size("8") + declare("n", "string", "", `can(cidrhost(var.n, 0))`), "x rule 1, ?n 0"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			old, new := parsed(t, tt.old), parsed(t, tt.new)
			got := CheckRelease(old, new, Suite{})
			if s := summary(got); s != tt.want {
				t.Errorf("got %q, want %q", s, tt.want)
			}
			checkWitnesses(t, old, new, got)
		})
	}
	// A message is evaluated for every value, so an input that only a message reads can
	// make a plan fail.
	plain, other := strVar(`var.x != ""`), declare("y", "string", `"a"`, `var.y != ""`)
	says := func(text string) string { return strings.Replace(plain, `"private text"`, text, 1) }
	for name, tt := range map[string]struct{ message, want string }{
		"inserted":            {`"No ${var.y}"`, "x message 1"},
		"inserted by a local": {`local.l`, "?x 1"},
		"its length":          {`"No ${length(var.y)}"`, "x message 1"},
		"guarded":             {`var.y == null ? "No." : "No ${var.y}"`, "?x 1"},
	} {
		local := ""
		if tt.message == "local.l" {
			local = "locals {\n  l = \"No ${var.y}\"\n}\n"
		}
		old, m := parsed(t, plain+other), parsed(t, says(tt.message)+other+local)
		got := CheckRelease(old, m, suiteOf(t, "variables: {y: {accept: [null]}}"))
		if s := summary(got); s != tt.want {
			t.Errorf("%s: got %q, want %q", name, s, tt.want)
		}
		checkWitnesses(t, old, m, got)
	}
	// Null is the last of many values to try, and a search can end before it.
	var names []string
	for i := range 40 {
		names = append(names, fmt.Sprintf("%q", fmt.Sprint("name", i)))
	}
	long := declare("y", "string", `"name1"`, `var.y == null ? true : contains([`+strings.Join(names, ", ")+`], var.y)`)
	never := declare("y", "string", `"a"`, `var.y != null`)
	costly := strVar(`can(regex("^(([a-z]{0,30}){0,30}x?){0,1}$", var.x))`)
	for name, tt := range map[string]struct{ x, y, want string }{
		"null after many others":   {plain, long, "x message 1"},
		"null is refused":          {plain, never, ""},
		"the search ends too soon": {costly, never, "?x 1"},
	} {
		if got := summary(CheckRelease(parsed(t, tt.x+tt.y), parsed(t, strings.Replace(tt.x, `"private text"`, `"No ${var.y}"`, 1)+tt.y), Suite{})); got != tt.want {
			t.Errorf("%s: got %q, want %q", name, got, tt.want)
		}
	}
	// A new output that fails before an engine knows any input, but not for the default.
	first := "output \"o\" {\n  value = try(null == (var.y > 2), true) ? 1 : [][0]\n}\n"
	if got := summary(CheckRelease(parsed(t, plain+other), parsed(t, plain+other+first), Suite{})); got != "output.o value 0" {
		t.Errorf("a new output that always fails: %q", got)
	}
	got := CheckRelease(parsed(t, size("10")+env), parsed(t, size("8")+env), Suite{})
	if got.Breaks[0].Witness.Given["env"] == cty.NilVal {
		t.Error("the witness leaves out a required input")
	}
}

// The same text can still decide differently, so these must not pass in silence.
func TestCheckReleaseUnchangedRules(t *testing.T) {
	for _, tt := range []struct{ name, src, want string }{
		{"decided by its inputs alone", strVar(`can(cidrhost(var.x, 0))`), ""},
		{"reads a file", strVar(`contains(jsondecode(file("sizes.json")), var.x)`), "?x 1"},
		{"reads a resource", strVar(`var.x != data.aws_region.now.name`), "?x 1"},
		{"reads a file through a local", "locals { ok = fileset(\".\", \"*\") }\n" + strVar(`contains(local.ok, var.x)`), "?x 1"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := summary(CheckRelease(parsed(t, tt.src), parsed(t, "\n\n"+tt.src), Suite{})); got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
	if got := CheckRelease(nil, parsed(t, strVar()), Suite{}); len(got.Unchecked) != 1 {
		t.Errorf("a missing module passed: %v", got)
	}
}

// The same call in every form a suite can give it. Terraform 1.14.6 and OpenTofu 1.9.1
// accept each on the old version and refuse it on the new one.
func TestReleaseTriesEachSuppliedCall(t *testing.T) {
	const (
		four   = `length(split(".", var.x)) == 4`
		secret = `!(var.x == "10.9.8.7" && var.y == "qq-42")`
	)
	x := func(more, message string, rules ...string) string {
		return declare("x", "string", more, append([]string{four}, rules...)...) + "#" + message
	}
	withMessage := func(src string) string {
		src, message, _ := strings.Cut(src, "#")
		return strings.Replace(src, `"private text"`, `"`+message+`"`, 1)
	}
	y, z := declare("y", "string", `"a"`, `var.y != ""`), declare("z", "string", `"a"`, `var.z != ""`)
	given := func(variable, value, given string) string {
		return "cases:\n  - {variable: " + variable + ", value: " + value + ", given: {" + given + "}, expect: accept}\n"
	}
	null := map[string]string{
		"x first":        given("x", "10.0.0.1", "y: null"),
		"y first":        given("y", "null", "x: 10.0.0.1"),
		"a third first":  given("z", "b", "y: null, x: 10.0.0.1"),
		"separate cases": "variables: {x: {accept: [10.0.0.1]}, y: {accept: [null]}}\n",
	}
	both := map[string]string{"x first": given("x", "10.9.8.7", "y: qq-42"), "y first": given("y", "qq-42", "x: 10.9.8.7"), "a third first": given("z", "b", "y: qq-42, x: 10.9.8.7")}
	for _, tt := range []struct {
		name, old, new string
		suites         map[string]string
		want           string
	}{
		{"a message", x("", "no"), x("", "no ${var.y}"), null, "x message 1"},
		{"a message, x optional", x(`"10.0.0.2"`, "no"), x(`"10.0.0.2"`, "no ${var.y}"), map[string]string{"only y": "variables: {y: {accept: [null]}}"}, "x message 1"},
		{"a rule", x("", "no"), x("", "no", secret), both, "x rule 2"},
		{"a rule, x at its default", x(`"10.9.8.7"`, "no"), x(`"10.9.8.7"`, "no", `!(var.x == "10.9.8.7" && length(split("w", var.y)) == 3)`), map[string]string{"only y": "variables: {y: {accept: [awbwc]}}"}, "x rule 2"},
		{"a rule of a new variable", x(`"10.0.0.2"`, "no"), x(`"10.0.0.2"`, "no") + "\n" + declare("n", "string", `"a"`, secret+` || var.n == ""`), both, "n rule 1"},
		{"nothing", x("", "no"), x("", "no"), null, ""},
	} {
		for form, suite := range tt.suites {
			old := parsed(t, withMessage(tt.old)+"\n"+y+z)
			next, added, _ := strings.Cut(tt.new, "\n"+`variable "n"`)
			if added != "" {
				added = `variable "n"` + added
			}
			new := parsed(t, withMessage(next)+"\n"+added+y+z)
			s := suiteOf(t, suite)
			for _, r := range TestInputs(old, s) {
				if r.Status != diagnostic.Pass {
					t.Fatalf("%s, %s: the suite does not hold for the old version: %v", tt.name, form, r)
				}
			}
			r := CheckRelease(old, new, s)
			if got := summary(r); got != tt.want {
				t.Errorf("%s, %s: %q, want %q", tt.name, form, got, tt.want)
			}
			checkWitnesses(t, old, new, r)
		}
	}
}

// A call of the suite sets what it says and nothing else, in both versions. Accepts is
// what the engines make of the call on each.
func TestReleaseKeepsWhatACallLeavesOut(t *testing.T) {
	block := func(name, def, condition, message string) string {
		kind := map[bool]string{def == "true": "bool", strings.HasPrefix(def, `"`): "string"}[true]
		if kind == "" {
			kind = "number"
		}
		return "variable \"" + name + "\" {\n  type = " + kind + "\n  default = " + def + "\n  validation {\n    condition = " + condition + "\n    error_message = " + message + "\n  }\n}\n"
	}
	const pick = `var.x ? var.y : var.z != null`
	y, z := "variable \"y\" {\n  type = bool\n  default = false\n}\n", block("z", `"ok"`, `var.z != ""`, `"No."`)
	old := block("x", "true", pick, `"No."`) + y + z
	calls := map[string]string{
		"z tested": "{variable: z, value: null, given: {y: true}, expect: accept}", "y tested": "{variable: y, value: true, given: {z: null}, expect: accept}",
		"the default named": "{variable: z, value: null, given: {y: true, x: true}, expect: accept}",
	}
	set := map[string]string{"y": "true", "z": "null"}
	sum := func(def, more string) string {
		return block("x", def, `var.x + length(var.z == null ? "" : var.z) < 10`+more, `"No."`) + z
	}
	for _, tt := range []struct {
		name, old, new string
		calls, set     map[string]string
		accepts        [2]bool
		want           string
	}{
		{"a message", old, block("x", "true", pick, `"No ${var.z}"`) + y + z, calls, set, [2]bool{true, false}, "x message 1"},
		{"a rule", old, block("x", "true", "("+pick+") && !(var.x && var.z == null)", `"No."`) + y + z, calls, set, [2]bool{true, false}, "x rule 1"},
		{"a new variable", old, old + block("n", "1", `var.n == 1 && !(var.x && var.y && var.z == null)`, `"No."`), calls, set, [2]bool{true, false}, "n rule 1"},
		{"the default of each version", sum("1", ""), sum("5", " && true"), map[string]string{"z tested": "{variable: z, value: sevenxx, expect: accept}"}, map[string]string{"z": `"sevenxx"`}, [2]bool{true, false}, "x rule 1, ?x 0"},
	} {
		for form, call := range tt.calls {
			was, is := parsed(t, tt.old), parsed(t, tt.new)
			r := CheckRelease(was, is, suiteOf(t, "cases: ["+call+"]"))
			if got := summary(r); got != tt.want {
				t.Errorf("%s, %s: %q, want %q", tt.name, form, got, tt.want)
			}
			checkWitnesses(t, was, is, r)
			if own := tt.name == "the default of each version"; own != (len(r.Breaks) > 0 && r.Breaks[0].Witness == nil) {
				t.Errorf("%s, %s: a case cannot say which default it means: %+v", tt.name, form, r.Breaks)
			}
		}
		for _, engine := range enginesOrNone(t) {
			for i, src := range []string{tt.old, tt.new} {
				if got := planAccepts(t, engine, src, tt.set); got != tt.accepts[i] {
					t.Errorf("%s, version %d: %s accepts it: %t", tt.name, i+1, engine, got)
				}
			}
		}
	}
	// Without the suite nothing finds the call, and that is not a clean answer.
	message := parsed(t, block("x", "true", pick, `"No ${var.z}"`)+y+z)
	if got := summary(CheckRelease(parsed(t, old), message, Suite{})); got != "?x 1" {
		t.Errorf("no suite: %q", got)
	}
	// The old version refuses the call, because x keeps a default that its rule rejects.
	refused := suiteOf(t, "cases: [{variable: z, value: null, expect: accept}]")
	if got := CheckRelease(parsed(t, old), message, refused); len(got.Breaks) != 0 {
		t.Errorf("a call that never worked is called broken: %+v", got.Breaks)
	}
}

// The old default needs a second input, so a call that sets nothing never worked. Each
// call that sets only the second one gets the new default.
func TestReleaseListsEveryChangedDefault(t *testing.T) {
	network := func(def, otherwise string) string {
		return declare("subnet", "string", "null") + declare("network", "string", def, `var.network == "custom" ? var.subnet != null : `+otherwise)
	}
	const old, breaking, harmless = `"custom"`, `var.subnet == null`, `true`
	call := suiteOf(t, "variables: {subnet: {accept: [s-1]}}")
	for _, tt := range []struct {
		name, was, is, rule string
		suite               Suite
		want                string
	}{
		{"the call of the suite breaks", old, `"managed"`, breaking, call, "network rule 1, ?network 0"},
		{"no suite", old, `"managed"`, breaking, Suite{}, "?network 0"},
		{"nothing breaks", old, `"managed"`, harmless, call, "?network 0"},
		{"the same default", old, old, breaking, call, ""},
	} {
		was, is := parsed(t, network(tt.was, tt.rule)), parsed(t, network(tt.is, tt.rule))
		r := CheckRelease(was, is, tt.suite)
		if got := summary(r); got != tt.want {
			t.Errorf("%s: got %q, want %q", tt.name, got, tt.want)
		}
		checkWitnesses(t, was, is, r)
	}
	for _, engine := range enginesOrNone(t) {
		for def, want := range map[string]bool{old: true, `"managed"`: false} {
			if got := planAccepts(t, engine, network(def, breaking), map[string]string{"subnet": `"s-1"`}); got != want {
				t.Errorf("network = %s: %s accepts it: %t", def, engine, got)
			}
		}
	}
}

// A message fails for an input that is null or that text cannot hold. Where the search
// finds no such call, only a declaration or a rule that no other input can change shows
// that there is none.
func TestReleaseListsAMessageThatCanFail(t *testing.T) {
	const pattern = `can(regex("^[a-z][a-z0-9-]{2,30}$", var.x))`
	says := func(src, name string) string {
		return strings.Replace(src, `"private text"`, `"No ${var.`+name+`}."`, 1)
	}
	on := declare("on", "bool", "true")
	named := declare("x", "string", `"app"`, `!var.on || `+pattern) + on
	needed := declare("x", "string", `"app"`, `!var.on || var.x != null`) + on
	path := declare("path", "string", `"/"`, `startswith(var.path, "/")`)
	fixed := func(src string) string { return strings.Replace(src, "  type", "  nullable = false\n  type", 1) }
	untyped := strings.Replace(declare("x", "any", "", `length(var.x) >= 2`), "  type = any\n", "", 1)
	for _, tt := range []struct{ name, old, new, want string }{
		{"null beside a switch", named, says(named, "x"), "?x 1"},
		{"null beside a switch, in the message of another", path + needed, says(path, "x") + needed, "?path 1"},
		{"a list without a type", untyped, says(untyped, "x"), "?x 1"},
		{"a list", declare("x", "list(string)", "", `length(var.x) >= 2`), says(declare("x", "list(string)", "", `length(var.x) >= 2`), "x"), "x message 1"},
		{"null stood for the default", path + fixed(declare("x", "string", `"app"`, `var.x != null`)), says(path, "x") + declare("x", "string", `"app"`, `var.x != null`), "x rule 1, ?path 1, ?x 0"},
		{"a new input", path, says(path, "x") + declare("x", "string", `"app"`), "?path 1"},
		// Ordinary inputs that cannot be null keep a clean answer.
		{"its own rule refuses null", strVar(pattern), says(strVar(pattern), "x"), ""},
		{"not nullable", fixed(named), says(fixed(named), "x"), ""},
		{"a number", fixed(declare("x", "number", "", `var.x > 2`)), says(fixed(declare("x", "number", "", `var.x > 2`)), "x"), ""},
	} {
		was, is := parsed(t, tt.old), parsed(t, tt.new)
		r := CheckRelease(was, is, Suite{})
		if got := summary(r); got != tt.want {
			t.Errorf("%s: got %q, want %q", tt.name, got, tt.want)
		}
		checkWitnesses(t, was, is, r)
	}
	for _, engine := range enginesOrNone(t) {
		for src, vars := range map[string]map[string]string{named: {"on": "false", "x": "null"}, untyped: {"x": `["a", "b"]`}} {
			if !planAccepts(t, engine, src, vars) || planAccepts(t, engine, says(src, "x"), vars) {
				t.Errorf("%s does not break on the new message of\n%s", engine, src)
			}
		}
	}
}

// A suite of any size is tried whole, however little the search may spend.
func TestSuppliedCallsAreNotLimited(t *testing.T) {
	many := make([]string, 60)
	for i := range many {
		many[i] = fmt.Sprintf("%q", strings.Repeat("a", i%50+1))
	}
	s := suiteOf(t, "variables: {x: {accept: ["+strings.Join(many, ", ")+", aqbqcqd]}}")
	old, new := strVar(`can(regex("^.{1,900}$", var.x))`), strVar(`can(regex("^.{1,900}$", var.x)) && length(split("q", var.x)) != 4`)
	if got := summary(CheckRelease(parsed(t, old), parsed(t, new), s)); got != "x rule 1" {
		t.Errorf("got %q", got)
	}
}

// The engines name the message in the first pair and the rule in the second.
func TestReleaseNamesTheCause(t *testing.T) {
	const old = "variable \"x\" {\n  type = string\n  default = \"a\"\n}\n"
	added := func(condition, message string) string {
		return old + "variable \"y\" {\n  default = \"b\"\n  validation {\n    condition = " + condition + "\n    error_message = " + message + "\n  }\n}\n"
	}
	for _, tt := range [][3]string{
		{`var.y != ""`, `"No ${var.x}"`, "y message 1"}, {`var.x != null || var.y == ""`, `"No."`, "y rule 1"}, {`length(var.y) == 1`, `"${var.x == null ? var.x : "a"}b"`, "y message 1"},
		// A condition that cannot be evaluated rejects nothing.
		{`var.y == split("-", var.x)[1]`, `"No."`, "y value 1"}, {`var.y == split("-", var.x)[0]`, `"No."`, "y default 1"},
	} {
		was, is := parsed(t, old), parsed(t, added(tt[0], tt[1]))
		r := CheckRelease(was, is, Suite{})
		if got := summary(r); got != tt[2] {
			t.Errorf("%s with %s: %q, want %q", tt[0], tt[1], got, tt[2])
		}
		checkWitnesses(t, was, is, r)
	}
}

// Only the suite knows this value: the pattern gives no clue that it matters.
func TestCheckReleaseUsesTheSuite(t *testing.T) {
	old, new := strVar(`length(var.x) > 0`), strVar(`length(var.x) > 0 && length(split("q", var.x)) != 4`)
	s := suiteOf(t, `variables: {x: {accept: [aqbqcqd]}}`)
	if got := summary(CheckRelease(parsed(t, old), parsed(t, new), Suite{})); got != "?x 1" {
		t.Errorf("without the suite: %q", got)
	}
	if got := summary(CheckRelease(parsed(t, old), parsed(t, new), s)); got != "x rule 1" {
		t.Errorf("with the suite: %q", got)
	}
}
