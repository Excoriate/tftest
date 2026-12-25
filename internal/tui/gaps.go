package tui

import (
	"context"
	"fmt"
	"maps"
	"slices"

	"github.com/Excoriate/tftest/pkg/contract"
	"github.com/Excoriate/tftest/pkg/diagnostic"
	"github.com/hashicorp/hcl/v2"
)

const (
	noAccepted = "No case shows a value this variable must accept."
	noRejected = "No case has a value that only this rule rejects."
	noneFound  = "no input that would show it was found"
)

// hunt turns every result of Coverage and Challenge that did not pass into an
// item, so a variable without items is one that both of them pass. It can take
// seconds; what it returns once ctx is done is incomplete.
func hunt(ctx context.Context, f files) []item {
	if !f.exists {
		return starters(f.module)
	}
	results, survivors, err := contract.Challenge(ctx, f.module, f.parsed)
	if err != nil {
		return nil
	}
	var items []item
	for _, s := range survivors {
		it := item{
			variable: s.Mutant.Variable, rule: s.Mutant.Rule - 1,
			what: explain(s.Mutant, f.source[s.Mutant.Range.Filename]), mark: s.Mutant.Range,
			proposal: s.Suggestion, reason: s.Reason,
		}
		if s.Mutant.Kind == disabled {
			it.mark = hcl.Range{} // all of the rule, so a mark says nothing
		}
		items = append(items, it)
	}
	for _, r := range results {
		if r.Status != diagnostic.Pass && r.Status != diagnostic.Fail { // each FAIL is a survivor
			items = append(items, unsettled(r))
		}
	}
	return append(missing(f.module, f.parsed, items), items...)
}

// missing lists the witnesses that Coverage wants and that no item in known
// already stands for.
func missing(m *contract.Module, s contract.Suite, known []item) []item {
	var drafts []contract.Case
	for _, k := range known {
		if k.proposal != nil {
			drafts = append(drafts, *k.proposal)
		}
	}
	drafted := false
	witness := func(name string, rule int) *contract.Case {
		find := func(c contract.Case) bool { return c.Variable == name && shows(m, c, rule) }
		i := slices.IndexFunc(drafts, find)
		if i < 0 && !drafted {
			drafted = true
			starter, _ := contract.StarterSuite(m)
			drafts = append(drafts, starter.Cases...)
			i = slices.IndexFunc(drafts, find)
		}
		if i < 0 {
			return nil
		}
		return &drafts[i]
	}
	var out []item
	accepted := map[string]bool{}
	for _, r := range contract.Coverage(m, s) {
		if r.Status == diagnostic.Pass {
			continue
		}
		it := unsettled(r)
		var name, kind string
		var number int
		if n, _ := fmt.Sscanf(r.Subject, "%s rule %d %s", &name, &number, &kind); n != 3 || r.Status != diagnostic.Fail {
			out = append(out, it)
			continue
		}
		wanted := number - 1
		it = item{variable: name, rule: wanted, what: noRejected, reason: noneFound}
		if kind == "positive" {
			if accepted[name] {
				continue // one accepted case serves every rule of a variable
			}
			accepted[name] = true
			wanted = everyRule
			it.what = noAccepted
		} else if slices.ContainsFunc(known, func(k item) bool {
			return k.variable == name && k.rule == wanted && k.proposal != nil && shows(m, *k.proposal, wanted)
		}) {
			continue
		}
		it.proposal = witness(name, wanted)
		out = append(out, it)
	}
	return out
}

const everyRule = -1

// shows reports whether a case is the witness Coverage asks for: one that all
// rules accept, or one that only the given rule rejects.
func shows(m *contract.Module, c contract.Case, rule int) bool {
	r, held := contract.Evaluate(m, c)
	if r.Status != diagnostic.Pass {
		return false
	}
	for i, ok := range held {
		if ok == (i == rule) {
			return false
		}
	}
	return c.Accept == (rule == everyRule)
}

// unsettled is a result that TFTest could not decide.
func unsettled(r diagnostic.Result) item {
	it := item{unknown: r.Status != diagnostic.Fail, what: "TFTest could not check all of this rule.", reason: r.Message}
	number := 1
	_, _ = fmt.Sscanf(r.Subject, "%s rule %d", &it.variable, &number)
	it.rule = number - 1
	return it
}

// starters proposes first cases for a module that has no suite, and names what
// is still missing once all of them are accepted.
func starters(m *contract.Module) []item {
	suite, _ := contract.StarterSuite(m)
	var items []item
	for _, c := range suite.Cases {
		it := item{variable: c.Variable, what: noAccepted, proposal: &c}
		if !c.Accept {
			_, held := contract.Evaluate(m, c)
			it.rule = max(0, slices.Index(held, false))
			it.what = "No case shows a value this rule must reject."
		}
		items = append(items, it)
	}
	if len(suite.Cases) > 0 {
		for _, it := range missing(m, suite, items) {
			it.proposal = nil
			items = append(items, it)
		}
		return items
	}
	for _, name := range slices.Sorted(maps.Keys(m.Variables)) {
		for i := range m.Variables[name].Rules {
			items = append(items, item{variable: name, rule: i, what: "No case tests this rule.", reason: noneFound})
		}
	}
	return items
}
