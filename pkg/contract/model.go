// Package contract inspects Terraform input validations and exercises them
// against examples without invoking Terraform or accessing providers.
package contract

import (
	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/ext/typeexpr"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"
)

// Module holds the parsed declarations of a single native HCL module.
type Module struct {
	Variables map[string]*Variable
	Locals    map[string]hclsyntax.Expression
	Outputs   map[string]hcl.Range
}

type Variable struct {
	Name     string
	Range    hcl.Range
	Type     cty.Type  // DynamicPseudoType when unconstrained
	Default  cty.Value // NilVal means required
	Nullable bool
	Rules    []Rule
	defaults *typeexpr.Defaults
}

type Rule struct {
	source    string // exact condition text, for single-token mutations
	Condition hclsyntax.Expression
	Message   hclsyntax.Expression
	Range     hcl.Range
}

// Case exercises one variable at a time; all other inputs use their defaults.
// Message optionally requires the exact text of a rejecting rule.
type Case struct {
	Variable string
	Value    cty.Value
	Accept   bool
	Message  string
}

type Suite struct {
	Module string
	Cases  []Case
}
