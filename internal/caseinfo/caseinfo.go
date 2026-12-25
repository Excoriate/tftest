// Package caseinfo answers questions about one case that the commands and the
// engines share.
package caseinfo

import (
	"maps"
	"slices"

	"github.com/Excoriate/tftest/pkg/contract"
	"github.com/zclconf/go-cty/cty"
	"github.com/zclconf/go-cty/cty/convert"
)

// MissingInputs names, in order, the variables a case leaves without a value:
// they have no default, and neither the case nor its given values set them. The
// offline checks do not need them. An engine refuses to plan without them, even
// when nothing reads them. A null counts as a value.
func MissingInputs(m *contract.Module, c contract.Case) []string {
	if m == nil {
		return nil
	}
	var names []string
	for _, name := range slices.Sorted(maps.Keys(m.Variables)) {
		v := m.Variables[name]
		if _, given := c.Given[name]; v != nil && v.Default == cty.NilVal && !given && name != c.Variable {
			names = append(names, name)
		}
	}
	return names
}

// Writable reports whether the YAML of a suite gives m the same inputs as c. YAML
// has one kind of list and one of mapping. The declared type usually restores the
// rest, but type any keeps the difference, and a rule can see it.
func Writable(m *contract.Module, c contract.Case) bool {
	same := func(name string, v cty.Value) bool {
		back, ok := ThroughYAML(v)
		if !ok {
			return false
		}
		declared := cty.DynamicPseudoType
		if m != nil && m.Variables[name] != nil {
			declared = m.Variables[name].Type
		}
		before, errBefore := convert.Convert(v, declared)
		after, errAfter := convert.Convert(back, declared)
		if errBefore != nil || errAfter != nil {
			return errBefore != nil && errAfter != nil
		}
		return before.RawEquals(after)
	}
	for name, v := range c.Given {
		if !same(name, v) {
			return false
		}
	}
	return same(c.Variable, c.Value)
}

// ThroughYAML returns a value as a suite would give it back, if one can hold it.
func ThroughYAML(v cty.Value) (cty.Value, bool) {
	text, err := contract.FormatSuite(contract.Suite{Cases: []contract.Case{{Variable: "v", Value: v, Accept: true}}})
	if err != nil {
		return cty.NilVal, false
	}
	back, err := contract.ParseSuite(text)
	if err != nil || len(back.Cases) != 1 {
		return cty.NilVal, false
	}
	return back.Cases[0].Value, true
}
