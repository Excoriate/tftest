package contract

import (
	"fmt"

	"github.com/Excoriate/tftest/pkg/diagnostic"
	"github.com/hashicorp/hcl/v2"
)

func suiteSubject(c Case, ordinal int) string {
	kind := suiteReject
	if c.Accept {
		kind = suiteAccept
	}
	return fmt.Sprintf("%s case %d %s", c.Variable, ordinal, kind)
}

// TestInputs evaluates every case without placing input values in diagnostics.
func TestInputs(m *Module, s Suite) []diagnostic.Result {
	if m == nil || len(s.Cases) == 0 {
		return []diagnostic.Result{diagnostic.New(diagnostic.Unknown, "suite", "suite", "no cases available", hcl.Range{})}
	}
	results := make([]diagnostic.Result, 0, len(s.Cases))
	ordinals := make(map[string]int)
	e := newEvaluator(m)
	for _, c := range s.Cases {
		ordinals[c.Variable]++
		r, _ := e.evaluate(c)
		r.Subject = suiteSubject(c, ordinals[c.Variable])
		results = append(results, r)
	}
	return results
}
