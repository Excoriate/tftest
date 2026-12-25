package contract

import (
	"fmt"
	"maps"
	"slices"

	"github.com/Excoriate/tftest/pkg/diagnostic"
	"github.com/hashicorp/hcl/v2"
	"github.com/zclconf/go-cty/cty"
)

// Inspect describes the declared module interface without revealing defaults. A
// cycle or an undeclared name comes first.
func Inspect(m *Module) []diagnostic.Result {
	if m == nil {
		return []diagnostic.Result{issue(diagnostic.Error, "inspect", "module", "Module is unavailable", hcl.Range{})}
	}
	e := newEvaluator(m)
	out := e.flaws()
	if e.incomplete() {
		return out
	}
	for _, n := range slices.Sorted(maps.Keys(m.Variables)) {
		v := m.Variables[n]
		ty := v.Type
		if ty == cty.NilType {
			ty = cty.DynamicPseudoType
		}
		requirement := "optional"
		if v.Default == cty.NilVal {
			requirement = "required"
		}
		out = append(out, issue(diagnostic.Pass, "variable", n, fmt.Sprintf("%s; %s; validations: %d", ty.FriendlyName(), requirement, len(v.Rules)), v.Range))
	}
	for _, n := range slices.Sorted(maps.Keys(m.Outputs)) {
		out = append(out, issue(diagnostic.Pass, "output", n, "Output declared", m.Outputs[n]))
	}
	for _, n := range slices.Sorted(maps.Keys(m.Locals)) {
		out = append(out, issue(diagnostic.Pass, "local", n, "Local declared", m.Locals[n].Range()))
	}
	return out
}
