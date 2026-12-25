package contract

import (
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Excoriate/tftest/pkg/diagnostic"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"
)

// newLetter has an upper case since Unicode 16, so both engines give it back.
const newLetter = `upper("ɤ") == "ɤ"`

// A doubt holds a verdict back wherever the tested rule needs the part it is in, and
// nowhere else. Accepts is what both engines answer to x = 1.
func TestDoubtsAreNeverLost(t *testing.T) {
	t.Parallel()
	number := func(name, value string, conditions ...string) string {
		return declare(name, "number", value, conditions...)
	}
	text := func(name, value, condition string) string { return declare(name, "string", value, condition) }
	message := func(src, text string) string { return strings.Replace(src, `"private text"`, text, 1) }
	local := func(text string) string { return "locals {\n  l = " + text + "\n}\n" }
	x := number("x", "1", "var.x > 0")
	readsY, readsL := number("x", "1", `var.x > 0 && var.y != ""`), number("x", "1", "var.x > 0 || local.l")
	const fails = newLetter + " ? [][0] : true"
	for _, tt := range []struct {
		name, src string
		held      bool
		accepts   bool
	}{
		// The rule of a default that the tested rule reads.
		{"a default whose rule is in doubt", readsY + text("y", `"ɤ"`, "upper(var.y) != var.y"), true, false},
		{"its message is", readsY + message(text("y", `"a"`, `var.y != ""`), newLetter+` ? [][0] : "Y."`), true, false},
		{"through a second default", readsY + text("y", `"a"`, `var.y != "" && var.z != ""`) + text("z", `"ɤ"`, "upper(var.z) != var.z"), true, false},
		{"through a local of the default", readsY + text("y", `"a"`, `var.y != "" || local.l`) + local(fails), true, false},
		{"a length", readsY + text("y", `"क्त"`, "length(var.y) == 1"), true, false},
		{"a class", readsY + text("y", `"ʕ"`, `!can(regex("\\p{Ll}", var.y))`), true, false},
		{"an unsupported function does not count", readsY + text("y", `"a"`, `abs(1) == 1 && var.y != ""`), false, true},

		// The message of an accepted value.
		{"the message", message(x, newLetter+` ? [][0] : "Bad."`), true, false},
		{"the message, when the rule holds", message(x, `var.x == 0 ? "Bad." : (`+newLetter+` ? [][0] : "Bad.")`), true, false},
		{"the message inside try", message(x, `try(`+newLetter+` ? [][0] : "a", split("-", "a")[1])`), true, false},
		{"the message reads a local", message(x, `"v ${local.l}"`) + local(fails), true, false},
		// Nobody knows yet which branch it takes when an engine validates the module.
		{"a branch the message does not take", message(x, `var.x > 0 ? "Bad." : upper("ɤ")`), true, true},
		{"a branch that no input can choose", message(x, `true ? "Bad." : upper("ɤ")`), false, true},

		// A local, whatever the rule makes of it.
		{"a local after ||", readsL + local(fails), true, false},
		{"a local inside can", number("x", "1", "var.x > 0 || can(local.l)") + local(fails), true, false},
		{"a local of a local", readsL + "locals {\n  l = can(local.k)\n  k = " + fails + "\n}\n", true, false},
		{"hidden by length", readsL + local("length(["+fails+"]) == 1"), true, false},
		{"hidden by an attribute", readsL + local("{ a = "+fails+", b = true }.b"), true, false},
		{"hidden by an index", readsL + local("["+fails+", true][1]"), true, false},
		{"hidden by a for", readsL + local("length([for i in [1] : "+fails+"]) == 1"), true, false},
		{"hidden by keys", readsL + local("length(keys({ a = "+fails+" })) == 1"), true, false},
		{"a doubt settled by ||", readsL + local(`true || upper("ɤ") == "A"`), false, true},
		{"a doubt in the other branch", readsL + local(`true ? true : upper("ɤ") == "A"`), false, true},
		{"a local nobody reads", x + local(fails), false, false},
		{"an output", x + "output \"o\" {\n  value = " + fails + "\n}\n", false, false},
		{"a default nobody reads", x + text("y", `"ɤ"`, "upper(var.y) != var.y"), false, false},

		// The tested rule itself.
		{"hidden in the rule", number("x", "1", "var.x > 0 && length(["+fails+"]) == 1"), true, false},
		{"both ways inside can", number("x", "1", `var.x > 0 && can(`+newLetter+` ? [][0] : 1) == false`), true, true},
		{"try falls back", number("x", "1", `var.x > 0 && try(`+newLetter+` ? [][0] : "a", "b") == "a"`), true, false},

		// Text that becomes a number.
		{"a sum in a default", readsY + text("y", `"1e1001"`, "var.y + 0 > 5"), true, true},
		{"a comparison in a default", readsY + text("y", `"1e1001"`, "var.y < 5"), true, false},
		{"a negation in a local", readsL + text("y", `"1e1001"`, `var.y != ""`) + local("-var.y < 0"), true, true},
		{"put together in the rule", number("x", "1", `var.x > 0 && "1e${1000 + var.x}" > 5`), true, true},
		{"beside an unrelated sum", readsY + text("y", `"1e1001"`, `var.y == "1e1001" && 1 + 1 == 2`), false, true},
		{"its length in a sum", readsY + text("y", `"1e1001"`, `length(var.y) + 1 == 7`), false, true},
		{"in another item of a for", readsY + text("y", `"1e1001"`, `alltrue([for s in [var.y, "2"] : s == "1e1001" || s + 1 == 3])`), false, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			m, c := parsed(t, tt.src), Case{Variable: "x", Value: cty.NumberIntVal(1), Accept: true}
			want := diagnostic.Pass
			if tt.held {
				want = diagnostic.Unknown
			}
			r, truths := Evaluate(m, c)
			if r.Status != want || (truths != nil) == tt.held {
				t.Errorf("got %v, want %s", r, want)
			}
			if tt.held && (strings.Contains(r.Message, "ɤ") || strings.Contains(r.Message, "Unicode version of the engine") == strings.Contains(r.Message, numberRange)) {
				t.Errorf("the reason is unclear or shows a value: %s", r.Message)
			}
			c.Accept = false
			if r, _ := Evaluate(m, c); tt.held && r.Status != diagnostic.Unknown {
				t.Errorf("the expectation changes what is known: %v", r)
			}
			lint := Lint(m)
			at := slices.IndexFunc(lint, func(r diagnostic.Result) bool { return r.Subject == "x default" })
			if at < 0 || lint[at].Status != want {
				t.Errorf("lint: %v, want %s", lint, want)
			}
			if len(enginesOrNone(t)) == 0 {
				return
			}
			for _, engine := range engines(t) {
				if accepts := planAccepts(t, engine.name, tt.src, map[string]string{"x": "1"}); accepts != tt.accepts && !engine.disputes(r.Status, tt.accepts) {
					t.Errorf("%s accepts: %t, recorded %t", engine.name, accepts, tt.accepts)
				}
			}
		})
	}
}

// Without an error, the value that a doubt stands for can still decide: through can and
// try, through the type of a conditional, and through an operand that is no boolean.
// Accepts is what both engines answer.
func TestDoubtsBehindALostError(t *testing.T) {
	t.Parallel()
	const letter, number = "ɤ", "1e1001"
	hidden := func(doubt string) string { return `can(length([regex("X", try(` + doubt + `, "X"))]))` }
	for _, tt := range []struct {
		name, condition, value string
		want                   diagnostic.Status
		accepts                bool
	}{
		{"behind try and can", hidden("upper(var.x)"), letter, diagnostic.Unknown, false},
		{"a number behind them", hidden("var.x + 0"), number, diagnostic.Unknown, false},
		{"a negation behind them", hidden("-var.x"), number, diagnostic.Unknown, false},
		{"turned around", "!" + hidden("upper(var.x)"), letter, diagnostic.Unknown, true},
		{"try alone", `try(regex("X", upper(var.x)), "a") == "a"`, letter, diagnostic.Unknown, true},
		{"a pattern behind them", `can(length([regex("X", try(regex("(?i)ɤ", var.x), "X"))]))`, letter, diagnostic.Unknown, false},
		{"a length behind them", `can(length([regex("9", try(length(var.x), "9"))]))`, "क्त", diagnostic.Unknown, false},
		{"can around a comparison", `can(length([upper(var.x) == "ɤ" ? [][0] : 1]))`, letter, diagnostic.Unknown, false},

		{"the type of a conditional", `(var.x != "" ? 1 : upper(var.x)) == 1`, letter, diagnostic.Unknown, false},
		{"the other branch", `(var.x == "" ? upper(var.x) : 1) == 1`, letter, diagnostic.Unknown, false},
		{"in a tuple", `(true ? [1] : [for c in split("ɤ", upper(var.x)) : c]) == [1]`, letter + "b", diagnostic.Unknown, false},
		{"an inner conditional", `(var.x != "" ? 1 : (var.x == "b" ? 2 : lower(var.x))) == 1`, "Ɤ", diagnostic.Unknown, false},
		{"text beside true", `var.x != "" || upper(var.x)`, letter, diagnostic.Unknown, false},
		{"text beside false", `!(var.x == "" && upper(var.x))`, letter, diagnostic.Unknown, false},
		{"text before true", `upper(var.x) || var.x != ""`, letter, diagnostic.Unknown, false},
		{"a list beside true", `var.x != "" || [upper(var.x)]`, letter, diagnostic.Unknown, false},

		// The doubt cannot matter, or there is none.
		{"a boolean beside true", `var.x != "" || upper(var.x) == ""`, letter, diagnostic.Pass, true},
		{"a call beside true", `var.x != "" || (startswith(upper(var.x), "a"))`, letter, diagnostic.Pass, true},
		{"booleans in both branches", `var.x != "" ? true : !(upper(var.x) == "A")`, letter, diagnostic.Pass, true},
		{"texts in both branches", `(var.x != "" ? "b" : trimspace(upper(var.x))) == "b"`, letter, diagnostic.Pass, true},
		{"numbers in both branches", `(var.x != "" ? 1 : length(upper(var.x))) == 1`, letter, diagnostic.Pass, true},
		{"ordinary text", `can(regex("^[a-z]+$", lower(var.x)))`, "Abc", diagnostic.Pass, true},
		{"ordinary text behind try and can", "!" + hidden("upper(var.x)"), "abc", diagnostic.Pass, true},
		{"an ordinary number", `try(var.x + 0, 1) == 5`, "5", diagnostic.Pass, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			// The guard keeps an engine from settling the rule before it has the value.
			src := declare("x", "string", "", "var.x == null ? true : ("+tt.condition+")")
			c := Case{Variable: "x", Value: cty.StringVal(tt.value), Accept: true}
			r, truths := Evaluate(parsed(t, src), c)
			if r.Status != tt.want || (tt.want == diagnostic.Unknown && truths != nil) {
				t.Errorf("got %v, want %s", r, tt.want)
			}
			if len(enginesOrNone(t)) == 0 {
				return
			}
			for _, engine := range engines(t) {
				if accepts := planAccepts(t, engine.name, src, map[string]string{"x": hclText(t, c.Value)}); accepts != tt.accepts && !engine.disputes(r.Status, tt.accepts) {
					t.Errorf("%s accepts: %t, recorded %t", engine.name, accepts, tt.accepts)
				}
			}
		})
	}
}

// No command may count such a verdict as a witness or as a kill.
func TestHiddenDoubtsAreNoEvidence(t *testing.T) {
	hides := `!can(length([regex("X", try(upper(var.x), "X"))]))`
	m, s := parsed(t, declare("x", "string", "", `var.x == null ? true : `+hides)), suiteOf(t, "variables: {x: {accept: [a], reject: [ɤ]}}")
	for name, results := range map[string][]diagnostic.Result{"test inputs": TestInputs(m, s), "coverage": Coverage(m, s), "mutate": Mutate(m, s)} {
		if diagnostic.ExitCode(results) != 2 {
			t.Errorf("%s: %v", name, results)
		}
	}
	// Both engines agree with this suite, and with the module that has && for ||.
	m, s = parsed(t, declare("x", "string", "", `var.x == null ? true : (var.x == "ɤ" || `+hides+`)`)), suiteOf(t, "variables: {x: {accept: [ɤ], reject: [X]}}")
	if results, survivors, _ := Challenge(t.Context(), m, s); diagnostic.ExitCode(results) == 0 && len(survivors) == 0 {
		t.Errorf("a surviving edit was called killed: %v", results)
	}
}

// Luck is what 24 runs of both engines showed: false in some, unknown in others.
func TestComparisonsByLuck(t *testing.T) {
	x, one, two, q, null := cty.UnknownVal(cty.String), cty.NumberIntVal(1), cty.NumberIntVal(2), cty.StringVal("q"), cty.NullVal(cty.Number)
	object := func(a, b cty.Value) cty.Value { return cty.ObjectVal(map[string]cty.Value{"a": a, "b": b}) }
	tuple := func(items ...cty.Value) cty.Value { return cty.TupleVal(items) }
	table := func(items map[string]cty.Value) cty.Value { return cty.MapVal(items) }
	for _, tt := range []struct {
		name string
		a, b cty.Value
		luck bool
	}{
		{"one unknown, one different", object(x, one), object(q, two), true},
		{"one unknown, one equal", object(x, one), object(q, one), false},
		{"one unknown, one null", object(x, null), object(q, one), true},
		{"one unknown, both null", object(x, null), object(q, null), false},
		{"another type", object(x, one), object(q, q), false},
		{"against null", object(x, one), cty.NullVal(cty.DynamicPseudoType), false},
		{"all unknown", x, q, false},
		{"in a tuple", tuple(object(x, one)), tuple(object(q, two)), true},
		{"a tuple has an order", tuple(x, one), tuple(q, two), false},
		{"unknown inside, different beside", object(tuple(x, one), one), object(tuple(q, one), two), true},
		{"different later in a tuple", object(tuple(x, one), one), object(tuple(q, two), one), false},
		{"a map", table(map[string]cty.Value{"a": x, "b": q}), table(map[string]cty.Value{"a": q, "b": cty.StringVal("r")}), true},
		{"a map with another key", table(map[string]cty.Value{"a": x, "b": q}), table(map[string]cty.Value{"a": q, "c": q}), true},
		{"a longer map", table(map[string]cty.Value{"a": x, "b": q}), table(map[string]cty.Value{"a": q}), false},
	} {
		if got := compare(tt.a, tt.b) == byLuck; got != tt.luck {
			t.Errorf("%s: %t, want %t", tt.name, got, tt.luck)
		}
		l := newLogic()
		if _, err := l.current[hclsyntax.OpEqual].Impl.Call([]cty.Value{tt.a, tt.b}); (err != nil) != tt.luck || (l.doubt != "") != tt.luck {
			t.Errorf("%s: == gives %v and notes %q", tt.name, err, l.doubt)
		}
		if _, err := l.functions["contains"].Call([]cty.Value{tuple(q, tt.a), tt.b}); (err != nil) != (tt.luck || tt.b.IsNull()) {
			t.Errorf("%s: contains gives %v", tt.name, err)
		}
	}
}

// Such a number is quick to calculate with, but turning it back into text writes out
// ten million digits, which takes minutes.
func TestExtremeTextIsNeverCalculated(t *testing.T) {
	src := declare("y", "string", `"1e-9999999"`) + declare("x", "number", "1", `var.x > 0 && can("${var.y * 1}a" == "b")`)
	start := time.Now()
	if r, _ := Evaluate(parsed(t, src), Case{Variable: "x", Value: cty.NumberIntVal(1), Accept: true}); r.Status != diagnostic.Unknown || !strings.Contains(r.Message, numberRange) {
		t.Errorf("got %v", r)
	}
	// Each local is in the range of what the one before it can still be multiplied with.
	squares := "locals {\n  l0 = 1e1000\n"
	for i := range 24 {
		squares += fmt.Sprintf("  l%d = local.l%d * local.l%d\n", i+1, i, i)
	}
	m := parsed(t, squares+"}\n"+declare("x", "string", "", `var.x != "a${local.l24}"`))
	if r, _ := Evaluate(m, Case{Variable: "x", Value: cty.StringVal("b"), Accept: true}); r.Status != diagnostic.Unknown || !strings.Contains(r.Message, numberRange) {
		t.Errorf("a number that locals build: %v", r)
	}
	if spent := time.Since(start); spent > 2*time.Second {
		t.Errorf("took %s", spent)
	}
}

// 1/0 is a legal limit, and cty panics when it subtracts one infinity from another.
func TestInfiniteLimitsInASearch(t *testing.T) {
	for _, condition := range []string{"var.x < 1/0", "var.x > -1/0 && var.x < 1/0", "var.x % (1/0) == 1 || var.x < 1/0", "var.x < 1/0 && var.x % 2 == 1"} {
		m, other := parsed(t, declare("x", "number", "1", condition)), parsed(t, declare("x", "number", "1", "var.x > 0"))
		s := suiteOf(t, `variables: {x: {accept: [1]}}`)
		_, _, err := Challenge(t.Context(), m, s)
		StarterSuite(m)
		CheckRelease(m, other, s)
		CheckRelease(other, m, s)
		if len(ComputedInputs(m, s)) != 1 || err != nil {
			t.Errorf("%s: no answer: %v", condition, err)
		}
	}
}

// Whether a map with one missing and one different item equals another is a matter of
// luck, here as in an engine. It must never look settled in one run of can alone.
func TestPartlyUnknownComparison(t *testing.T) {
	m := parsed(t, declare("gone", "string", "")+declare("x", "number", "1", `var.x > 0 && can({ a = var.gone, b = 1, c = var.gone } == { a = "a", b = 2, c = "c" })`))
	for range 200 {
		r, _ := Evaluate(m, Case{Variable: "x", Value: cty.NumberIntVal(1), Accept: true})
		if r.Status == diagnostic.Fail || r.Status == diagnostic.Error || (r.Status == diagnostic.Unknown && strings.HasSuffix(r.Message, undecided)) {
			t.Fatalf("got %v", r)
		}
	}
}

// Every command stands on the same evaluation, so none may pass such a module.
func TestEveryCommandSeesADoubt(t *testing.T) {
	src := strings.Replace(declare("x", "number", "1", "var.x > 0"), `"private text"`, `var.x == 0 ? "Bad." : (`+newLetter+` ? [][0] : "Bad.")`, 1)
	m, clean := parsed(t, src), parsed(t, declare("x", "number", "1", "var.x > 0"))
	s := suiteOf(t, `variables: {x: {accept: [1], reject: [0]}}`)
	challenge, survivors, _ := Challenge(t.Context(), m, s)
	for name, results := range map[string][]diagnostic.Result{
		"test inputs": TestInputs(m, s), "lint": Lint(m), "coverage": Coverage(m, s), "mutate": Mutate(m, s), "challenge": challenge,
		"compare": Compare(clean, m, s), "boundaries": Boundaries(m), "property": CheckProperty(m, Property{Variable: "x", Min: 1, Max: 9, Count: 4}),
	} {
		if diagnostic.ExitCode(results) != 2 {
			t.Errorf("%s: %v", name, results)
		}
	}
	if len(survivors) != 0 {
		t.Errorf("survivors of a suite that did not pass: %v", survivors)
	}
	if suite, uncovered := StarterSuite(m); slices.ContainsFunc(suite.Cases, func(c Case) bool { return c.Accept }) || len(uncovered) != 1 {
		t.Errorf("a drafted case that nobody could check: %v, uncovered %v", suite.Cases, uncovered)
	}
}

func TestReleaseListsWhatItCouldNotCompare(t *testing.T) {
	clean := declare("x", "number", "1", "var.x > 0")
	local := func(text string) string { return clean + "locals {\n  y = " + text + "\n}\n" }
	y := declare("y", "number", "1", "var.y > 0")
	const older, doubt = "true || length(null) > 0", newLetter + " ? [][0] : 1"
	for _, tt := range []struct {
		name, old, new string
		older          bool
		want           string
	}{
		{"older engines differ", clean, local(older), true, "?local.y 0"},
		{"without the flag they are not asked", clean, local(older), false, ""},
		{"in both versions alike", local(older), local(older), true, ""},
		{"in both versions, but changed", local(older), local("false || " + older), true, "?local.y 0"},
		{"a doubtful local", clean, local(doubt), false, "?local.y 0"},
		{"a doubtful output", clean, clean + "output \"o\" {\n  value = " + doubt + "\n}\n", false, "?output.o 0"},
		{"a doubtful count", clean, clean + "resource \"terraform_data\" \"r\" {\n  count = " + doubt + "\n}\n", false, "?count 0"},
		{"a local that no longer fails for sure", local("[][0]"), local(doubt), false, "?local.y 0"},
		{"a new input with a doubtful message", clean, clean + strings.Replace(y, `"private text"`, newLetter+` ? [][0] : "Bad."`, 1), false, "?y 0"},
		{"a new input with a doubtful rule", clean, clean + declare("y", "string", `"ɤ"`, "upper(var.y) != var.y"), false, "?y 0"},
		{"a message becomes doubtful", clean, strings.Replace(clean, `"private text"`, newLetter+` ? [][0] : "Bad."`, 1), false, "?x 1"},
		{"a second count fails", clean + "resource \"terraform_data\" \"r\" {\n  count = -1\n}\n", clean + "resource \"terraform_data\" \"r\" {\n  count = -1\n}\nresource \"terraform_data\" \"s\" {\n  count = -2\n}\n", false, "count value 0"},
		{"an unsupported function", clean, local("abs(1)"), false, ""},
	} {
		old, next := parsed(t, tt.old), parsed(t, tt.new)
		old.OlderEngines, next.OlderEngines = tt.older, tt.older
		if got := summary(CheckRelease(old, next, Suite{})); got != tt.want {
			t.Errorf("%s: got %q, want %q", tt.name, got, tt.want)
		}
	}
}

// A flaw comes first in every command, also without a default and when the name is in
// the tested rule.
func TestEveryCommandReportsAFlawFirst(t *testing.T) {
	required := declare("x", "string", "", `can(regex("a", var.x))`)
	s := suiteOf(t, `variables: {x: {accept: [a]}}`)
	for name, src := range map[string]string{
		"cycle":           required + "locals {\n  a = local.b\n  b = local.a\n}\n",
		"undeclared":      required + "locals {\n  y = var.none\n}\n",
		"in the rule":     declare("x", "string", "", `var.x != "" || can(var.none)`),
		"in its message":  strings.Replace(required, `"private text"`, `"${local.none}"`, 1),
		"unsupported too": declare("x", "string", "", `abs(var.x) == 1 || var.none`),
		"in a resource":   required + "resource \"terraform_data\" \"r\" {\n  input = var.none\n}\n",
		"no variable":     "locals {\n  y = var.none\n}\n",
	} {
		m, clean := parsed(t, src), parsed(t, required)
		challenge, _, _ := Challenge(t.Context(), m, s)
		for command, results := range map[string][]diagnostic.Result{
			"lint": Lint(m), "inspect": Inspect(m), "boundaries": Boundaries(m), "property": CheckProperty(m, Property{Variable: "x", Min: 1, Max: 9, Count: 4}),
			"test inputs": TestInputs(m, s), "coverage": Coverage(m, s), "mutate": Mutate(m, s), "challenge": challenge,
			"compare": Compare(m, clean, s), "older engines": TestInputs(func() *Module { c := *m; c.OlderEngines = true; return &c }(), s),
		} {
			if len(results) == 0 || results[0].Status != diagnostic.Error || results[0].Code != "module" || !strings.Contains(results[0].Message, "no plan of this module works") {
				t.Errorf("%s, %s: %v", name, command, results)
			}
		}
		if suite, uncovered := StarterSuite(m); len(suite.Cases) != 0 || (m.Variables["x"] != nil) != (len(uncovered) == 1) {
			t.Errorf("%s: drafted %v, uncovered %v", name, suite.Cases, uncovered)
		}
		if got := summary(CheckRelease(clean, m, Suite{})); !strings.Contains(got, " module 0") {
			t.Errorf("%s: release says %q", name, got)
		}
	}
}

func block(kind, text string) string { return kind + " {\n" + text + "\n}\n" }

// Named is what TFTest calls undeclared, or empty. Both engines refuse a module
// with a name and plan the others, unless unchecked says why that was not asked.
func TestUndeclaredNames(t *testing.T) {
	t.Parallel()
	data, resource := func(text string) string { return block(`data "terraform_remote_state" "a"`, text) }, func(text string) string { return block(`resource "terraform_data" "a"`, text) }
	const provider = "terraform {\n  required_providers {\n    local = {\n      source = \"terraform.io/builtin/terraform\"\n    }\n  }\n}\nprovider \"local\" {\n  alias = \"foo\"\n}\n"
	for _, tt := range []struct{ name, src, named, unchecked string }{
		{"a resource input", resource("input = var.none"), "var.none", ""},
		{"a local in it", resource("input = local.none"), "local.none", ""},
		{"inside can", resource("input = can(var.none)"), "var.none", ""},
		{"with a count of 0", resource("count = 0\ninput = var.none"), "var.none", ""},
		{"a computed key", resource("input = { (var.none) = 1 }"), "var.none", ""},
		{"inside a template", resource(`input = "a ${var.none}"`), "var.none", ""},
		{"depends_on", resource("depends_on = [var.none]"), "var.none", ""},
		{"a provisioner", resource("provisioner \"local-exec\" {\ncommand = var.none\n}"), "var.none", ""},
		{"a connection beside a provisioner", resource("connection {\nhost = local.none\n}\nprovisioner \"local-exec\" {\ncommand = \"true\"\n}"), "local.none", ""},
		{"a condition of a data source", data("backend = \"local\"\nlifecycle {\nprecondition {\ncondition = local.none\nerror_message = \"x\"\n}\n}"), "local.none", ""},
		{"a condition of an output", block(`output "o"`, "value = 1\nprecondition {\ncondition = var.none\nerror_message = \"x\"\n}"), "var.none", ""},
		{"depends_on of an output", block(`output "o"`, "value = 1\ndepends_on = [local.none]"), "local.none", ""},
		{"an assertion of a check", block(`check "c"`, "assert {\ncondition = local.none\nerror_message = \"x\"\n}"), "local.none", ""},
		{"an input of a module", block(`module "m"`, "source = \"./m\"\nx = var.none"), "var.none", "needs init"},
		{"a dynamic block", block(`resource "x_y" "a"`, "dynamic \"setting\" {\nfor_each = [1]\ncontent {\na = var.none\nb = setting.value\n}\n}"), "var.none", "needs a provider"},
		{"what a dynamic block repeats", block(`resource "x_y" "a"`, "dynamic \"var\" {\nfor_each = var.none\ncontent {\na = var.value\n}\n}"), "var.none", "needs a provider"},
		{"a provider in use", block(`provider "x"`, "a = var.none") + block(`resource "x_y" "a"`, ""), "var.none", "needs a provider"},
		{"an aliased provider in use", block(`provider "x"`, "alias = \"b\"\na = var.none") + block(`resource "x_y" "a"`, "provider = x.b"), "var.none", "needs a provider"},

		// Names that somebody else binds, and places that hold no reference.
		{"declared", resource("input = [var.y, local.z]") + "variable \"y\" {\ndefault = 1\n}\nlocals {\nz = 1\n}\n", "", ""},
		{"a for named var", resource("input = [for var in [{ x = 1 }] : var.x]"), "", ""},
		{"a for named local, var", resource(`input = [for local, var in { a = { x = 1 } } : "${local}${var.x}"]`), "", ""},
		{"each, path, terraform and self", resource("for_each = { a = 1 }\ninput = \"${each.key}${path.module}${terraform.workspace}\"\nlifecycle {\npostcondition {\ncondition = self.id != \"\"\nerror_message = \"x\"\n}\n}"), "", ""},
		{"count", resource("count = 1\ninput = count.index"), "", ""},
		{"keys called var and local", resource("input = { var = 1, local = 2 }"), "", ""},
		{"text that looks like one", resource(`input = "var.none $${var.none}"`), "", ""},
		{"the provider called local", provider + resource("provider = local.foo"), "", "needs init"},
		{"a provider passed on", provider + block(`module "m"`, "source = \"./m\"\nproviders = {\nlocal = local.foo\n}"), "", "needs init"},
		{"a connection nobody makes", resource("connection {\nhost = local.none\n}"), "", ""},
		{"an unused provider", block(`provider "terraform"`, "alias = \"b\"\na = var.none") + resource(""), "", ""},
		{"ignored attributes", block(`resource "x_y" "a"`, "lifecycle {\nignore_changes = [local.size, var]\n}"), "", "needs a provider"},
		{"dynamic blocks called local and var", block(`resource "x_y" "a"`, "dynamic \"local\" {\nfor_each = [1]\ncontent {\na = local.value\ndynamic \"b\" {\nfor_each = local.value.c\niterator = var\nlabels = [var.key]\ncontent {\nd = [var.value, local.key]\n}\n}\n}\n}"), "", "needs a provider"},
		{"blocks TFTest does not read", block("terraform", "required_version = \">= 1.0\"") + block("moved", "from = terraform_data.b\nto = terraform_data.a") + resource(""), "", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			src := declare("x", "number", "1", "var.x > 0") + tt.src
			r, _ := Evaluate(parsed(t, src), Case{Variable: "x", Value: cty.NumberIntVal(1), Accept: true})
			if tt.named == "" && r.Status != diagnostic.Pass || tt.named != "" && (r.Status != diagnostic.Error || !strings.HasPrefix(r.Message, tt.named+" is not declared")) {
				t.Errorf("got %v, want %q", r, tt.named)
			}
			if tt.unchecked != "" {
				return
			}
			for _, engine := range enginesOrNone(t) {
				if works := planAccepts(t, engine, src, map[string]string{"x": "1"}); works != (tt.named == "") {
					t.Errorf("%s plans it: %t", engine, works)
				}
			}
		})
	}
}

// One file of several cannot say what the others declare.
func TestPartOfAModuleIsNotFlawed(t *testing.T) {
	rule, use := declare("x", "number", "1", "var.x > 0"), "resource \"terraform_data\" \"r\" {\n  input = var.y\n}\n"
	c := Case{Variable: "x", Value: cty.NumberIntVal(1), Accept: true}
	for _, tt := range []struct {
		name  string
		files map[string]string
		load  string
		want  diagnostic.Status
	}{
		{"the whole module", map[string]string{"main.tf": rule + use}, "", diagnostic.Error},
		{"its only file", map[string]string{"main.tf": rule + use, "notes.md": "", ".hidden.tf": "", "old.tf~": ""}, "main.tf", diagnostic.Error},
		{"declared in another file", map[string]string{"main.tf": rule + use, "variables.tf": "variable \"y\" {\n  default = 1\n}\n"}, "", diagnostic.Pass},
		{"one of two files", map[string]string{"main.tf": rule + use, "variables.tf": "variable \"y\" {\n  default = 1\n}\n"}, "main.tf", diagnostic.Pass},
		{"declared for OpenTofu only", map[string]string{"main.tf": rule + use, "variables.tofu": "variable \"y\" {\n  default = 1\n}\n"}, "", diagnostic.Pass},
		{"the rule needs the other file", map[string]string{"main.tf": declare("x", "number", "1", "var.x > var.y"), "variables.tf": "variable \"y\" {\n  default = 0\n}\n"}, "main.tf", diagnostic.Unknown},
		{"a cycle is one all the same", map[string]string{"main.tf": rule + "locals {\n  a = local.b\n  b = local.a\n}\n", "variables.tf": ""}, "main.tf", diagnostic.Error},
	} {
		dir := t.TempDir()
		for name, text := range tt.files {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		m, issues := Load(filepath.Join(dir, tt.load))
		if len(issues) != 0 {
			t.Fatal(issues)
		}
		if r, _ := Evaluate(m, c); r.Status != tt.want {
			t.Errorf("%s: %v, want %s", tt.name, r, tt.want)
		}
	}
	m, _ := Parse("<stdin>", []byte(rule+use))
	if r, _ := Evaluate(m, c); r.Status != diagnostic.Pass {
		t.Errorf("a file on standard input: %v", r)
	}
}

// The modules of this repository all plan, so none may be called flawed.
func TestOwnModulesHaveNoFlaw(t *testing.T) {
	found := 0
	for _, pattern := range []string{"../../examples/*/*.tf", "../../test/data/*/*.tf"} {
		files, err := filepath.Glob(pattern)
		if err != nil {
			t.Fatal(err)
		}
		for _, file := range files {
			for _, path := range []string{filepath.Dir(file), file} {
				m, _ := Load(path)
				found++
				if e := newEvaluator(m); e.flaw != nil {
					t.Errorf("%s: %v", path, e.flaw)
				}
			}
		}
	}
	if found < 14 {
		t.Errorf("only %d modules and files found", found)
	}
}

// randomRule writes a condition from every operator, function and awkward constant.
// Each rule accepts 1234: an engine validates a module before it has inputs, and a
// rule that is false for all of them fails there, where no test can expect it.
type randomRule struct{ *rand.Rand }

func (r randomRule) of(options ...string) string { return options[r.IntN(len(options))] }

func (r randomRule) number(depth int) string {
	if depth == 0 || r.IntN(3) == 0 {
		return r.of("var.x", "var.x", "0", "1", "-1", "2.5", "1/0", "-1/0", "1e1000", "1e-1000", `"7"`, `"1e1001"`, "null", "length(var.t)", "length(var.l)", "local.n")
	}
	switch r.IntN(6) {
	case 0:
		return "(" + r.boolean(depth-1) + " ? " + r.number(depth-1) + " : " + r.number(depth-1) + ")"
	case 1:
		return "length(" + r.of("var.t", "var.l", `"${var.t}ɤ"`, "[for i in var.l : "+r.number(depth-1)+"]") + ")"
	case 2:
		return "-" + r.number(depth-1)
	case 3:
		return "try(" + r.number(depth-1) + ", " + r.number(depth-1) + ")"
	}
	return "(" + r.number(depth-1) + r.of(" + ", " - ", " * ", " / ", " % ") + r.number(depth-1) + ")"
}

func (r randomRule) boolean(depth int) string {
	if depth == 0 {
		return r.of("true", "false", "var.x > 0", "var.x < 1/0", `var.t != ""`, "local.b")
	}
	switch r.IntN(10) {
	case 8, 9: // where an error, or the type of a branch, can get lost
		part := r.of("upper(var.t)", "var.t + 0", "length(var.t)", `regex("(?i)a", var.t)`, r.number(depth-1))
		return fmt.Sprintf(r.of(`can(length([regex("X", try(%s, "X"))]))`, "can(length([%s]))", "try(null == (%s), true)", "(var.x > 0 ? 1 : %s) == 1", "(true || %s)", "try(%s, 1) == 1"), part)
	case 0:
		return "(" + r.boolean(depth-1) + r.of(" && ", " || ") + r.boolean(depth-1) + ")"
	case 1:
		return "!" + r.boolean(depth-1)
	case 2:
		return "can(" + r.number(depth-1) + ")"
	case 3:
		return r.of("alltrue", "anytrue") + "([" + r.boolean(depth-1) + ", " + r.boolean(depth-1) + "])"
	case 4:
		return r.of(`upper(var.t) == "ɤ"`, `can(regex("^[a-z]$", var.t))`, `startswith(var.t, "a")`, `contains(var.l, var.t)`, `lower("Ɤ") == var.t`)
	}
	return "(" + r.number(depth-1) + r.of(" < ", " <= ", " > ", " >= ", " == ", " != ") + r.number(depth-1) + ")"
}

func (r randomRule) module() string {
	return fmt.Sprintf(`variable "t" {
  type    = string
  default = %s
}
variable "l" {
  type    = list(string)
  default = %s
}
locals {
  n = %s
  b = %s
}
variable "x" {
  type = number
  validation {
    condition     = var.x == 1234 || (var.x != 77 && (%s))
    error_message = %s
  }
}
`, r.of(`"a"`, `"ɤ"`, `"1e1001"`, `""`), r.of(`["a"]`, `[]`, `["ɤ", "b"]`), r.of("1", "1/0", "var.l[0]", "length(var.t)", `upper("ɤ") == "ɤ" ? 1 : 2`), r.of("true", "false", "length(var.l) > 0", "null", `can(upper(var.t))`),
		r.boolean(3), r.of(`"Bad."`, `"Bad."`, `"Bad ${var.x}."`, `"${upper(var.t)}"`, `var.l[0]`))
}

// Random rules, with infinities, extreme numbers and doubts, must not crash a
// command. Engines answer a part of them, and no decided verdict may differ.
func TestRandomRules(t *testing.T) {
	t.Parallel()
	seed := uint64(1)
	if text := os.Getenv("TFTEST_SEED"); text != "" {
		if _, err := fmt.Sscan(text, &seed); err != nil {
			t.Fatal(err)
		}
	}
	r := randomRule{rand.New(rand.NewPCG(seed, 2))}
	s := suiteOf(t, `variables: {x: {accept: [1], reject: [77]}}`)
	var modules []generated
	decided := 0
	next := func() (m *Module, src string) {
		for {
			src = r.module()
			// Loading refuses a constant text that is an extreme number as an operand.
			if m, issues := Parse("test.tf", []byte(src)); len(issues) == 0 {
				return m, src
			}
		}
	}
	for i := range 200 {
		m, src := next()
		scope := map[string]bool{"var.x": true, "local.n": strings.Contains(src[strings.Index(src, `variable "x"`):], "local.n"), "local.b": strings.Contains(src[strings.Index(src, `variable "x"`):], "local.b")}
		func() {
			defer func() {
				if p := recover(); p != nil {
					t.Errorf("panic: %v\n%s", p, src)
				}
			}()
			if diagnostic.ExitCode(TestInputs(m, s)) != 2 {
				decided++
			}
			for _, results := range [][]diagnostic.Result{Lint(m), Coverage(m, s), Mutate(m, s), Boundaries(m)} {
				_ = results
			}
			ComputedInputs(m, s)
			if i%25 == 0 { // a search takes longer
				_, _, _ = Challenge(t.Context(), m, s)
				StarterSuite(m)
				other, _ := next()
				CheckRelease(m, other, s)
			}
		}()
		if i < 90 {
			modules = append(modules, generated{key: fmt.Sprint("random ", i), src: src, scope: scope, excused: map[string]bool{}})
		}
	}
	if decided < 60 {
		t.Errorf("only %d rules decided, which tests little", decided)
	}
	if len(enginesOrNone(t)) == 0 {
		return
	}
	for _, engine := range engines(t) {
		for i, answer := range askEngine(t, engine.name, modules) {
			if engine.current {
				checkVerdicts(t, modules[i], answer, verdicts(t, modules[i], false))
			}
			checkVerdicts(t, modules[i], answer, verdicts(t, modules[i], true))
		}
	}
}
