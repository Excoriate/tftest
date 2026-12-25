package contract

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/Excoriate/tftest/pkg/diagnostic"
	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"
	"github.com/zclconf/go-cty/cty/convert"
)

// evaluator walks a module as an engine does for one plan: every rule with its
// message, also when the condition holds, and every local, output, count and
// for_each. What reads a rejected input, or something that failed, is skipped.
//
// A verdict on a case says what the rules of the tested variable do, not whether
// a whole plan works. So only the scope of the case can hold it back: the rules
// and messages of the tested variable and of the given ones, and everything those
// depend on, through locals and through the values and rules of other variables.
// All of that needs to be evaluated here without a failure and without a doubt;
// judge is the one place that decides so. A rejected default or a failing local
// outside the scope stops a plan too, but says nothing about the tested rules. An
// output, count or for_each is always outside, because no rule can read one.
//
// Before it uses an input, an engine evaluates all this once with every variable
// unknown. What fails or is false there is so for every caller, whatever the rule
// would make of the value: see ahead.
//
// Two things in the scope do not hold a verdict back, as in v0.1.1: a function or
// reference this package does not support, in a rule of a variable at its default,
// and a required variable the case leaves out. They are limited, not open.
//
// A cycle and an undeclared name need no value and stop every plan, so they are an
// error for the whole module and come before everything else.
//
// An evaluator belongs to one call of this package: it keeps what it has evaluated,
// is not safe for concurrent use, and does not notice a change to the module.
type evaluator struct {
	m      *Module
	logic  *logic
	locals map[string]*part
	rules  map[string][]rulePart
	others []otherPart
	reach  map[string]map[string]bool // for each node, the nodes it depends on; a variable's rules read itself
	flaw   *diagnostic.Result         // why no plan of this module can work, or an UNKNOWN when it is incomplete
	base   *walk                      // every variable at its default
	blank  []*walk                    // every variable unknown, for each family of engines that has to agree

	scopes map[string][]string // for each variable, its node and what that depends on, in order
	users  map[string][]string // for each node, the nodes that depend on it, in order
}

// part is one expression of the module.
type part struct {
	expr         hclsyntax.Expression
	blocked      string // a function or reference that is not supported, or a call that always fails
	gate         state  // see blockerState
	doubt        string // why no engine's answer is known, whatever the inputs are
	vars, locals []string

	current, earlier hclsyntax.Expression // with the operators of a logic, made by settle
	loses, logic     bool                 // losesErrors and hasLogic
}

type rulePart struct {
	condition, message *part
	hidden             string
	at                 hcl.Range
}

type otherPart struct {
	name, node string // several resources can have a count
	part       *part
}

func localNode(name string) string { return localRoot + "." + name }
func varNode(name string) string   { return varRoot + "." + name }

// walk is one plan: the values and findings for one set of inputs.
type walk struct {
	e       *evaluator
	engines family
	blank   bool // one of e.blank
	inputs  map[string]cty.Value
	changed map[string]bool // nodes of the inputs that differ from e.base, whose findings are reused
	found   map[string]finding
	locals  map[string]cty.Value
	rules   map[string][]ruled
	busy    map[string]bool
}

func newEvaluator(m *Module) *evaluator {
	e := &evaluator{m: m, logic: newLogic(), locals: map[string]*part{}, rules: map[string][]rulePart{}, reach: map[string]map[string]bool{}, scopes: map[string][]string{}, users: map[string][]string{}}
	if e.flaw = m.incomplete(); e.flaw != nil {
		return e // nothing more: whoever holds e looks at the flaw first
	}
	for name, expr := range m.Locals {
		e.locals[name] = e.part(expr)
	}
	for name, v := range m.Variables {
		for _, r := range v.Rules {
			e.rules[name] = append(e.rules[name], rulePart{condition: e.part(r.Condition), message: e.part(r.Message), hidden: hiddenReference(r.Message, m, map[string]bool{}), at: r.Range})
		}
	}
	for i, o := range slices.Concat(m.values, m.repeats) {
		e.others = append(e.others, otherPart{o.name, fmt.Sprint(o.name, " ", i), e.part(o.expr)})
	}
	e.connect()
	for name := range e.m.Variables {
		e.scopes[name] = slices.Sorted(maps.Keys(e.reach[varNode(name)]))
	}
	for _, node := range slices.Sorted(maps.Keys(e.reach)) {
		for read := range e.reach[node] {
			e.users[read] = append(e.users[read], node)
		}
	}
	families := []family{currentEngines}
	if m.OlderEngines {
		families = append(families, earlierEngines)
	}
	for _, engines := range families {
		w := e.walk(e.nothingKnown(), nil)
		w.blank, w.engines = true, engines
		e.blank = append(e.blank, w)
	}
	e.base = e.walk(e.defaults(), nil)
	return e
}

func (e *evaluator) part(expr hclsyntax.Expression) *part {
	p := &part{expr: expr, blocked: blocker(expr, e.m, nil), gate: blockerState(expr, e.m)}
	if composesLater(expr) {
		p.doubt = versionedText
	}
	if _, found := e.logic.extreme(expr); found {
		p.doubt = "it holds " + numberRange
	}
	vars, locals := map[string]bool{}, map[string]bool{}
	for _, tr := range expr.Variables() {
		if len(tr) < 2 {
			continue
		}
		attr, ok := tr[1].(hcl.TraverseAttr)
		switch {
		case ok && tr.RootName() == varRoot:
			vars[attr.Name] = true
		case ok && tr.RootName() == localRoot:
			locals[attr.Name] = true
		}
	}
	p.vars, p.locals = slices.Sorted(maps.Keys(vars)), slices.Sorted(maps.Keys(locals))
	return p
}

// connect finds what each node depends on, and the flaws no plan survives: a
// reference to something undeclared, and a cycle. A rule that reads a local built
// from its own variable is such a cycle.
func (e *evaluator) connect() {
	const visiting = 1
	marks := map[string]int{}
	var trail []string
	var visit func(node string, parts []*part, self string) map[string]bool
	follow := func(p *part, self string, into map[string]bool) {
		for _, name := range p.vars {
			if name == self {
				continue
			}
			into[varNode(name)] = true
			if e.m.Variables[name] == nil {
				e.undeclared(varNode(name), p.expr.Range())
				continue
			}
			maps.Copy(into, visit(varNode(name), e.ruleParts(name), name))
		}
		for _, name := range p.locals {
			into[localNode(name)] = true
			if _, ok := e.locals[name]; !ok {
				e.undeclared(localNode(name), p.expr.Range())
				continue
			}
			maps.Copy(into, visit(localNode(name), []*part{e.locals[name]}, ""))
		}
	}
	visit = func(node string, parts []*part, self string) map[string]bool {
		if found, done := e.reach[node]; done {
			return found
		}
		if marks[node] == visiting {
			start := slices.Index(trail, node)
			e.noPlan("Reference cycle: "+strings.Join(append(slices.Clone(trail[start:]), node), ", "), parts[0].expr.Range())
			return nil
		}
		marks[node] = visiting
		trail = append(trail, node)
		found := map[string]bool{}
		if self != "" {
			found[node] = true
		}
		for _, p := range parts {
			follow(p, self, found)
		}
		trail = trail[:len(trail)-1]
		marks[node] = 0
		e.reach[node] = found
		return found
	}
	for _, name := range slices.Sorted(maps.Keys(e.m.Variables)) {
		visit(varNode(name), e.ruleParts(name), name)
	}
	for _, name := range slices.Sorted(maps.Keys(e.locals)) {
		visit(localNode(name), []*part{e.locals[name]}, "")
	}
	for _, o := range e.others {
		visit(o.node, []*part{o.part}, "")
	}
	if r, found := e.m.undeclared(); found {
		e.undeclared(r.node, r.at)
	}
}

// noPlan records the first flaw.
func (e *evaluator) noPlan(why string, at hcl.Range) {
	if e.flaw == nil {
		r := issue(diagnostic.Error, "module", "module", why+"; no plan of this module works", at)
		e.flaw = &r
	}
}

func (e *evaluator) undeclared(node string, at hcl.Range) {
	if !e.m.partial { // else another file may declare it
		e.noPlan(node+" is not declared", at)
	}
}

func (e *evaluator) incomplete() bool { return e.flaw != nil && e.flaw.Status == diagnostic.Unknown }

// flaws returns the flaw as results, for the commands that judge no single case.
func (e *evaluator) flaws() []diagnostic.Result {
	if e.flaw == nil {
		return nil
	}
	return []diagnostic.Result{*e.flaw}
}

func (e *evaluator) ruleParts(name string) []*part {
	var out []*part
	for _, r := range e.rules[name] {
		out = append(out, r.condition, r.message)
	}
	return out
}

func (e *evaluator) defaults() map[string]cty.Value {
	inputs := make(map[string]cty.Value, len(e.m.Variables))
	for name, v := range e.m.Variables {
		inputs[name] = cty.DynamicVal
		if v != nil && v.Default != cty.NilVal {
			inputs[name] = v.Default
		}
	}
	return inputs
}

// nothingKnown holds what an engine knows when it validates a module: the types. A
// default does not count, nor does nullable = false.
func (e *evaluator) nothingKnown() map[string]cty.Value {
	inputs := make(map[string]cty.Value, len(e.m.Variables))
	for name, v := range e.m.Variables {
		inputs[name] = cty.DynamicVal
		if v != nil && v.Type != cty.NilType {
			inputs[name] = cty.UnknownVal(v.Type.WithoutOptionalAttributesDeep())
		}
	}
	return inputs
}

// state says how far an engine gets with a node.
type state int

const (
	held    state = iota // no failure; what a missing input leaves unknown counts too
	limited              // not evaluated: something unsupported, or a missing input that decides
	open                 // evaluated, but engines differ or the answer is not known here
	skipped              // not reached
	refused              // a rule is false
	failed               // an error
)

type finding struct {
	state state
	code  string // for an UNKNOWN result
	why   string
	at    hcl.Range
	rule  int
	// cut means that one part of a variable's rules was skipped, whatever is known of
	// the others.
	cut bool
}

// stops reports that an engine does not go on to what depends on the node.
func (f finding) stops() bool { return f.state >= skipped || f.cut }

type ruled struct {
	condition, message finding
	holds              bool
	waits              bool // without inputs, an engine does not settle the rule yet
	text               string
	// mute means that the rule is false without inputs, but its message is unknown
	// then, and an engine leaves a rule that it cannot explain.
	mute bool
	// always means that the rule is false before an engine knows any input, although the
	// value alone would not have been refused.
	always bool
}

func (r ruled) refuses() bool { return r.condition.state == held && !r.holds && !r.waits && !r.mute }

func (e *evaluator) walk(inputs map[string]cty.Value, changed map[string]bool) *walk {
	engines := currentEngines
	if e.m.OlderEngines {
		engines = allEngines
	}
	return &walk{e: e, engines: engines, inputs: inputs, changed: changed, found: map[string]finding{}, locals: map[string]cty.Value{}, rules: map[string][]ruled{}, busy: map[string]bool{}}
}

// visit returns the finding for a node, once, and reuses the one for the default
// inputs when no changed input reaches the node.
func (w *walk) visit(node string, evaluate func() finding) (f finding, reused bool) {
	if f, done := w.found[node]; done {
		return f, false
	}
	if w.busy[node] { // a cycle, which e.flaw reports
		return finding{state: open, code: expressionCode, why: node + " refers to itself"}, false
	}
	w.busy[node] = true
	defer delete(w.busy, node)
	reused = w.changed != nil && w.e.flaw == nil
	for read := range w.e.reach[node] {
		reused = reused && !w.changed[read]
	}
	if !reused {
		f = evaluate()
	}
	w.found[node] = f
	return f, reused
}

func (w *walk) local(name string) (cty.Value, finding) {
	p, exists := w.e.locals[name]
	if !exists {
		return cty.DynamicVal, finding{state: limited, code: expressionCode, why: localNode(name) + " is not declared"}
	}
	f, reused := w.visit(localNode(name), func() finding {
		w.locals[name] = cty.DynamicVal
		value, f := w.value(p, "")
		if f.state == held {
			w.locals[name] = value
		}
		return w.before(f, func(b *walk) finding {
			_, f := b.local(name)
			return f
		})
	})
	if reused {
		w.locals[name], f = w.e.base.local(name)
		w.found[localNode(name)] = f
	}
	value, known := w.locals[name]
	if !known {
		value = cty.DynamicVal
	}
	return value, f
}

func (w *walk) variable(name string) finding {
	f, reused := w.visit(varNode(name), func() finding { return w.check(name) })
	if reused {
		f = w.e.base.variable(name)
		w.found[varNode(name)], w.rules[name] = f, w.e.base.rules[name]
	}
	return f
}

func (w *walk) other(o otherPart) finding {
	f, reused := w.visit(o.node, func() finding {
		value, f := w.value(o.part, "")
		if f.state == held && value.IsKnown() && ((o.name == metaCount && countOutcome(value) == broken) || (o.name == metaForEach && forEachOutcome(value) == broken)) {
			f = finding{state: failed, code: expressionCode, why: "the value cannot be used there"}
		}
		return w.before(f, func(b *walk) finding { return b.other(o) })
	})
	if reused {
		f = w.e.base.other(o)
		w.found[o.node] = f
	}
	return f
}

// before returns what an engine finds in a node or part before it knows any input,
// if that is a failure or not known here, and else f.
func (w *walk) before(f finding, blank func(*walk) finding) finding {
	if w.blank || f.state == limited || f.state == open || f.state == failed {
		return f
	}
	var first finding
	stopped := 0
	for _, b := range w.e.blank {
		if g := blank(b); g.state == limited || g.state == open || g.state == failed {
			if stopped == 0 {
				first = g
			}
			stopped++
		}
	}
	switch {
	case stopped == 0:
		return f
	case stopped < len(w.e.blank):
		first.state, first.why = open, enginesDiffer
		if first.code == messageCode {
			first.why = inMessage + enginesDiffer
		}
	case first.state == failed:
		first.why = strings.TrimSuffix(first.why, thisCase) + ", whatever the inputs are"
	}
	return first
}

// ahead adds to a rule what an engine makes of it before it knows any input.
func (w *walk) ahead(out ruled, name string, i int) ruled {
	blank := func(b *walk) ruled {
		b.variable(name)
		if i >= len(b.rules[name]) { // a cycle, which e.flaw reports
			return ruled{waits: true}
		}
		return b.rules[name][i]
	}
	refusing := 0
	for _, b := range w.e.blank {
		if blank(b).refuses() {
			refusing++
		}
	}
	if refusing == len(w.e.blank) {
		first := blank(w.e.blank[0])
		first.always = !out.refuses()
		return first
	}
	if refusing > 0 && out.condition.state == held && out.holds {
		out.condition = finding{state: open, code: expressionCode, why: enginesDiffer}
	}
	out.condition = w.before(out.condition, func(b *walk) finding { return blank(b).condition })
	out.message = w.before(out.message, func(b *walk) finding { return blank(b).message })
	return out
}

// check evaluates every rule of a variable. One without a value has only what an
// engine finds before it needs one.
func (w *walk) check(name string) finding {
	value, set := w.inputs[name]
	var worst finding
	cut, ended := false, false
	for i, r := range w.e.rules[name] {
		out := ruled{waits: true}
		if (w.blank && !ended) || (set && value.IsKnown()) {
			out = w.rule(r, name)
		}
		// OpenTofu 1.9 goes no further than the first false rule.
		ended = ended || (out.mute && w.engines == earlierEngines)
		if !w.blank {
			out = w.ahead(out, name, i)
		}
		w.rules[name] = append(w.rules[name], out)
		fs := []finding{out.condition, out.message}
		if out.refuses() {
			fs = append(fs, finding{state: refused})
		}
		for _, f := range fs {
			f.rule = i + 1
			if f.at == (hcl.Range{}) {
				f.at = r.at
			}
			if f.state == skipped {
				cut = true
			} else if f.state > worst.state {
				worst = f
			}
		}
	}
	if worst.cut = cut; cut && worst.state == held {
		worst.state = skipped
	}
	return worst
}

// holds reads the value of a condition as an engine does, which takes the text "true"
// as well. Usable is false for null, for what is no boolean and for no value at all.
func holds(condition cty.Value) (is, usable bool) {
	if condition == cty.NilVal {
		return false, false
	}
	x, err := convert.Convert(condition, cty.Bool)
	if err != nil || x.IsNull() {
		return false, false
	}
	return x.IsKnown() && x.True(), true
}

func (w *walk) rule(r rulePart, name string) ruled {
	var out ruled
	value, f := w.value(r.condition, name)
	if f.state == held {
		is, usable := holds(value)
		switch {
		case !value.IsKnown() && w.blank:
			out.waits = true
		case !value.IsKnown():
			f = finding{state: limited, code: expressionCode, why: w.missing(r.condition)}
		case !usable:
			f = finding{state: failed, code: expressionCode, why: "the result has the wrong type or is null"}
		default:
			out.holds = is
		}
	}
	out.condition = f
	value, f = w.value(r.message, name)
	if f.why != "" {
		f.code, f.why = messageCode, inMessage+f.why
	}
	if f.state == held && out.refuses() {
		text, err := convert.Convert(value, cty.String)
		switch {
		case !value.IsKnown() && w.blank:
			out.mute = true
		case !value.IsWhollyKnown() && !w.blank:
			f = finding{state: limited, code: messageCode, why: inMessage + w.missing(r.message)}
		case err != nil:
			f = finding{state: failed, code: messageCode, why: inMessage + "the result is not text"}
		default:
			out.text = printed(text)
		}
	}
	out.message = f
	return out
}

// printed is a message as the engines print it: without white space at its ends, and
// with words of their own when nothing is left.
func printed(message cty.Value) string {
	if !message.IsNull() {
		if text := strings.TrimSpace(message.AsString()); text != "" {
			return text
		}
	}
	return "Failed to evaluate condition error message."
}

// missing explains a part that is unknown because an input is. A doubt never gets
// this far: value reports it.
func (w *walk) missing(p *part) string { return failure(p.expr, w.e.m, w.context(), nil) }

// value evaluates one part after everything it reads. Self is the variable whose
// rule it belongs to, which an engine does not wait for.
func (w *walk) value(p *part, self string) (cty.Value, finding) {
	without := func(s state, code, why string) (cty.Value, finding) {
		return cty.DynamicVal, finding{state: s, code: code, why: why}
	}
	for _, name := range p.vars {
		if name != self && w.variable(name).stops() {
			return without(skipped, "", "")
		}
	}
	locals := map[string]cty.Value{}
	var doubted *finding
	for _, name := range p.locals {
		value, f := w.local(name)
		if f.stops() {
			// The engine stops at the local. Say so where the rule asks for it.
			return without(skipped, expressionCode, localNode(name)+" could not be computed")
		}
		if f.state == open && doubted == nil {
			doubted = &f
		}
		locals[name] = value
	}
	switch {
	case p.gate != held:
		return without(p.gate, expressionCode, p.blocked)
	case doubted != nil:
		return without(open, doubted.code, doubted.why)
	case p.doubt != "":
		return without(open, expressionCode, p.doubt)
	}
	vars := map[string]cty.Value{}
	for _, name := range p.vars {
		vars[name] = w.inputs[name]
		if holdsVersionedText(vars[name]) {
			return without(open, expressionCode, versionedText)
		}
	}
	scope := map[string]cty.Value{varRoot: cty.ObjectVal(vars), localRoot: cty.ObjectVal(locals)}
	value, diags, doubt := w.e.logic.settle(p, scope, w.engines)
	switch {
	case doubt == numberDoubt:
		return without(open, numberCode, doubt)
	case doubt != "":
		return without(open, expressionCode, doubt)
	case diags.HasErrors() && p.blocked != "":
		return without(failed, expressionCode, p.blocked)
	case diags.HasErrors() || value == cty.NilVal:
		return without(failed, expressionCode, failure(p.expr, w.e.m, w.context(), diags))
	}
	return value, finding{}
}

// context holds every value known so far, to explain why one is missing.
func (w *walk) context() *hcl.EvalContext {
	locals := make(map[string]cty.Value, len(w.e.locals))
	for name := range w.e.locals {
		locals[name] = cty.DynamicVal
		if v, known := w.locals[name]; known {
			locals[name] = v
		}
	}
	return &hcl.EvalContext{Variables: map[string]cty.Value{varRoot: cty.ObjectVal(w.inputs), localRoot: cty.ObjectVal(locals)}}
}

// scope lists, in order, the nodes that can hold a case back; see evaluator.
func (e *evaluator) scope(c Case) []string {
	if len(c.Given) == 0 {
		return e.scopes[c.Variable]
	}
	nodes := slices.Clone(e.scopes[c.Variable])
	for name := range c.Given {
		nodes = append(nodes, e.scopes[name]...)
	}
	slices.Sort(nodes)
	return slices.Compact(nodes)
}

// otherVariables returns a failure of another variable's validation in the scope
// if there is one, and else a finding that leaves the case open.
func (w *walk) otherVariables(c Case) (bad, unsettled *diagnostic.Result) {
	for _, node := range w.e.scope(c) {
		name, isVariable := strings.CutPrefix(node, varRoot+".")
		if !isVariable || name == c.Variable {
			continue
		}
		f := w.variable(name)
		_, isGiven := c.Given[name]
		source := "Default of "
		switch {
		case isGiven:
			source = "Given value for "
		case w.e.m.Variables[name] != nil && w.e.m.Variables[name].Default == cty.NilVal: // no value at all would pass
			source = "Any value for "
		}
		switch {
		case f.state == refused:
			r := issue(diagnostic.Error, "given", c.Variable, source+name+" is rejected by its own validation", f.at)
			return &r, nil
		case f.state == failed:
			r := issue(diagnostic.Error, "given", c.Variable, source+name+" makes its own validation fail: "+f.why, f.at)
			return &r, nil
		case (f.state == open || (f.state == limited && isGiven)) && unsettled == nil:
			r := issue(diagnostic.Unknown, "given", c.Variable, undecided+source+name+" could not be checked: "+f.why, f.at)
			unsettled = &r
		}
	}
	return nil, unsettled
}

// scopeLocals does the same for the locals in the scope.
func (w *walk) scopeLocals(c Case) (bad, unsettled *diagnostic.Result) {
	for _, node := range w.e.scope(c) {
		name, isLocal := strings.CutPrefix(node, localRoot+".")
		if !isLocal || w.e.locals[name] == nil {
			continue
		}
		at := w.e.locals[name].expr.Range()
		_, f := w.local(name)
		switch {
		case f.state == failed:
			r := issue(diagnostic.Error, "module", c.Variable, node+" fails for this case: "+f.why, at)
			return &r, nil
		case f.state == open && unsettled == nil:
			r := issue(diagnostic.Unknown, f.code, c.Variable, undecided+"in "+node+", "+f.why, at)
			unsettled = &r
		}
	}
	return nil, unsettled
}

type named struct {
	name string
	expr hclsyntax.Expression
	finding
}

// troubles returns the locals, outputs, counts and for_each that fail or are open,
// whether or not a rule reads them.
func (w *walk) troubles() []named {
	var out []named
	note := func(name string, p *part, f finding) {
		if f.state == failed || f.state == open {
			f.at = p.expr.Range()
			out = append(out, named{name, p.expr, f})
		}
	}
	for _, name := range slices.Sorted(maps.Keys(w.e.locals)) {
		_, f := w.local(name)
		note(localNode(name), w.e.locals[name], f)
	}
	for _, o := range w.e.others {
		note(o.name, o.part, w.other(o))
	}
	return out
}

// judgment is what an engine would make of one case, as far as it is known here.
type judgment struct {
	// stop is an ERROR or UNKNOWN result that rules out a verdict.
	stop   *diagnostic.Result
	truths []bool
	texts  [][]string // for each family of engines, the messages that it shows
	always bool       // for any rule; see ruled
	// hidden says why an engine refuses to show a message of a false rule. The
	// value is still rejected.
	hidden *diagnostic.Result
	misfit bool // the value does not convert, which an engine rejects
	free   bool // no rules
	broken int  // the rule whose message fails, from 1
}

// judgeRules settles the rules of the tested variable. Done means that they rule
// out a verdict.
func (w *walk) judgeRules(c Case) (out judgment, done bool) {
	tested := c.Variable
	stop := func(status diagnostic.Status, code, why string, at hcl.Range) judgment {
		r := issue(status, code, tested, why, at)
		return judgment{stop: &r}
	}
	v := w.e.m.Variables[tested]
	w.variable(tested)
	out = judgment{free: len(v.Rules) == 0}
	for i, r := range w.rules[tested] {
		at := v.Rules[i].Range
		// What always fails in the tested rule itself is a mistake to name, not a verdict.
		if p := w.e.rules[tested][i].condition; p.gate == held && p.blocked != "" {
			return stop(diagnostic.Unknown, expressionCode, undecided+p.blocked, at), true
		}
		if r.condition.state == skipped {
			if bad, _ := w.scopeLocals(c); bad != nil {
				return judgment{stop: bad}, true
			}
		}
		if r.condition.state != held {
			return stop(diagnostic.Unknown, r.condition.code, undecided+r.condition.why, at), true
		}
		out.truths = append(out.truths, r.holds)
		out.always = out.always || r.always
	}
	for i, r := range w.rules[tested] {
		at := v.Rules[i].Range
		switch p := w.e.rules[tested][i].message; {
		case p.gate == held && p.blocked != "":
			return stop(diagnostic.Unknown, messageCode, undecided+inMessage+p.blocked, at), true
		case r.message.state == failed:
			j := stop(diagnostic.Error, messageCode, "The validation fails "+r.message.why, at)
			j.broken = i + 1
			return j, true
		case r.message.state != held:
			return stop(diagnostic.Unknown, messageCode, undecided+r.message.why, at), true
		}
	}
	// An engine that refuses a rule before it knows any input never gets to the value.
	// Terraform shows the message of every rule that is false then, OpenTofu 1.9 only
	// the first.
	for _, b := range w.e.blank {
		shown, texts := w.rules[tested], []string(nil)
		if slices.ContainsFunc(b.rules[tested], ruled.refuses) {
			shown = b.rules[tested]
		}
		for i, r := range shown {
			if !r.refuses() || (b.engines == earlierEngines && len(texts) > 0) {
				continue
			}
			texts = append(texts, r.text)
			if hidden := w.e.rules[tested][i].hidden; hidden != "" && out.hidden == nil {
				h := issue(diagnostic.Unknown, messageCode, tested, undecided+inMessage+hidden+" and Terraform refuses to show it", v.Rules[i].Range)
				out.hidden = &h
			}
		}
		out.texts = append(out.texts, texts)
	}
	return out, false
}

func (e *evaluator) judge(c Case) judgment {
	stop := func(r diagnostic.Result) judgment { return judgment{stop: &r} }
	unknown := func(code, why string, at hcl.Range) judgment {
		return stop(issue(diagnostic.Unknown, code, c.Variable, undecided+why, at))
	}
	if e.flaw != nil {
		flaw := *e.flaw
		flaw.Subject = c.Variable
		return stop(flaw)
	}
	v := e.m.Variables[c.Variable]
	if v == nil {
		return stop(issue(diagnostic.Error, "variable", c.Variable, "Variable not declared", hcl.Range{}))
	}
	if valueOutOfRange(c.Value, v.Type) {
		return unknown(numberCode, "the case value holds "+numberRange, v.Range)
	}
	value := convertValue(v, c.Value)
	w, reason, at := e.prepare(c, value)
	if reason != "" {
		return stop(issue(diagnostic.Error, "given", c.Variable, reason, at))
	}
	if value == cty.NilVal {
		j := unknown("input", "the case value does not fit the variable's declaration", v.Range)
		j.misfit, j.free = true, len(v.Rules) == 0
		return j
	}
	bad, unsettled := w.otherVariables(c)
	if bad != nil {
		return judgment{stop: bad}
	}
	if r := patternProblem(v); r != nil {
		return judgment{stop: r}
	}
	out, done := w.judgeRules(c)
	if done {
		return out
	}
	bad, doubted := w.scopeLocals(c)
	switch {
	case bad != nil:
		return judgment{stop: bad}
	case unsettled != nil:
		return judgment{stop: unsettled}
	case doubted != nil:
		return judgment{stop: doubted}
	}
	return out
}

// inputs gives every variable its value in this case: the tested value, a given
// value or the default. Unknown stands for a value nobody set.
func (e *evaluator) inputs(c Case, tested cty.Value) (inputs map[string]cty.Value, reason string, at hcl.Range) {
	inputs = e.defaults()
	if tested != cty.NilVal {
		inputs[c.Variable] = tested
	}
	for _, name := range slices.Sorted(maps.Keys(c.Given)) {
		v := e.m.Variables[name]
		if name == c.Variable {
			return nil, "Given names the tested variable", v.Range
		}
		if v == nil {
			// Terraform only warns, so the case would silently use a default.
			if !hclsyntax.ValidIdentifier(name) {
				return nil, "Given names an undeclared variable", hcl.Range{}
			}
			return nil, "Given variable " + name + " is not declared", hcl.Range{}
		}
		if valueOutOfRange(c.Given[name], v.Type) {
			return nil, "Given value for " + name + " holds " + numberRange, v.Range
		}
		value := convertValue(v, c.Given[name])
		if value == cty.NilVal {
			return nil, "Given value for " + name + " does not fit its declaration", v.Range
		}
		inputs[name] = value
	}
	return inputs, "", hcl.Range{}
}

// prepare starts the walk for a case, or says why its inputs cannot be used.
func (e *evaluator) prepare(c Case, tested cty.Value) (w *walk, reason string, at hcl.Range) {
	inputs, reason, at := e.inputs(c, tested)
	if reason != "" {
		return nil, reason, at
	}
	changed := map[string]bool{varNode(c.Variable): true}
	for name := range c.Given {
		changed[varNode(name)] = true
	}
	return e.walk(inputs, changed), "", at
}

// start returns the walk for a case with usable inputs, or nil.
func (e *evaluator) start(c Case) *walk {
	w, _, _ := e.prepare(c, convertValue(e.m.Variables[c.Variable], c.Value))
	return w
}

// Evaluate checks one case without returning input values or validation messages.
// It looks at the rules and messages of the tested variable and of the given ones,
// and at what those depend on. ERROR means that an engine cannot settle these: a
// message or local fails, or a value they read is rejected by its own validation.
// It also means that no plan of the module works, because of a cycle or an
// undeclared name anywhere in it. UNKNOWN means that something they need could not
// be evaluated, or that engines differ about it.
//
// A rule that is false before an engine knows any input rejects every value.
//
// Two things are not reported, and a plan can still fail because of them: a rule
// with an unsupported function on a variable at its default, and a required
// variable that the case leaves out. The same holds for what nothing here reads,
// such as an unrelated default that is rejected or an output that fails.
//
// A message that this package cannot evaluate leaves the case UNKNOWN even when the
// value is accepted, as in v0.1.1.
func Evaluate(m *Module, c Case) (result diagnostic.Result, truthValues []bool) {
	if m == nil {
		return issue(diagnostic.Unknown, "module", c.Variable, undecided+"no module is loaded", hcl.Range{}), nil
	}
	return newEvaluator(m).evaluate(c)
}

func (e *evaluator) evaluate(c Case) (result diagnostic.Result, truthValues []bool) {
	j := e.judge(c)
	if j.stop != nil && (j.stop.Status == diagnostic.Error || !j.free) {
		return *j.stop, nil
	}
	v := e.m.Variables[c.Variable]
	if j.free {
		return issue(diagnostic.Unknown, "no_rules", c.Variable, undecided+"the variable has no validation", v.Range), nil
	}
	if j.hidden != nil {
		return *j.hidden, nil
	}
	rejected, silent := slices.Contains(j.truths, false), 0
	for _, texts := range j.texts {
		// A suite can copy the white space of a heredoc, which no engine prints.
		if c.Message != "" && !slices.Contains(texts, strings.TrimSpace(c.Message)) {
			silent++
		}
	}
	switch {
	case c.Accept && j.always:
		return issue(diagnostic.Fail, "mismatch", c.Variable, "rejected, whatever the value is; expected acceptance", v.Range), j.truths
	case c.Accept && rejected:
		return issue(diagnostic.Fail, "mismatch", c.Variable, "rejected; expected acceptance", v.Range), j.truths
	case !c.Accept && !rejected:
		return issue(diagnostic.Fail, "mismatch", c.Variable, "accepted; expected rejection", v.Range), j.truths
	case rejected && silent == len(j.texts):
		return issue(diagnostic.Fail, "mismatch", c.Variable, "rejection message did not match", v.Range), j.truths
	case rejected && silent > 0:
		return issue(diagnostic.Unknown, messageCode, c.Variable, undecided+"several rules reject the value, and not every engine shows this message", v.Range), nil
	}
	return issue(diagnostic.Pass, "match", c.Variable, "as expected", v.Range), j.truths
}
