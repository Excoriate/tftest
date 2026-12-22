package contract

import (
	"fmt"
	"maps"
	"slices"

	"github.com/Excoriate/tftest/pkg/diagnostic"
	"github.com/hashicorp/hcl/v2"
	"github.com/zclconf/go-cty/cty"
)

// Inspect describes the declared module interface without revealing defaults.
func Inspect(m *Module) []diagnostic.Result {
	var out []diagnostic.Result
	if m == nil {
		return []diagnostic.Result{issue(diagnostic.Error, "inspect", "module", "Module is unavailable", hcl.Range{})}
	}
	for _, n := range slices.Sorted(maps.Keys(m.Variables)) {
		v := m.Variables[n]
		requirement := "optional"
		if v.Default == cty.NilVal {
			requirement = "required"
		}
		out = append(out, issue(diagnostic.Pass, "variable", n, fmt.Sprintf("%s; %s; validations: %d", v.Type.FriendlyName(), requirement, len(v.Rules)), v.Range))
	}
	for _, n := range slices.Sorted(maps.Keys(m.Outputs)) {
		out = append(out, issue(diagnostic.Pass, "output", n, "Output declared", m.Outputs[n]))
	}
	for _, n := range slices.Sorted(maps.Keys(m.Locals)) {
		out = append(out, issue(diagnostic.Pass, "local", n, "Local declared", m.Locals[n].Range()))
	}
	return out
}
