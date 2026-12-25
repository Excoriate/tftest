package contracttest

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Excoriate/tftest/pkg/contract"
	"github.com/Excoriate/tftest/pkg/diagnostic"
)

const enginesModule = `variable "x" {
  type    = object({ n = optional(number, 1) })
  default = {}
  validation {
    condition     = var.x.n > 0
    error_message = "Bad."
  }
}
variable "a" {
  type    = number
  default = 0
  validation {
    condition     = var.a > var.b
    error_message = "Bad."
  }
}
variable "b" {
  type    = number
  default = -1
}
`

type pointerArgs struct {
	N *int `json:"n,omitempty"`
}

// The engines read values written by hand in HCL, not values that this package
// converted, so they cannot share a mistake with it.
func TestGoValuesMatchTheEngines(t *testing.T) {
	type sample struct {
		name string
		c    Case
		hcl  string
	}
	samples := []sample{
		{"zero behind a pointer", Reject("x", pointerArgs{N: new(int)}), "x = { n = 0 }"},
		{"nil pointer left out", Accept("x", pointerArgs{}), "x = {}"},
		{"zero in a map", Reject("x", map[string]int{"n": 0}), "x = { n = 0 }"},
		{"replaced given", Accept("a", 1, Given("b", []byte{}), Given("b", 0)), "a = 1\n b = 0"},
		{"replaced given, rejected", Reject("a", 1, Given("b", 0), Given("b", 2)), "a = 1\n b = 2"},
	}
	m, issues := contract.Parse("main.tf", []byte(enginesModule))
	if len(issues) > 0 {
		t.Fatal(issues)
	}
	var file strings.Builder
	for i, s := range samples {
		if why := s.c.invalid(); why != "" {
			t.Fatalf("%s: %s", s.name, why)
		}
		if r, _ := contract.Evaluate(m, s.c.contract); r.Status != diagnostic.Pass {
			t.Errorf("%s: %s %s", s.name, r.Status, r.Message)
		}
		file.WriteString(nativeRun(i, s.hcl, s.c.contract.Variable, s.c.contract.Accept))
	}
	for _, engine := range []string{"terraform", "tofu"} {
		t.Run(engine, func(t *testing.T) {
			if _, err := exec.LookPath(engine); err != nil {
				t.Skip(engine, " is not installed")
			}
			if out, ok := runEngine(t, engine, file.String()); !ok {
				t.Errorf("the engine disagrees:\n%s", out)
			}
			if _, ok := runEngine(t, engine, nativeRun(0, "x = { n = 0 }", "x", true)); ok {
				t.Error("the engine accepts a rejected value, so this comparison proves nothing")
			}
		})
	}
}

func nativeRun(i int, values, variable string, accept bool) string {
	expect := ""
	if !accept {
		expect = "  expect_failures = [var." + variable + "]\n"
	}
	return fmt.Sprintf("run \"case_%d\" {\n  command = plan\n  variables {\n %s\n  }\n%s}\n", i, values, expect)
}

func runEngine(t *testing.T, engine, tests string) (output string, passed bool) {
	t.Helper()
	dir := t.TempDir()
	for name, text := range map[string]string{"main.tf": enginesModule, "cases.tftest.hcl": tests} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{{"init", "-backend=false", "-input=false", "-no-color"}, {"test", "-no-color"}} {
		cmd := exec.CommandContext(t.Context(), engine, args...) //nolint:gosec // one of two fixed names
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "CHECKPOINT_DISABLE=1")
		out, err := cmd.CombinedOutput()
		if err != nil {
			if args[0] == "init" {
				t.Fatalf("%v\n%s", err, out)
			}
			return string(out), false
		}
		output = string(out)
	}
	return output, true
}
