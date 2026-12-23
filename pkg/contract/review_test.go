package contract

import (
	"testing"

	"github.com/Excoriate/tftest/pkg/diagnostic"
	"github.com/zclconf/go-cty/cty"
)

func TestNoSuccessOnInvalidDeclaration(t *testing.T) {
	_, ds := Parse("test.tf", []byte(`variable "x" {
 type = string
 defaut = "typo"
}`))
	if diagnostic.ExitCode(ds) != 1 {
		t.Errorf("typo accepted: %v", ds)
	}
	m, ds := Parse("test.tf", []byte(`variable "x" {
 type = string
 validation {
   condition = can(regex("^ok$", var.x))
   error_message = missing_function(var.x)
 }
}`))
	if len(ds) > 0 {
		t.Fatal(ds)
	}
	s := Suite{Cases: []Case{{Variable: "x", Value: cty.StringVal("bad")}, {Variable: "x", Value: cty.StringVal("ok"), Accept: true}}}
	for _, results := range [][]diagnostic.Result{TestInputs(m, s), Lint(m), Coverage(m, s)} {
		if diagnostic.ExitCode(results) == 0 {
			t.Errorf("unsupported error_message passed: %v", results)
		}
	}
}

func TestMutateNestedComparisonsNotStrings(t *testing.T) {
	m, ds := Parse("test.tf", []byte(`variable "x" {
 type = number
 validation {
  condition = alltrue([var.x >= 1, var.x <= 5, ">" != "<"])
  error_message = "Range"
 }
}`))
	if len(ds) > 0 {
		t.Fatal(ds)
	}
	s := Suite{Cases: []Case{{Variable: "x", Value: cty.NumberIntVal(1), Accept: true}, {Variable: "x", Value: cty.NumberIntVal(5), Accept: true}, {Variable: "x", Value: cty.NumberIntVal(6)}}}
	if got := Mutate(m, s); len(got) != 3 || diagnostic.ExitCode(got) != 0 {
		t.Fatal(got)
	}
}

func TestUnvalidatedComparisonIsInconclusive(t *testing.T) {
	m, ds := Parse("test.tf", []byte(`variable "x" { type = string }`))
	if len(ds) > 0 {
		t.Fatal(ds)
	}
	s := Suite{Cases: []Case{{Variable: "x", Value: cty.StringVal("hello"), Accept: true}}}
	if got := Compare(m, m, s); diagnostic.ExitCode(got) != 2 || got[0].Code != "no_rules" {
		t.Fatal(got)
	}
}
