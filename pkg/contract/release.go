package contract

import (
	"maps"
	"reflect"
	"slices"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/ext/typeexpr"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"
)

const (
	breakRemoved        = "removed"         // variable no longer declared
	breakOutput         = "output"          // output no longer declared; Variable holds its name
	breakRequired       = "required"        // new variable without a default
	breakDefaultRemoved = "default-removed" // callers that leave it out now fail
	breakDefault        = "default"         // the default fails a rule
	breakType           = "type"            // a value no longer converts
	breakRule           = "rule"            // a rule decides differently
	breakMessage        = "message"         // the message of a rule fails, so the plan does
	breakEphemeral      = "ephemeral"       // ephemeral values are refused now
	breakValue          = "value"           // a local, output, count, for_each or condition fails; Variable names it
	breakModule         = "module"          // no plan of the new version works
)

// Break is one difference a caller can notice. Kind is "removed", "output" (its
// name is in Variable), "required", "default-removed", "default", "type",
// "rule", "message", "ephemeral", "value" (Variable names a local, output, count or
// for_each that fails, or the variable whose Rule cannot be evaluated when calls leave
// it out) or "module" (no plan works). Rule counts from 1, or is
// 0 when no rule is involved. Range points at the declaration or rule responsible: in
// the new version, or in the old one for a removal or a loosened rule.
//
// Witness is a call on which the versions differ. It states what the old version
// did, so it passes there and fails on the new one. Given includes a value for
// each other variable the caller must set, unless none could be confirmed. It is nil
// when only calls that leave Variable out differ, by the defaults of the versions. A
// witness can come from the suite, so it may hold a caller's value. Like a suite's
// case, it says nothing about parts of a version that fail for every such call. When a new
// variable's rule rejects the call, Variable names that one and the witness sets
// the input it reads.
type Break struct {
	Variable, Kind string
	Rule           int
	Range          hcl.Range
	Witness        *Case
}

// Unchecked names something the comparison could not settle. Rule counts from
// 1 in the new version, or is 0 for the declaration as a whole.
type Unchecked struct {
	Variable string
	Rule     int
	Reason   string
	Range    hcl.Range
}

// ReleaseReport is evidence, not proof: no Break means only that none was found.
// It does not compare resources or output values. Locals, outputs, counts and
// for_each are evaluated with every input at its default, not for each call, to see
// whether they fail. One about which engines differ is unchecked. One that uses an
// unsupported function is not looked at and not listed.
type ReleaseReport struct {
	Breaks, Loosened []Break
	Unchecked        []Unchecked
}

// CheckRelease looks for calls that old accepts and new rejects, and the reverse.
// A changed rule or type without such a call is listed as unchecked. A rule that
// is the same in both versions, along with everything it reads, is not listed: it
// decides differently only when a call leaves out an input whose default changed, and
// each such input is listed.
func CheckRelease(old, next *Module, s Suite) ReleaseReport {
	var report ReleaseReport
	if old == nil || next == nil {
		report.Unchecked = []Unchecked{{Reason: "a module is not loaded"}}
		return report
	}
	structure(old, next, &report)
	was, is := newEvaluator(old), newEvaluator(next)
	if !newFailures(was, is, &report) {
		return report
	}
	var changed []change
	for _, name := range slices.Sorted(maps.Keys(old.Variables)) {
		if old.Variables[name] == nil || next.Variables[name] == nil {
			continue
		}
		if c := compareVariable(old, next, name); c.declaration || c.defaulted || len(c.rules)+len(c.messages)+len(c.dropped) > 0 {
			changed = append(changed, c)
		}
	}
	if len(changed) > 0 {
		forward, backward := newFiller(was, is, s), newFiller(is, was, s)
		for _, c := range changed {
			breaks, exhausted := tightened(was, is, forward, s, c)
			report.Breaks = append(report.Breaks, breaks...)
			loosened, loosenedExhausted := tightened(is, was, backward, s, change{name: c.name, declaration: c.declaration, rules: c.dropped})
			loosened = slices.DeleteFunc(loosened, func(b Break) bool { return b.Kind == breakMessage })
			for _, b := range loosened {
				if b.Witness != nil {
					b.Witness.Accept = false // the old version rejects it
				}
				report.Loosened = append(report.Loosened, b)
			}
			c.unsettled(was, is, &report, breaks, loosened, exhausted, loosenedExhausted)
		}
		for _, name := range slices.Sorted(maps.Keys(forward.found)) {
			if forward.found[name] == cty.NilVal && forward.needs(name) {
				report.Unchecked = append(report.Unchecked, Unchecked{Variable: name, Range: old.Variables[name].Range, Reason: "no accepted value could be confirmed for this required variable, so examples leave it out"})
			}
		}
	}
	defaults(was, is, &report)
	newcomers(was, is, s, &report)
	order := func(a, b Break) int { return strings.Compare(a.Variable, b.Variable) }
	slices.SortStableFunc(report.Breaks, order)
	slices.SortStableFunc(report.Loosened, order)
	slices.SortStableFunc(report.Unchecked, func(a, b Unchecked) int { return strings.Compare(a.Variable, b.Variable) })
	return report
}

func structure(old, next *Module, report *ReleaseReport) {
	add := func(name, kind string, at hcl.Range) {
		report.Breaks = append(report.Breaks, Break{Variable: name, Kind: kind, Range: at})
	}
	for _, name := range slices.Sorted(maps.Keys(old.Variables)) {
		was, is := old.Variables[name], next.Variables[name]
		switch {
		case was == nil:
		case is == nil:
			add(name, breakRemoved, was.Range)
		case was.Default != cty.NilVal && is.Default == cty.NilVal:
			add(name, breakDefaultRemoved, is.Range)
		}
		if was == nil || is == nil {
			continue
		}
		switch {
		case was.ephemeral && !is.ephemeral:
			add(name, breakEphemeral, is.Range)
		case was.ephemeral != is.ephemeral:
			report.Unchecked = append(report.Unchecked, Unchecked{Variable: name, Range: is.Range, Reason: "the input became ephemeral, which limits where its value can be used"})
		}
		if was.sensitive != is.sensitive {
			report.Unchecked = append(report.Unchecked, Unchecked{Variable: name, Range: is.Range, Reason: "the sensitive setting changed, which can hide or show values that callers use"})
		}
	}
	for _, name := range slices.Sorted(maps.Keys(next.Variables)) {
		if is := next.Variables[name]; old.Variables[name] == nil && is != nil && is.Default == cty.NilVal {
			add(name, breakRequired, is.Range)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(old.Outputs)) {
		if _, kept := next.Outputs[name]; !kept {
			add(name, breakOutput, old.Outputs[name])
		}
	}
}

// newFailures reports what fails in the new version for a call that sets nothing
// it need not set. It returns false when no call can work, so nothing else matters.
func newFailures(was, is *evaluator, report *ReleaseReport) bool {
	for _, e := range []*evaluator{was, is} {
		if e.incomplete() {
			report.Unchecked = append(report.Unchecked, Unchecked{Variable: e.flaw.Subject, Reason: e.flaw.Message})
			return false
		}
	}
	if was.flaw != nil {
		report.Unchecked = append(report.Unchecked, Unchecked{Range: was.flaw.Range, Reason: "no plan of the old version works, so there is nothing to compare with"})
		return false
	}
	if is.flaw != nil {
		report.Breaks = append(report.Breaks, Break{Kind: breakModule, Range: is.flaw.Range})
		return false
	}
	old, next := was.m, is.m
	before := was.base.troubles()
	for _, f := range is.base.troubles() {
		// Several resources can have a count, so only a local or output is known by name.
		repeated := f.name == metaCount || f.name == metaForEach
		if slices.ContainsFunc(before, func(g named) bool {
			return g.name == f.name && g.state == f.state && (sameNode(next, old, f, g) || (f.state == failed && !repeated))
		}) {
			continue
		}
		if f.state == open {
			report.Unchecked = append(report.Unchecked, Unchecked{Variable: f.name, Range: f.at, Reason: undecided + f.why})
			continue
		}
		report.Breaks = append(report.Breaks, Break{Variable: f.name, Kind: breakValue, Range: f.at})
	}
	return true
}

// sameNode reports whether two values of the module are written alike, along with
// everything they read.
func sameNode(a, b *Module, x, y named) bool {
	return sameRule(a, b, "", Rule{Condition: x.expr}, Rule{Condition: y.expr})
}

// defaults checks callers that leave a variable out.
func defaults(was, is *evaluator, report *ReleaseReport) {
	for _, name := range slices.Sorted(maps.Keys(is.m.Variables)) {
		before, after := was.m.Variables[name], is.m.Variables[name]
		if after == nil || after.Default == cty.NilVal || (before != nil && before.Default == cty.NilVal) {
			continue
		}
		if before != nil {
			if !before.Default.RawEquals(after.Default) {
				report.Unchecked = append(report.Unchecked, Unchecked{Variable: name, Range: after.Range, Reason: "the default changed; callers that leave it out now get another value"})
			}
			if was.base.variable(name).stops() { // a call that sets nothing else never worked
				continue
			}
		}
		f := is.base.variable(name)
		if (f.state == open || f.state == limited) && before == nil {
			report.Unchecked = append(report.Unchecked, Unchecked{Variable: name, Range: after.Range, Reason: "the default of this new variable could not be checked against its rules"})
		}
		if f.state != refused && f.state != failed {
			continue
		}
		for i, out := range is.base.rules[name] {
			kind := ""
			switch {
			case out.message.state == failed:
				kind = breakMessage
			case out.condition.state == failed:
				kind = breakValue
			case out.condition.state == held && !out.holds:
				kind = breakDefault
			}
			known := slices.ContainsFunc(report.Breaks, func(b Break) bool { return b.Variable == name && b.Rule == i+1 })
			if kind != "" && !known {
				report.Breaks = append(report.Breaks, Break{Variable: name, Kind: kind, Rule: i + 1, Range: after.Rules[i].Range})
			}
		}
	}
}

// newcomers checks rules of new optional variables that read variables callers
// already set. Such a rule can reject a call that never mentions the new one.
func newcomers(was, is *evaluator, suite Suite, report *ReleaseReport) {
	old, next := was.m, is.m
	fill := newFiller(was, is, suite)
	for _, name := range slices.Sorted(maps.Keys(next.Variables)) {
		v := next.Variables[name]
		if old.Variables[name] != nil || v == nil || v.Default == cty.NilVal {
			continue
		}
		for i, rule := range v.Rules {
			reads, _, _ := references(next, []hclsyntax.Expression{rule.Condition, rule.Message})
			maps.DeleteFunc(reads, func(n string, _ bool) bool { return old.Variables[n] == nil })
			known := slices.ContainsFunc(report.Breaks, func(b Break) bool { return b.Variable == name && b.Rule == i+1 })
			if len(reads) == 0 || known {
				continue
			}
			if kind, witness := newlyRejected(was, is, name, i+1, slices.Sorted(maps.Keys(reads)), fill); witness != nil {
				report.Breaks = append(report.Breaks, Break{Variable: name, Kind: kind, Rule: i + 1, Range: rule.Range, Witness: witness})
				continue
			}
			report.Unchecked = append(report.Unchecked, Unchecked{Variable: name, Rule: i + 1, Range: rule.Range, Reason: "this rule of a new variable reads inputs callers already set; no input was found that it rejects"})
		}
	}
}

// newlyRejected finds a call old accepts that fails at a rule of a variable left at its
// default, and says whether the rule rejects it or its message fails. The suite's own
// cases come first.
func newlyRejected(was, is *evaluator, name string, rule int, reads []string, fill *filler) (kind string, witness *Case) {
	fails := func(c Case, accepts func(Case) bool) bool {
		there, _ := is.about(name, c)
		verdict, failed := is.decide(there)
		if !slices.Contains(failed, rule) || !accepts(c) {
			return false
		}
		c.Accept, c.Message = true, ""
		kind, witness = breakRule, &c
		if verdict == verdictBroken {
			kind = breakMessage
		}
		return true
	}
	for _, c := range fill.suite.Cases {
		filled := c
		filled.Given = mergeGiven(fill.others(c.Variable), c.Given)
		if fails(fill.written(c), was.runs) || fails(filled, was.acceptsCall) {
			return kind, witness
		}
	}
	for _, input := range reads {
		given, work := fill.others(input), budget{left: searchWork}
		for _, v := range candidates(was, is, input, given, &work) {
			if work.left -= weigh(is.m, name).of(v); work.left < 0 {
				break
			}
			if fails(Case{Variable: input, Value: v, Given: given}, was.acceptsCall) {
				return kind, witness
			}
		}
	}
	return "", nil
}

// change lists what may decide differently for one variable.
type change struct {
	name        string
	declaration bool  // type, nullable or attribute defaults
	defaulted   bool  // both have a default, and not the same
	rules       []int // in new, without the same rule in old
	messages    []int // in new, whose message changed and could fail
	dropped     []int // in old, without the same rule in new
}

func compareVariable(old, next *Module, name string) change {
	was, is := old.Variables[name], next.Variables[name]
	return change{
		name:        name,
		declaration: !sameDeclaration(was, is),
		defaulted:   was.Default != cty.NilVal && is.Default != cty.NilVal && !was.Default.RawEquals(is.Default),
		rules:       unmatched(next, old, name),
		messages:    changedMessages(next, old, name),
		dropped:     unmatched(old, next, name),
	}
}

// unmatched returns the rules of a's variable that b's does not have.
func unmatched(a, b *Module, name string) []int {
	var out []int
	for i, rule := range a.Variables[name].Rules {
		if !slices.ContainsFunc(b.Variables[name].Rules, func(r Rule) bool { return sameRule(a, b, name, rule, r) }) {
			out = append(out, i+1)
		}
	}
	return out
}

// changedMessages returns the rules of a's variable with a message that b's does
// not have beside the same condition, unless it is a constant.
func changedMessages(a, b *Module, name string) []int {
	var out []int
	for i, rule := range a.Variables[name].Rules {
		if _, ds := rule.Message.Value(nil); !ds.HasErrors() {
			continue
		}
		same := func(r Rule) bool {
			return sameRule(a, b, name, rule, r) && sameRule(a, b, name, Rule{Condition: rule.Message}, Rule{Condition: r.Message})
		}
		if !slices.ContainsFunc(b.Variables[name].Rules, same) {
			out = append(out, i+1)
		}
	}
	return out
}

func sameDeclaration(a, b *Variable) bool {
	return a.Type.Equals(b.Type) && a.Nullable == b.Nullable && sameDefaults(a.defaults, b.defaults)
}

func sameDefaults(a, b *typeexpr.Defaults) bool {
	if a == nil || b == nil {
		return a == b
	}
	return maps.EqualFunc(a.DefaultValues, b.DefaultValues, cty.Value.RawEquals) && maps.EqualFunc(a.Children, b.Children, sameDefaults)
}

// sameRule reports whether two rules must decide alike: equal conditions over
// equal locals and equal other variables. When in doubt it says no.
func sameRule(a, b *Module, name string, x, y Rule) bool {
	exprs := []hclsyntax.Expression{x.Condition}
	if !sameExpression(x.Condition, y.Condition) || readsOutside(a, x.Condition) {
		return false
	}
	vars, locals, _ := references(a, exprs)
	for n := range locals {
		if e, f := a.Locals[n], b.Locals[n]; e == nil || f == nil || !sameExpression(e, f) {
			return false
		}
	}
	for n := range vars {
		if n == name {
			continue
		}
		v, w := a.Variables[n], b.Variables[n]
		if v == nil || w == nil || !sameDeclaration(v, w) || !v.Default.RawEquals(w.Default) {
			return false
		}
	}
	return true
}

// readsOutside reports whether a condition can change without its text changing:
// it reads a resource, a path or a file, or calls a provider or the clock.
func readsOutside(m *Module, e hclsyntax.Expression) bool {
	_, locals, outside := references(m, []hclsyntax.Expression{e})
	exprs := []hclsyntax.Expression{e}
	for n := range locals {
		exprs = append(exprs, m.Locals[n])
	}
	for _, e := range exprs {
		if e == nil {
			return true
		}
		_ = hclsyntax.VisitAll(e, func(n hclsyntax.Node) hcl.Diagnostics {
			call, ok := n.(*hclsyntax.FunctionCallExpr)
			if !ok {
				return nil
			}
			switch call.Name {
			case "templatefile", "timestamp", "plantimestamp", "uuid", "bcrypt", "abspath", "pathexpand":
				outside = true
			}
			if strings.HasPrefix(call.Name, "file") || strings.Contains(call.Name, "::") {
				outside = true
			}
			return nil
		})
	}
	return outside
}

func sameExpression(a, b hclsyntax.Expression) bool {
	return sameSyntax(reflect.ValueOf(a), reflect.ValueOf(b))
}

// sameSyntax compares syntax trees and ignores where they appear in a file.
func sameSyntax(a, b reflect.Value) bool {
	if a.IsValid() != b.IsValid() {
		return false
	}
	if !a.IsValid() {
		return true
	}
	if a.Type() != b.Type() {
		return false
	}
	switch x := a.Interface().(type) {
	case hcl.Range:
		return true
	case cty.Value:
		return x.RawEquals(b.Interface().(cty.Value))
	case *hclsyntax.Operation:
		return x == b.Interface().(*hclsyntax.Operation)
	}
	switch a.Kind() {
	case reflect.Pointer, reflect.Interface:
		if a.IsNil() || b.IsNil() {
			return a.IsNil() == b.IsNil()
		}
		return sameSyntax(a.Elem(), b.Elem())
	case reflect.Slice:
		if a.Len() != b.Len() {
			return false
		}
		for i := range a.Len() {
			if !sameSyntax(a.Index(i), b.Index(i)) {
				return false
			}
		}
		return true
	case reflect.Struct:
		for i := range a.NumField() {
			if a.Type().Field(i).IsExported() && !sameSyntax(a.Field(i), b.Field(i)) {
				return false
			}
		}
		return true
	}
	return a.Comparable() && a.Equal(b)
}

// tightened searches for calls that from accepts and to does not, one for each
// rule and message of to and one for the type. Cases say accept, as from does. It
// stops early once everything in c has one. For a changed default alone that is the
// first one found, which only a call of the suite that leaves the input out can be.
func tightened(from, to *evaluator, fill *filler, suite Suite, c change) (found []Break, exhausted bool) {
	is := to.m.Variables[c.name]
	type unit struct {
		kind string
		rule int
	}
	wanted := map[unit]bool{}
	if c.declaration {
		wanted[unit{breakType, 0}] = true
	}
	for _, rule := range c.rules {
		wanted[unit{breakRule, rule}] = true
	}
	for _, rule := range c.messages {
		wanted[unit{breakMessage, rule}] = true
	}
	seen := map[unit]bool{}
	s := search{from: from, to: to, name: c.name, fill: fill, suite: suite}
	s.run(func(c Case, here, there verdict, failed []int) bool {
		if here != verdictAccepted {
			return false
		}
		kind := breakRule
		switch there {
		case verdictMisfit:
			kind, failed = breakType, []int{0}
		case verdictBroken:
			kind = breakMessage
		case verdictRejected:
		default:
			return false
		}
		failed = slices.DeleteFunc(failed, func(rule int) bool { return seen[unit{kind, rule}] })
		if len(failed) == 0 {
			return false
		}
		whole, accepts, sayable := c, from.runs, true
		if s.written == nil {
			whole.Given, accepts = mergeGiven(fill.others(c.Variable), c.Given), from.acceptsCall
		} else if c.Variable != s.written.Variable && !names(s.written.Given, c.Variable) {
			// No case can say "left out" about the variable it tests, so it names the default.
			sayable = is.Default != cty.NilVal && is.Default.RawEquals(from.m.Variables[c.Variable].Default)
		}
		if !accepts(whole) {
			return false
		}
		for _, rule := range failed {
			seen[unit{kind, rule}] = true
			delete(wanted, unit{kind, rule})
			at := is.Range
			if rule > 0 {
				at = is.Rules[rule-1].Range
			}
			b := Break{Variable: c.Variable, Kind: kind, Rule: rule, Range: at}
			if sayable {
				witness := whole
				witness.Accept = true
				b.Witness = &witness
			}
			found = append(found, b)
		}
		return len(wanted) == 0
	})
	slices.SortStableFunc(found, func(a, b Break) int { return a.Rule - b.Rule })
	return found, s.exhausted
}

// acceptsCall reports whether an engine accepts a call as far as is known here. It
// asks more than a verdict does: nothing the call's inputs reach may fail, and no
// rule that reads the tested variable may be left open. What fails whatever this
// call sets is not held against it.
func (e *evaluator) acceptsCall(c Case) bool {
	if v, _ := e.decide(c); v != verdictAccepted {
		return false
	}
	w, tested := e.start(c), varNode(c.Variable)
	if w == nil {
		return false
	}
	for _, node := range slices.Sorted(maps.Keys(w.changed)) {
		for _, user := range e.users[node] {
			name, isVariable := strings.CutPrefix(user, varRoot+".")
			if _, given := c.Given[name]; !isVariable || given || name == c.Variable {
				continue
			}
			f, reads := w.variable(name), e.reach[user][tested]
			required := e.m.Variables[name].Default == cty.NilVal && len(e.rules[name]) > 0
			if f.state == refused || f.state == failed || f.state == open || (reads && (required || f.state != held)) {
				return false
			}
		}
	}
	return !slices.ContainsFunc(w.troubles(), func(f named) bool {
		return !slices.ContainsFunc(e.base.troubles(), func(g named) bool { return g.expr == f.expr && g.state >= f.state })
	})
}

// runs reports whether an engine accepts a call just as it stands. Unlike acceptsCall it
// also holds against the call what fails without it, such as a default nobody replaced.
func (e *evaluator) runs(c Case) bool {
	if !e.acceptsCall(c) {
		return false
	}
	w := e.start(c)
	for name := range e.m.Variables {
		if f := w.variable(name); f.state == refused || f.state == failed || f.state == open {
			return false
		}
	}
	return !slices.ContainsFunc(w.troubles(), func(f named) bool { return f.state == failed })
}

// alwaysPrints reports that text can hold this input of the new version in every call
// that the old one accepts. The type has to be one that prints, and null has to be
// impossible: by the new declaration, or because the old version refuses it. Such a
// refusal counts only if its rules read no other variable, which could change it.
func alwaysPrints(was, is *evaluator, name string) bool {
	before, after := was.m.Variables[name], is.m.Variables[name]
	if after == nil || !after.Type.IsPrimitiveType() {
		return false
	}
	if !after.Nullable {
		return true
	}
	if before == nil || !before.Nullable { // null stood for the default before, if there was one
		return false
	}
	for node := range was.reach[varNode(name)] {
		if node != varNode(name) && strings.HasPrefix(node, varRoot+".") {
			return false
		}
	}
	f := was.start(Case{Variable: name, Value: cty.NullVal(cty.DynamicPseudoType)}).variable(name)
	return f.state == refused || f.state == failed
}

// unsettled lists each change that produced no example.
func (c change) unsettled(was, is *evaluator, report *ReleaseReport, breaks, loosened []Break, exhausted, loosenedExhausted bool) {
	before, after := was.m.Variables[c.name], is.m.Variables[c.name]
	missing := func(found []Break, kind string, rule int) bool {
		return !slices.ContainsFunc(found, func(b Break) bool { return b.Rule == rule && b.Kind == kind })
	}
	// A rule that cannot be decided in either version explains an empty search.
	blocked := ""
	for _, side := range []struct {
		m     *Module
		rules []Rule
	}{{was.m, before.Rules}, {is.m, after.Rules}} {
		for _, r := range side.rules {
			if code, why := evalReady(r, side.m); code != "" {
				blocked = undecided + why
			}
		}
	}
	reason := func(limit bool, none string) string {
		if blocked != "" {
			return blocked
		}
		if limit {
			return "the search reached its limit"
		}
		return none
	}
	add := func(rule int, at hcl.Range, why string) {
		report.Unchecked = append(report.Unchecked, Unchecked{Variable: c.name, Rule: rule, Range: at, Reason: why})
	}
	if c.declaration && missing(breaks, breakType, 0) {
		add(0, after.Range, "the declaration changed; "+reason(exhausted, "no value was found that stopped converting"))
	}
	for _, i := range c.rules {
		if missing(breaks, breakRule, i) {
			add(i, after.Rules[i-1].Range, "the rule or something it reads changed; "+reason(exhausted, "no input was found that it newly rejects"))
		}
	}
	for _, i := range c.messages {
		rule := after.Rules[i-1]
		reads, _, _ := references(is.m, []hclsyntax.Expression{rule.Message})
		safe := plainMessage(rule.Message) && !slices.ContainsFunc(slices.Collect(maps.Keys(reads)), func(n string) bool { return !alwaysPrints(was, is, n) })
		if missing(breaks, breakMessage, i) && (exhausted || !safe) && !slices.Contains(c.rules, i) {
			add(i, rule.Range, "the message changed; "+reason(exhausted, "no input was found that makes it fail"))
		}
	}
	// A rule that is gone cannot reject. It matters only if nothing replaced it.
	if len(c.rules) == 0 {
		for _, i := range c.dropped {
			if missing(loosened, breakRule, i) {
				add(0, before.Rules[i-1].Range, "a rule was removed; "+reason(loosenedExhausted, "no input was found that is newly accepted"))
			}
		}
	}
}

// plainMessage reports a message that only inserts whole inputs into text. That fails
// for a null and for a value that is no text, number or boolean, and for nothing else.
func plainMessage(e hclsyntax.Expression) bool {
	plain := true
	_ = hclsyntax.VisitAll(e, func(n hclsyntax.Node) hcl.Diagnostics {
		switch n := n.(type) {
		case *hclsyntax.TemplateExpr, *hclsyntax.TemplateWrapExpr, *hclsyntax.LiteralValueExpr, *hclsyntax.ParenthesesExpr:
		case *hclsyntax.ScopeTraversalExpr:
			plain = plain && len(n.Traversal) == 2 && n.Traversal.RootName() == varRoot
		default:
			plain = false
		}
		return nil
	})
	return plain
}
