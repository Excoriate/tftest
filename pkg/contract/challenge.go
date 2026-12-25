package contract

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/Excoriate/tftest/pkg/diagnostic"
	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/hashicorp/hcl/v2/hclwrite"
	"github.com/zclconf/go-cty/cty"
)

// Kinds of Mutant.
const (
	mutantDisabled = "disabled" // the rule always holds
	mutantEdge     = "edge"     // an inclusive comparison made exclusive, or the reverse
	mutantLogic    = "logic"    // && and || swapped
	mutantAnchor   = "anchor"   // a leading ^ or trailing $ dropped from a pattern
	mutantLiteral  = "literal"  // one allowed value of contains changed

	containsName = "contains"

	maxEdits      = 200       // edits tried on one rule
	challengeWork = 4_000_000 // for one module, in the units of searchWork
)

// Mutant is one small edit to a rule. Rule counts from 1. Edge counts edits of
// the same Kind within the rule, from 1; a disabled rule has 0.
type Mutant struct {
	Variable, Kind string
	Rule, Edge     int
	Range          hcl.Range
	module         *Module
}

func (e Mutant) subject() string {
	if e.Kind == mutantDisabled {
		return fmt.Sprintf("%s rule %d %s", e.Variable, e.Rule, e.Kind)
	}
	return fmt.Sprintf("%s rule %d %s %d", e.Variable, e.Rule, e.Kind, e.Edge)
}

// Survivor is an edit the suite does not notice. Suggestion, when set, is an
// input on which the module and the edit differ. Its Accept is what the module
// does today, which may be the very bug: a person must decide whether it is
// right. Without a Suggestion, Reason says why there is none.
type Survivor struct {
	Mutant     Mutant
	Suggestion *Case
	Reason     string
}

// Challenge makes the edits of Mutate and several more, and searches for an
// input that would expose each one the suite misses. Results hold no invented
// value; only Survivor.Suggestion does.
//
// The search can take seconds. Once ctx is done, Challenge returns what it has, an
// UNKNOWN result that says so, and an error that wraps the cause. A short or empty
// list of survivors then proves nothing. There is no other error.
func Challenge(ctx context.Context, m *Module, s Suite) ([]diagnostic.Result, []Survivor, error) {
	stop := func() bool { return ctx.Err() != nil }
	stopped := func(results []diagnostic.Result, survivors []Survivor) ([]diagnostic.Result, []Survivor, error) {
		return append(results, issue(diagnostic.Unknown, "stopped", "suite", "The search was stopped before every edit was tried", hcl.Range{})), survivors, fmt.Errorf("challenge stopped: %w", context.Cause(ctx))
	}
	if stop() {
		return stopped(nil, nil)
	}
	if r := unfitForMutation(m, s); r != nil {
		return r, nil, nil
	}
	var results []diagnostic.Result
	var survivors []Survivor
	left := challengeWork
	today := newEvaluator(m)
	fill := newFiller(today, today, Suite{})
	fill.stop = stop
	for _, name := range slices.Sorted(maps.Keys(m.Variables)) {
		cases := 0
		for _, c := range s.Cases {
			if c.Variable == name {
				cases++
			}
		}
		// Reading an edit back and scoring it costs about one evaluation each.
		weight := weigh(m, name).fixed * (cases + 2)
		for i := range m.Variables[name].Rules {
			if stop() {
				return stopped(results, survivors)
			}
			mutants, skipped := mutate(m, name, i, max(1, min(maxEdits, searchWork/weight)))
			share := searchWork
			for _, e := range mutants {
				if stop() {
					return stopped(results, survivors)
				}
				status, detail := scoreMutation(e.module, s, name)
				if status == diagnostic.Fail {
					survivor := Survivor{Mutant: e}
					survivor.Suggestion, survivor.Reason = distinguish(e, fill, s, &share, &left)
					detail = "survived; " + survivor.Reason
					if survivor.Suggestion != nil {
						detail = "survived; an input that exposes it exists"
					}
					survivors = append(survivors, survivor)
				}
				results = append(results, issue(status, "mutation", e.subject(), detail, e.Range))
			}
			for _, why := range skipped {
				results = append(results, issue(diagnostic.Unknown, "mutation", fmt.Sprintf("%s rule %d", name, i+1), why, m.Variables[name].Rules[i].Range))
			}
		}
	}
	if stop() {
		return stopped(results, survivors)
	}
	return results, survivors, nil
}

// distinguish finds an input that the module and the mutant treat differently.
func distinguish(e Mutant, fill *filler, suite Suite, share, left *int) (found *Case, reason string) {
	if min(*left, *share) <= 0 {
		return nil, "not searched; earlier edits used the search limit"
	}
	m := fill.from
	s := search{from: m, to: newEvaluator(e.module), name: e.Variable, fill: fill, suite: suite, budget: budget{left: min(*left, *share), stop: fill.stop}}
	settled := 0
	s.run(func(c Case, today, edited verdict, _ []int) bool {
		if today == verdictUndecided || edited == verdictUndecided || today == verdictMisfit || today == verdictBroken || edited == verdictBroken {
			return false
		}
		settled++
		c.Accept = today == verdictAccepted
		if today == edited || (c.Accept && !m.acceptsCall(c)) || !m.holds(c) {
			return false
		}
		found = &c
		return true
	})
	spent := min(*left, *share) - max(s.left, 0)
	*left, *share = *left-spent, *share-spent
	switch {
	case found != nil:
		return found, ""
	case s.stopped():
		return nil, "the search was stopped"
	case s.exhausted:
		return nil, fmt.Sprintf("no input that exposes it found in %d tries before the search limit", s.tried)
	case settled == 0:
		return nil, "none of the inputs tried could be evaluated"
	}
	return nil, fmt.Sprintf("no input that exposes it found in %d tries; one may still exist", s.tried)
}

// holds reports whether c passes as a suite case. A rejection whose message the
// engine would hide does not, although the rule itself is decided.
func (e *evaluator) holds(c Case) bool {
	r, _ := e.evaluate(c)
	return r.Status == diagnostic.Pass
}

// mutate lists the edits to one rule, and says what it had to leave out.
func mutate(m *Module, name string, i, limit int) (mutants []Mutant, skipped []string) {
	rule := m.Variables[name].Rules[i]
	count, omitted := map[string]int{}, 0
	full := func() bool {
		if len(mutants) < limit {
			return false
		}
		omitted++
		return true
	}
	add := func(kind string, at hcl.Range, module *Module) {
		e := Mutant{Variable: name, Kind: kind, Rule: i + 1, Range: at, module: module}
		if kind != mutantDisabled {
			count[kind]++
			e.Edge = count[kind]
		}
		mutants = append(mutants, e)
	}
	add(mutantDisabled, rule.Condition.Range(), withCondition(m, name, i, &hclsyntax.LiteralValueExpr{Val: cty.True, SrcRange: rule.Range}))

	text, ok := m.spell(rule)
	if !ok {
		return mutants, append(skipped, replacedCondition)
	}
	respell := func(kind string, at hcl.Range, with string) {
		if full() {
			return
		}
		expr, ok := text.respell(at, with)
		if !ok {
			skipped = append(skipped, "Cannot reconstruct a variant of kind "+kind)
			return
		}
		add(kind, at, withCondition(m, name, i, expr))
	}
	for _, tok := range text.tokens {
		if op, ok := alternate[tok.Type]; ok {
			respell(mutantEdge, tok.Range, op)
		}
	}
	for _, tok := range text.tokens {
		switch tok.Type {
		case hclsyntax.TokenAnd:
			respell(mutantLogic, tok.Range, "||")
		case hclsyntax.TokenOr:
			respell(mutantLogic, tok.Range, "&&")
		}
	}
	_ = hclsyntax.VisitAll(text.expr, func(n hclsyntax.Node) hcl.Diagnostics {
		if pattern, ok := patternOf(n); ok {
			for _, at := range anchors(text, pattern, n.(*hclsyntax.FunctionCallExpr).Args[0].Range()) {
				respell(mutantAnchor, at, "")
			}
			return nil
		}
		call, ok := n.(*hclsyntax.FunctionCallExpr)
		if !ok || call.Name != containsName || len(call.Args) != 2 {
			return nil
		}
		list, local := allowedList(m, call)
		if list == nil {
			return nil
		}
		listed := constantItems(list)
		for j, item := range list.Exprs {
			changed, ok := differentLiteral(listed, item)
			if !ok {
				continue
			}
			if local == "" {
				respell(mutantLiteral, item.Range(), string(hclwrite.TokensForValue(changed).Bytes()))
				continue
			}
			if full() {
				continue
			}
			edited := *list
			edited.Exprs = slices.Clone(list.Exprs)
			edited.Exprs[j] = &hclsyntax.LiteralValueExpr{Val: changed, SrcRange: item.Range()}
			module := *m
			module.Locals = maps.Clone(m.Locals)
			module.Locals[local] = &edited
			add(mutantLiteral, item.Range(), &module)
		}
		return nil
	})
	if omitted > 0 {
		skipped = append(skipped, fmt.Sprintf("%d more edits were not tried; the limit for this rule is %d", omitted, limit))
	}
	return mutants, skipped
}

func withCondition(m *Module, name string, i int, expr hclsyntax.Expression) *Module {
	c, v := *m, *m.Variables[name]
	c.Variables = maps.Clone(m.Variables)
	v.Rules = slices.Clone(v.Rules)
	v.Rules[i].Condition = expr
	c.Variables[name] = &v
	return &c
}

// anchors returns where a quoted pattern has a leading ^ or a trailing $.
func anchors(s spelling, pattern string, arg hcl.Range) []hcl.Range {
	start := s.at.Start.Byte
	text := s.text[arg.Start.Byte-start : arg.End.Byte-start]
	one := func(at int) hcl.Range {
		r := arg
		if strings.Contains(text, "\n") {
			return r
		}
		r.Start.Byte, r.Start.Column = arg.Start.Byte+at, arg.Start.Column+at
		r.End = hcl.Pos{Line: arg.Start.Line, Byte: r.Start.Byte + 1, Column: r.Start.Column + 1}
		return r
	}
	var out []hcl.Range
	if strings.HasPrefix(pattern, "^") && strings.HasPrefix(text, `"^`) {
		out = append(out, one(1))
	}
	body := strings.TrimSuffix(pattern, "$")
	escaped := (len(body)-len(strings.TrimRight(body, `\`)))%2 == 1
	if body != pattern && !escaped && strings.HasSuffix(text, `$"`) {
		out = append(out, one(len(text)-2))
	}
	return out
}

// allowedList returns the list a contains call searches when it is written in
// the rule or directly in a local, and the name of that local.
func allowedList(m *Module, call *hclsyntax.FunctionCallExpr) (list *hclsyntax.TupleConsExpr, local string) {
	if list, ok := call.Args[0].(*hclsyntax.TupleConsExpr); ok {
		return list, ""
	}
	tr, ds := hcl.AbsTraversalForExpr(call.Args[0])
	if ds.HasErrors() || len(tr) != 2 || tr.RootName() != localRoot {
		return nil, ""
	}
	attr, ok := tr[1].(hcl.TraverseAttr)
	if !ok {
		return nil, ""
	}
	list, _ = m.Locals[attr.Name].(*hclsyntax.TupleConsExpr)
	return list, attr.Name
}

func constantItems(list *hclsyntax.TupleConsExpr) map[string]bool {
	held := map[string]bool{}
	for _, e := range list.Exprs {
		if v, ds := e.Value(nil); !ds.HasErrors() {
			held[v.GoString()] = true
		}
	}
	return held
}

// differentLiteral returns a value near item that the list does not hold.
func differentLiteral(listed map[string]bool, item hclsyntax.Expression) (cty.Value, bool) {
	v, ds := item.Value(nil)
	if ds.HasErrors() || !v.IsKnown() || v.IsNull() || (v.Type() != cty.String && v.Type() != cty.Number) {
		return cty.NilVal, false
	}
	for listed[v.GoString()] {
		if v.Type() == cty.String {
			v = cty.StringVal(v.AsString() + "x")
			continue
		}
		next := v.Add(cty.NumberIntVal(1))
		if next.RawEquals(v) {
			// One more is lost in the rounding of a huge number, or it is infinite.
			// Counting from zero finds a number long before it gets here again.
			next = cty.Zero
		}
		v = next
	}
	return v, true
}
