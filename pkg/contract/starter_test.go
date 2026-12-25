package contract

import (
	"slices"
	"testing"

	"github.com/Excoriate/tftest/pkg/diagnostic"
)

func TestStarterSuite(t *testing.T) {
	const free = "variable \"free\" {}\n"
	for _, tt := range []struct {
		name, src string
		uncovered []string
		full      bool // Challenge finds nothing left to add
	}{
		{"strings", strVar(`length(var.x) >= 3 && length(var.x) <= 8`, `can(regex("^[a-z]+$", var.x))`) + free, nil, true},
		{"numbers", declare("x", "number", "1", `var.x >= 1 && var.x <= 5`), nil, true},
		{"objects in a list", declare("x", "list(object({ port = number, proto = string }))", "", `alltrue([for r in var.x : r.port >= 1 && r.port <= 65535 && contains(["tcp", "udp"], r.proto)])`), nil, true},
		{"needs another input", strVar(`var.y != "prd" || length(var.x) >= 5`) + declare("y", "string", "", `contains(["dev", "prd"], var.y)`), nil, true},
		{"a number as pattern", strVar(`can(regex(1, var.x))`), nil, true},
		{"unsupported", strVar(`can(cidrhost(var.x, 0))`), []string{"x"}, false},
		{"a rule that never fails", strVar(`length(var.x) >= 0`), []string{"x"}, false},
		{"rules that hide each other", strVar(`length(var.x) > 2`, `length(var.x) > 1`), []string{"x"}, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			m := parsed(t, tt.src)
			s, uncovered := StarterSuite(m)
			if !slices.Equal(uncovered, tt.uncovered) {
				t.Errorf("uncovered %v, want %v", uncovered, tt.uncovered)
			}
			if len(s.Cases) == 0 {
				if tt.full {
					t.Fatal("no cases")
				}
				return
			}
			text, err := FormatSuite(s)
			if err != nil {
				t.Fatal(err)
			}
			back := suiteOf(t, string(text))
			if results := TestInputs(m, back); diagnostic.ExitCode(results) != 0 {
				t.Errorf("the suite does not hold as written: %v\n%s", results, text)
			}
			if !tt.full {
				return
			}
			if results := Coverage(m, back); diagnostic.ExitCode(results) != 0 {
				t.Errorf("coverage: %v\n%s", results, text)
			}
			if _, survivors, _ := Challenge(t.Context(), m, back); slices.ContainsFunc(survivors, func(s Survivor) bool { return s.Suggestion != nil }) {
				t.Errorf("a suggestion was left out:\n%s", text)
			}
		})
	}
	if s, uncovered := StarterSuite(nil); len(s.Cases) > 0 || uncovered != nil {
		t.Error("a missing module has no cases")
	}
}
