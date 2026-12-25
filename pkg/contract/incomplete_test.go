package contract

import (
	"fmt"
	"path/filepath"
	"reflect"
	"runtime/debug"
	"slices"
	"strings"
	"testing"

	"github.com/Excoriate/tftest/pkg/diagnostic"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"
)

// y is required by nobody, reads x and a local, and closes a cycle when asked to.
const wholeModule = `
locals { l = "b" }
variable "x" {
  type    = string
  default = "a"
  validation {
    condition     = var.x != "" && var.x != local.l && length(var.x) > 0
    error_message = "No."
  }
}
variable "y" {
  type     = string
  default  = "c"
  nullable = false
  validation {
    condition     = var.y != var.x && can(regex("^[a-z]+$", var.y))
    error_message = "No ${var.x} ${local.l}"
  }
}
resource "terraform_data" "a" { count = length(var.y) }
output "o" { value = local.l }
`

// everyFunction calls each exported function that takes a module. Mutate and
// Challenge must also say something.
func everyFunction(t *testing.T, m *Module) map[string]func() {
	s := suiteOf(t, "variables: {x: {accept: [a, q], reject: [\"\"]}, y: {accept: [z]}}")
	s.Cases = append(s.Cases, suiteOf(t, "cases: [{variable: y, value: d, given: {x: k}, expect: accept}]").Cases...)
	other := parsed(t, wholeModule)
	spoke := func(r []diagnostic.Result) {
		if len(r) == 0 {
			t.Error("mutation said nothing")
		}
	}
	return map[string]func(){
		"Evaluate": func() {
			for _, c := range s.Cases {
				Evaluate(m, c)
			}
		},
		"Patterns": func() {
			for _, v := range m.Variables {
				Patterns(v)
			}
		},
		"TestInputs":       func() { TestInputs(m, s) },
		"Lint":             func() { Lint(m) },
		"Inspect":          func() { Inspect(m) },
		"Boundaries":       func() { Boundaries(m) },
		"Coverage":         func() { Coverage(m, s) },
		"ComputedInputs":   func() { ComputedInputs(m, s) },
		"StarterSuite":     func() { StarterSuite(m) },
		"CheckProperty":    func() { CheckProperty(m, Property{Variable: "x", Max: 3, Count: 3}) },
		"Compare from":     func() { Compare(m, other, s) },
		"Compare to":       func() { Compare(other, m, s) },
		"CheckRelease old": func() { CheckRelease(m, other, s) },
		"CheckRelease new": func() { CheckRelease(other, m, s) },
		"Mutate":           func() { spoke(Mutate(m, s)) },
		"Challenge": func() {
			r, _, _ := Challenge(t.Context(), m, s)
			spoke(r)
		},
	}
}

// panics calls f and says where it panicked, if it did.
func panics(f func()) (where string) {
	defer func() {
		if r := recover(); r != nil {
			for _, line := range strings.Split(string(debug.Stack()), "\n") {
				if strings.Contains(line, "/contract/") && !strings.Contains(line, "_test.go") {
					where = fmt.Sprint(r, " at ", filepath.Base(strings.Fields(line)[0]))
					return
				}
			}
			where = fmt.Sprint(r)
		}
	}()
	f()
	return ""
}

// A Go caller can hold a module at any point of an edit: each exported field of the
// module, a variable and a rule is set to its zero value, one at a time.
func TestNoFunctionPanicsOnAnIncompleteModule(t *testing.T) {
	const cyclic = "\nvariable \"z\" {\n  default = \"a\"\n  validation {\n    condition     = var.z != \"\"\n    error_message = local.z\n  }\n}\nlocals { z = var.z }\n"
	for _, src := range []string{wholeModule, wholeModule + cyclic} {
		edits := map[string]func(*Module){"nothing": func(*Module) {}}
		zero := func(name string, find func(*Module) any) {
			ty := reflect.TypeOf(find(parsed(t, src))).Elem()
			for i := range ty.NumField() {
				if ty.Field(i).IsExported() {
					edits[name+" without "+ty.Field(i).Name] = func(m *Module) { reflect.ValueOf(find(m)).Elem().Field(i).SetZero() }
				}
			}
		}
		zero("module", func(m *Module) any { return m })
		for name, v := range parsed(t, src).Variables {
			zero(name, func(m *Module) any { return m.Variables[name] })
			edits[name+" removed"] = func(m *Module) { delete(m.Variables, name) }
			for i := range v.Rules {
				zero(fmt.Sprint(name, " rule ", i+1), func(m *Module) any { return &m.Variables[name].Rules[i] })
			}
		}
		for name, edit := range edits {
			m := parsed(t, src)
			edit(m)
			for function, call := range everyFunction(t, m) {
				if where := panics(call); where != "" {
					t.Errorf("%s, %s: %s", function, name, where)
				}
			}
		}
	}
}

type foreignStruct struct{ hclsyntax.Expression }

// Whatever a Go caller puts in the place of an expression, a part that is missing or that
// this package cannot look into never gives a pass, and never a panic.
func TestIncompleteExpressionsNeverPass(t *testing.T) {
	inner := func(src string) hclsyntax.Expression { return evalExpr(t, src) }
	odd := map[string]hclsyntax.Expression{
		"nil": nil, "typed nil": (*hclsyntax.LiteralValueExpr)(nil), "no value": &hclsyntax.LiteralValueExpr{}, "wrapped": foreignStruct{inner("var.x != \"\"")}, "pointer to a wrapper": &foreignStruct{inner("true")},
		"wrapped unsupported call": foreignStruct{inner(`!can(cidrhost(var.x, 0))`)}, "empty wrapper": foreignStruct{},
		"operand missing": &hclsyntax.BinaryOpExpr{LHS: inner("true"), Op: hclsyntax.OpLogicalAnd}, "operator missing": &hclsyntax.UnaryOpExpr{Val: inner("true")},
		"typed nil inside": &hclsyntax.ParenthesesExpr{Expression: (*hclsyntax.TemplateExpr)(nil)}, "wrapped inside": &hclsyntax.ParenthesesExpr{Expression: foreignStruct{inner("true")}},
		"no traversal": &hclsyntax.ScopeTraversalExpr{}, "argument missing": &hclsyntax.FunctionCallExpr{Name: "length", Args: []hclsyntax.Expression{nil}}, "for without a value": &hclsyntax.ForExpr{ValVar: "x", CollExpr: inner("[1]")},
	}
	places := map[string]func(*Module, hclsyntax.Expression){
		"condition": func(m *Module, e hclsyntax.Expression) { m.Variables["x"].Rules[0].Condition = e },
		"message":   func(m *Module, e hclsyntax.Expression) { m.Variables["x"].Rules[0].Message = e },
		"local":     func(m *Module, e hclsyntax.Expression) { m.Locals["l"] = e },
		"another":   func(m *Module, e hclsyntax.Expression) { m.Variables["y"].Rules[0].Message = e },
	}
	for place, put := range places {
		for name, e := range odd {
			m := parsed(t, wholeModule)
			put(m, e)
			for function, call := range everyFunction(t, m) {
				if where := panics(call); where != "" {
					t.Errorf("%s, %s as %s: %s", function, name, place, where)
				}
			}
			s := suiteOf(t, "variables: {x: {accept: [q], reject: [\"\"]}}")
			for function, results := range map[string][]diagnostic.Result{
				"TestInputs": TestInputs(m, s), "Coverage": Coverage(m, s), "Lint": Lint(m), "Inspect": Inspect(m), "Boundaries": Boundaries(m), "Mutate": Mutate(m, s), "Compare": Compare(m, m, s),
				"CheckProperty": CheckProperty(m, Property{Variable: "x", Min: 1, Max: 3, Count: 4}),
			} {
				if diagnostic.ExitCode(results) == 0 || slices.ContainsFunc(results, func(r diagnostic.Result) bool { return r.Status == diagnostic.Pass }) {
					t.Errorf("%s, %s as %s: %v", function, name, place, results)
				}
			}
			for _, r := range []ReleaseReport{CheckRelease(m, parsed(t, wholeModule), s), CheckRelease(parsed(t, wholeModule), m, s)} {
				if len(r.Breaks) != 0 || len(r.Unchecked) != 1 {
					t.Errorf("CheckRelease, %s as %s: %+v", name, place, r)
				}
			}
			if starter, uncovered := StarterSuite(m); len(starter.Cases) != 0 || len(uncovered) != 2 {
				t.Errorf("StarterSuite, %s as %s: %v", name, place, uncovered)
			}
		}
	}
	if r := Patterns(&Variable{Name: "x", Rules: []Rule{{Message: inner("true")}}}); diagnostic.ExitCode(r) != 2 {
		t.Errorf("Patterns: %v", r)
	}
}

// What is missing comes before what the suite says about the rest.
func TestMutationLooksAtTheModuleFirst(t *testing.T) {
	missing := (*hclsyntax.LiteralValueExpr)(nil)
	for name, edit := range map[string]func(*Module){
		"no variable":         func(m *Module) { m.Variables["x"] = nil },
		"no condition":        func(m *Module) { m.Variables["x"].Rules[0].Condition = nil },
		"no message":          func(m *Module) { m.Variables["x"].Rules[0].Message = nil },
		"typed nil condition": func(m *Module) { m.Variables["x"].Rules[0].Condition = missing },
		"typed nil message":   func(m *Module) { m.Variables["x"].Rules[0].Message = missing },
		"nil local":           func(m *Module) { m.Locals["l"] = nil },
		"typed nil local":     func(m *Module) { m.Locals["l"] = missing },
	} {
		m := parsed(t, "locals { l = var.x }\nvariable \"x\" {\n validation {\n  condition = var.x != \"\"\n  error_message = local.l\n }\n}")
		edit(m)
		s := Suite{Cases: []Case{{Variable: "x", Value: cty.StringVal("a"), Accept: true}}}
		challenged, _, _ := Challenge(t.Context(), m, s)
		for _, r := range [][]diagnostic.Result{Mutate(m, s), challenged} {
			if len(r) != 1 || r[0].Status != diagnostic.Unknown || r[0].Code != "mutation" || !slices.Contains([]string{"x", "local.l"}, r[0].Subject) {
				t.Errorf("%s: %v", name, r)
			}
		}
	}
}
