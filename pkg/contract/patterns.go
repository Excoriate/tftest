package contract

import (
	"strings"

	"github.com/Excoriate/tftest/pkg/diagnostic"
	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"
	"github.com/zclconf/go-cty/cty/function/stdlib"
)

const regexName = "regex"

// Patterns checks every regex call, including calls nested in other expressions.
func Patterns(v *Variable) []diagnostic.Result {
	var out []diagnostic.Result
	for _, rule := range v.Rules {
		if rule.Condition == nil {
			continue
		}
		_ = hclsyntax.VisitAll(rule.Condition, func(n hclsyntax.Node) hcl.Diagnostics {
			call, ok := n.(*hclsyntax.FunctionCallExpr)
			if !ok || (call.Name != regexName && call.Name != "regexall") {
				return nil
			}
			add := func(s diagnostic.Status, msg string, r hcl.Range) {
				out = append(out, issue(s, "pattern", v.Name, msg, r))
			}
			if call.ExpandFinal {
				add(diagnostic.Unknown, "Expanded regex arguments cannot be checked statically", call.Range())
				return nil
			}
			if len(call.Args) != 2 {
				add(diagnostic.Error, "Regex requires exactly two arguments", call.Range())
				return nil
			}
			expr := call.Args[0]
			value, ds := expr.Value(nil)
			if ds.HasErrors() || !value.IsKnown() {
				add(diagnostic.Unknown, "Regex pattern is not a constant", expr.Range())
				return nil
			}
			if value.IsNull() || value.Type() != cty.String {
				add(diagnostic.Error, "Regex pattern must be a string", expr.Range())
				return nil
			}
			fn := stdlib.RegexFunc
			if call.Name == "regexall" {
				fn = stdlib.RegexAllFunc
			}
			if _, err := fn.ReturnTypeForValues([]cty.Value{value, cty.UnknownVal(cty.String)}); err != nil {
				msg := "Invalid regex pattern"
				// cty appends the offending expression. Report only fixed reasons.
				switch {
				case strings.Contains(err.Error(), "cannot mix both named and unnamed"):
					msg += ": mixed capture groups"
				case strings.HasPrefix(err.Error(), "invalid regexp pattern: missing closing ]"):
					msg += ": missing closing ]"
				case strings.HasPrefix(err.Error(), "invalid regexp pattern: missing closing )"):
					msg += ": missing closing )"
				}
				add(diagnostic.Error, msg, expr.Range())
			} else {
				add(diagnostic.Pass, "Valid regex pattern", expr.Range())
			}
			return nil
		})
	}
	return out
}
