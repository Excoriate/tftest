package contract

import (
	"maps"
	"math/big"
	"regexp/syntax"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"
)

// Limits keep the search finite and repeatable. They count work, never time, so
// two machines try the same inputs.
const (
	maxValues   = 600     // inputs tried for one variable
	maxTexts    = 240     // strings taken from one pattern
	maxRelated  = 24      // values tried for one other variable
	maxJoint    = 40      // inputs combined with each of those values
	maxTogether = 4       // ways of varying all other variables at once
	maxItems    = 1024    // longest generated collection
	maxDepth    = 4       // nesting levels that are varied
	searchWork  = 150_000 // about one unit per microsecond
	alltrueName = "alltrue"
	anytrueName = "anytrue"
	letters     = "abcdefghijklmnopqrstuvwxyz0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZ-_. /:"
)

type verdict int

const (
	verdictUndecided verdict = iota
	verdictAccepted
	verdictMisfit // the value does not convert, which Terraform rejects
	verdictRejected
	verdictBroken // a message of the variable fails, and so does the plan, whatever the rules say
)

// decide says what an engine does with an input. Failed counts rules from 1. A
// variable without rules accepts every value that converts.
func (e *evaluator) decide(c Case) (v verdict, failed []int) {
	j := e.judge(c)
	switch {
	case j.misfit:
		return verdictMisfit, nil
	case j.broken > 0:
		return verdictBroken, []int{j.broken}
	case j.stop != nil:
		return verdictUndecided, nil
	}
	for i, ok := range j.truths {
		if !ok {
			failed = append(failed, i+1)
		}
	}
	if len(failed) > 0 {
		return verdictRejected, failed
	}
	return verdictAccepted, nil
}

// references lists the variables and locals that expressions read, following
// locals. Outside is true when they also read something this package cannot see.
func references(m *Module, exprs []hclsyntax.Expression) (vars, locals map[string]bool, outside bool) {
	vars, locals = map[string]bool{}, map[string]bool{}
	var visit func(hclsyntax.Expression)
	visit = func(e hclsyntax.Expression) {
		if e == nil {
			return
		}
		for _, tr := range e.Variables() {
			attr, ok := hcl.TraverseAttr{}, false
			if len(tr) > 1 {
				attr, ok = tr[1].(hcl.TraverseAttr)
			}
			switch {
			case ok && tr.RootName() == varRoot:
				vars[attr.Name] = true
			case ok && tr.RootName() == localRoot:
				if !locals[attr.Name] {
					locals[attr.Name] = true
					visit(m.Locals[attr.Name])
				}
			default:
				outside = true
			}
		}
	}
	for _, e := range exprs {
		visit(e)
	}
	return vars, locals, outside
}

func conditions(v *Variable) []hclsyntax.Expression {
	if v == nil {
		return nil
	}
	out := make([]hclsyntax.Expression, 0, len(v.Rules))
	for _, r := range v.Rules {
		out = append(out, r.Condition)
	}
	return out
}

// ruleReads names the variables that the rules of one depend on. A message counts:
// it is evaluated for each value, and one that fails stops a plan.
func ruleReads(m *Module, name string) map[string]bool {
	exprs := conditions(m.Variables[name])
	if v := m.Variables[name]; v != nil {
		for _, r := range v.Rules {
			exprs = append(exprs, r.Message)
		}
	}
	reads, _, _ := references(m, exprs)
	return reads
}

// related names the other variables that share a rule with this one.
func related(m *Module, name string) []string {
	found := ruleReads(m, name)
	for other := range m.Variables {
		if ruleReads(m, other)[name] {
			found[other] = true
		}
	}
	delete(found, name)
	return slices.Sorted(maps.Keys(found))
}

// search tries inputs for one variable on two versions of a module.
type search struct {
	from, to  *evaluator
	name      string
	fill      *filler
	suite     Suite
	written   *Case // the call of the suite that is being tried just as it stands
	tried     int
	exhausted bool
	budget
}

// budget limits a search by work, and lets a caller stop it. A nil stop never does.
type budget struct {
	left int
	stop func() bool
}

func (b *budget) stopped() bool { return b.stop != nil && b.stop() }

// about looks at a call as a case of one variable. An input that the call leaves out
// stays out, so this version uses its own default. Ok is false when a call has to set
// the variable and does not.
func (e *evaluator) about(name string, call Case) (c Case, ok bool) {
	given := declaredIn(e.m, mergeGiven(call.Given, map[string]cty.Value{call.Variable: call.Value}))
	value, set := given[name]
	if !set {
		value = e.m.Variables[name].Default
	}
	delete(given, name)
	return Case{Variable: name, Value: value, Given: given}, value != cty.NilVal
}

// ask passes one call and what both versions make of it to visit. True ends the search.
func (s *search) ask(call Case, visit func(c Case, from, to verdict, failed []int) bool) bool {
	if s.stopped() {
		return true
	}
	here, usable := s.from.about(s.name, call)
	there, usableThere := s.to.about(s.name, call)
	if !usable || !usableThere {
		return false
	}
	s.tried++
	from, _ := s.from.decide(here)
	to, failed := s.to.decide(there)
	return visit(here, from, to, failed)
}

// askSuite passes each call of the suite that sets this variable or one of others. No
// engine runs a call that leaves out an unusable default. Its values still say where to
// look, so it is passed again with the inputs of nearby that need one filled in.
func (s *search) askSuite(others, nearby []string, visit func(c Case, from, to verdict, failed []int) bool) bool {
	for _, c := range s.suite.Cases {
		if c.Variable != s.name && !names(c.Given, s.name) && !slices.ContainsFunc(others, func(n string) bool { return n == c.Variable || names(c.Given, n) }) {
			continue
		}
		call := s.fill.written(c)
		s.written = &call
		found := s.ask(call, visit)
		s.written = nil
		filled := s.fill.complete(call, nearby)
		if found || (len(filled.Given) > len(call.Given) && s.ask(filled, visit)) {
			return true
		}
	}
	return false
}

// run visits inputs in a fixed order until visit returns true: first the suite's own
// cases, which no budget limits, then others with the other variables at rest, then
// varying one related variable at a time, then all of them together.
func (s *search) run(visit func(c Case, from, to verdict, failed []int) bool) {
	if s.left == 0 {
		s.left = searchWork
	}
	weight := weigh(s.from.m, s.name).add(weigh(s.to.m, s.name))
	others := append(related(s.from.m, s.name), related(s.to.m, s.name)...)
	slices.Sort(others)
	others = slices.DeleteFunc(slices.Compact(others), func(n string) bool { return s.from.m.Variables[n] == nil })
	// A given value makes the rules that share it run again.
	surroundings := 0
	for _, n := range others {
		surroundings += 2 * weigh(s.from.m, n).fixed
	}
	try := func(c Case) bool {
		price := weight.of(c.Value)
		if len(c.Given) > 0 {
			price += surroundings
		}
		if price > s.left {
			// A shorter input later in the list may still be affordable.
			s.exhausted = true
			return s.left < weight.fixed
		}
		s.left -= price
		return s.ask(c, visit)
	}
	nearby := append(s.fill.unusable(s.name), others...)
	rest := s.fill.values(nearby)
	if s.askSuite(others, append(nearby, s.name), visit) {
		return
	}
	values := candidates(s.from, s.to, s.name, rest, &s.budget)
	for _, v := range values {
		if try(Case{Variable: s.name, Value: v, Given: mergeGiven(rest, nil)}) {
			return
		}
	}
	joint := values[:min(len(values), maxJoint)]
	with := func(given map[string]cty.Value) bool {
		return slices.ContainsFunc(joint, func(v cty.Value) bool { return try(Case{Variable: s.name, Value: v, Given: given}) })
	}
	options := map[string][]cty.Value{}
	for _, n := range others {
		for _, v := range candidates(s.from, s.to, n, nil, &s.budget) {
			// Null comes last in the list, and a message that inserts it fails.
			if verdict, _ := s.from.decide(Case{Variable: n, Value: v}); verdict != verdictRejected && verdict != verdictMisfit && (len(options[n]) < maxRelated || v.IsNull()) {
				options[n] = append(options[n], v)
			}
		}
		for _, v := range options[n] {
			if with(mergeGiven(rest, map[string]cty.Value{n: v})) {
				return
			}
		}
	}
	if len(others) > 1 {
		for i := range maxTogether {
			given := maps.Clone(rest)
			for _, n := range others {
				if len(options[n]) > 0 {
					given[n] = options[n][i%len(options[n])]
				}
			}
			if with(given) {
				return
			}
		}
	}
}

func declaredIn(m *Module, given map[string]cty.Value) map[string]cty.Value {
	kept := maps.Clone(given)
	maps.DeleteFunc(kept, func(n string, _ cty.Value) bool { return m.Variables[n] == nil })
	return kept
}

// filler finds, once, a value for each variable a caller must set: one that both
// versions accept, or else one that from accepts.
type filler struct {
	from, to *evaluator
	suite    Suite
	stop     func() bool
	found    map[string]cty.Value // NilVal when no value could be confirmed
}

func newFiller(from, to *evaluator, suite Suite) *filler {
	return &filler{from: from, to: to, suite: suite, found: map[string]cty.Value{}}
}

// values covers those of names that need one. A nil filler gives none.
func (f *filler) values(names []string) map[string]cty.Value {
	out := map[string]cty.Value{}
	if f == nil {
		return out
	}
	for _, name := range names {
		v, done := f.found[name]
		if !done {
			v = f.find(name)
			f.found[name] = v
		}
		if v != cty.NilVal {
			out[name] = v
		}
	}
	return out
}

// written completes a call of the suite with what no engine runs it without: the inputs
// that have no default. Every other one it leaves out stays out.
func (f *filler) written(c Case) Case {
	if f == nil {
		return c
	}
	var required []string
	for _, name := range slices.Sorted(maps.Keys(f.from.m.Variables)) {
		if v := f.from.m.Variables[name]; v != nil && v.Default == cty.NilVal {
			required = append(required, name)
		}
	}
	return f.complete(c, required)
}

// complete gives a value to each of these inputs that needs one and that the call leaves out.
func (f *filler) complete(c Case, wanted []string) Case {
	out := slices.DeleteFunc(slices.Clone(wanted), func(n string) bool { return n == c.Variable || names(c.Given, n) })
	c.Given = mergeGiven(f.values(out), c.Given)
	return c
}

// others covers every variable of from except one.
func (f *filler) others(name string) map[string]cty.Value {
	names := slices.Sorted(maps.Keys(f.from.m.Variables))
	return f.values(slices.DeleteFunc(names, func(n string) bool { return n == name }))
}

// unusable names the variables whose default no engine accepts, except one.
func (f *filler) unusable(name string) []string {
	if f == nil {
		return nil
	}
	var out []string
	for _, n := range slices.Sorted(maps.Keys(f.from.m.Variables)) {
		if n != name && f.from.base.variable(n).stops() {
			out = append(out, n)
		}
	}
	return out
}

func (f *filler) needs(name string) bool {
	v := f.from.m.Variables[name]
	if v == nil {
		return false
	}
	return v.Default == cty.NilVal || f.from.base.variable(name).stops()
}

func (f *filler) find(name string) cty.Value {
	best := cty.NilVal
	if !f.needs(name) || slices.ContainsFunc(f.from.m.Variables[name].Rules, func(r Rule) bool { _, why := evalReady(r, f.from.m); return why != "" }) {
		return best
	}
	s := search{from: f.from, to: f.to, name: name, suite: f.suite, budget: budget{stop: f.stop}}
	s.run(func(c Case, here, there verdict, _ []int) bool {
		if here != verdictAccepted || len(c.Given) > 0 {
			return false
		}
		if best == cty.NilVal || there == verdictAccepted {
			best = c.Value
		}
		return there == verdictAccepted
	})
	return best
}

// cost estimates one evaluation: a fixed part and a part for each character.
type cost struct{ fixed, perHundred int }

func (c cost) of(v cty.Value) int { return c.fixed + sizeOf(v)*(1+c.perHundred)/100 }

func weigh(m *Module, name string) cost {
	c := cost{fixed: 20}
	exprs := conditions(m.Variables[name])
	_, locals, _ := references(m, exprs)
	for n := range locals {
		if e := m.Locals[n]; e != nil {
			exprs = append(exprs, e)
		}
	}
	for _, e := range exprs {
		before := c
		_ = hclsyntax.VisitAll(e, func(n hclsyntax.Node) hcl.Diagnostics {
			c.fixed++
			if _, ok := n.(*hclsyntax.FunctionCallExpr); ok {
				c.perHundred += 2 // a call may read the whole input
			}
			if p, ok := patternOf(n); ok {
				if re, err := syntax.Parse(p, syntax.Perl); err == nil {
					if prog, err := syntax.Compile(re.Simplify()); err == nil {
						c.fixed += len(prog.Inst)
						c.perHundred += len(prog.Inst)
					}
				}
			}
			return nil
		})
		if m.OlderEngines && hasLogic(e) { // evaluated twice, see settle
			c.fixed += c.fixed - before.fixed
			c.perHundred += c.perHundred - before.perHundred
		}
	}
	return c
}

func (c cost) add(o cost) cost { return cost{c.fixed + o.fixed, c.perHundred + o.perHundred} }

func sizeOf(v cty.Value) int {
	if v.IsNull() || !v.IsKnown() {
		return 1
	}
	if v.Type() == cty.String {
		return len(v.AsString())
	}
	size := 1
	if v.CanIterateElements() {
		for it := v.ElementIterator(); it.Next(); {
			_, e := it.Element()
			size += 1 + sizeOf(e)
		}
	}
	return size
}

// patternOf returns the constant pattern of a regex or regexall call.
func patternOf(n hclsyntax.Node) (string, bool) {
	call, ok := n.(*hclsyntax.FunctionCallExpr)
	if !ok || (call.Name != regexName && call.Name != evalRegexAll) || len(call.Args) != 2 {
		return "", false
	}
	p, _ := constantPattern(call.Args[0])
	if p == cty.NilVal {
		return "", false
	}
	return p.AsString(), true
}

// parts splits a condition into the tests it is made of. Tests joined by || or
// negated are split only when either is true, because then all of them need not hold.
func parts(e hclsyntax.Expression, either bool) []hclsyntax.Expression {
	switch e := e.(type) {
	case *hclsyntax.ParenthesesExpr:
		return parts(e.Expression, either)
	case *hclsyntax.BinaryOpExpr:
		if e.Op == hclsyntax.OpLogicalAnd || (either && e.Op == hclsyntax.OpLogicalOr) {
			return append(parts(e.LHS, either), parts(e.RHS, either)...)
		}
	case *hclsyntax.UnaryOpExpr:
		if either && e.Op == hclsyntax.OpLogicalNot {
			return parts(e.Val, either)
		}
	case *hclsyntax.FunctionCallExpr:
		if len(e.Args) != 1 || e.ExpandFinal || (e.Name != alltrueName && (!either || e.Name != anytrueName)) {
			break
		}
		var out []hclsyntax.Expression
		switch arg := e.Args[0].(type) {
		case *hclsyntax.TupleConsExpr:
			for _, item := range arg.Exprs {
				out = append(out, parts(item, either)...)
			}
			return out
		case *hclsyntax.ForExpr:
			for _, p := range parts(arg.ValExpr, either) {
				loop, call := *arg, *e
				loop.ValExpr = p
				call.Args = []hclsyntax.Expression{&loop}
				out = append(out, &call)
			}
			return out
		}
	}
	return []hclsyntax.Expression{e}
}

// scorer counts the tests of name's rules that hold for a value. It only steers
// the search towards accepted inputs; it never decides a verdict. It spends at
// most half of the work left.
func scorer(e *evaluator, name string, given map[string]cty.Value, work *budget) func(cty.Value) int {
	var tests []*part
	for _, c := range conditions(e.m.Variables[name]) {
		for _, t := range parts(c, false) {
			tests = append(tests, e.part(t))
		}
	}
	if len(tests) == 0 {
		return func(cty.Value) int { return 0 }
	}
	reserve, weight := work.left/2, weigh(e.m, name)
	return func(value cty.Value) int {
		if work.left-weight.of(value) < reserve || work.stopped() {
			return 0
		}
		work.left -= weight.of(value)
		c := Case{Variable: name, Value: value, Given: given}
		fit := convertValue(e.m.Variables[name], value)
		w, _, _ := e.prepare(c, fit)
		if w == nil || fit == cty.NilVal {
			return 0
		}
		count := 0
		for _, t := range tests {
			if x, f := w.value(t, name); f.state == held && isDecided(x) && x.True() {
				count++
			}
		}
		return count
	}
}

// clues are the constants that rules compare an input with.
type clues struct {
	texts, patterns []string
	numbers, steps  []cty.Value
}

// finite leaves out the infinity that 1/0 gives. Nothing beside it can be tried, and
// cty panics when it subtracts one infinity from another.
func finite(n cty.Value) bool { return !n.AsBigFloat().IsInf() }

func (c *clues) take(v cty.Value) {
	if !v.IsKnown() || v.IsNull() {
		return
	}
	switch {
	case v.Type() == cty.String:
		c.texts = append(c.texts, v.AsString())
	case v.Type() == cty.Number:
		if finite(v) {
			c.numbers = append(c.numbers, v)
		}
	case v.CanIterateElements():
		for it := v.ElementIterator(); it.Next(); {
			k, e := it.Element()
			if v.Type().IsMapType() || v.Type().IsObjectType() {
				c.take(k)
			}
			c.take(e)
		}
	}
}

func (c *clues) read(e hclsyntax.Expression) {
	skip := map[hclsyntax.Expression]bool{}
	_ = hclsyntax.VisitAll(e, func(n hclsyntax.Node) hcl.Diagnostics {
		if p, ok := patternOf(n); ok {
			c.patterns = append(c.patterns, p)
			_ = hclsyntax.VisitAll(n.(*hclsyntax.FunctionCallExpr).Args[0], func(n hclsyntax.Node) hcl.Diagnostics {
				if e, ok := n.(hclsyntax.Expression); ok {
					skip[e] = true
				}
				return nil
			})
		}
		expr, ok := n.(hclsyntax.Expression)
		if !ok || skip[expr] {
			return nil
		}
		if op, ok := expr.(*hclsyntax.BinaryOpExpr); ok && op.Op == hclsyntax.OpModulo {
			if k, ds := op.RHS.Value(nil); !ds.HasErrors() && k.IsKnown() && !k.IsNull() && k.Type() == cty.Number && k.AsBigFloat().Sign() != 0 && finite(k) {
				c.steps = append(c.steps, k)
			}
		}
		if v, ds := expr.Value(nil); !ds.HasErrors() && v != cty.NilVal && (v.Type().IsPrimitiveType()) {
			c.take(v)
		}
		return nil
	})
}

// generator makes values of a type from the constants in two versions' rules.
type generator struct {
	modules [2]*Module
	tests   [2][]hclsyntax.Expression
}

// candidates lists inputs worth trying for one variable, simplest first and in
// a fixed order. They come from the constants in the rules, so a rule without
// usable constants gets only a few plain values.
func candidates(fromE, toE *evaluator, name string, given map[string]cty.Value, work *budget) []cty.Value {
	from, to := fromE.m, toE.m
	g := generator{modules: [2]*Module{from, to}}
	for i, m := range g.modules {
		for _, other := range slices.Sorted(maps.Keys(m.Variables)) {
			if other != name && !ruleReads(m, other)[name] {
				continue
			}
			for _, e := range conditions(m.Variables[other]) {
				g.tests[i] = append(g.tests[i], parts(e, true)...)
			}
		}
	}
	out := distinct{limit: maxValues}
	perSide := [2][]cty.Value{}
	for i, m := range g.modules {
		v := m.Variables[name]
		if v == nil {
			continue
		}
		if v.Default != cty.NilVal && !v.Default.IsNull() {
			out.add(v.Default)
		}
		if i == 1 && from == to {
			continue
		}
		perSide[i] = g.values(v.Type, "", scorer([]*evaluator{fromE, toE}[i], name, declaredIn(m, given), work), 0)
	}
	// Alternate, so that a long list for one version cannot crowd out the other.
	for i := range max(len(perSide[0]), len(perSide[1])) {
		for _, side := range perSide {
			if i < len(side) {
				out.add(side[i])
			}
		}
	}
	// Null is legal but rarely what a person wants to read, so it comes last.
	out.limit++
	out.add(cty.NullVal(cty.DynamicPseudoType))
	return out.values
}

type distinct struct {
	limit  int
	seen   map[int][]cty.Value
	values []cty.Value
}

func (d *distinct) add(vs ...cty.Value) {
	if d.seen == nil {
		d.seen = map[int][]cty.Value{}
	}
	for _, v := range vs {
		h := v.Hash()
		if len(d.values) >= d.limit || slices.ContainsFunc(d.seen[h], v.RawEquals) {
			continue
		}
		d.seen[h] = append(d.seen[h], v)
		d.values = append(d.values, v)
	}
}

// clues gathers constants from the tests that mention attr, or from all of them
// when attr is empty. Constants only one version has come first: they are where
// the versions differ.
func (g *generator) clues(attr string) clues {
	var sides [2]clues
	for i, m := range g.modules {
		var used []hclsyntax.Expression
		for _, t := range g.tests[i] {
			if attr == "" || mentions(t, attr) {
				used = append(used, t)
				sides[i].read(t)
			}
		}
		vars, locals, _ := references(m, used)
		for _, n := range slices.Sorted(maps.Keys(locals)) {
			if e := m.Locals[n]; e != nil {
				sides[i].read(e)
			}
		}
		for _, n := range slices.Sorted(maps.Keys(vars)) {
			if v := m.Variables[n]; v != nil && v.Default != cty.NilVal {
				sides[i].take(v.Default)
			}
		}
	}
	a, b := sides[0], sides[1]
	text := func(s string) string { return s }
	number := func(n cty.Value) string {
		if i, acc := n.AsBigFloat().Int64(); acc == big.Exact {
			return strconv.FormatInt(i, 10)
		}
		return n.AsBigFloat().Text('g', -1)
	}
	return clues{
		texts: changedFirst(a.texts, b.texts, text), patterns: changedFirst(a.patterns, b.patterns, text),
		numbers: changedFirst(a.numbers, b.numbers, number), steps: changedFirst(a.steps, b.steps, number),
	}
}

// changedFirst merges two lists without repeats, items missing from one first.
func changedFirst[T any](a, b []T, key func(T) string) []T {
	count := map[string]int{}
	for i, list := range [][]T{a, b} {
		for _, x := range list {
			count[key(x)] |= i + 1
		}
	}
	var changed, shared []T
	for _, x := range slices.Concat(a, b) {
		switch count[key(x)] {
		case 0:
			continue
		case 3:
			shared = append(shared, x)
		default:
			changed = append(changed, x)
		}
		count[key(x)] = 0
	}
	return append(changed, shared...)
}

func mentions(e hclsyntax.Expression, attr string) bool {
	found := false
	steps := func(tr hcl.Traversal) {
		for _, s := range tr {
			if a, ok := s.(hcl.TraverseAttr); ok && a.Name == attr {
				found = true
			}
		}
	}
	_ = hclsyntax.VisitAll(e, func(n hclsyntax.Node) hcl.Diagnostics {
		switch n := n.(type) {
		case *hclsyntax.ScopeTraversalExpr:
			steps(n.Traversal)
		case *hclsyntax.RelativeTraversalExpr:
			steps(n.Traversal)
		}
		return nil
	})
	return found
}

func (g *generator) values(t cty.Type, attr string, score func(cty.Value) int, depth int) []cty.Value {
	switch {
	case t == cty.Bool:
		return []cty.Value{cty.True, cty.False}
	case t == cty.Number:
		return g.clues(attr).numberValues()
	case t == cty.String:
		return g.clues(attr).textValues(score)
	case t == cty.DynamicPseudoType:
		c := g.clues(attr)
		texts := c.textValues(score)
		out := distinct{limit: maxValues}
		out.add(plain(t), cty.TupleVal([]cty.Value{plain(t)}), cty.ObjectVal(map[string]cty.Value{"a": plain(t)}), cty.True, cty.NumberIntVal(1))
		out.add(texts[:min(len(texts), maxTexts)]...)
		out.add(c.numberValues()...)
		return out.values
	case depth >= maxDepth:
		return []cty.Value{plain(t)}
	case t.IsListType() || t.IsSetType():
		return g.lists(t.ElementType(), attr, score, depth)
	case t.IsMapType():
		return g.mapsOf(t.ElementType(), attr, score, depth)
	case t.IsObjectType():
		return g.objects(t, score, depth)
	}
	return []cty.Value{plain(t)}
}

// plain is the simplest non-null value of a type.
func plain(t cty.Type) cty.Value {
	switch {
	case t == cty.Bool:
		return cty.True
	case t == cty.Number:
		return cty.NumberIntVal(1)
	case t.IsListType() || t.IsSetType():
		return cty.EmptyTupleVal
	case t.IsMapType():
		return cty.EmptyObjectVal
	case t.IsTupleType():
		var items []cty.Value
		for _, e := range t.TupleElementTypes() {
			items = append(items, plain(e))
		}
		return cty.TupleVal(items)
	case t.IsObjectType():
		fields := map[string]cty.Value{}
		for name, a := range t.AttributeTypes() {
			fields[name] = plain(a)
		}
		return cty.ObjectVal(fields)
	}
	return cty.StringVal("a")
}

// best returns the values with the highest score, in order.
func best(values []cty.Value, score func(cty.Value) int) []cty.Value {
	top, out := -1, []cty.Value(nil)
	for _, v := range values {
		if s := score(v); s > top {
			top, out = s, []cty.Value{v}
		} else if s == top {
			out = append(out, v)
		}
	}
	return out
}

func (g *generator) lists(item cty.Type, attr string, score func(cty.Value) int, depth int) []cty.Value {
	list := func(vs ...cty.Value) cty.Value { return cty.TupleVal(vs) }
	single := func(v cty.Value) int { return score(list(v)) }
	items := g.values(item, attr, single, depth+1)
	good := best(items, single)
	out := distinct{limit: maxValues}
	out.add(list(good[0]), cty.EmptyTupleVal)
	for _, n := range g.clues(attr).sizes() {
		if n > 0 && n <= maxItems {
			varied, repeated := make([]cty.Value, n), make([]cty.Value, n)
			for i := range n {
				varied[i], repeated[i] = good[i%len(good)], good[0]
			}
			out.add(list(varied...), list(repeated...))
		}
	}
	out.add(list(good[0], good[0]))
	for i, v := range items {
		out.add(list(v))
		if i < maxJoint {
			out.add(list(good[0], v))
		}
	}
	return out.values
}

func (g *generator) mapsOf(item cty.Type, attr string, score func(cty.Value) int, depth int) []cty.Value {
	entry := func(k string, v cty.Value) cty.Value { return cty.ObjectVal(map[string]cty.Value{k: v}) }
	keys := []string{"a"}
	for _, k := range g.clues(attr).textValues(func(k cty.Value) int { return score(entry(k.AsString(), plain(item))) }) {
		keys = append(keys, k.AsString())
	}
	keys = keys[:min(len(keys), maxTexts)]
	filler, key, top := plain(item), keys[0], -1
	for _, k := range keys[:min(len(keys), maxJoint)] {
		if s := score(entry(k, filler)); s > top {
			key, top = k, s
		}
	}
	single := func(v cty.Value) int { return score(entry(key, v)) }
	items := g.values(item, attr, single, depth+1)
	filler = best(items, single)[0]
	out := distinct{limit: maxValues}
	out.add(entry(key, filler), cty.EmptyObjectVal)
	for _, n := range g.clues(attr).sizes() {
		if n > 0 && n <= maxItems {
			fields := make(map[string]cty.Value, n)
			for i := range n {
				fields[key+string([]byte{letters[i/676%26], letters[i/26%26], letters[i%26]})] = filler
			}
			out.add(cty.ObjectVal(fields))
		}
	}
	for i := range max(len(keys), len(items)) {
		if i < len(keys) {
			out.add(entry(keys[i], filler))
		}
		if i < len(items) {
			out.add(entry(key, items[i]))
		}
	}
	return out.values
}

// objects starts from plain attributes, keeps each change that satisfies more
// tests, then varies one attribute at a time around the result.
func (g *generator) objects(t cty.Type, score func(cty.Value) int, depth int) []cty.Value {
	fields := plain(t).AsValueMap()
	if len(fields) == 0 {
		return []cty.Value{cty.EmptyObjectVal}
	}
	with := func(name string, v cty.Value) cty.Value {
		c := maps.Clone(fields)
		c[name] = v
		return cty.ObjectVal(c)
	}
	names := slices.Sorted(maps.Keys(fields))
	options := map[string][]cty.Value{}
	for _, name := range names {
		in := func(v cty.Value) int { return score(with(name, v)) }
		options[name] = g.values(t.AttributeType(name), name, in, depth+1)
		top := in(fields[name])
		for _, v := range options[name] {
			if s := in(v); s > top {
				fields[name], top = v, s
			}
		}
	}
	out := distinct{limit: maxValues}
	out.add(cty.ObjectVal(fields))
	needed := maps.Clone(fields)
	for _, name := range names {
		less := maps.Clone(fields)
		delete(less, name)
		out.add(cty.ObjectVal(less))
		if t.AttributeOptional(name) {
			delete(needed, name)
		}
	}
	out.add(cty.ObjectVal(needed))
	for i := range maxTexts {
		for _, name := range names {
			if i < len(options[name]) {
				out.add(with(name, options[name][i]))
			}
		}
	}
	for _, name := range names {
		out.add(with(name, cty.NullVal(cty.DynamicPseudoType)))
	}
	return out.values
}

// sizes lists the lengths just below, at and above every whole number.
func (c clues) sizes() []int {
	var out []int
	for _, n := range c.numbers {
		i, acc := n.AsBigFloat().Int64()
		if acc != big.Exact || i < 0 || i > maxSize {
			continue
		}
		for _, size := range []int{int(i), int(i) - 1, int(i) + 1} {
			if size >= 0 && !slices.Contains(out, size) {
				out = append(out, size)
			}
		}
		if len(out) > maxJoint {
			break
		}
	}
	return out
}

func (c clues) numberValues() []cty.Value {
	out := distinct{limit: maxValues}
	one, half := cty.NumberIntVal(1), cty.NumberFloatVal(0.5)
	for _, n := range c.numbers[:min(len(c.numbers), maxTexts)] {
		out.add(n, n.Subtract(one), n.Add(one), n.Subtract(half), n.Add(half), n.Negate())
	}
	for _, k := range c.steps {
		out.add(k, k.Add(k), k.Add(k).Add(k), k.Add(one))
		for _, n := range c.numbers[:min(len(c.numbers), maxJoint)] {
			down := n.Subtract(n.Modulo(k))
			out.add(down, down.Subtract(k), down.Add(k))
		}
	}
	for _, n := range []int64{1, 0, -1, 2, 3, 10, 100} {
		out.add(cty.NumberIntVal(n))
	}
	out.add(half)
	return out.values
}

func (c clues) textValues(score func(cty.Value) int) []cty.Value {
	out := distinct{limit: maxValues}
	text := func(ss ...string) {
		for _, s := range ss {
			if utf8.ValidString(s) && len(s) <= maxSize+maxJoint {
				out.add(cty.StringVal(s))
			}
		}
	}
	text(c.texts[:min(len(c.texts), maxTexts)]...)
	sizes := c.sizes()
	var fits []cty.Value
	var trees []*syntax.Regexp
	for _, p := range c.patterns {
		re, err := syntax.Parse(p, syntax.Perl)
		if err != nil {
			continue
		}
		trees = append(trees, re)
		fits = append(fits, cty.StringVal(grow(re, 3)))
		for _, n := range sizes {
			fits = append(fits, cty.StringVal(grow(re, n)))
		}
	}
	for _, n := range sizes {
		fits = append(fits, cty.StringVal(word(n)))
	}
	if len(fits) == 0 {
		fits = append(fits, cty.StringVal(word(3)))
	}
	fits = fits[:min(len(fits), maxTexts)]
	base := best(fits, score)[0].AsString()
	text(base)
	text(base+"!", "!"+base, base+"A", base+"-", base+" ", " "+base, base+"\n", "\n"+base)
	for _, f := range fits {
		text(f.AsString())
	}
	// A prefix or suffix the rules look for, at a length they allow.
	n := utf8.RuneCountInString(base)
	for _, s := range c.texts[:min(len(c.texts), maxJoint)] {
		pad := word(max(1, n-utf8.RuneCountInString(s)))
		text(s+pad, pad+s, strings.ToUpper(s), strings.ToLower(s), s+" ")
	}
	for _, re := range trees {
		variants := texts(re)
		text(variants...)
		pad := word(max(1, n-utf8.RuneCountInString(variants[0])))
		text(variants[0]+pad, pad+variants[0])
		for _, r := range edges(re) {
			text(replaced(base, r)...)
		}
	}
	text("a", "", "A", "0", "5", "true", " ", "a b", "é", "a.b", "a-b", "a_b")
	return out.values
}

func word(n int) string {
	s := strings.Repeat(letters[:26], n/26+1)
	return s[:n]
}

// replaced puts a character at the start, middle and end, and doubled inside.
func replaced(s string, r rune) []string {
	rs := []rune(s)
	if len(rs) == 0 {
		return []string{string(r)}
	}
	var out []string
	for _, at := range [][]int{{0}, {len(rs) - 1}, {len(rs) / 2}, {(len(rs) - 1) / 2, len(rs) / 2}} {
		c := slices.Clone(rs)
		for _, i := range at {
			c[i] = r
		}
		out = append(out, string(c))
	}
	return out
}

func inClass(ranges []rune, r rune) bool {
	for i := 0; i+1 < len(ranges); i += 2 {
		if r >= ranges[i] && r <= ranges[i+1] {
			return true
		}
	}
	return false
}

// classRunes returns both ends of every range of a class, then the characters
// just outside each range.
func classRunes(ranges []rune) []rune {
	var in, out []rune
	for i := 0; i+1 < len(ranges) && i < maxJoint; i += 2 {
		in = append(in, ranges[i], ranges[i+1])
		out = append(out, ranges[i]-1, ranges[i+1]+1)
	}
	out = slices.DeleteFunc(out, func(r rune) bool { return inClass(ranges, r) })
	return slices.DeleteFunc(append(in, out...), func(r rune) bool { return !utf8.ValidRune(r) })
}

// edges collects classRunes over a whole pattern.
func edges(re *syntax.Regexp) []rune {
	var out []rune
	if re.Op == syntax.OpCharClass {
		out = classRunes(re.Rune)
	}
	for _, sub := range re.Sub {
		if len(out) >= maxTexts {
			break
		}
		for _, r := range edges(sub) {
			if !slices.Contains(out, r) {
				out = append(out, r)
			}
		}
	}
	return out
}

func classLetter(ranges []rune, i int) rune {
	var usable []rune
	for _, r := range letters {
		if inClass(ranges, r) {
			usable = append(usable, r)
		}
	}
	if len(usable) == 0 {
		if len(ranges) == 0 {
			return 'a'
		}
		return ranges[0]
	}
	// Stay within one kind of character: a name reads better than a mix.
	kind := usable
	for _, group := range []string{letters[:26], letters[26:36], letters[36:62]} {
		if strings.ContainsRune(group, usable[0]) {
			kind = slices.DeleteFunc(slices.Clone(usable), func(r rune) bool { return !strings.ContainsRune(group, r) })
		}
	}
	return kind[i%len(kind)]
}

// repeats returns how often a repetition may occur; most is -1 without a limit.
func repeats(re *syntax.Regexp) (least, most int, ok bool) {
	switch re.Op {
	case syntax.OpStar:
		return 0, -1, true
	case syntax.OpPlus:
		return 1, -1, true
	case syntax.OpQuest:
		return 0, 1, true
	case syntax.OpRepeat:
		return re.Min, re.Max, true
	}
	return 0, 0, false
}

// shortest is the length of the shortest match, stopping above maxSize.
func shortest(re *syntax.Regexp) int {
	if least, _, ok := repeats(re); ok {
		return min(least*shortest(re.Sub[0]), maxSize+1)
	}
	n := 0
	switch re.Op {
	case syntax.OpLiteral:
		n = len(re.Rune)
	case syntax.OpCharClass, syntax.OpAnyChar, syntax.OpAnyCharNotNL:
		n = 1
	case syntax.OpAlternate:
		return shortest(re.Sub[0])
	default:
		for _, sub := range re.Sub {
			n = min(n+shortest(sub), maxSize+1)
		}
	}
	return n
}

// grow writes a match of about size characters, or the shortest one if that is
// longer. Where the pattern offers alternatives it takes the first.
func grow(re *syntax.Regexp, size int) string {
	var out strings.Builder
	extra := size - shortest(re)
	var emit func(re *syntax.Regexp, i int)
	emit = func(re *syntax.Regexp, i int) {
		if out.Len() > maxSize {
			return
		}
		if least, most, ok := repeats(re); ok {
			unit := shortest(re.Sub[0])
			for n := 0; out.Len() <= maxSize; n++ {
				if n >= least {
					if unit == 0 || extra < unit || (most >= 0 && n >= most) {
						break
					}
					extra -= unit
				}
				emit(re.Sub[0], n)
			}
			return
		}
		switch re.Op {
		case syntax.OpLiteral:
			out.WriteString(string(re.Rune))
		case syntax.OpCharClass:
			out.WriteRune(classLetter(re.Rune, i))
		case syntax.OpAnyChar, syntax.OpAnyCharNotNL:
			out.WriteByte(letters[i%26])
		case syntax.OpAlternate:
			emit(re.Sub[0], i)
		default:
			for _, sub := range re.Sub {
				emit(sub, i)
			}
		}
	}
	emit(re, 0)
	return out.String()
}

// texts lists strings around a pattern: every alternative, every bound of a
// repetition and every edge of a class, changing one place at a time. The first
// is a match. Neighbors outside a class or bound are misses on purpose.
func texts(re *syntax.Regexp) []string {
	out := []string{grow(re, 0)}
	add := func(ss ...string) {
		for _, s := range ss {
			if len(out) < maxTexts && len(s) <= maxSize {
				out = append(out, s)
			}
		}
	}
	if least, most, ok := repeats(re); ok {
		unit := texts(re.Sub[0])
		counts := []int{least, least + 1, least - 1, least + 2}
		if most >= 0 {
			counts = append(counts, most, most-1, most+1)
		}
		for _, n := range counts {
			if n >= 0 && n*len(unit[0]) <= maxSize {
				loop := syntax.Regexp{Op: syntax.OpRepeat, Min: n, Max: n, Sub: re.Sub}
				add(grow(&loop, 0))
			}
		}
		if len(unit[0])*least <= maxSize {
			before := strings.Repeat(unit[0], max(0, least-1))
			for _, u := range unit[1:] {
				add(before + u)
			}
		}
		return out
	}
	switch re.Op {
	case syntax.OpLiteral:
		if re.Flags&syntax.FoldCase != 0 {
			add(strings.ToUpper(string(re.Rune)), strings.ToLower(string(re.Rune)))
		}
	case syntax.OpCharClass:
		for _, r := range classRunes(re.Rune) {
			add(string(r))
		}
	case syntax.OpAnyChar, syntax.OpAnyCharNotNL:
		add(" ", "\n", "é")
	case syntax.OpAlternate:
		for _, sub := range re.Sub[:min(len(re.Sub), maxTexts)] {
			add(grow(sub, 0))
		}
		for _, sub := range re.Sub {
			if len(out) >= maxTexts {
				break
			}
			add(texts(sub)[1:]...)
		}
	default:
		bases := make([]string, len(re.Sub))
		for i, sub := range re.Sub {
			bases[i] = grow(sub, 0)
		}
		for i, sub := range re.Sub {
			if len(out) >= maxTexts {
				break
			}
			before, after := strings.Join(bases[:i], ""), strings.Join(bases[i+1:], "")
			for _, s := range texts(sub)[1:] {
				add(before + s + after)
			}
		}
	}
	return out
}
