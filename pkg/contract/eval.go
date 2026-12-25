package contract

import (
	"maps"
	"math/big"
	"regexp"
	"slices"

	"github.com/Excoriate/tftest/pkg/diagnostic"
	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/ext/typeexpr"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"
	"github.com/zclconf/go-cty/cty/convert"
	"github.com/zclconf/go-cty/cty/function"
	"github.com/zclconf/go-cty/cty/function/stdlib"
)

const (
	varRoot        = "var"
	localRoot      = "local"
	canName        = "can"
	tryName        = "try"
	lengthName     = "length"
	lowerName      = "lower"
	upperName      = "upper"
	evalRegexAll   = "regexall"
	expressionCode = "expression"
	messageCode    = "message"
	numberCode     = "number"
	inMessage      = "in error_message, "
)

// evalTextTest compares exact text: no case folding, patterns or null arguments.
func evalTextTest(test func(text, part string) bool) function.Function {
	return function.New(&function.Spec{Params: []function.Parameter{{Name: "text", Type: cty.String}, {Name: "part", Type: cty.String}}, Type: function.StaticReturnType(cty.Bool), Impl: func(args []cty.Value, _ cty.Type) (cty.Value, error) {
		return cty.BoolVal(test(args[0].AsString(), args[1].AsString())), nil
	}})
}

// evalLength counts what the engines count: characters as a reader sees them,
// items, or an object's attributes. The type alone can settle it.
func evalLength(d doubter) function.Function {
	return function.New(&function.Spec{
		Params: []function.Parameter{{Name: "of", Type: cty.DynamicPseudoType, AllowUnknown: true, AllowDynamicType: true}},
		Type: func(args []cty.Value) (cty.Type, error) {
			ty := args[0].Type()
			if ty == cty.String || ty == cty.DynamicPseudoType || ty.IsTupleType() || ty.IsObjectType() || ty.IsCollectionType() {
				return cty.Number, nil
			}
			return cty.NilType, function.NewArgErrorf(0, "expected text or a collection")
		},
		RefineResult: func(b *cty.RefinementBuilder) *cty.RefinementBuilder {
			return b.NotNull().NumberRangeLowerBound(cty.Zero, true)
		},
		Impl: func(args []cty.Value, _ cty.Type) (cty.Value, error) {
			ty := args[0].Type()
			switch {
			case ty == cty.DynamicPseudoType:
				return cty.UnknownVal(cty.Number), nil
			case ty == cty.String && args[0].IsKnown():
				return textLength(args[0], d)
			case ty == cty.String:
				return stdlib.Strlen(args[0])
			case ty.IsTupleType():
				return cty.NumberIntVal(int64(ty.Length())), nil
			case ty.IsObjectType():
				return cty.NumberIntVal(int64(len(ty.AttributeTypes()))), nil
			}
			return args[0].Length(), nil
		},
	})
}

// evalAllAny converts the whole list first, so one item that is no boolean fails
// the call wherever it stands. A null item counts as not true. The order of unknown
// items matters: alltrue stops at the first unknown or false item, while anytrue
// looks past unknown items for a true one.
func evalAllAny(all bool) function.Function {
	return function.New(&function.Spec{
		Params: []function.Parameter{{Name: "list", Type: cty.List(cty.Bool)}},
		Type:   function.StaticReturnType(cty.Bool), RefineResult: notNull,
		Impl: func(args []cty.Value, _ cty.Type) (cty.Value, error) {
			unknown := false
			for _, item := range args[0].AsValueSlice() {
				switch {
				case !item.IsKnown() && all:
					return cty.UnknownVal(cty.Bool), nil
				case !item.IsKnown():
					unknown = true
				case item.IsNull() && all:
					return cty.False, nil
				case item.IsNull():
				case item.True() != all:
					return cty.BoolVal(!all), nil
				}
			}
			if unknown {
				return cty.UnknownVal(cty.Bool), nil
			}
			return cty.BoolVal(all), nil
		},
	})
}

// evalContains leaves a null item open. Terraform before 1.16 and OpenTofu before 1.13
// refuse one, and later versions look for it in the list.
func evalContains(f function.Function, d doubter) function.Function {
	return function.New(&function.Spec{
		Params: []function.Parameter{
			{Name: "list", Type: cty.DynamicPseudoType, AllowUnknown: true},
			{Name: "item", Type: cty.DynamicPseudoType, AllowUnknown: true, AllowDynamicType: true, AllowNull: true},
		},
		Type: func(args []cty.Value) (cty.Type, error) {
			if args[1].IsNull() {
				return cty.Bool, nil
			}
			return f.ReturnTypeForValues(args)
		},
		Impl: func(args []cty.Value, _ cty.Type) (cty.Value, error) {
			if ty := args[0].Type(); args[1].IsNull() && (ty.IsListType() || ty.IsSetType() || ty.IsTupleType()) {
				return d(nullItemDoubt)
			}
			return f.Call(args)
		},
	})
}

const enginesDiffer = "&& or || meets a null or failed operand, which versions before Terraform 1.12 and OpenTofu 1.10 refuse"

func isDecided(x cty.Value) bool {
	return x != cty.NilVal && x.IsKnown() && !x.IsNull() && x.Type() == cty.Bool
}

// patternProblem returns the first invalid pattern, or else the last undecided one.
func patternProblem(v *Variable) *diagnostic.Result {
	var unresolved *diagnostic.Result
	for _, r := range Patterns(v) {
		if r.Status == diagnostic.Error {
			return &r
		}
		if r.Status == diagnostic.Unknown {
			unresolved = &r
		}
	}
	return unresolved
}

const (
	maxNumberLength = 10_000 // characters in one number
	numberRange     = "a number outside the supported range: 1e-1000 to 1e1000, at most 10000 characters"
)

// numberText matches what converts to a number.
var numberText = regexp.MustCompile(`^[-+]?(\d+\.?\d*|\.\d+)([eE][-+]?\d+)?$`)

// outOfRange reports a number that takes seconds or never finishes: comparing or
// printing one writes out every decimal place. The engines stall on them too.
func outOfRange(f *big.Float) bool {
	size := new(big.Float).Abs(f)
	return size.Sign() != 0 && (size.Cmp(largestNumber) > 0 || size.Cmp(smallestNumber) < 0)
}

var largestNumber, smallestNumber = mustNumber("1e1000"), mustNumber("1e-1000")

func mustNumber(s string) *big.Float { return cty.MustParseNumberVal(s).AsBigFloat() }

func textOutOfRange(s string) bool {
	if !numberText.MatchString(s) {
		return false
	}
	if len(s) > maxNumberLength {
		return true
	}
	f, _, err := big.ParseFloat(s, 10, 512, big.ToNearestEven)
	return NumberVanishes(s) || err == nil && outOfRange(f)
}

// incalculable reports an operand of a calculation that is such a number or spells one.
// 1/0 is a legal limit, and quick to compare with.
func incalculable(operand cty.Value) bool {
	return valueOutOfRange(operand, cty.Number) && (operand.Type() == cty.String || (operand.Type() == cty.Number && finite(operand)))
}

// valueOutOfRange looks for such a number in a value that is about to become ty.
// Text counts only at a place where the type has a number.
func valueOutOfRange(value cty.Value, ty cty.Type) bool {
	if value == cty.NilVal || !value.IsKnown() || value.IsNull() || value.IsMarked() {
		return false
	}
	switch {
	case value.Type() == cty.Number:
		return outOfRange(value.AsBigFloat())
	case value.Type() == cty.String:
		return ty == cty.Number && textOutOfRange(value.AsString())
	case value.CanIterateElements():
		at := 0
		for it := value.ElementIterator(); it.Next(); at++ {
			if key, item := it.Element(); valueOutOfRange(item, itemType(ty, key, at)) {
				return true
			}
		}
	}
	return false
}

// itemType is the type that a value has at one of its places once it becomes ty:
// under a key, or in a list, tuple or set as the item at a position. It is NilType
// when ty has no such place.
func itemType(ty cty.Type, key cty.Value, at int) cty.Type {
	switch {
	case ty == cty.NilType:
	case ty.IsCollectionType():
		return ty.ElementType()
	case ty.IsTupleType() && at < ty.Length():
		return ty.TupleElementType(at)
	case ty.IsObjectType() && key.Type() == cty.String && ty.HasAttribute(key.AsString()):
		return ty.AttributeType(key.AsString())
	}
	return cty.NilType
}

func attributeDefaultsOutOfRange(d *typeexpr.Defaults) bool {
	if d == nil {
		return false
	}
	for name, v := range d.DefaultValues {
		if valueOutOfRange(v, itemType(d.Type, cty.StringVal(name), 0)) {
			return true
		}
	}
	return slices.ContainsFunc(slices.Collect(maps.Values(d.Children)), attributeDefaultsOutOfRange)
}

// onExit visits a node after everything in it.
type onExit func(hclsyntax.Node)

func (onExit) Enter(hclsyntax.Node) hcl.Diagnostics { return nil }
func (f onExit) Exit(n hclsyntax.Node) hcl.Diagnostics {
	f(n)
	return nil
}

// extreme finds such a number in a block or expression: one written as a number, or
// one that a calculation with constants meets. Text counts only as the operand of such
// a calculation; in a for, the operators of l say whether one gets it.
//
// An operand is evaluated after everything inside it, and not once a number is found. So a caller that finds none can evaluate the constants of the node.
func (l *logic) extreme(node hclsyntax.Node) (at hcl.Range, found bool) {
	operand := func(e hclsyntax.Expression) {
		if found {
			return
		}
		if v, ds := e.Value(nil); !ds.HasErrors() && incalculable(v) {
			at, found = e.Range(), true
		}
	}
	_ = hclsyntax.Walk(node, onExit(func(n hclsyntax.Node) {
		if found {
			return
		}
		switch n := n.(type) {
		case *hclsyntax.LiteralValueExpr:
			at, found = n.SrcRange, valueOutOfRange(n.Val, cty.NilType)
		case *hclsyntax.BinaryOpExpr:
			if slices.Contains(numericOperations, n.Op) {
				operand(n.LHS)
				operand(n.RHS)
			}
		case *hclsyntax.UnaryOpExpr:
			if slices.Contains(numericOperations, n.Op) {
				operand(n.Val)
			}
		case *hclsyntax.ForExpr: // an operand can depend on a name that the for binds
			l.doubt = ""
			_, _ = l.current.replace(n).Value(nil) // only the doubt matters
			at, found = n.Range(), l.doubt == numberDoubt
		}
	}))
	return at, found
}

func convertValue(v *Variable, value cty.Value) cty.Value {
	if value == cty.NilVal || !value.IsWhollyKnown() || value.ContainsMarked() || valueOutOfRange(value, v.Type) {
		return cty.NilVal
	}
	if value.IsNull() && !v.Nullable {
		if v.Default == cty.NilVal {
			return cty.NilVal
		}
		value = v.Default
	}
	if v.defaults != nil && !value.IsNull() {
		value = v.defaults.Apply(value)
	}
	if v.Type != cty.DynamicPseudoType && v.Type != cty.NilType {
		var err error
		value, err = convert.Convert(value, v.Type)
		if err != nil {
			return cty.NilVal
		}
	}
	return value
}

// Lint checks patterns and checks declared defaults against validation rules. A
// cycle or an undeclared name comes first, also in a module without a default.
func Lint(m *Module) []diagnostic.Result {
	if m == nil {
		return nil
	}
	e := newEvaluator(m)
	out := e.flaws()
	if e.incomplete() {
		return out
	}
	for _, name := range slices.Sorted(maps.Keys(m.Variables)) {
		v := m.Variables[name]
		out = append(out, emptyMessages(v)...)
		patterns := Patterns(v)
		out = append(out, patterns...)
		if e.flaw != nil || (len(patterns) > 0 && diagnostic.ExitCode(patterns) != 0) {
			continue
		}
		for _, rule := range v.Rules {
			if _, why := evalReady(rule, m); why != "" {
				out = append(out, issue(diagnostic.Unknown, expressionCode, name, undecided+why, rule.Range))
			}
		}
		if v.Default != cty.NilVal && len(v.Rules) > 0 {
			r, _ := e.evaluate(Case{Variable: name, Value: v.Default, Accept: true})
			r.Subject = name + " default"
			out = append(out, r)
		}
	}
	return out
}
