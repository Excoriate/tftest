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
	if r := unfitForMutation(m, s); r != nil {
		return r
	}
	var out []diagnostic.Result
	for _, name := range slices.Sorted(maps.Keys(m.Variables)) {
		for i, rule := range m.Variables[name].Rules {
			test := func(kind string, expr hclsyntax.Expression) {
				status, detail := scoreMutation(withCondition(m, name, i, expr), s, name)
				subject := fmt.Sprintf("%s rule %d %s", name, i+1, kind)
				out = append(out, issue(status, "mutation", subject, detail, rule.Condition.Range()))
			}
			refuse := func(why string) {
				out = append(out, issue(diagnostic.Unknown, "mutation", name, why, rule.Range))
			}
			test("disabled", &hclsyntax.LiteralValueExpr{Val: cty.True, SrcRange: rule.Range})
			text, ok := m.spell(rule)
			if !ok {
				refuse(replacedCondition)
				continue
			}
			index := 0
			for _, tok := range text.tokens {
				op, ok := alternate[tok.Type]
				if !ok {
					continue
				}
				expr, ok := text.respell(tok.Range, op)
				if !ok {
					refuse("Cannot reconstruct comparison variants")
					break
				}
				index++
				test(fmt.Sprintf("edge %d", index), expr)
			}
		}
	}
	return out
}

const replacedCondition = "The condition is not the one that was loaded, so no edit of it was tried except disabling it"

// unfitForMutation returns the results that stand in the way of any edit: a declaration
// that a Go caller left incomplete, or a suite that does not pass.
func unfitForMutation(m *Module, s Suite) []diagnostic.Result {
	if r := m.incomplete(); r != nil {
		r.Code = "mutation"
		return []diagnostic.Result{*r}
	}
	if r := TestInputs(m, s); diagnostic.ExitCode(r) != 0 {
		return r
	}
	return nil
}

// spelling is a condition as its file spells it. Expr is that text parsed, so its
// ranges fit the text.
type spelling struct {
	text   string
	at     hcl.Range
	expr   hclsyntax.Expression
	tokens hclsyntax.Tokens
}

// spell finds the text of a rule's condition. The condition itself decides: a caller
// may have replaced it, and then the text at its range says something else or is not
// there.
func (m *Module) spell(rule Rule) (s spelling, ok bool) {
	at := rule.Condition.Range()
	for _, f := range m.files {
		if f.name != at.Filename {
			continue
		}
		text := string(at.SliceBytes(f.src)) + "\n" // which ends a heredoc; a range outside the file gives no text
		expr, ds := hclsyntax.ParseExpression([]byte(text), at.Filename, at.Start)
		if ds.HasErrors() || !sameExpression(expr, rule.Condition) {
			continue
		}
		tokens, ds := hclsyntax.LexExpression([]byte(text), at.Filename, at.Start)
		return spelling{text: text, at: at, expr: expr, tokens: tokens}, !ds.HasErrors()
	}
	return s, false
}

// respell parses the condition again with other text at one place.
func (s spelling) respell(at hcl.Range, text string) (hclsyntax.Expression, bool) {
	from, to := at.Start.Byte-s.at.Start.Byte, at.End.Byte-s.at.Start.Byte
	expr, ds := hclsyntax.ParseExpression([]byte(s.text[:from]+text+s.text[to:]), s.at.Filename, s.at.Start)
	return expr, !ds.HasErrors()
}

func scoreMutation(m *Module, s Suite, name string) (outcome diagnostic.Status, message string) {
	e := newEvaluator(m)
	status, detail := diagnostic.Fail, "survived; add a distinguishing case"
	for i, c := range s.Cases {
		if c.Variable != name {
			continue
		}
		r, _ := e.evaluate(c)
		if r.Status == diagnostic.Fail && r.Code == "mismatch" {
			return diagnostic.Pass, fmt.Sprintf("killed by suite case %d", i+1)
		}
		if r.Status != diagnostic.Pass {
			status, detail = diagnostic.Unknown, "mutant could not be evaluated"
		}
	}
	return status, detail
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
