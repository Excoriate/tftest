package contract

import (
	"slices"
	"strings"
	"testing"

	"github.com/Excoriate/tftest/pkg/diagnostic"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"
)

// A Go caller may put another condition in a rule. An edit of the text that was
// loaded says nothing about it.
func TestMutationFollowsTheRuleItHolds(t *testing.T) {
	number := func(cond string) *Module { return parsed(t, declare("x", "number", "", cond)) }
	suite := Suite{Cases: []Case{{Variable: "x", Value: cty.NumberIntVal(1)}}}
	loaded := number("var.x >= 2")
	if r := Mutate(loaded, suite); len(r) != 2 || r[1].Status != diagnostic.Fail {
		t.Fatalf("the edge of the loaded rule survives: %v", r)
	}
	nested := func() hclsyntax.Expression {
		return &hclsyntax.ParenthesesExpr{Expression: number("var.x >= 2").Variables["x"].Rules[0].Condition}
	}
	for name, condition := range map[string]hclsyntax.Expression{
		"the same length":      number("var.x >= 2").Variables["x"].Rules[0].Condition,
		"longer":               number("contains([2, 3, 4, 5, 6, 7], var.x)").Variables["x"].Rules[0].Condition,
		"shorter":              number("var.x>1").Variables["x"].Rules[0].Condition,
		"from another place":   parsed(t, strings.Repeat("\n", 400)+declare("x", "number", "", "var.x > 1")).Variables["x"].Rules[0].Condition,
		"built by hand":        nested(),
		"with no place at all": &hclsyntax.LiteralValueExpr{Val: cty.False},
	} {
		m := number("var.x > 0 && 1 < 2")
		m.Variables["x"].Rules[0].Condition = condition
		challenged, _, err := Challenge(t.Context(), m, suite)
		if err != nil {
			t.Errorf("%s: %v", name, err)
		}
		for command, results := range map[string][]diagnostic.Result{"Mutate": Mutate(m, suite), "Challenge": challenged} {
			if len(results) != 2 || results[0].Status != diagnostic.Pass || results[1].Status != diagnostic.Unknown || results[1].Message != replacedCondition {
				t.Errorf("%s, %s: want the disabled rule caught and the rest refused: %v", name, command, results)
			}
		}
	}

	// The same text again is the same rule, wherever the caller took it from.
	again := number("var.x >= 2")
	again.Variables["x"].Rules[0].Condition = loaded.Variables["x"].Rules[0].Condition
	if got, want := Mutate(again, suite), Mutate(loaded, suite); !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestMutationSurvivesMissingParts(t *testing.T) {
	s := suiteOf(t, `variables: {x: {accept: [a], reject: [b]}}`)
	whole := parsed(t, strVar(`var.x == "a"`)).Variables["x"].Rules[0]
	for name, y := range map[string]*Variable{
		"no variable":  nil,
		"no condition": {Name: "y", Type: cty.String, Default: cty.StringVal("b"), Rules: []Rule{{Message: whole.Message}}},
		"no message":   {Name: "y", Type: cty.String, Default: cty.StringVal("b"), Rules: []Rule{{Condition: whole.Condition}}},
	} {
		m := parsed(t, strVar(`var.x == "a"`))
		m.Variables["y"] = y
		challenged, _, _ := Challenge(t.Context(), m, s)
		for _, results := range [][]diagnostic.Result{Mutate(m, s), challenged} {
			if len(results) != 1 || results[0].Status != diagnostic.Unknown || results[0].Subject != "y" {
				t.Errorf("%s: %v", name, results)
			}
		}
	}
}

// Every condition that loads must also be found again, or its edits are lost.
func TestLoadedConditionsAreSpelled(t *testing.T) {
	for _, cond := range []string{
		`var.x == "a"`, `(var.x == "a")`, "(\n    var.x == \"a\" ||\n    # why\n    var.x == \"b\"\n  )", "alltrue([\n    var.x != \"\", // no\n    length(var.x) >= 1,\n  ])",
		`!(length(var.x) > 3)`, `-length(var.x) < 0`, `alltrue([for c in split("", var.x) : c != "é" if c != ""])`, `{ for i, c in [var.x] : c => i... } != {}`,
		`length([var.x][*]) > 0`, `length([{ a = var.x }].*.a) >= 1`, `length([{ a = var.x }][*].a) >= 1`, `"${var.x}-${1 > 0}" != "%{if var.x == "a"}b%{else}c%{endif}"`, `var.x != "a$${b}\n\u00e9"`,
		"var.x != <<-E\n    a ${1 < 2}\n    E\n", `try(regex("^a\\.b$", var.x), "") != null`, `{ a = var.x, (var.x) = 1, "b" : 2 }["a"] != ""`, `var.x == "a" ? 1e200 > 1 : 0.1 < 1.50`,
		`length(var.x) > 1/3`, `contains([["a", "b"], var.x]...)`,
	} {
		m := parsed(t, strVar(cond))
		s, ok := m.spell(m.Variables["x"].Rules[0])
		if !ok || strings.TrimSpace(s.text) != strings.TrimSpace(cond) {
			t.Errorf("%s: found %t as %q", cond, ok, s.text)
		}
	}
}

// Adding one to a huge or an infinite number changes nothing.
func TestAnotherLiteralIsAlwaysFound(t *testing.T) {
	for name, items := range map[string]string{
		"huge": "1e200", "several huge": "1e200, 1e200 + 1e100, 0, 1, 2", "negative": "-1e200", "largest": "1e1000", "infinite": "1/0", "both infinities": "1/0, -1/0, 0",
		"near the last exact integer": "13407807929942597099574024998205846127479365820592393377723561443721764030073546976801874298166903427690031858186486050853753882811946569946433649006084095",
		"tiny":                        "1e-1000", "a run": "1, 2, 3, 4", "text": `"a", "ax", "axx"`, "marks": `"e", "e\u0301", "é"`, "empty": `"", "x"`,
	} {
		list, ok := parsed(t, "locals {\n  l = ["+items+"]\n}\n").Locals["l"].(*hclsyntax.TupleConsExpr)
		if !ok {
			t.Fatal(name)
		}
		listed := constantItems(list)
		for _, item := range list.Exprs {
			if v, found := differentLiteral(listed, item); !found || listed[v.GoString()] {
				t.Errorf("%s: %#v is in the list", name, v)
			}
		}
	}
	m := parsed(t, declare("x", "number", "", "contains([1e200, 1/0, 3], var.x)"))
	_, survivors, _ := Challenge(t.Context(), m, suiteOf(t, "variables: {x: {reject: [1]}}"))
	if len(survivors) != 3 {
		t.Errorf("each of three literals can change unnoticed: %v", survivorKinds(survivors))
	}
	checkSuggestions(t, m, survivors)
}
