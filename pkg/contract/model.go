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
	// OlderEngines also holds every rule to engines before Terraform 1.12 and
	// OpenTofu 1.10. Where those would answer differently, the result is UNKNOWN.
	// Set it after Load, on both modules when comparing two.
	OlderEngines bool
	repeats      []repeat
	values       []repeat // the value of each output
	files        []sourceFile

	references    []reference
	providers     []providerBlock
	usedProviders map[string]bool
	partial       bool // other files of this module were not read
}

// repeat is an expression an engine evaluates by itself, such as the count or
// for_each of a resource, data or module block.
type repeat struct {
	name string
	expr hclsyntax.Expression
	both bool // the block sets both, which no engine accepts
}

// sourceFile lets ComputedInputs parse a module again with other operators, and lets
// a mutation respell a part of a condition.
type sourceFile struct {
	name string
	src  []byte
}

type Variable struct {
	Name     string
	Range    hcl.Range
	Type     cty.Type  // DynamicPseudoType when unconstrained
	Default  cty.Value // NilVal means required
	Nullable bool
	Rules    []Rule
	defaults *typeexpr.Defaults

	sensitive, ephemeral bool
}

type Rule struct {
	Condition hclsyntax.Expression
	Message   hclsyntax.Expression
	Range     hcl.Range
	messageAt hcl.Range // of the whole argument
}

// Case exercises one variable. Given sets other variables by name; those it
// does not name, or all of them when it is nil, use their defaults.
// Message optionally requires the exact text of a rejecting rule.
type Case struct {
	Variable string
	Value    cty.Value
	Accept   bool
	Message  string
	Given    map[string]cty.Value
}

type Suite struct {
	Module string
	Cases  []Case
}
