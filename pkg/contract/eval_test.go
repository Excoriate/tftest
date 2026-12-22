package contract

import (
	"testing"

	"github.com/Excoriate/tftest/pkg/diagnostic"
	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"
)

func evalExpr(t *testing.T, s string) hclsyntax.Expression {
	t.Helper()
	e, d := hclsyntax.ParseExpression([]byte(s), "test.tf", hcl.InitialPos)
	if d.HasErrors() {
		t.Fatal(d)
	}
	return e
}
func evalModule(t *testing.T, condition string) *Module {
	t.Helper()
	return &Module{Variables: map[string]*Variable{"x": {Name: "x", Type: cty.String, Nullable: true, Default: cty.NilVal, Rules: []Rule{{Condition: evalExpr(t, condition), Message: evalExpr(t, `"rejected"`)}}}}, Locals: map[string]hclsyntax.Expression{}}
}
func TestEvaluateOutcomes(t *testing.T) {
	tests := []struct {
		name, expr string
		value      cty.Value
		accept     bool
		message    string
		status     diagnostic.Status
		code       string
	}{
		{"accepted", `length(var.x) == 1`, cty.StringVal("é"), true, "", diagnostic.Pass, "match"},
		{"rejected", `contains(["a", "b"], var.x)`, cty.StringVal("z"), false, "rejected", diagnostic.Pass, "match"},
		{"mismatch", `var.x == "yes"`, cty.StringVal("no"), true, "", diagnostic.Fail, "mismatch"},
		{"wrong message", `var.x == "yes"`, cty.StringVal("no"), false, "wrong", diagnostic.Fail, "mismatch"},
		{"missing function in can", `can(missing(var.x))`, cty.StringVal("x"), false, "", diagnostic.Unknown, "expression"},
		{"empty try in can", `can(try()) && var.x!="bad"`, cty.StringVal("x"), false, "", diagnostic.Unknown, "expression"},
		{"bad arity in can", `can(length(var.x, var.x))`, cty.StringVal("x"), false, "", diagnostic.Unknown, "expression"},
		{"missing reference in try", `try(data.x, false)`, cty.StringVal("x"), false, "", diagnostic.Unknown, "expression"},
		{"invalid pattern", `can(regex("[", var.x))`, cty.StringVal("secret"), false, "", diagnostic.Error, "pattern"},
		{"dynamic pattern", `can(regex(var.x, "foo"))`, cty.StringVal("["), false, "", diagnostic.Unknown, "expression"},
		{"alltrue", `alltrue([var.x != "", length(var.x) == 1])`, cty.StringVal("x"), true, "", diagnostic.Pass, "match"},
		{"try", `try(regex("^a", var.x), "") == ""`, cty.StringVal("b"), true, "", diagnostic.Pass, "match"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := evalModule(t, tt.expr)
			r, truth := Evaluate(m, Case{Variable: "x", Value: tt.value, Accept: tt.accept, Message: tt.message})
			if r.Status != tt.status || (r.Code != tt.code && !(tt.name == "dynamic pattern" && r.Code == "pattern")) {
				t.Fatalf("got %#v", r)
			}
			if (r.Status == diagnostic.Unknown || r.Status == diagnostic.Error) && truth != nil {
				t.Fatal("unknown returned truth values")
			}
			if r.Status != diagnostic.Unknown && r.Status != diagnostic.Error && len(truth) != 1 {
				t.Fatalf("truth = %v", truth)
			}
		})
	}
}
func TestEvaluateDependenciesAndLint(t *testing.T) {
	m := evalModule(t, `var.x == local.expected`)
	m.Locals["expected"] = evalExpr(t, `var.other`)
	m.Variables["other"] = &Variable{Name: "other", Type: cty.String, Default: cty.NilVal, Nullable: true}
	r, _ := Evaluate(m, Case{Variable: "x", Value: cty.StringVal("a"), Accept: true})
	if r.Status != diagnostic.Unknown {
		t.Fatalf("unresolved: %#v", r)
	}
	m.Variables["other"].Default = cty.StringVal("a")
	r, _ = Evaluate(m, Case{Variable: "x", Value: cty.StringVal("a"), Accept: true})
	if r.Status != diagnostic.Pass {
		t.Fatalf("resolved: %#v", r)
	}
	m.Variables["x"].Default = cty.StringVal("bad")
	results := Lint(m)
	found := false
	for _, r := range results {
		if r.Status == diagnostic.Fail && r.Code == "mismatch" {
			found = true
		}
	}
	if !found {
		t.Fatalf("invalid default not found: %#v", results)
	}
	m.Variables["x"].Rules = nil
	r, _ = Evaluate(m, Case{Variable: "x", Value: cty.StringVal("a"), Accept: true})
	if r.Status != diagnostic.Unknown {
		t.Fatalf("no rules: %#v", r)
	}
}
