package contract

import (
	"maps"
	"reflect"
	"slices"
	"strings"

	"github.com/Excoriate/tftest/pkg/diagnostic"
	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"
	"github.com/zclconf/go-cty/cty/function"
)

const undecided = "Undecided: "

// incomplete names the first variable or local that a Go caller left without something
// an engine needs. Every exported function asks before it reads an expression, because
// this package reads one by the types of the HCL syntax: it would overlook a call
// inside any other type, and cannot visit a part that is missing.
func (m *Module) incomplete() *diagnostic.Result {
	if m == nil {
		return nil
	}
	for _, name := range slices.Sorted(maps.Keys(m.Variables)) {
		if v := m.Variables[name]; !v.complete() {
			return incomplete(name)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(m.Locals)) {
		if !complete(m.Locals[name]) {
			return incomplete(localNode(name))
		}
	}
	return nil
}

func incomplete(name string) *diagnostic.Result {
	r := issue(diagnostic.Unknown, "module", name, undecided+"the declaration of "+name+" is missing, or a part of its expressions is missing or not HCL syntax", hcl.Range{})
	return &r
}

func (v *Variable) complete() bool {
	return v != nil && !slices.ContainsFunc(v.Rules, func(r Rule) bool { return !complete(r.Condition) || !complete(r.Message) })
}

func complete(expr hclsyntax.Expression) bool { return completeSyntax(reflect.ValueOf(&expr).Elem()) }

var syntaxPackage = reflect.TypeFor[hclsyntax.LiteralValueExpr]().PkgPath()

func completeSyntax(v reflect.Value) bool {
	switch x := v.Interface().(type) {
	case hcl.Range:
		return true
	case hcl.Traversal:
		return len(x) > 0
	case cty.Value:
		return x != cty.NilVal
	case *hclsyntax.Operation:
		return x != nil
	}
	switch v.Kind() {
	case reflect.Interface:
		if v.IsNil() {
			return false
		}
		ty := v.Elem().Type()
		return ty.Kind() == reflect.Pointer && ty.Elem().PkgPath() == syntaxPackage && completeSyntax(v.Elem())
	case reflect.Pointer:
		return !v.IsNil() && completeSyntax(v.Elem())
	case reflect.Slice:
		for i := range v.Len() {
			if !completeSyntax(v.Index(i)) {
				return false
			}
		}
	case reflect.Struct:
		_, isFor := v.Interface().(hclsyntax.ForExpr)
		for i := range v.NumField() {
			field := v.Type().Field(i)
			optional := isFor && (field.Name == "KeyExpr" || field.Name == "CondExpr") && v.Field(i).IsNil()
			if field.IsExported() && !optional && !completeSyntax(v.Field(i)) {
				return false
			}
		}
	}
	return true
}

// evalReady is the readiness gate for one rule. It returns the result code of
// the blocked part and what blocks it, or two empty strings.
func evalReady(rule Rule, m *Module) (code, why string) {
	if why := blocker(rule.Condition, m, nil); why != "" {
		return expressionCode, why
	}
	if why := blocker(rule.Message, m, nil); why != "" {
		return messageCode, inMessage + why
	}
	return "", ""
}

// blocker names the function or reference that stops offline evaluation, or
// returns "" when nothing does. Without a context it checks only what the source
// says: can and try would otherwise swallow the failure. With a context it also
// finds references that have no value in this case.
// It uses names from the module's source, never values or text from HCL errors.
func blocker(expr hclsyntax.Expression, m *Module, ctx *hcl.EvalContext) string {
	return findBlocker(expr, m, ctx, callBlocker, map[string]string{})
}

// blockerState says what a blocked part means for the parts around it. Held: an
// engine only fails there, as with a malformed pattern, and evaluating it says so.
// Open: no engine accepts the reference, not even inside try. Limited is the rest.
func blockerState(expr hclsyntax.Expression, m *Module) state {
	if expr != nil && slices.ContainsFunc(expr.Variables(), neverValid) {
		return open
	}
	if findBlocker(expr, m, nil, unsupportedCall, map[string]string{}) != "" {
		return limited
	}
	return held
}

// neverValid reports a reference that a rule or local cannot have in any module.
func neverValid(tr hcl.Traversal) bool {
	if len(tr) < 2 {
		return true
	}
	_, named := tr[1].(hcl.TraverseAttr)
	switch tr.RootName() {
	case varRoot, localRoot:
		return !named
	case "each", metaCount, "self":
		return true
	}
	return false
}

func findBlocker(expr hclsyntax.Expression, m *Module, ctx *hcl.EvalContext, check func(*hclsyntax.FunctionCallExpr) string, locals map[string]string) string {
	if expr == nil {
		return "the expression is missing"
	}
	why := ""
	_ = hclsyntax.VisitAll(expr, func(n hclsyntax.Node) hcl.Diagnostics {
		if call, ok := n.(*hclsyntax.FunctionCallExpr); ok && why == "" {
			why = check(call)
		}
		return nil
	})
	if why != "" {
		return why
	}
	for _, tr := range expr.Variables() {
		if why := referenceBlocker(tr, m, ctx, check, locals); why != "" {
			return why
		}
	}
	return ""
}

// callBlocker also names a call that every engine fails.
func callBlocker(call *hclsyntax.FunctionCallExpr) string {
	if why := unsupportedCall(call); why != "" {
		return why
	}
	f := evalFunctions[call.Name]
	switch {
	case (call.Name == tryName && len(call.Args) == 0) || len(call.Args) < len(f.Params()) || (f.VarParam() == nil && len(call.Args) != len(f.Params())):
		return "function " + call.Name + " has the wrong number of arguments"
	case call.Name == regexName || call.Name == evalRegexAll:
		return patternBlocker(call, f)
	}
	return ""
}

func unsupportedCall(call *hclsyntax.FunctionCallExpr) string {
	_, exists := evalFunctions[call.Name]
	switch {
	case !exists:
		return "function " + call.Name + " is not supported offline"
	case call.ExpandFinal:
		return "function " + call.Name + " is not supported offline with expanded arguments"
	case (call.Name == regexName || call.Name == evalRegexAll) && len(call.Args) == 2:
		if _, constant := constantPattern(call.Args[0]); !constant {
			return "function " + call.Name + " needs a constant pattern"
		}
	}
	return ""
}

// patternBlocker allows only statically known patterns, even under can and try.
func patternBlocker(call *hclsyntax.FunctionCallExpr, f function.Function) string {
	p, _ := constantPattern(call.Args[0])
	if p == cty.NilVal {
		return "function " + call.Name + " needs a constant pattern"
	}
	if _, err := f.ReturnTypeForValues([]cty.Value{p, cty.UnknownVal(cty.String)}); err != nil {
		return "function " + call.Name + " has an invalid pattern"
	}
	return ""
}

func referenceBlocker(tr hcl.Traversal, m *Module, ctx *hcl.EvalContext, check func(*hclsyntax.FunctionCallExpr) string, locals map[string]string) string {
	root := tr.RootName()
	unsupported := "reference " + referenceName(tr) + " is not supported offline"
	if len(tr) < 2 || (root != varRoot && root != localRoot) {
		return unsupported
	}
	attr, ok := tr[1].(hcl.TraverseAttr)
	if !ok {
		return unsupported
	}
	name := root + "." + attr.Name
	valueless := ctx != nil && !contextKnows(ctx, root, attr.Name)
	if root == varRoot {
		switch {
		case m.Variables[attr.Name] == nil:
			return name + " is not declared"
		case valueless:
			return name + " has no value"
		}
		return ""
	}
	e, exists := m.Locals[attr.Name]
	if !exists {
		return name + " is not declared"
	}
	why, checked := locals[attr.Name]
	if !checked {
		locals[attr.Name] = name + " refers to itself"
		why = findBlocker(e, m, ctx, check, locals)
		locals[attr.Name] = why
	}
	if why == "" && valueless {
		return name + " could not be computed"
	}
	return why
}

func contextKnows(ctx *hcl.EvalContext, root, name string) bool {
	object := ctx.Variables[root]
	return object.Type().HasAttribute(name) && object.GetAttr(name).IsKnown()
}

// referenceName keeps attribute names and drops indexes, which can hold literals.
func referenceName(tr hcl.Traversal) string {
	parts := []string{tr.RootName()}
	for _, step := range tr[1:] {
		attr, ok := step.(hcl.TraverseAttr)
		if !ok {
			break
		}
		parts = append(parts, attr.Name)
	}
	return strings.Join(parts, ".")
}

const thisCase = " for this case"

// failure explains why a supported expression still gave no usable result. The
// text of an HCL error can quote values, so only the names it points at are used.
func failure(expr hclsyntax.Expression, m *Module, ctx *hcl.EvalContext, diags hcl.Diagnostics) string {
	for _, d := range diags {
		if d.Severity != hcl.DiagError {
			continue
		}
		if call, ok := hcl.DiagnosticExtra[hclsyntax.FunctionCallDiagExtra](d); ok && call.CalledFunctionName() != "" {
			return "function " + call.CalledFunctionName() + " failed" + thisCase
		}
		at := d.Expression
		if op, ok := at.(*hclsyntax.BinaryOpExpr); ok { // numeric says which operand it could not use
			switch {
			case strings.Contains(d.Detail, "operation: "+operandNames[0]):
				at = op.LHS
			case strings.Contains(d.Detail, "operation: "+operandNames[1]):
				at = op.RHS
			}
		}
		if at != nil {
			if refs := at.Variables(); len(refs) == 1 {
				return "evaluation failed at " + referenceName(refs[0])
			}
		}
		return "evaluation failed" + thisCase
	}
	if why := blocker(expr, m, ctx); why != "" {
		return why
	}
	return "the result has the wrong type or is null"
}

// hiddenReference finds a sensitive or ephemeral variable that an expression
// refers to, directly or through locals, and says which it is. Terraform and OpenTofu refuse a run that would show one in an
// error message. A reference is enough, so an expression that hides it also counts.
func hiddenReference(expr hclsyntax.Expression, m *Module, seen map[string]bool) string {
	for _, tr := range expr.Variables() {
		if len(tr) < 2 {
			continue
		}
		attr, ok := tr[1].(hcl.TraverseAttr)
		if !ok {
			continue
		}
		switch tr.RootName() {
		case varRoot:
			v := m.Variables[attr.Name]
			switch {
			case v == nil:
			case v.sensitive:
				return varRoot + "." + attr.Name + " is sensitive"
			case v.ephemeral:
				return varRoot + "." + attr.Name + " is ephemeral"
			}
		case localRoot:
			e := m.Locals[attr.Name]
			if e == nil || seen[attr.Name] {
				continue
			}
			seen[attr.Name] = true
			if found := hiddenReference(e, m, seen); found != "" {
				return found
			}
		}
	}
	return ""
}
