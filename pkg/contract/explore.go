package contract

import (
	"fmt"
	"maps"
	"math/big"
	"math/rand/v2"
	"slices"
	"strings"

	"github.com/Excoriate/tftest/pkg/diagnostic"
	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"
)

const maxSize = 4096

// Boundaries observes the whole variable at each integer threshold and its
// immediate neighbors. These are observations, not independent expectations.
func Boundaries(m *Module) []diagnostic.Result {
	if m == nil {
		return nil
	}
	e := newEvaluator(m)
	if e.flaw != nil {
		return e.flaws()
	}
	var out []diagnostic.Result
	for _, name := range slices.Sorted(maps.Keys(m.Variables)) {
		v := m.Variables[name]
		for _, condition := range conditions(v) {
			_ = hclsyntax.VisitAll(condition, func(n hclsyntax.Node) hcl.Diagnostics {
				op, ok := n.(*hclsyntax.BinaryOpExpr)
				if !ok {
					return nil
				}
				switch op.Op {
				case hclsyntax.OpGreaterThan, hclsyntax.OpLessThan, hclsyntax.OpGreaterThanOrEqual, hclsyntax.OpLessThanOrEqual:
				default:
					return nil
				}
				limit, ok := threshold(v, op.LHS, op.RHS)
				if !ok {
					limit, ok = threshold(v, op.RHS, op.LHS)
				}
				if ok {
					out = append(out, probe(e, v, limit, op.Range())...)
				}
				return nil
			})
		}
	}
	return out
}

func threshold(v *Variable, source, literal hclsyntax.Expression) (int64, bool) {
	if v.Type == cty.String {
		f, ok := source.(*hclsyntax.FunctionCallExpr)
		if !ok || f.Name != lengthName || len(f.Args) != 1 {
			return 0, false
		}
		source = f.Args[0]
	} else if v.Type != cty.Number {
		return 0, false
	}
	tr, ds := hcl.AbsTraversalForExpr(source)
	if ds.HasErrors() || len(tr) != 2 || tr.RootName() != varRoot {
		return 0, false
	}
	attr, ok := tr[1].(hcl.TraverseAttr)
	if !ok || attr.Name != v.Name {
		return 0, false
	}
	n, d := literal.Value(nil)
	if d.HasErrors() || n.IsNull() || !n.IsKnown() || n.Type() != cty.Number {
		return 0, false
	}
	i, acc := n.AsBigFloat().Int64()
	return i, acc == big.Exact
}

func probe(e *evaluator, v *Variable, limit int64, at hcl.Range) []diagnostic.Result {
	if limit < -maxSize || limit > maxSize || (v.Type == cty.String && limit < 0) {
		return []diagnostic.Result{issue(diagnostic.Unknown, "boundary", v.Name, "Threshold outside supported range", at)}
	}
	var results []diagnostic.Result
	for i := limit - 1; i <= limit+1; i++ {
		value := cty.NumberIntVal(i)
		unit := "value"
		if v.Type == cty.String {
			if i < 0 {
				continue
			}
			unit = lengthName
			value = cty.StringVal(strings.Repeat("a", int(i)))
		}
		r, truth := e.evaluate(Case{Variable: v.Name, Value: value, Accept: true})
		r.Subject = fmt.Sprintf("%s %s=%d", v.Name, unit, i)
		if truth != nil {
			r.Code, r.Range = "boundary", at
			r.Message = "accepted"
			if r.Status == diagnostic.Fail {
				r.Message = "rejected"
			}
			r.Status = diagnostic.Pass
		}
		results = append(results, r)
	}
	return results
}

// Property independently specifies the inclusive range of expected accepted
// numbers or lowercase ASCII string lengths, rather than copying the HCL rule.
type Property struct {
	Variable string
	Min, Max int
	Count    int
	Seed     uint64
}

// CheckProperty tries endpoints and neighbors before seeded random samples.
// The first non-pass includes the index and dimension needed to reproduce it.
func CheckProperty(m *Module, p Property) []diagnostic.Result {
	if m == nil {
		return []diagnostic.Result{issue(diagnostic.Error, "property", p.Variable, "Module is unavailable", hcl.Range{})}
	}
	e := newEvaluator(m)
	if e.flaw != nil {
		return e.flaws()
	}
	v := m.Variables[p.Variable]
	if v == nil || (v.Type != cty.String && v.Type != cty.Number) || p.Min > p.Max ||
		p.Min < -maxSize || p.Max > maxSize || p.Count < 4 || p.Count > 100000 || (v.Type == cty.String && p.Min < 0) {
		return []diagnostic.Result{issue(diagnostic.Error, "property", p.Variable, "Expected string length or integer bounds within 4096 and 4..100000 samples", hcl.Range{})}
	}
	rng := rand.New(rand.NewPCG(p.Seed, 0))
	edges := []int{p.Min, p.Max, p.Min - 1, p.Max + 1}
	for i := 0; i < p.Count; i++ {
		n := p.Min - 2 + rng.IntN(p.Max-p.Min+5)
		if i < len(edges) {
			n = edges[i]
		}
		dim := "value"
		x := cty.NumberIntVal(int64(n))
		if v.Type == cty.String {
			dim = lengthName
			n = max(n, 0)
			b := make([]byte, n)
			for j := range b {
				b[j] = "abcdefghijklmnopqrstuvwxyz"[rng.IntN(26)]
			}
			x = cty.StringVal(string(b))
		}
		accept := n >= p.Min && n <= p.Max
		r, _ := e.evaluate(Case{Variable: p.Variable, Value: x, Accept: accept})
		if r.Status != diagnostic.Pass {
			r.Subject = fmt.Sprintf("%s sample=%d seed=%d %s=%d expect_accept=%t", v.Name, i+1, p.Seed, dim, n, accept)
			return []diagnostic.Result{r}
		}
	}
	return []diagnostic.Result{issue(diagnostic.Pass, "property", v.Name, fmt.Sprintf("%d samples matched [%d, %d] (seed %d)", p.Count, p.Min, p.Max, p.Seed), v.Range)}
}
