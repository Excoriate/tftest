package contract

import (
	"fmt"
	"sort"

	"github.com/Excoriate/tftest/pkg/diagnostic"
	"github.com/hashicorp/hcl/v2"
)

// Coverage requires passing accepted cases and isolated rejected cases for each rule.
// A case whose evaluation did not pass is reported but cannot be a witness.
func Coverage(m *Module, s Suite) []diagnostic.Result {
	if m == nil || len(s.Cases) == 0 {
		return []diagnostic.Result{diagnostic.New(diagnostic.Unknown, "coverage", "suite", "no cases available", hcl.Range{})}
	}
	type evidence struct {
		positive, negative []bool
		uncertain          bool
	}
	observed := make(map[string]*evidence, len(m.Variables))
	for name, v := range m.Variables {
		if v != nil {
			observed[name] = &evidence{positive: make([]bool, len(v.Rules)), negative: make([]bool, len(v.Rules))}
		}
	}
	var results []diagnostic.Result
	ordinals := make(map[string]int)
	for _, c := range s.Cases {
		ordinals[c.Variable]++
		r, truth := Evaluate(m, c)
		if r.Status != diagnostic.Pass {
			r.Subject = suiteSubject(c, ordinals[c.Variable])
			results = append(results, r)
		}
		e, exists := observed[c.Variable]
		if !exists {
			if r.Status == diagnostic.Pass {
				results = append(results, diagnostic.New(diagnostic.Fail, "coverage", suiteSubject(c, ordinals[c.Variable]), "case names an undeclared variable", hcl.Range{}))
			}
			continue
		}
		if r.Status != diagnostic.Pass || len(truth) != len(e.positive) {
			e.uncertain = true
			continue
		}
		falseCount := 0
		for _, b := range truth {
			if !b {
				falseCount++
			}
		}
		for i, b := range truth {
			if c.Accept && falseCount == 0 {
				e.positive[i] = true
			}
			if !c.Accept && !b && falseCount == 1 {
				e.negative[i] = true
			}
		}
	}
	names := make([]string, 0, len(observed))
	for name := range observed {
		names = append(names, name)
	}
	sort.Strings(names)
	rules := 0
	for _, name := range names {
		v, e := m.Variables[name], observed[name]
		for i, rule := range v.Rules {
			rules++
			for _, witness := range []struct {
				kind    string
				present bool
			}{{"positive", e.positive[i]}, {"isolated rejection", e.negative[i]}} {
				status, message := diagnostic.Pass, "witness found"
				if !witness.present {
					status, message = diagnostic.Fail, "witness missing"
					if e.uncertain {
						status, message = diagnostic.Unknown, "witness not established; some cases could not be evaluated"
					}
				}
				results = append(results, diagnostic.New(status, "coverage", fmt.Sprintf("%s rule %d %s", name, i+1, witness.kind), message, rule.Range))
			}
		}
	}
	if rules == 0 {
		results = append(results, diagnostic.New(diagnostic.Unknown, "coverage", "suite", "no validation rules available", hcl.Range{}))
	}
	return results
}
