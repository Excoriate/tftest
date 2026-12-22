package contract

import (
	"fmt"
	"maps"
	"slices"

	"github.com/Excoriate/tftest/pkg/diagnostic"
	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"
)

var alternate = map[hclsyntax.TokenType]string{
	hclsyntax.TokenGreaterThan: ">=", hclsyntax.TokenGreaterThanEq: ">",
	hclsyntax.TokenLessThan: "<=", hclsyntax.TokenLessThanEq: "<",
}

// Mutate disables each rule and flips inclusive comparisons to exclusive
// (and vice versa). Only a real expectation mismatch kills a mutant.
func Mutate(m *Module, s Suite) []diagnostic.Result {
	if r := TestInputs(m, s); diagnostic.ExitCode(r) != 0 {
		return r
	}
	var out []diagnostic.Result
	for _, name := range slices.Sorted(maps.Keys(m.Variables)) {
		v := m.Variables[name]
		for i, rule := range v.Rules {
			test := func(kind string, expr hclsyntax.Expression) {
				copyModule := *m
				copyModule.Variables = maps.Clone(m.Variables)
				variant := *v
				variant.Rules = slices.Clone(v.Rules)
				variant.Rules[i].Condition = expr
				copyModule.Variables[name] = &variant
				status, detail := scoreMutation(&copyModule, s, name)
				subject := fmt.Sprintf("%s rule %d %s", name, i+1, kind)
				out = append(out, issue(status, "mutation", subject, detail, rule.Condition.Range()))
			}
			test("disabled", &hclsyntax.LiteralValueExpr{Val: cty.True, SrcRange: rule.Range})
			index := 0
			ok := flipComparisons(rule, func(e hclsyntax.Expression) {
				index++
				test(fmt.Sprintf("edge %d", index), e)
			})
			if !ok {
				out = append(out, issue(diagnostic.Unknown, "mutation", name, "Cannot reconstruct comparison variants", rule.Range))
			}
		}
	}
	return out
}

func scoreMutation(m *Module, s Suite, name string) (outcome diagnostic.Status, message string) {
	status, detail := diagnostic.Fail, "survived; add a distinguishing case"
	for i, c := range s.Cases {
		if c.Variable != name {
			continue
		}
		r, _ := Evaluate(m, c)
		if r.Status == diagnostic.Fail && r.Code == "mismatch" {
			return diagnostic.Pass, fmt.Sprintf("killed by suite case %d", i+1)
		}
		if r.Status != diagnostic.Pass {
			status, detail = diagnostic.Unknown, "mutant could not be evaluated"
		}
	}
	return status, detail
}

// Lex the original expression so a comparison inside a function or a for
// expression can be changed without touching a similar-looking string.
func flipComparisons(rule Rule, emit func(hclsyntax.Expression)) bool {
	if rule.source == "" {
		return false
	}
	tokens, ds := hclsyntax.LexExpression([]byte(rule.source), rule.Range.Filename, hcl.InitialPos)
	if ds.HasErrors() {
		return false
	}
	for _, tok := range tokens {
		op, ok := alternate[tok.Type]
		if !ok {
			continue
		}
		src := rule.source[:tok.Range.Start.Byte] + op + rule.source[tok.Range.End.Byte:]
		expr, d := hclsyntax.ParseExpression([]byte(src), rule.Range.Filename, rule.Condition.Range().Start)
		if d.HasErrors() {
			return false
		}
		emit(expr)
	}
	return true
}

// Compare checks a known-good suite against a candidate module. It cannot
// establish compatibility for values absent from the suite.
func Compare(base, candidate *Module, s Suite) []diagnostic.Result {
	if r := TestInputs(base, s); diagnostic.ExitCode(r) != 0 {
		for i := range r {
			r[i].Subject = "baseline " + r[i].Subject
		}
		return r
	}
	out := TestInputs(candidate, s)
	if candidate == nil {
		return out
	}
	for i, c := range s.Cases {
		v := candidate.Variables[c.Variable]
		switch {
		case v == nil:
			out[i].Status, out[i].Code, out[i].Message = diagnostic.Fail, "removed", "Input no longer declared"
		case len(v.Rules) == 0 && len(base.Variables[c.Variable].Rules) > 0:
			out[i].Status, out[i].Code, out[i].Message = diagnostic.Fail, "removed", "Input no longer has validations"
		case out[i].Status == diagnostic.Fail:
			out[i].Code, out[i].Message = "changed", "Candidate no longer satisfies this case"
		}
	}
	return out
}
