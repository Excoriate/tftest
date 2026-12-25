package contracttest_test

import (
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/Excoriate/tftest/pkg/contract"
	"github.com/Excoriate/tftest/pkg/contracttest"
)

func TestExample(t *testing.T) { testInputs(t) }

func FuzzExample(f *testing.F) { fuzzCode(f) }

const fuzzModule = `
variable "short" {
  type = string
  validation {
    condition     = length(var.short) <= 8
    error_message = "Too long."
  }
}
variable "any_text" {
  type = string
  validation {
    condition     = var.any_text == var.any_text
    error_message = "Never."
  }
}
variable "undecided" {
  type = string
  validation {
    condition     = cidrhost(var.undecided, 1) != ""
    error_message = "Bad range."
  }
}
`

var fuzzProbes = map[string]func(*testing.F, *contract.Module){
	"loose": func(f *testing.F, m *contract.Module) {
		contracttest.FuzzString(f, m, "short", maxBytes(8), "secret", "éééééé") // at:loose
	},
	"strict": func(f *testing.F, m *contract.Module) {
		contracttest.FuzzString(f, m, "short", maxBytes(9), "secret123") // at:strict
	},
	"undecided": func(f *testing.F, m *contract.Module) {
		contracttest.FuzzString(f, m, "undecided", maxBytes(8)) // at:undecided
	},
	"undeclared": func(f *testing.F, m *contract.Module) {
		contracttest.FuzzString(f, m, "missing", maxBytes(8)) // at:undeclared
	},
	"normalized": func(f *testing.F, m *contract.Module) {
		contracttest.FuzzString(f, m, "any_text", func(s string) bool { return s == "\u00e9" }, "e\u0301")
	},
	"invalid": func(f *testing.F, m *contract.Module) {
		contracttest.FuzzString(f, m, "any_text", func(string) bool { return false }, "\xff")
	},
}

func maxBytes(n int) func(string) bool { return func(s string) bool { return len(s) <= n } }

// FuzzProbe holds failures on purpose. TestFuzzString runs it in a child process.
func FuzzProbe(f *testing.F) {
	probe := fuzzProbes[os.Getenv("CONTRACTTEST_PROBE")]
	if probe == nil {
		f.Skip("run by TestFuzzString")
	}
	m, results := contract.Parse("fuzz.tf", []byte(fuzzModule))
	if len(results) > 0 {
		f.Fatal(results)
	}
	probe(f, m)
}

func TestFuzzString(t *testing.T) {
	for name, want := range map[string]struct {
		pass bool
		text string
	}{
		"loose":      {false, "short: the module accepts a value the independent rule rejects (fuzz.tf:2)"},
		"strict":     {false, "short: the module rejects a value the independent rule accepts (fuzz.tf:4)"},
		"undecided":  {false, "undecided: Undecided: function cidrhost is not supported offline (fuzz.tf:18)"},
		"undeclared": {false, "missing: Variable not declared"},
		"normalized": {true, "--- PASS: FuzzProbe/seed#0"},
		"invalid":    {true, "--- SKIP: FuzzProbe/seed#0"},
	} {
		t.Run(name, func(t *testing.T) {
			//nolint:gosec // The test binary runs itself.
			cmd := exec.Command(os.Args[0], "-test.run=^FuzzProbe$", "-test.v")
			cmd.Env = append(os.Environ(), "CONTRACTTEST_PROBE="+name)
			raw, err := cmd.CombinedOutput()
			out := string(raw)
			if (err == nil) != want.pass {
				t.Fatalf("passed = %v, want %v:\n%s", err == nil, want.pass, out)
			}
			text := want.text
			if !want.pass {
				text = contracttest.MarkedLine(t, "fuzz_test.go", name) + ": " + text
			}
			if !strings.Contains(out, text) {
				t.Errorf("missing %q:\n%s", text, out)
			}
			for _, hidden := range []string{"secret", "ééé"} {
				if strings.Contains(out, hidden) {
					t.Errorf("output shows the value:\n%s", out)
				}
			}
		})
	}
}
