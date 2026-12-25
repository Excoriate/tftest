package contract

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/ext/tryfunc"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"
	"github.com/zclconf/go-cty/cty/convert"
	"github.com/zclconf/go-cty/cty/function"
	"github.com/zclconf/go-cty/cty/function/stdlib"
)

// logic holds the functions and operators of an engine, for known and for unknown
// arguments, except for doubts. A doubt is a call or operation that this package
// evaluates, but not for these arguments: engines answer differently from version to
// version, take very long, or leave the answer to luck.
//
// A doubt is an error here, and the first one is noted. Until then the evaluation is
// the engine's own, so an answer without a note is the engine's. After a note there
// is an answer only where no result of the doubt could change it; see run.
//
// A logic is not safe for concurrent use.
type logic struct {
	functions map[string]function.Function
	current   operations
	earlier   operations // && and || as before Terraform 1.12 and OpenTofu 1.10
	doubt     string     // why, of the first doubt since the caller cleared it
	compared  *constants // collects what comparisons meet, when it is set
}

// doubter notes a doubt and returns the error that stands for it.
type doubter func(why string) (cty.Value, error)

func (l *logic) meet(why string) (cty.Value, error) {
	if l.doubt == "" {
		l.doubt = why
	}
	return cty.NilVal, errors.New(why)
}

const (
	caseDoubt       = "the upper or lower case of a letter depends on the Unicode version of the engine"
	patternDoubt    = "what the pattern matches depends on the Unicode version of the engine"
	lengthDoubt     = "the length of a text depends on the Unicode version of the engine"
	nullItemDoubt   = "function contains got a null, which Terraform before 1.16 and OpenTofu before 1.13 refuse"
	numberDoubt     = "a calculation meets " + numberRange
	comparisonDoubt = "comparing a value that is partly unknown can end either way"
)

func newLogic() *logic {
	l := &logic{}
	// testdata records how the engines answer: functions_test.go for known arguments,
	// computed/functions.tsv for what they know about an unknown result. They do not
	// know that strcontains, can and try give a value. docs/reference.md lists the set.
	l.functions = map[string]function.Function{
		"contains": evalContains(l.watched(stdlib.ContainsFunc, true), l.meet), lengthName: evalLength(l.meet), regexName: evalPattern(stdlib.RegexFunc, l.meet), evalRegexAll: evalPattern(stdlib.RegexAllFunc, l.meet),
		alltrueName: evalAllAny(true), anytrueName: evalAllAny(false), canName: tryfunc.CanFunc, tryName: tryfunc.TryFunc,
		lowerName: evalCase(stdlib.LowerFunc, l.meet), upperName: evalCase(stdlib.UpperFunc, l.meet), "trimspace": neverNull(stdlib.TrimSpaceFunc),
		"join": stdlib.JoinFunc, "split": stdlib.SplitFunc, "keys": stdlib.KeysFunc, "values": stdlib.ValuesFunc,
		startsWith: l.startsWith(), "endswith": neverNull(evalTextTest(strings.HasSuffix)), "strcontains": evalTextTest(strings.Contains),
	}
	operationsWith := func() operations {
		out := operations{
			hclsyntax.OpEqual:    {Impl: l.watched(stdlib.EqualFunc, false), Type: cty.Bool},
			hclsyntax.OpNotEqual: {Impl: l.watched(stdlib.NotEqualFunc, false), Type: cty.Bool},
		}
		for _, op := range numericOperations {
			impl := op.Impl
			if op.Type == cty.Bool {
				impl = l.watched(impl, false)
			}
			out[op] = &hclsyntax.Operation{Impl: numeric(impl, op.Type, l.meet), Type: op.Type}
		}
		return out
	}
	l.current, l.earlier = operationsWith(), operationsWith()
	l.earlier[hclsyntax.OpLogicalAnd] = &hclsyntax.Operation{Impl: strictLogic(stdlib.AndFunc), Type: cty.Bool}
	l.earlier[hclsyntax.OpLogicalOr] = &hclsyntax.Operation{Impl: strictLogic(stdlib.OrFunc), Type: cty.Bool}
	return l
}

// evalFunctions gives the names and parameters of the functions. A call would share
// its note of a doubt.
var evalFunctions = newLogic().functions

// numericOperations are those that convert text to a number.
var numericOperations = []*hclsyntax.Operation{
	hclsyntax.OpGreaterThan, hclsyntax.OpGreaterThanOrEqual, hclsyntax.OpLessThan, hclsyntax.OpLessThanOrEqual,
	hclsyntax.OpAdd, hclsyntax.OpSubtract, hclsyntax.OpMultiply, hclsyntax.OpDivide, hclsyntax.OpModulo, hclsyntax.OpNegate,
}

type operations map[*hclsyntax.Operation]*hclsyntax.Operation

// numeric looks at the operands before they become numbers. HCL would convert them
// first, which hides where a number came from. The conversion belongs to the type of
// the call: an operand of the wrong type fails while any value is still unknown.
func numeric(impl function.Function, result cty.Type, d doubter) function.Function {
	params := slices.Clone(impl.Params())
	for i := range params {
		params[i].Type, params[i].AllowDynamicType = cty.DynamicPseudoType, true
	}
	numbers := func(args []cty.Value) ([]cty.Value, error) {
		out := make([]cty.Value, len(args))
		for i, arg := range args {
			if incalculable(arg) {
				_, err := d(numberDoubt)
				return nil, err
			}
			number, err := convert.Convert(arg, cty.Number)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", operandNames[i], err)
			}
			out[i] = number
		}
		return out, nil
	}
	return function.New(&function.Spec{
		Params: params, RefineResult: notNull,
		Type: func(args []cty.Value) (cty.Type, error) {
			_, err := numbers(args)
			return result, err
		},
		Impl: func(args []cty.Value, _ cty.Type) (cty.Value, error) {
			operands, err := numbers(args)
			if err != nil {
				return cty.NilVal, err
			}
			return impl.Call(operands)
		},
	})
}

var operandNames = [2]string{"left operand", "right operand"}

// strictLogic gives no answer without both operands. The library's own can settle
// beside one that is unknown.
func strictLogic(f function.Function) function.Function {
	return function.New(&function.Spec{
		Params: []function.Parameter{{Name: "a", Type: cty.Bool}, {Name: "b", Type: cty.Bool}},
		Type:   function.StaticReturnType(cty.Bool), RefineResult: notNull,
		Impl: func(args []cty.Value, _ cty.Type) (cty.Value, error) { return f.Call(args) },
	})
}

// neverNull makes an unknown result of f say that it is not null.
func neverNull(f function.Function) function.Function {
	return function.New(&function.Spec{
		Params: f.Params(), VarParam: f.VarParam(),
		Type: f.ReturnTypeForValues, RefineResult: notNull,
		Impl: func(args []cty.Value, _ cty.Type) (cty.Value, error) { return f.Call(args) },
	})
}

func notNull(b *cty.RefinementBuilder) *cty.RefinementBuilder { return b.NotNull() }

// watched wraps a comparison, or contains, which compares each item of a with b.
func (l *logic) watched(f function.Function, items bool) function.Function {
	return function.New(&function.Spec{
		Params: f.Params(),
		Type:   function.StaticReturnType(cty.Bool), RefineResult: notNull,
		Impl: func(args []cty.Value, _ cty.Type) (cty.Value, error) {
			a, b := args[0], args[1]
			l.record(a, b)
			luck := !items && compare(a, b) == byLuck
			if items && a.CanIterateElements() {
				for it := a.ElementIterator(); it.Next(); {
					_, item := it.Element()
					luck = luck || compare(item, b) == byLuck
				}
			}
			if luck {
				return l.meet(comparisonDoubt)
			}
			return f.Call(args)
		},
	})
}

// match is how far two values are known to be equal.
type match int

const (
	matches match = iota
	mayMatch
	differs
	byLuck // mayMatch in one plan and differs in the next
)

// compare does what cty does, except for the order of object attributes and map
// items. cty visits those in random order and stops at the first that is unknown or
// different, so the answer is a matter of luck where it has both kinds.
func compare(a, b cty.Value) match {
	known := func(same bool) match {
		if same {
			return matches
		}
		return differs
	}
	switch {
	case !a.IsKnown() || !b.IsKnown():
		return mayMatch
	case a.IsNull() || b.IsNull():
		return known(a.IsNull() && b.IsNull())
	case a.Type().HasDynamicTypes() || b.Type().HasDynamicTypes():
		return mayMatch // whatever cty makes of the types, it does before it visits an item
	case !a.Type().Equals(b.Type()):
		return differs
	case a.Type().IsSetType() || !a.CanIterateElements():
		return known(a.RawEquals(b))
	case a.LengthInt() != b.LengthInt():
		return differs
	}
	named := a.Type().IsObjectType() || a.Type().IsMapType()
	others := map[string]cty.Value{}
	for it := b.ElementIterator(); it.Next(); {
		key, item := it.Element()
		others[key.GoString()] = item
	}
	out := matches
	for it := a.ElementIterator(); it.Next(); {
		key, item := it.Element()
		found := differs
		if other, exists := others[key.GoString()]; exists {
			found = compare(item, other)
		}
		switch {
		case found == matches:
		case !named || found == byLuck:
			return found
		case out != matches && out != found:
			return byLuck
		default:
			out = found
		}
	}
	return out
}

func (l *logic) record(operands ...cty.Value) {
	if l.compared == nil {
		return
	}
	for _, x := range operands {
		l.compared.add(x)
	}
}

func (l *logic) startsWith() function.Function {
	return function.New(&function.Spec{
		Params: []function.Parameter{{Name: "text", Type: cty.String, AllowUnknown: true}, {Name: "part", Type: cty.String}},
		Type:   function.StaticReturnType(cty.Bool), RefineResult: notNull,
		Impl: func(args []cty.Value, _ cty.Type) (cty.Value, error) {
			l.record(args[1])
			part := args[1].AsString()
			if args[0].IsKnown() {
				return cty.BoolVal(strings.HasPrefix(args[0].AsString(), part)), nil
			}
			start := args[0].Range().StringPrefix()
			if strings.HasPrefix(start, part) {
				return cty.True, nil
			}
			if len(start) >= len(part) {
				return cty.False, nil
			}
			return cty.UnknownVal(cty.Bool), nil
		},
	})
}

// replace returns an expression with other operators. It shares every part without
// one, and returns expr itself when there is none.
func (ops operations) replace(expr hclsyntax.Expression) hclsyntax.Expression {
	out, changed := ops.syntax(reflect.ValueOf(expr))
	if !changed {
		return expr
	}
	return out.Interface().(hclsyntax.Expression)
}

func (ops operations) syntax(v reflect.Value) (reflect.Value, bool) {
	if !v.IsValid() {
		return v, false
	}
	switch x := v.Interface().(type) {
	case hcl.Range, hcl.Traversal, cty.Value:
		return v, false
	case *hclsyntax.Operation:
		other, found := ops[x]
		return reflect.ValueOf(other), found
	}
	switch v.Kind() {
	case reflect.Interface, reflect.Pointer:
		if v.IsNil() {
			return v, false
		}
		inner, changed := ops.syntax(v.Elem())
		if !changed || v.Kind() == reflect.Interface {
			return inner, changed
		}
		out := reflect.New(v.Type().Elem())
		out.Elem().Set(inner)
		return out, true
	case reflect.Slice, reflect.Struct:
		size, item := v.Len, v.Index
		if v.Kind() == reflect.Struct {
			size, item = v.NumField, v.Field
		}
		out, changed := v, false
		for i := range size() {
			if v.Kind() == reflect.Struct && !v.Type().Field(i).IsExported() {
				continue
			}
			next, replaced := ops.syntax(item(i))
			if !replaced {
				continue
			}
			if !changed {
				out, changed = reflect.New(v.Type()).Elem(), true
				if v.Kind() == reflect.Slice {
					out.Set(reflect.AppendSlice(reflect.MakeSlice(v.Type(), 0, v.Len()), v))
				} else {
					out.Set(v)
				}
			}
			if v.Kind() == reflect.Slice {
				out.Index(i).Set(next)
			} else {
				out.Field(i).Set(next)
			}
		}
		return out, changed
	}
	return v, false
}

func isLogic(n hclsyntax.Node) (*hclsyntax.BinaryOpExpr, bool) {
	op, ok := n.(*hclsyntax.BinaryOpExpr)
	return op, ok && (op.Op == hclsyntax.OpLogicalAnd || op.Op == hclsyntax.OpLogicalOr)
}

func hasLogic(expr hclsyntax.Expression) bool {
	return containsNode(expr, func(n hclsyntax.Node) bool {
		_, ok := isLogic(n)
		return ok
	})
}

func containsNode(expr hclsyntax.Expression, test func(hclsyntax.Node) bool) bool {
	found := false
	_ = hclsyntax.VisitAll(expr, func(n hclsyntax.Node) hcl.Diagnostics {
		found = found || test(n)
		return nil
	})
	return found
}

// losesErrors reports that an error inside an expression could leave another answer
// than the value it stands for. In any other expression an error is the answer, with
// two exceptions, where the value cannot matter:
//
//   - && and || drop an operand beside one that settles them. They still refuse one
//     that is no boolean, so it has to be one by its form.
//   - A conditional drops the branch it does not take. That branch still takes part in
//     the type of the result: (true ? 1 : upper(var.x)) is "1". So both need to have
//     the same primitive type by their form.
//
// A part that calculates nothing has no doubt to lose.
func losesErrors(expr hclsyntax.Expression) bool {
	calculates := func(n hclsyntax.Node) bool {
		switch n.(type) {
		case *hclsyntax.FunctionCallExpr, *hclsyntax.BinaryOpExpr, *hclsyntax.UnaryOpExpr:
			return true
		}
		return false
	}
	return containsNode(expr, func(n hclsyntax.Node) bool {
		if op, ok := isLogic(n); ok {
			return (kindOf(op.LHS) != cty.Bool && containsNode(op.LHS, calculates)) || (kindOf(op.RHS) != cty.Bool && containsNode(op.RHS, calculates))
		}
		switch n := n.(type) {
		case *hclsyntax.FunctionCallExpr:
			return n.Name == canName || n.Name == tryName
		case *hclsyntax.ConditionalExpr:
			return kindOf(n) == cty.NilType && (containsNode(n.TrueResult, calculates) || containsNode(n.FalseResult, calculates))
		}
		return false
	})
}

// kindOf is the primitive type that an expression has by its form, whatever its
// operands are, or NilType.
func kindOf(expr hclsyntax.Expression) cty.Type {
	switch e := expr.(type) {
	case *hclsyntax.ParenthesesExpr:
		return kindOf(e.Expression)
	case *hclsyntax.LiteralValueExpr:
		if e.Val.Type().IsPrimitiveType() {
			return e.Val.Type()
		}
	case *hclsyntax.TemplateExpr:
		return cty.String
	case *hclsyntax.BinaryOpExpr:
		return e.Op.Type
	case *hclsyntax.UnaryOpExpr:
		return e.Op.Type
	case *hclsyntax.ConditionalExpr:
		if kind := kindOf(e.TrueResult); kind == kindOf(e.FalseResult) {
			return kind
		}
	case *hclsyntax.FunctionCallExpr:
		switch e.Name {
		case "contains", alltrueName, anytrueName, startsWith, "endswith", "strcontains":
			return cty.Bool
		case lengthName:
			return cty.Number
		case lowerName, upperName, "trimspace", "join":
			return cty.String
		}
	}
	return cty.NilType
}

// run evaluates an expression with these operators. Doubt says why the answer is
// open, or is empty. A result that is still unknown says nothing about how it could
// have failed, so a doubt leaves that open as well.
func (l *logic) run(expr hclsyntax.Expression, loses bool, scope map[string]cty.Value) (value cty.Value, diags hcl.Diagnostics, doubt string) {
	l.doubt = ""
	value, diags = expr.Value(&hcl.EvalContext{Functions: l.functions, Variables: scope})
	if l.doubt != "" && (loses || diags.HasErrors() || value == cty.NilVal || !value.IsWhollyKnown()) {
		return cty.DynamicVal, nil, l.doubt
	}
	return value, diags, ""
}

// family says which engines a walk stands for.
type family int

const (
	currentEngines family = iota
	earlierEngines
	allEngines // open where the two differ
)

// settle evaluates a part. Doubt says why the answer is open, or is empty.
func (l *logic) settle(p *part, scope map[string]cty.Value, engines family) (value cty.Value, diags hcl.Diagnostics, doubt string) {
	if p.current == nil {
		p.current, p.loses, p.logic = l.current.replace(p.expr), losesErrors(p.expr), hasLogic(p.expr)
		if p.earlier = p.current; p.logic {
			p.earlier = l.earlier.replace(p.expr)
		}
	}
	if engines == earlierEngines {
		return l.run(p.earlier, p.loses, scope)
	}
	value, diags, doubt = l.run(p.current, p.loses, scope)
	if engines == allEngines && doubt == "" && p.logic {
		if other, otherDiags, met := l.run(p.earlier, p.loses, scope); met != "" || !sameAnswer(value, diags, other, otherDiags) {
			return cty.DynamicVal, nil, enginesDiffer
		}
	}
	return value, diags, doubt
}

func sameAnswer(a cty.Value, aDiags hcl.Diagnostics, b cty.Value, bDiags hcl.Diagnostics) bool {
	if aDiags.HasErrors() || bDiags.HasErrors() {
		return aDiags.HasErrors() == bDiags.HasErrors()
	}
	return a != cty.NilVal && b != cty.NilVal && a.RawEquals(b)
}
