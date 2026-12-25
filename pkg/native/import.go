package native

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/Excoriate/tftest/internal/caseinfo"
	"github.com/Excoriate/tftest/pkg/contract"
	"github.com/Excoriate/tftest/pkg/diagnostic"
	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/hashicorp/hcl/v2/hclwrite"
	"github.com/zclconf/go-cty/cty"
)

const (
	runType       = "run"
	variablesType = "variables"
	assertType    = "assert"
)

// noInputBlocks change what a run plans, never whether an input is valid.
var noInputBlocks = []string{"provider", "mock_provider", "override_resource", "override_data", "override_module", "test"}

// inputNeutral settings choose a provider configuration, a state or an order. A
// plan_options block is not neutral: a target can leave out other variables' rules.
var inputNeutral = []string{"providers", "state_key", "parallel"}

// Skipped names a run with something that was not imported: the whole run, or
// only its assertions. The reason never quotes a value.
type Skipped struct {
	Run    string
	Reason string
}

// Imported is what Import made of a file. Without a module the last two are empty.
type Imported struct {
	Suite   contract.Suite
	Skipped []Skipped
	// Untested names, in order, the variables without rules that the cases of Suite
	// give a value and none of them tests.
	Untested []string
	// Undeclared names, in order, the variables that runs set and the module does
	// not declare. No case has them.
	Undeclared []string
}

// Import turns the runs of a .tftest.hcl file into input cases. Every run keeps at
// least one case that holds all of its values, or is returned as skipped. A run
// with assertions is both: its inputs are imported and its assertions are not.
//
// A run that expects var.x to fail becomes one rejected case for x. A run that
// expects no failure accepts all its values, so each of them becomes an accepted
// case, with the others given. Only a case that is equal in full is left out.
//
// Import inverts Generate: a file that Generate wrote yields the same cases, one
// for each run, unless a default needs a case of its own, as below. The file does
// not say which module it tests, so Suite.Module is empty. Values from .tfvars
// files are not visible here.
//
// With the module m, Import gives a value for a variable without rules but does not
// test it, and ignores one m does not declare, as the engines do. A run also checks
// the variables it leaves at their defaults, so it gets a case for each of those
// whose rule reads its values or does not pass. A run that expects a failure cannot
// show that, so it is returned as skipped unless all of those pass. A nil m means
// the module is not known: every value is tested and nothing is said about defaults.
func Import(name string, src []byte, m *contract.Module) (Imported, error) {
	file, diags := hclsyntax.ParseConfig(src, name, hcl.InitialPos)
	if diags.HasErrors() {
		return Imported{}, syntaxError(name, diags)
	}
	body, ok := file.Body.(*hclsyntax.Body)
	if !ok {
		return Imported{}, fmt.Errorf("%s: not native HCL syntax", name)
	}
	shared, problem := fileInputs(body, src)
	var runs []importedRun
	var skipped []Skipped
	var undeclared []string
	var cases []contract.Case
	defaults := false // whether a case tests a variable its run does not set
	for _, block := range body.Blocks {
		if block.Type != runType {
			continue
		}
		run, reason := importRun(block, src, shared, m)
		if problem != "" {
			reason = problem
		} else {
			undeclared = append(undeclared, run.undeclared...)
		}
		var own []contract.Case
		if reason == "" {
			own, reason = run.cases(m)
		}
		if reason != "" {
			skipped = append(skipped, Skipped{Run: strings.Join(block.Labels, " "), Reason: reason})
			continue
		}
		if run.asserts {
			skipped = append(skipped, Skipped{Run: block.Labels[0], Reason: "its inputs were imported but its assertions were not"})
		}
		runs = append(runs, run)
		for _, c := range own {
			defaults = defaults || !hasInput(run.inputs, c.Variable)
			if !slices.ContainsFunc(cases, func(k contract.Case) bool { return equalCase(k, c) }) {
				cases = append(cases, c)
			}
		}
	}
	if len(runs)+len(skipped) == 0 {
		return Imported{}, fmt.Errorf("%s: no run blocks", name)
	}
	slices.Sort(undeclared)
	out := Imported{Suite: contract.Suite{Cases: cases}, Skipped: skipped, Untested: untested(m, cases), Undeclared: slices.Compact(undeclared)}
	// One case holds all values of its run, so it also judges their rules. It says
	// nothing about a variable at its default.
	if suite, ok := generatedSuite(runs, src); ok && !defaults && testable(m, suite) {
		out.Suite, out.Skipped = suite, nil
	}
	return out, nil
}

func equalCase(a, b contract.Case) bool {
	return a.Variable == b.Variable && a.Accept == b.Accept && a.Message == b.Message && a.Value.RawEquals(b.Value) &&
		maps.EqualFunc(a.Given, b.Given, func(x, y cty.Value) bool { return x.RawEquals(y) })
}

func testable(m *contract.Module, s contract.Suite) bool {
	return m == nil || !slices.ContainsFunc(s.Cases, func(c contract.Case) bool { return len(m.Variables[c.Variable].Rules) == 0 })
}

type importedRun struct {
	rejects string  // the variable expected to fail; empty if the run accepts
	inputs  []input // the run's own values, then the file-level values it keeps
	asserts bool    // the run also checks something other than its inputs

	undeclared []string // what the run sets and the module does not declare
}

// untested names the variables without rules that the cases give and none tests. A
// run can expect such a variable to fail.
func untested(m *contract.Module, cases []contract.Case) []string {
	names := map[string]bool{}
	for _, c := range cases {
		for name := range c.Given {
			if m != nil && len(m.Variables[name].Rules) == 0 && !slices.ContainsFunc(cases, func(k contract.Case) bool { return k.Variable == name }) {
				names[name] = true
			}
		}
	}
	return slices.Sorted(maps.Keys(names))
}

// cases returns what the run says about the inputs of m, or why it cannot be said.
func (r importedRun) cases(m *contract.Module) (out []contract.Case, reason string) {
	values := make(map[string]cty.Value, len(r.inputs))
	for _, in := range r.inputs {
		values[in.name] = in.value
		if r.rejects == "" && (m == nil || len(m.Variables[in.name].Rules) > 0) {
			out = append(out, r.toCase(in.name))
		}
	}
	if r.rejects != "" {
		out = append(out, r.toCase(r.rejects))
	}
	if m == nil {
		return out, ""
	}
	var spare *contract.Case
	for _, name := range slices.Sorted(maps.Keys(m.Variables)) {
		v := m.Variables[name]
		if _, set := values[name]; set || len(v.Rules) == 0 || v.Default == cty.NilVal {
			continue
		}
		c := contract.Case{Variable: name, Value: v.Default, Accept: true, Given: values}
		if r.rejects != "" {
			// A rejected case shows one failure. The run expects no other. A bad given
			// value is no fault of name: the imported case reports it.
			result, _ := contract.Evaluate(withoutRules(m, r.rejects), c)
			switch {
			case result.Code == "given" || result.Status == diagnostic.Pass:
				continue
			case result.Status == diagnostic.Unknown:
				return nil, "whether " + name + " passes in this run could not be checked, which a rejected case for " + r.rejects + " cannot show"
			}
			return nil, name + " does not pass in this run either, which a rejected case for " + r.rejects + " cannot show"
		}
		result, _ := contract.Evaluate(m, c)
		needed := reads(m, v, values) || result.Status != diagnostic.Pass
		switch {
		case !caseinfo.Writable(m, c):
			if needed {
				return nil, "a suite cannot hold the default of " + name + ", whose rule takes part in this run"
			}
		case needed:
			out = append(out, c)
		case spare == nil:
			spare = &c
		}
	}
	if len(out) == 0 && spare != nil {
		out = append(out, *spare)
	}
	if len(out) == 0 {
		return nil, "it sets only variables without rules, so there is nothing to test"
	}
	return out, ""
}

func withoutRules(m *contract.Module, name string) *contract.Module {
	c, v := *m, *m.Variables[name]
	v.Rules = nil
	c.Variables = maps.Clone(m.Variables)
	c.Variables[name] = &v
	return &c
}

// reads reports whether a rule of v uses one of the values, also through locals.
func reads(m *contract.Module, v *contract.Variable, values map[string]cty.Value) bool {
	seen := map[string]bool{}
	var visit func(hclsyntax.Expression) bool
	visit = func(e hclsyntax.Expression) bool {
		if e == nil {
			return false
		}
		return slices.ContainsFunc(e.Variables(), func(t hcl.Traversal) bool {
			if len(t) < 2 {
				return true // var or local as a whole
			}
			step, named := t[1].(hcl.TraverseAttr)
			switch t.RootName() {
			case "var":
				_, set := values[step.Name]
				return set || !named
			case "local":
				if !named || seen[step.Name] {
					return !named
				}
				seen[step.Name] = true
				return visit(m.Locals[step.Name])
			}
			return false
		})
	}
	return slices.ContainsFunc(v.Rules, func(r contract.Rule) bool { return visit(r.Condition) || visit(r.Message) })
}

// syntaxError keeps only the line: HCL messages can quote the source.
func syntaxError(name string, diags hcl.Diagnostics) error {
	for _, d := range diags {
		if d.Severity == hcl.DiagError && d.Subject != nil {
			return fmt.Errorf("%s: line %d: not valid HCL", name, d.Subject.Start.Line)
		}
	}
	return fmt.Errorf("%s: not valid HCL", name)
}

// input is one assignment in a variables block. A value that needs anything
// outside its own expression is cty.NilVal.
type input struct {
	name  string
	value cty.Value
}

// toCase tests one input and gives the others.
func (r importedRun) toCase(variable string) contract.Case {
	c := contract.Case{Variable: variable, Accept: r.rejects == ""}
	for _, in := range r.inputs {
		if in.name == variable {
			c.Value = in.value
			continue
		}
		if c.Given == nil {
			c.Given = make(map[string]cty.Value, len(r.inputs)-1)
		}
		c.Given[in.name] = in.value
	}
	return c
}

// generatedSuite recognizes a file that Generate wrote, formatted or not. Such a
// run states one case and puts the tested variable first.
func generatedSuite(runs []importedRun, src []byte) (contract.Suite, bool) {
	var suite contract.Suite
	for _, r := range runs {
		variable := r.rejects
		if variable == "" {
			variable = r.inputs[0].name
		}
		suite.Cases = append(suite.Cases, r.toCase(variable))
	}
	written, err := Generate(suite)
	return suite, err == nil && bytes.Equal(hclwrite.Format(written), hclwrite.Format(src))
}

// fileInputs reads the file-level values. The reason says why no run in the file
// can be imported: settings outside a run affect all of them.
func fileInputs(body *hclsyntax.Body, src []byte) (inputs []input, reason string) {
	for _, name := range slices.Sorted(maps.Keys(body.Attributes)) {
		return nil, "the file sets " + name
	}
	for _, block := range body.Blocks {
		if block.Type != runType && block.Type != variablesType && !slices.Contains(noInputBlocks, block.Type) {
			return nil, "the file has a block of type " + block.Type
		}
	}
	inputs, err := readInputs(body.Blocks, src)
	if err != nil {
		return nil, "the file has " + err.Error()
	}
	return inputs, ""
}

func importRun(block *hclsyntax.Block, src []byte, shared []input, m *contract.Module) (run importedRun, reason string) {
	if len(block.Labels) != 1 {
		return run, "it needs exactly one name"
	}
	if reason = unsupported(block.Body); reason != "" {
		return run, reason
	}
	applies, reason := runApplies(block.Body.Attributes["command"])
	if reason != "" {
		return run, reason
	}
	run.asserts = slices.ContainsFunc(block.Body.Blocks, func(b *hclsyntax.Block) bool { return b.Type == assertType })
	inputs, err := readInputs(block.Body.Blocks, src)
	if err != nil {
		return run, "it has " + err.Error()
	}
	for _, in := range shared {
		if !hasInput(inputs, in.name) {
			inputs = append(inputs, in)
		}
	}
	if m != nil {
		inputs = slices.DeleteFunc(inputs, func(in input) bool {
			if m.Variables[in.name] != nil {
				return false
			}
			run.undeclared = append(run.undeclared, in.name)
			return true
		})
	}
	run.inputs = inputs
	if len(inputs) == 0 {
		return run, "it sets no variables"
	}
	names := map[string]bool{}
	for _, in := range inputs {
		name := cty.NormalizeString(in.name)
		if names[name] {
			return run, "it sets two variables whose names are the same text after Unicode normalization"
		}
		names[name] = true
		if in.value == cty.NilVal {
			return run, "the value of " + in.name + " is not a constant a suite can hold"
		}
		if back, ok := caseinfo.ThroughYAML(in.value); !ok || !back.RawEquals(in.value) {
			return run, "the value of " + in.name + " would have another value or type in a suite"
		}
	}
	if run.rejects, reason = expectedFailure(block.Body.Attributes["expect_failures"]); reason != "" {
		return run, reason
	}
	if run.rejects != "" && applies {
		return run, "it applies, and an engine fails a run that applies and expects " + run.rejects + " to fail"
	}
	if run.rejects != "" && !hasInput(inputs, run.rejects) {
		return run, "it expects " + run.rejects + " to fail but sets no value for it"
	}
	return run, ""
}

// runApplies tells an apply from a plan. A run without a command applies.
func runApplies(command *hclsyntax.Attribute) (applies bool, reason string) {
	if command == nil {
		return true, ""
	}
	switch hcl.ExprAsKeyword(command.Expr) {
	case "plan":
		return false, ""
	case "apply":
		return true, ""
	}
	return false, "its command is neither plan nor apply"
}

// unsupported finds a setting that could change what the run says about inputs.
func unsupported(body *hclsyntax.Body) string {
	for _, block := range body.Blocks {
		switch {
		case block.Type == "module":
			return "it tests another module"
		case block.Type != variablesType && block.Type != assertType && !slices.Contains(noInputBlocks, block.Type):
			return "it has a block of type " + block.Type
		}
	}
	for _, name := range slices.Sorted(maps.Keys(body.Attributes)) {
		if name != "command" && name != "expect_failures" && !slices.Contains(inputNeutral, name) {
			return "it sets " + name
		}
	}
	return ""
}

// expectedFailure returns the one variable a run expects to fail, or neither a
// variable nor a reason when it expects no failure.
func expectedFailure(attr *hclsyntax.Attribute) (variable, reason string) {
	if attr == nil {
		return "", ""
	}
	expected, diags := hcl.ExprList(attr.Expr)
	switch {
	case diags.HasErrors():
		return "", "its expect_failures is not a list"
	case len(expected) == 0:
		return "", ""
	case len(expected) > 1:
		return "", "it expects several failures"
	}
	path, diags := hcl.AbsTraversalForExpr(expected[0])
	if !diags.HasErrors() && len(path) == 2 && path.RootName() == "var" {
		if step, ok := path[1].(hcl.TraverseAttr); ok {
			return step.Name, ""
		}
	}
	return "", "it expects something other than an input variable to fail"
}

// readInputs reads the only variables block, in source order.
func readInputs(blocks hclsyntax.Blocks, src []byte) ([]input, error) {
	var body *hclsyntax.Body
	for _, block := range blocks {
		if block.Type != variablesType {
			continue
		}
		if body != nil {
			return nil, errors.New("several variables blocks")
		}
		body = block.Body
		if len(block.Labels)+len(body.Blocks) > 0 {
			return nil, errors.New("an invalid variables block")
		}
	}
	if body == nil {
		return nil, nil
	}
	attrs := slices.SortedFunc(maps.Values(body.Attributes), func(a, b *hclsyntax.Attribute) int {
		return cmp.Compare(a.SrcRange.Start.Byte, b.SrcRange.Start.Byte)
	})
	inputs := make([]input, 0, len(attrs))
	for _, attr := range attrs {
		inputs = append(inputs, input{name: attr.Name, value: constant(attr.Expr, src)})
	}
	return inputs, nil
}

// constant evaluates an expression, or returns cty.NilVal if it needs a reference
// or a function, or if it holds a number that neither format can write: an infinite
// one, or one that HCL reads as zero though it is not. Evaluation alone does not
// tell: HCL drops the errors of a branch it does not choose, though that branch can
// change the type of the result.
func constant(expr hclsyntax.Expression, src []byte) cty.Value {
	refused := len(expr.Variables()) > 0
	_ = hclsyntax.VisitAll(expr, func(node hclsyntax.Node) hcl.Diagnostics {
		switch node := node.(type) {
		case *hclsyntax.FunctionCallExpr:
			refused = true
		case *hclsyntax.LiteralValueExpr: // also the text of a string
			refused = refused || node.Val.Type() == cty.Number && contract.NumberVanishes(string(node.SrcRange.SliceBytes(src)))
		}
		return nil
	})
	if refused {
		return cty.NilVal
	}
	value, diags := expr.Value(nil)
	if diags.HasErrors() || !value.IsWhollyKnown() {
		return cty.NilVal
	}
	finite := true
	_ = cty.Walk(value, func(_ cty.Path, v cty.Value) (bool, error) {
		if v.RawEquals(cty.PositiveInfinity) || v.RawEquals(cty.NegativeInfinity) {
			finite = false
		}
		return finite, nil
	})
	if !finite {
		return cty.NilVal
	}
	return value
}

func hasInput(inputs []input, name string) bool {
	return slices.ContainsFunc(inputs, func(in input) bool { return in.name == name })
}
