package contract

import (
	"cmp"
	"maps"
	"math/big"
	"slices"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"
	"github.com/zclconf/go-cty/cty/convert"
	"github.com/zclconf/go-cty/cty/function/stdlib"
)

const (
	metaCount   = "count"
	metaForEach = "for_each"
	startsWith  = "startswith"
	tosetName   = "toset"
	anyElement  = "[*]"
	longText    = 1024    // characters, longer than the limits rules usually set
	longestText = 1 << 16 // characters, whatever limit an expression names
	manyItems   = 1 << 20 // a length bound, so nothing this long is built
)

// Timing says what happens to a rule, count or for_each when an input is
// computed, that is, unknown until apply.
type Timing string

const (
	// TimingPlan means plan settles it although the input is unknown. For a
	// count or for_each, the input may be computed.
	TimingPlan Timing = "plan"
	// TimingCanWait means plan can pass and leave the rule until apply.
	TimingCanWait Timing = "can-wait"
	// TimingMustBeKnown means plan fails, because count or for_each is unknown.
	TimingMustBeKnown Timing = "must-be-known"
	// TimingEngineDependent means Terraform 1.12 and later differ from earlier
	// versions and from OpenTofu 1.9, which do not settle && or || beside an
	// unknown or failed operand. See OlderFails.
	TimingEngineDependent Timing = "engine-dependent"
	// TimingUndecided means this package makes no claim.
	TimingUndecided Timing = "undecided"
)

// InputTiming is the answer for one part of an input and one rule, count or
// for_each that reads the input. Input names the part, such as var.o.name, with
// [*] for any item or map value. Rule counts from 1 within the variable that
// declares it, which Where locates and which can differ from Input. For a count
// or for_each, Rule is 0 and Meta names it.
type InputTiming struct {
	Input  string
	Timing Timing
	Rule   int
	Where  hcl.Range
	Meta   string
	// CallerDecides means the answer depends on what plan already knows about the
	// caller's unknown value: its type, that it is not null, how it starts, as in
	// "app-${id}", or a range for the number or the length, as in id == "x" ? 1 : 2.
	CallerDecides bool
	// OlderFails belongs to TimingEngineDependent: newer engines settle the answer and
	// older ones do not. False means that it is, or can be, the other way round. With
	// CallerDecides, plan can know enough about the value for all of them to agree.
	OlderFails bool
}

// ComputedInputs replaces each part of every accepted case with an unknown value
// and reports what that does to the rules, counts and for_each arguments that
// read the input. A rule includes its message, which an engine evaluates at plan as
// well. One part is unknown at a time. An answer holds for these values
// of the rest: the case's own value and given values, then defaults, then, for a
// required variable the case does not give, that variable's first accepted case.
// Inputs without an accepted case are absent.
// The module must be as Load or Parse returned it.
func ComputedInputs(m *Module, s Suite) []InputTiming {
	if m == nil {
		return nil
	}
	type key struct {
		input  string
		target int
	}
	targets := timingTargets(m)
	fallback := firstAccepted(m, s)
	e := newEvaluator(m)
	found := map[key]InputTiming{}
	for _, c := range s.Cases {
		v := m.Variables[c.Variable]
		if !c.Accept || v == nil {
			continue
		}
		value := convertValue(v, c.Value)
		w, reason, _ := e.prepare(c, value)
		usable := value != cty.NilVal && reason == "" && e.flaw == nil
		if usable {
			bad, unsettled := w.otherVariables(c)
			usable = bad == nil && unsettled == nil && !slices.ContainsFunc(slices.Collect(maps.Values(w.inputs)), holdsVersionedText)
		}
		var inputs map[string]cty.Value
		if usable {
			inputs = maps.Clone(w.inputs)
		}
		filled := map[string]bool{}
		for name, x := range fallback {
			if _, given := c.Given[name]; usable && !given && name != c.Variable && m.Variables[name] != nil && m.Variables[name].Default == cty.NilVal {
				inputs[name], filled[name] = x, true
			}
		}
		parts := []inputPart{{name: varRoot + "." + v.Name}}
		if usable {
			parts = inputParts(v, value)
		}
		for i, t := range targets {
			if !t.reads[v.Name] {
				continue
			}
			answer := func(inputPart) InputTiming { return InputTiming{Timing: TimingUndecided} }
			if usable && !t.blocked && !w.refuses(t.reads, v.Name) && (!overlap(t.reads, filled) || othersAccept(targets, i, inputs)) {
				answer = t.asker(inputs, v.Name)
			}
			for _, p := range parts {
				next := answer(p)
				next.Input, next.Rule, next.Where, next.Meta = p.name, t.rule, t.where, t.meta
				k := key{p.name, i}
				old, seen := found[k]
				if seen && !worse(next, old) {
					old.OlderFails = old.OlderFails && (next.OlderFails || next.Timing != old.Timing)
					old.CallerDecides = old.CallerDecides || (next.CallerDecides && next.Timing == old.Timing)
					next = old
				}
				found[k] = next
			}
		}
	}
	keys := slices.SortedFunc(maps.Keys(found), func(a, b key) int {
		return cmp.Or(cmp.Compare(a.input, b.input), cmp.Compare(a.target, b.target))
	})
	out := make([]InputTiming, 0, len(keys))
	for _, k := range keys {
		out = append(out, found[k])
	}
	return out
}

// refuses reports that a plan stops at one of these variables, or at one its rules
// read, so nothing that reads them is reached, or that it may stop there. The tested
// variable does not count: its value is about to be replaced.
func (w *walk) refuses(names map[string]bool, tested string) bool {
	for name := range names {
		if f := w.variable(name); name != tested && (f.stops() || f.state == open) {
			return true
		}
	}
	return false
}

// firstAccepted gives each variable the value of its first accepted case.
func firstAccepted(m *Module, s Suite) map[string]cty.Value {
	out := map[string]cty.Value{}
	seen := map[string]bool{}
	for _, c := range s.Cases {
		v := m.Variables[c.Variable]
		if !c.Accept || v == nil || seen[v.Name] {
			continue
		}
		seen[v.Name] = true
		if x := convertValue(v, c.Value); x != cty.NilVal {
			out[v.Name] = x
		}
	}
	return out
}

// othersAccept reports whether every other rule about the inputs of one target is
// true for them. Values from separate cases need not go together.
func othersAccept(targets []timingTarget, target int, inputs map[string]cty.Value) bool {
	for i, t := range targets {
		if i == target || t.meta != "" || !overlap(t.reads, targets[target].reads) {
			continue
		}
		if t.blocked {
			return false
		}
		x, _ := t.now.value(t.now.expr, inputs)
		if t.now.outcome(t.meta, inputs) == broken {
			return false
		}
		if is, _ := holds(x); !is {
			return false
		}
	}
	return true
}

func overlap(a, b map[string]bool) bool {
	for name := range a {
		if b[name] {
			return true
		}
	}
	return false
}

// worse orders answers from several cases or items. One that delays a rule or
// fails a plan is enough; "plan" needs all of them to agree.
func worse(a, b InputTiming) bool {
	order := []Timing{TimingPlan, TimingUndecided, TimingEngineDependent, TimingCanWait, TimingMustBeKnown}
	return slices.Index(order, a.Timing) > slices.Index(order, b.Timing)
}

// timingTarget is one rule, count or for_each.
type timingTarget struct {
	rule    int
	meta    string
	where   hcl.Range
	reads   map[string]bool        // by a rule's message too
	settles map[string]bool        // those that the condition, count or for_each itself reads
	source  []hclsyntax.Expression // now's expressions and every local they read
	typed   bool                   // the type of an unknown value could settle them
	blocked bool
	now     timingView
	earlier timingView // without short-circuit logic
	logic   *logic
}

// timingView is a rule, count or for_each under one kind of && and ||. An engine
// evaluates the message of a rule whether or not the condition is known.
type timingView struct {
	module        *Module
	expr, message hclsyntax.Expression // message is nil for count and for_each
	logic         *logic
}

func timingTargets(m *Module) []timingTarget {
	logic := newTimingLogic()
	now, earlier := logic.module(m, true), logic.module(m, false)
	var out []timingTarget
	add := func(t timingTarget, expr, message, earlierExpr, earlierMessage hclsyntax.Expression) {
		t.logic, t.now, t.earlier = logic, timingView{now, expr, message, logic}, timingView{earlier, earlierExpr, earlierMessage, logic}
		t.settles, _, _ = references(now, []hclsyntax.Expression{expr})
		t.source = []hclsyntax.Expression{expr}
		if message != nil {
			t.source = append(t.source, message)
		}
		reads, locals, outside := references(now, t.source)
		for _, name := range slices.Sorted(maps.Keys(locals)) {
			t.source = append(t.source, now.Locals[name])
		}
		t.reads, t.typed = reads, slices.ContainsFunc(t.source, logic.readsType)
		t.blocked = t.blocked || outside || !canRead(now, t.source, reads, locals) || slices.ContainsFunc(t.source, composesLater) || refusesHidden(m, t.meta, reads)
		out = append(out, t)
	}
	for _, name := range slices.Sorted(maps.Keys(now.Variables)) {
		for i, r := range now.Variables[name].Rules {
			before := earlier.Variables[name].Rules[i]
			add(timingTarget{rule: i + 1, where: r.Range}, r.Condition, r.Message, before.Condition, before.Message)
		}
	}
	for i, r := range now.repeats {
		add(timingTarget{meta: r.name, where: r.expr.Range(), blocked: r.both}, r.expr, nil, earlier.repeats[i].expr, nil)
	}
	return out
}

// readsType reports an expression that can settle from the type of an unknown value
// alone, such as its length, a try that fails or the join of an empty tuple. Every
// other operator and function gives an unknown result or an error, or settles for one
// of triedTypes as well. TestOnlyNamedFormsReadAType asks each of them.
func (l *logic) readsType(expr hclsyntax.Expression) bool {
	return containsNode(expr, func(n hclsyntax.Node) bool {
		switch n := n.(type) {
		case *hclsyntax.FunctionCallExpr:
			return slices.Contains([]string{lengthName, "keys", "values", canName, tryName, alltrueName, anytrueName, "join"}, n.Name)
		case *hclsyntax.BinaryOpExpr:
			return n.Op == l.current[hclsyntax.OpEqual] || n.Op == l.current[hclsyntax.OpNotEqual]
		case *hclsyntax.TupleConsExpr:
			return len(n.Variables()) > 0
		case *hclsyntax.ObjectConsExpr:
			return len(n.Variables()) > 0
		case *hclsyntax.ForExpr, *hclsyntax.SplatExpr:
			return true
		}
		return false
	})
}

// canRead is the gate that blocker is for the evaluator, which has no toset.
// Without it, can and try would hide a function that does not exist here.
func canRead(m *Module, exprs []hclsyntax.Expression, vars, locals map[string]bool) bool {
	for name := range vars {
		if m.Variables[name] == nil {
			return false
		}
	}
	for name := range locals {
		if m.Locals[name] == nil {
			return false
		}
		if _, itself, _ := references(m, []hclsyntax.Expression{m.Locals[name]}); itself[name] {
			return false
		}
	}
	ok := true
	for _, e := range exprs {
		_ = hclsyntax.VisitAll(e, func(n hclsyntax.Node) hcl.Diagnostics {
			if call, isCall := n.(*hclsyntax.FunctionCallExpr); isCall {
				toset := call.Name == tosetName && len(call.Args) == 1 && !call.ExpandFinal
				ok = ok && (toset || callBlocker(call) == "")
			}
			return nil
		})
	}
	return ok
}

// refusesHidden reports a sensitive or ephemeral input that an engine refuses in
// this argument even when its value is known.
func refusesHidden(m *Module, meta string, reads map[string]bool) bool {
	for name := range reads {
		v := m.Variables[name]
		if v != nil && ((meta != "" && v.ephemeral) || (meta == metaForEach && v.sensitive)) {
			return true
		}
	}
	return false
}

// module parses m again with this logic. Without shortCircuit, && and || work as
// before Terraform 1.12: any unknown or failed operand decides.
func (l *logic) module(m *Module, shortCircuit bool) *Module {
	out := emptyModule()
	out.OlderEngines = m.OlderEngines
	for _, f := range m.files {
		_ = parseInto(out, f.name, f.src) // the same issues Load already returned
	}
	operations := l.current
	if !shortCircuit {
		operations = l.earlier
	}
	replace := func(e hclsyntax.Expression) {
		_ = hclsyntax.VisitAll(e, func(n hclsyntax.Node) hcl.Diagnostics {
			switch n := n.(type) {
			case *hclsyntax.BinaryOpExpr:
				if other := operations[n.Op]; other != nil {
					n.Op = other
				}
			case *hclsyntax.UnaryOpExpr:
				if other := operations[n.Op]; other != nil {
					n.Op = other
				}
			}
			return nil
		})
	}
	for _, v := range out.Variables {
		for _, r := range v.Rules {
			replace(r.Condition)
			replace(r.Message)
		}
	}
	for _, e := range out.Locals {
		replace(e)
	}
	for _, r := range out.repeats {
		replace(r.expr)
	}
	return out
}

type outcome int

const (
	broken    outcome = iota // an error, or a value the engine refuses
	waits                    // unknown
	textWaits                // the rule holds, but its message is unknown and can still fail
	settled
)

// asker returns the answers for one case and one input. A target the case does
// not settle while everything is known says nothing about an unknown part.
func (t timingTarget) asker(inputs map[string]cty.Value, input string) func(inputPart) InputTiming {
	always := func(out InputTiming) func(inputPart) InputTiming {
		return func(inputPart) InputTiming { return out }
	}
	// A message that is unknown for want of another input says nothing about this one.
	unread := settled
	ask := func(x cty.Value) (now, earlier outcome) {
		if x == cty.NilVal {
			return broken, broken
		}
		changed := maps.Clone(inputs)
		changed[input] = x
		t.logic.doubt = ""
		now, earlier = t.now.outcome(t.meta, changed), t.earlier.outcome(t.meta, changed)
		if t.logic.doubt != "" {
			return broken, broken
		}
		for _, o := range []*outcome{&now, &earlier} {
			if *o == textWaits {
				*o = unread
			}
		}
		return now, earlier
	}
	now, earlier := ask(inputs[input])
	switch {
	case now != settled || earlier == waits:
		return always(InputTiming{Timing: TimingUndecided})
	case earlier == broken && t.meta == "": // a null guard such as var.o == null || var.o.x > 0
		return always(InputTiming{Timing: TimingEngineDependent, OlderFails: true})
	}
	if t.now.outcome(t.meta, inputs) == settled {
		unread = waits
	}
	known := t.now.constants(t.source, inputs)
	missing := false
	for name := range t.settles {
		missing = missing || (name != input && !inputs[name].IsKnown())
	}
	return func(p inputPart) InputTiming {
		waiting, answer := 0, InputTiming{Timing: TimingPlan}
		for _, x := range p.unknown {
			now, earlier := ask(x)
			switch {
			case now == broken:
				return InputTiming{Timing: TimingUndecided}
			case now != earlier && (now == settled || earlier == settled): // else no engine settles it
				answer.Timing, answer.OlderFails = TimingEngineDependent, now == settled
			case now == waits:
				waiting++
			}
		}
		switch {
		case missing && (waiting > 0 || answer.Timing != TimingPlan):
			return InputTiming{Timing: TimingUndecided} // a value for the other input could settle it
		case answer.Timing == TimingPlan && waiting == 0:
			return answer
		}
		tries, all := p.known(known)
		if waiting == 0 { // what plan knows of the value can end the difference
			answer.CallerDecides = !all || (p.anyType && t.typed) || slices.ContainsFunc(tries, func(x cty.Value) bool {
				now, earlier := ask(x)
				return x != cty.NilVal && (now == settled) == (earlier == settled)
			})
			return answer
		}
		callerDecides := waiting < len(p.unknown) || slices.ContainsFunc(tries, func(x cty.Value) bool {
			now, earlier := ask(x)
			return now == settled || earlier == settled
		})
		switch {
		case t.meta == "":
			return InputTiming{Timing: TimingCanWait, CallerDecides: callerDecides}
		case callerDecides || (p.anyType && t.typed): // tries cannot hold every type
			return InputTiming{Timing: TimingUndecided, CallerDecides: true}
		case !all:
			return InputTiming{Timing: TimingUndecided}
		}
		return InputTiming{Timing: TimingMustBeKnown}
	}
}

func (v timingView) outcome(meta string, inputs map[string]cty.Value) outcome {
	x, ok := v.value(v.expr, inputs)
	is, usable := holds(x)
	text := cty.EmptyTupleVal
	if ok && v.message != nil {
		text, ok = v.value(v.message, inputs)
	}
	switch {
	case !ok:
		return broken
	case !x.IsKnown():
		return waits
	case meta == metaCount:
		return countOutcome(x)
	case meta == metaForEach:
		return forEachOutcome(x)
	case !usable:
		return broken
	case is && !text.IsWhollyKnown() && !v.showsAll(inputs):
		return textWaits
	}
	return settled
}

// showsAll reports a message that will not fail, whatever becomes of its unknown
// inputs: it only inserts them, and none can turn out to be null or a collection.
func (v timingView) showsAll(inputs map[string]cty.Value) bool {
	reads, _, _ := references(v.module, []hclsyntax.Expression{v.message})
	for name := range reads {
		if x := inputs[name]; !x.IsKnown() && (!x.Type().IsPrimitiveType() || !x.Range().DefinitelyNotNull()) {
			return false
		}
	}
	return plainMessage(v.message)
}

func countOutcome(x cty.Value) outcome {
	n, err := convert.Convert(x, cty.Number)
	if err != nil || n.IsNull() {
		return broken
	}
	if _, accuracy := n.AsBigFloat().Int64(); accuracy != big.Exact || n.AsBigFloat().Sign() < 0 {
		return broken
	}
	return settled
}

// forEachOutcome needs known keys. Map values may be unknown.
func forEachOutcome(x cty.Value) outcome {
	ty := x.Type()
	switch {
	case x.IsNull():
		return broken
	case ty.IsMapType() || ty.IsObjectType():
		return settled
	case !ty.IsSetType():
		return broken
	case !x.IsWhollyKnown():
		return waits
	}
	for _, item := range x.AsValueSlice() {
		if item.Type() != cty.String || item.IsNull() {
			return broken
		}
	}
	return settled
}

func (v timingView) value(expr hclsyntax.Expression, inputs map[string]cty.Value) (cty.Value, bool) {
	ctx, ok := v.context(inputs, expr)
	if !ok {
		return cty.NilVal, false
	}
	x, diags := expr.Value(ctx)
	return x, !diags.HasErrors() && x != cty.NilVal
}

// context resolves the locals that the expressions read. An error in a local
// fails the engine's run even where can or try would hide it.
func (v timingView) context(inputs map[string]cty.Value, exprs ...hclsyntax.Expression) (*hcl.EvalContext, bool) {
	locals := make(map[string]cty.Value, len(v.module.Locals))
	for name := range v.module.Locals {
		locals[name] = cty.DynamicVal
	}
	ctx := &hcl.EvalContext{Functions: v.logic.functions, Variables: map[string]cty.Value{varRoot: cty.ObjectVal(inputs), localRoot: cty.ObjectVal(locals)}}
	done := map[string]bool{}
	var resolve func(hclsyntax.Expression) bool
	resolve = func(e hclsyntax.Expression) bool {
		for _, tr := range e.Variables() {
			if len(tr) < 2 || tr.RootName() != localRoot {
				continue
			}
			attr, ok := tr[1].(hcl.TraverseAttr)
			if !ok || done[attr.Name] {
				continue
			}
			done[attr.Name] = true
			local := v.module.Locals[attr.Name]
			if !resolve(local) {
				return false
			}
			x, diags := local.Value(ctx)
			if diags.HasErrors() || x == cty.NilVal {
				return false
			}
			locals[attr.Name] = x
			ctx.Variables[localRoot] = cty.ObjectVal(locals)
		}
		return true
	}
	for _, e := range exprs {
		if !resolve(e) {
			return ctx, false
		}
	}
	return ctx, true
}

// newTimingLogic adds toset, which a for_each needs and a rule may not use here.
func newTimingLogic() *logic {
	l := newLogic()
	l.functions[tosetName] = stdlib.MakeToFunc(cty.Set(cty.DynamicPseudoType))
	return l
}

// inputPart is one part of an input. Unknown holds the whole input with that part
// unknown: once with the part's type, and once without a type if it allows any.
type inputPart struct {
	name    string
	unknown []cty.Value
	anyType bool // the declaration leaves the type to the caller, at least in part
	// known gives unknown values with something known about them. All is false
	// when a value that was not tried could settle the expression.
	known func(constants) (tries []cty.Value, all bool)
}

// triedTypes are examples for a declaration that allows any type; see readsType for
// what they cannot show.
func triedTypes(declared cty.Type) []cty.Type {
	if declared != cty.DynamicPseudoType {
		return nil
	}
	return []cty.Type{cty.String, cty.Number, cty.Bool, cty.List(cty.String), cty.Set(cty.String), cty.Map(cty.String), cty.Object(map[string]cty.Type{"a": cty.String})}
}

func inputParts(v *Variable, value cty.Value) []inputPart {
	var out []inputPart
	declaration := v.Type
	if declaration == cty.NilType {
		declaration = cty.DynamicPseudoType
	}
	var walk func(name string, at cty.Value, declared cty.Type, put func(cty.Value) cty.Value)
	walk = func(name string, at cty.Value, declared cty.Type, put func(cty.Value) cty.Value) {
		fit := func(x cty.Value) cty.Value {
			whole, err := convert.Convert(put(x), declaration)
			if err != nil {
				return cty.NilVal
			}
			return whole
		}
		plain := cty.UnknownVal(at.Type())
		p := inputPart{name: name, unknown: []cty.Value{fit(plain)}, anyType: declared.HasDynamicTypes(), known: func(c constants) (tries []cty.Value, all bool) {
			types := append([]cty.Type{at.Type()}, triedTypes(declared)...)
			all = true
			for _, ty := range types {
				all = all && c.covers(ty)
				for _, x := range c.refinements(ty) {
					tries = append(tries, fit(x))
				}
			}
			return tries, all
		}}
		if declared.HasDynamicTypes() && at.Type() != cty.DynamicPseudoType {
			p.unknown = append(p.unknown, fit(cty.DynamicVal))
		}
		out = append(out, p)
		if at.IsNull() || !at.CanIterateElements() {
			return
		}
		for it := at.ElementIterator(); it.Next(); {
			k, child := it.Element()
			childName, childType := step(name, declared, k)
			walk(childName, child, childType, func(x cty.Value) cty.Value { return put(replaceItem(at, k, x)) })
		}
	}
	walk(varRoot+"."+v.Name, value, declaration, func(x cty.Value) cty.Value { return x })
	return out
}

// step names a child of a value. Only attributes the module declares are named:
// other keys come from the case, whose content stays out of reports.
func step(name string, declared cty.Type, k cty.Value) (childName string, childType cty.Type) {
	switch {
	case declared.IsObjectType():
		attr := k.AsString()
		return name + "." + attr, declared.AttributeType(attr)
	case declared.IsTupleType():
		i, _ := k.AsBigFloat().Int64()
		return name + anyElement, declared.TupleElementType(int(i))
	case declared.IsCollectionType():
		return name + anyElement, declared.ElementType()
	}
	return name + anyElement, cty.DynamicPseudoType
}

// replaceItem rebuilds a value the way a caller writes one, as an object or a
// tuple, so that converting it to the declared type does what the engine does.
func replaceItem(at, k, x cty.Value) cty.Value {
	ty := at.Type()
	if ty.IsObjectType() || ty.IsMapType() {
		items := at.AsValueMap()
		items[k.AsString()] = x
		return cty.ObjectVal(items)
	}
	items := make([]cty.Value, 0, at.LengthInt())
	for it := at.ElementIterator(); it.Next(); {
		key, item := it.Element()
		if key.RawEquals(k) {
			item = x
		}
		items = append(items, item)
	}
	return cty.TupleVal(items)
}

// constants are the texts and numbers that an unknown value could be compared with.
type constants struct {
	texts   []string
	numbers []cty.Value // sorted
}

// constants collects what an unknown value could be compared with: the value of each
// part of the expressions, such as 10 * 10, length(var.other) or a local, and what
// the comparisons inside a for report. A part counts even where this case skips it,
// as in try, or cannot compare it, because its value has another type.
func (v timingView) constants(exprs []hclsyntax.Expression, inputs map[string]cty.Value) constants {
	var out constants
	v.logic.compared = &out
	defer func() { v.logic.compared = nil }()
	ctx, ok := v.context(inputs, exprs...)
	if !ok {
		return out
	}
	for _, e := range exprs {
		_ = hclsyntax.VisitAll(e, func(n hclsyntax.Node) hcl.Diagnostics {
			if part, isExpr := n.(hclsyntax.Expression); isExpr {
				if x, diags := part.Value(ctx); !diags.HasErrors() && x != cty.NilVal {
					out.add(x)
				}
			}
			return nil
		})
	}
	slices.SortFunc(out.numbers, func(a, b cty.Value) int { return a.AsBigFloat().Cmp(b.AsBigFloat()) })
	return out
}

func (c *constants) add(x cty.Value) {
	switch {
	case !x.IsKnown() || x.IsNull():
	case x.Type() == cty.String && x.AsString() != "" && !slices.Contains(c.texts, x.AsString()):
		c.texts = append(c.texts, x.AsString())
	case x.Type() == cty.Number && finite(x) && !slices.ContainsFunc(c.numbers, x.RawEquals):
		c.numbers = append(c.numbers, x)
	}
}

// covers reports whether refinements tries everything that could matter for a
// type. A length above the limits is not tried, because building one is too costly.
func (c constants) covers(ty cty.Type) bool {
	switch {
	case ty == cty.String:
		return c.biggest(longestText) < longestText
	case ty.IsCollectionType():
		return c.biggest(longText) < longText
	}
	return true
}

// biggest is the largest constant as a size, at most limit. It compares before it
// converts: a constant can be far beyond any integer type.
func (c constants) biggest(limit int) int {
	if len(c.numbers) == 0 {
		return 0
	}
	n := c.numbers[len(c.numbers)-1].AsBigFloat()
	if n.Cmp(big.NewFloat(float64(limit))) >= 0 {
		return limit
	}
	i, _ := n.Int64()
	return int(max(i, 0))
}

// refinements lists unknown values that carry something plan knows. cty records
// four things: not null, how text starts, a number's range and a collection's
// length. Values that a refinement makes fully known are left out.
func (c constants) refinements(ty cty.Type) []cty.Value {
	if ty == cty.DynamicPseudoType {
		return nil
	}
	refine := func() *cty.RefinementBuilder { return cty.UnknownVal(ty).Refine().NotNull() }
	out := []cty.Value{refine().NewValue()}
	switch {
	case ty == cty.String:
		// Longer than every length the constants name, and like none of the texts.
		long := strings.Repeat("\uE000", max(longText, c.biggest(longestText)+1))
		out = append(out, refine().StringPrefixFull(long).NewValue())
		for _, text := range c.texts {
			out = append(out, refine().StringPrefixFull(text).NewValue(), refine().StringPrefixFull(text+long).NewValue())
		}
	case ty == cty.Number:
		for _, between := range c.ranges() {
			out = append(out, refine().NumberRangeInclusive(between[0], between[1]).NewValue())
		}
	case ty.IsCollectionType():
		for _, n := range c.lengths() {
			out = append(out, refine().CollectionLength(n).NewValue())
		}
		out = append(out, refine().CollectionLengthLowerBound(manyItems).NewValue())
	}
	return slices.DeleteFunc(out, cty.Value.IsWhollyKnown)
}

// ranges gives one range between each two neighbouring constants and one on each
// side of them all. The steps outside grow with the constant: 1e200 + 1 is 1e200
// at the precision of a number.
func (c constants) ranges() [][2]cty.Value {
	numbers := c.numbers
	if len(numbers) == 0 {
		numbers = []cty.Value{cty.Zero}
	}
	first, last := numbers[0], numbers[len(numbers)-1]
	step := func(x cty.Value) cty.Value { return x.Absolute().Add(cty.NumberIntVal(1)) }
	below, above := first.Subtract(step(first)), last.Add(step(last))
	out := [][2]cty.Value{{below.Subtract(step(below)), below}, {above, above.Add(step(above))}}
	for i := 1; i < len(numbers); i++ {
		quarter := numbers[i].Subtract(numbers[i-1]).Multiply(cty.NumberFloatVal(0.25))
		out = append(out, [2]cty.Value{numbers[i-1].Add(quarter), numbers[i].Subtract(quarter)})
	}
	return out
}

// lengths lists collection lengths at and beside each constant, and 1 and 2.
func (c constants) lengths() []int {
	found := map[int]bool{1: true, 2: true}
	for _, x := range c.numbers {
		// Int64 gives its own limits for a number beyond them.
		if n, _ := x.AsBigFloat().Int64(); n > 0 && n < longText {
			found[int(n)-1], found[int(n)], found[int(n)+1] = true, true, true
		}
	}
	delete(found, 0) // an empty collection is known
	return slices.Sorted(maps.Keys(found))
}
