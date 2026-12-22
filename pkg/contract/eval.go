package contract

import (
	"maps"
	"slices"
	"strings"

	"github.com/Excoriate/tftest/pkg/diagnostic"
	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/ext/tryfunc"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"
	"github.com/zclconf/go-cty/cty/convert"
	"github.com/zclconf/go-cty/cty/function"
	"github.com/zclconf/go-cty/cty/function/stdlib"
)

const (
	localRoot    = "local"
	lengthName   = "length"
	evalRegexAll = "regexall"
)

var evalFunctions = map[string]function.Function{
	"contains": stdlib.ContainsFunc, lengthName: evalLength(), regexName: stdlib.RegexFunc, evalRegexAll: stdlib.RegexAllFunc,
	"alltrue": evalAllAny(true), "anytrue": evalAllAny(false), "can": tryfunc.CanFunc, "try": tryfunc.TryFunc,
	"lower": stdlib.LowerFunc, "upper": stdlib.UpperFunc, "trimspace": stdlib.TrimSpaceFunc,
	"join": stdlib.JoinFunc, "split": stdlib.SplitFunc, "keys": stdlib.KeysFunc, "values": stdlib.ValuesFunc,
}

func evalLength() function.Function {
	return function.New(&function.Spec{Params: []function.Parameter{{Name: "collection", Type: cty.DynamicPseudoType}}, Type: function.StaticReturnType(cty.Number), Impl: func(args []cty.Value, _ cty.Type) (cty.Value, error) {
		if args[0].Type() == cty.String {
			return stdlib.Strlen(args[0])
		}
		return stdlib.Length(args[0])
	}})
}

func evalAllAny(all bool) function.Function {
	return function.New(&function.Spec{Params: []function.Parameter{{Name: "values", Type: cty.DynamicPseudoType}}, Type: function.StaticReturnType(cty.Bool), Impl: func(args []cty.Value, _ cty.Type) (cty.Value, error) {
		v := args[0]
		if !v.CanIterateElements() {
			return cty.NilVal, function.NewArgErrorf(0, "expected a collection")
		}
		unknown := false
		it := v.ElementIterator()
		for it.Next() {
			_, e := it.Element()
			b, err := convert.Convert(e, cty.Bool)
			if err != nil || b.IsNull() {
				return cty.NilVal, function.NewArgErrorf(0, "expected booleans")
			}
			if !b.IsKnown() {
				unknown = true
				continue
			}
			if b.True() != all {
				return cty.BoolVal(!all), nil
			}
		}
		if unknown {
			return cty.UnknownVal(cty.Bool), nil
		}
		return cty.BoolVal(all), nil
	}})
}

// evalReady rejects constructs whose failures can otherwise be swallowed by can/try.
func evalReady(expr hclsyntax.Expression, m *Module, seen map[string]bool) bool {
	if expr == nil {
		return false
	}
	ok := true
	_ = hclsyntax.VisitAll(expr, func(n hclsyntax.Node) hcl.Diagnostics {
		call, isCall := n.(*hclsyntax.FunctionCallExpr)
		if !isCall {
			return nil
		}
		f, exists := evalFunctions[call.Name]
		if !exists {
			ok = false
			return nil
		}
		if (call.Name == "try" && len(call.Args) == 0) || len(call.Args) < len(f.Params()) || (f.VarParam() == nil && len(call.Args) != len(f.Params())) || call.ExpandFinal {
			ok = false
		}
		if call.Name == regexName || call.Name == evalRegexAll {
			if len(call.Args) != 2 {
				ok = false
				return nil
			}
			// Only statically known patterns are safe to execute, even under can/try.
			p, d := call.Args[0].Value(nil)
			if d.HasErrors() || p == cty.NilVal || !p.IsKnown() || p.IsNull() || p.Type() != cty.String {
				ok = false
				return nil
			}
			if _, err := f.ReturnTypeForValues([]cty.Value{p, cty.UnknownVal(cty.String)}); err != nil {
				ok = false
			}
		}
		return nil
	})
	for _, tr := range expr.Variables() {
		if len(tr) < 2 {
			ok = false
			continue
		}
		root := tr.RootName()
		attr, yes := tr[1].(hcl.TraverseAttr)
		if !yes {
			ok = false
			continue
		}
		switch root {
		case "var":
			if _, exists := m.Variables[attr.Name]; !exists {
				ok = false
			}
		case localRoot:
			e, exists := m.Locals[attr.Name]
			if ready, checked := seen[attr.Name]; checked {
				ok = ok && ready
				continue
			}
			if !exists {
				ok = false
				continue
			}
			seen[attr.Name] = false
			seen[attr.Name] = evalReady(e, m, seen)
			ok = ok && seen[attr.Name]
		default:
			ok = false
		}
	}
	return ok
}

func evalContext(m *Module, input string, value cty.Value) *hcl.EvalContext {
	vars := make(map[string]cty.Value, len(m.Variables))
	for name, v := range m.Variables {
		x := v.Default
		if name == input {
			x = value
		}
		if x == cty.NilVal {
			x = cty.DynamicVal
		}
		vars[name] = x
	}
	locals := make(map[string]cty.Value, len(m.Locals))
	for name := range m.Locals {
		locals[name] = cty.DynamicVal
	}
	ctx := &hcl.EvalContext{Functions: evalFunctions, Variables: map[string]cty.Value{"var": cty.ObjectVal(vars), localRoot: cty.ObjectVal(locals)}}
	// Resolve dependencies before their consumers, once per case. Unrelated
	// locals (including provider lookups) are never evaluated.
	seen := make(map[string]bool)
	var resolve func(hclsyntax.Expression)
	resolve = func(expr hclsyntax.Expression) {
		if expr == nil {
			return
		}
		for _, tr := range expr.Variables() {
			if len(tr) < 2 || tr.RootName() != localRoot {
				continue
			}
			attr, ok := tr[1].(hcl.TraverseAttr)
			if !ok || seen[attr.Name] {
				continue
			}
			seen[attr.Name] = true
			e := m.Locals[attr.Name]
			if !evalReady(e, m, map[string]bool{}) {
				continue
			}
			resolve(e)
			if val, d := e.Value(ctx); !d.HasErrors() && val != cty.NilVal {
				locals[attr.Name] = val
				ctx.Variables[localRoot] = cty.ObjectVal(locals)
			}
		}
	}
	for _, rule := range m.Variables[input].Rules {
		resolve(rule.Condition)
		resolve(rule.Message)
	}
	return ctx
}

// Evaluate checks one case without returning input values or validation messages.
func Evaluate(m *Module, c Case) (result diagnostic.Result, truthValues []bool) {
	unknown := func(code string, at hcl.Range) (diagnostic.Result, []bool) {
		return diagnostic.New(diagnostic.Unknown, code, c.Variable, "Validation could not be determined", at), nil
	}
	if m == nil {
		return unknown("module", hcl.Range{})
	}
	v, exists := m.Variables[c.Variable]
	if !exists || v == nil {
		return issue(diagnostic.Error, "variable", c.Variable, "Variable not declared", hcl.Range{}), nil
	}
	if len(v.Rules) == 0 {
		return unknown("no_rules", v.Range)
	}
	var unresolved *diagnostic.Result
	for _, r := range Patterns(v) {
		if r.Status == diagnostic.Error {
			return r, nil
		}
		if r.Status == diagnostic.Unknown {
			unresolved = &r
		}
	}
	if unresolved != nil {
		return *unresolved, nil
	}
	value := convertValue(v, c.Value)
	if value == cty.NilVal {
		return unknown("input", v.Range)
	}
	ctx := evalContext(m, c.Variable, value)
	truths := make([]bool, 0, len(v.Rules))
	rejected := false
	messageMatch := false
	for _, rule := range v.Rules {
		if !evalReady(rule.Condition, m, map[string]bool{}) {
			return unknown("expression", rule.Range)
		}
		if !evalReady(rule.Message, m, map[string]bool{}) {
			return unknown("message", rule.Range)
		}
		x, d := rule.Condition.Value(ctx)
		if d.HasErrors() || x == cty.NilVal || !x.IsKnown() || x.IsNull() || x.Type() != cty.Bool {
			return unknown("expression", rule.Range)
		}
		b := x.True()
		truths = append(truths, b)
		if !b {
			rejected = true
			if rule.Message != nil {
				msg, diags := rule.Message.Value(ctx)
				if diags.HasErrors() || msg == cty.NilVal || !msg.IsKnown() || msg.IsNull() || msg.Type() != cty.String || strings.TrimSpace(msg.AsString()) == "" {
					return unknown("message", rule.Range)
				}
				if msg.AsString() == c.Message {
					messageMatch = true
				}
			}
		}
	}
	if c.Accept == rejected {
		msg := "accepted; expected rejection"
		if c.Accept {
			msg = "rejected; expected acceptance"
		}
		return diagnostic.New(diagnostic.Fail, "mismatch", c.Variable, msg, v.Range), truths
	}
	if rejected && c.Message != "" && !messageMatch {
		return diagnostic.New(diagnostic.Fail, "mismatch", c.Variable, "rejection message did not match", v.Range), truths
	}
	return diagnostic.New(diagnostic.Pass, "match", c.Variable, "as expected", v.Range), truths
}

func convertValue(v *Variable, value cty.Value) cty.Value {
	if value == cty.NilVal || !value.IsWhollyKnown() || value.ContainsMarked() {
		return cty.NilVal
	}
	if value.IsNull() && !v.Nullable {
		if v.Default == cty.NilVal {
			return cty.NilVal
		}
		value = v.Default
	}
	if v.defaults != nil && !value.IsNull() {
		value = v.defaults.Apply(value)
	}
	if v.Type != cty.DynamicPseudoType && v.Type != cty.NilType {
		var err error
		value, err = convert.Convert(value, v.Type)
		if err != nil {
			return cty.NilVal
		}
	}
	return value
}

// Lint checks patterns and checks declared defaults against validation rules.
func Lint(m *Module) []diagnostic.Result {
	if m == nil {
		return nil
	}
	var out []diagnostic.Result
	for _, name := range slices.Sorted(maps.Keys(m.Variables)) {
		v := m.Variables[name]
		if v == nil {
			continue
		}
		patterns := Patterns(v)
		out = append(out, patterns...)
		if len(patterns) > 0 && diagnostic.ExitCode(patterns) != 0 {
			continue
		}
		for _, rule := range v.Rules {
			if !evalReady(rule.Condition, m, map[string]bool{}) || !evalReady(rule.Message, m, map[string]bool{}) {
				out = append(out, issue(diagnostic.Unknown, "expression", name, "Unsupported function or reference; check with Terraform", rule.Range))
			}
		}
		if v.Default != cty.NilVal && len(v.Rules) > 0 {
			r, _ := Evaluate(m, Case{Variable: name, Value: v.Default, Accept: true})
			r.Subject = name + " default"
			out = append(out, r)
		}
	}
	return out
}
