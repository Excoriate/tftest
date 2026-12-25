package contract

import (
	"cmp"
	"context"
	"maps"
	"slices"
)

// StarterSuite records what m does today: an accepted input for each variable
// with rules, an input that only one rule rejects for each rule, and inputs that
// expose the edits of Challenge. It is a draft for review, because a bug in a
// rule is recorded as if it were intended.
//
// Uncovered names the variables that have rules but lack one of the first two.
// Variables without rules are in neither list, since there is nothing to check.
func StarterSuite(m *Module) (suite Suite, uncovered []string) {
	if m == nil {
		return suite, nil
	}
	e := newEvaluator(m)
	fill := newFiller(e, e, Suite{})
	for _, name := range slices.Sorted(maps.Keys(m.Variables)) {
		v := m.Variables[name]
		if v == nil || len(v.Rules) == 0 { // nil when the module is incomplete
			continue
		}
		if e.flaw != nil {
			uncovered = append(uncovered, name) // no input passes
			continue
		}
		var accepted *Case
		rejected := make([]*Case, len(v.Rules))
		s := search{from: e, to: e, name: name, fill: fill}
		s.run(func(c Case, today, _ verdict, failed []int) bool {
			switch {
			case today == verdictAccepted && accepted == nil && e.acceptsCall(c):
				c.Accept = true
				accepted = &c
			case today == verdictRejected && len(failed) == 1 && rejected[failed[0]-1] == nil && e.holds(c):
				rejected[failed[0]-1] = &c
			}
			return accepted != nil && !slices.Contains(rejected, nil)
		})
		for _, c := range append([]*Case{accepted}, rejected...) {
			if c != nil {
				suite.Cases = append(suite.Cases, *c)
			}
		}
		if accepted == nil || slices.Contains(rejected, nil) {
			uncovered = append(uncovered, name)
		}
	}
	if len(suite.Cases) > 0 {
		_, survivors, _ := Challenge(context.Background(), m, suite) // it cannot be stopped
		for _, s := range survivors {
			if s.Suggestion != nil && !slices.ContainsFunc(suite.Cases, func(c Case) bool { return sameCase(c, *s.Suggestion) }) {
				suite.Cases = append(suite.Cases, *s.Suggestion)
			}
		}
	}
	// The order FormatSuite can write in its short form.
	slices.SortStableFunc(suite.Cases, func(a, b Case) int {
		return cmp.Or(rank(len(a.Given) > 0)-rank(len(b.Given) > 0), cmp.Compare(a.Variable, b.Variable), rank(b.Accept)-rank(a.Accept))
	})
	return suite, uncovered
}

func rank(b bool) int {
	if b {
		return 1
	}
	return 0
}
