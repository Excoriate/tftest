package contract

import (
	"testing"

	"github.com/Excoriate/tftest/pkg/diagnostic"
	"github.com/zclconf/go-cty/cty"
)

func TestCoverageRequiresIsolatedWitnessesAndPassingCases(t *testing.T) {
	m, issues := Parse("test.tf", []byte(`variable "n" {
  type = number
  validation {
    condition = var.n > 0
    error_message = "positive"
  }
  validation {
    condition = var.n < 10
    error_message = "small"
  }
}`))
	if len(issues) != 0 {
		t.Fatalf("parse issues: %v", issues)
	}
	c := func(n int64, accept bool) Case {
		return Case{Variable: "n", Value: cty.NumberIntVal(n), Accept: accept}
	}
	full := Suite{Cases: []Case{c(5, true), c(0, false), c(10, false)}}
	if got := Coverage(m, full); diagnostic.ExitCode(got) != 0 {
		t.Fatalf("complete coverage: %#v", got)
	}
	incomplete := Suite{Cases: []Case{c(5, true), c(0, false)}}
	if got := Coverage(m, incomplete); diagnostic.ExitCode(got) == 0 {
		t.Fatalf("missing rule passed: %#v", got)
	}
	wrong := Suite{Cases: []Case{c(5, true), c(0, true), c(10, false)}}
	if got := Coverage(m, wrong); diagnostic.ExitCode(got) == 0 {
		t.Fatalf("mismatch passed: %#v", got)
	}
	typo := Suite{Cases: append(full.Cases, Case{Variable: "typo", Value: cty.StringVal("secret"), Accept: true})}
	if got := Coverage(m, typo); diagnostic.ExitCode(got) == 0 {
		t.Fatalf("typo passed: %#v", got)
	}
	for _, r := range TestInputs(m, typo) {
		if r.Subject == "secret" || r.Message == "secret" {
			t.Fatal("input leaked")
		}
	}
}

func TestCoverageDoesNotCountJointRejection(t *testing.T) {
	m, issues := Parse("test.tf", []byte(`variable "n" {
  type = number
  validation {
    condition = var.n > 0
    error_message = "one"
  }
  validation {
    condition = var.n > 10
    error_message = "two"
  }
}`))
	if len(issues) != 0 {
		t.Fatal(issues)
	}
	s := Suite{Cases: []Case{
		{Variable: "n", Value: cty.NumberIntVal(11), Accept: true},
		{Variable: "n", Value: cty.NumberIntVal(0), Accept: false},
		{Variable: "n", Value: cty.NumberIntVal(5), Accept: false},
	}}
	if got := Coverage(m, s); diagnostic.ExitCode(got) == 0 {
		t.Fatalf("joint rejection counted as isolated: %#v", got)
	}
}
