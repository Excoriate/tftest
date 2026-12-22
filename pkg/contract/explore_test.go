package contract

import (
	"strings"
	"testing"

	"github.com/Excoriate/tftest/pkg/diagnostic"
	"github.com/zclconf/go-cty/cty"
)

func sample(t *testing.T, name string) (*Module, Suite) {
	t.Helper()
	m, ds := Load("../../examples/" + name)
	if len(ds) > 0 {
		t.Fatal(ds)
	}
	return m, Suite{Cases: []Case{
		{Variable: "name", Value: cty.StringVal("abc"), Accept: true},
		{Variable: "name", Value: cty.StringVal("abcdefgh"), Accept: true},
		{Variable: "name", Value: cty.StringVal("ab")},
		{Variable: "name", Value: cty.StringVal("ABC")},
	}}
}

func TestMutationRequiresKnownBaselineAndDoesNotEditSource(t *testing.T) {
	m, s := sample(t, "names")
	if got := Mutate(m, s); len(got) != 4 || diagnostic.ExitCode(got) != 0 {
		t.Fatal(got)
	}
	weak := Suite{Cases: s.Cases[1:]}
	got := Mutate(m, weak)
	if len(got) != 4 || got[1].Status != diagnostic.Fail || !strings.Contains(got[1].Message, "survived") {
		t.Fatal(got)
	}
	if diagnostic.ExitCode(TestInputs(m, s)) != 0 {
		t.Fatal("the original module changed")
	}
	s.Cases[0].Accept = false
	if got := Mutate(m, s); diagnostic.ExitCode(got) != 1 || got[0].Code != "mismatch" {
		t.Fatal(got)
	}
}

func TestCompatibilityUsesOldExpectations(t *testing.T) {
	m, s := sample(t, "names")
	next, _ := sample(t, "tighter")
	if got := Compare(m, next, s); got[0].Code != "changed" || got[1].Status != diagnostic.Pass {
		t.Fatal(got)
	}
	if got := Compare(next, m, s); !strings.HasPrefix(got[0].Subject, "baseline ") || diagnostic.ExitCode(got) != 1 {
		t.Fatal(got)
	}
	if got := Compare(m, emptyModule(), s); got[0].Code != "removed" {
		t.Fatal(got)
	}
	if got := Compare(m, m, s); diagnostic.ExitCode(got) != 0 {
		t.Fatal(got)
	}
}

func TestGeneratedProbesAreNotAnOracle(t *testing.T) {
	m, _ := sample(t, "names")
	got := Boundaries(m)
	if len(got) != 6 || got[0].Message != "rejected" || got[1].Message != "accepted" || got[4].Message != "accepted" || got[5].Message != "rejected" {
		t.Fatal(got)
	}
	p := Property{Variable: "name", Min: 3, Max: 8, Count: 1000, Seed: 7}
	if got := CheckProperty(m, p); diagnostic.ExitCode(got) != 0 {
		t.Fatal(got)
	}
	p.Min = 2
	r := CheckProperty(m, p)[0]
	if r.Status != diagnostic.Fail || !strings.Contains(r.Subject, "sample=1 seed=7 length=2") || r != CheckProperty(m, p)[0] {
		t.Fatal(r)
	}
	p.Count = 0
	if got := CheckProperty(m, p); got[0].Status != diagnostic.Error {
		t.Fatal(got)
	}
}

func TestReversedNumericBoundary(t *testing.T) {
	m, issues := Parse("test.tf", []byte(`variable "n" {
 type = number
 validation {
   condition = 0 < var.n && var.n <= 2
   error_message = "Use 1 or 2."
 }
}`))
	if len(issues) != 0 {
		t.Fatal(issues)
	}
	got := Boundaries(m)
	if len(got) != 6 || got[1].Message != "rejected" || got[2].Message != "accepted" {
		t.Fatal(got)
	}
	if got := CheckProperty(m, Property{Variable: "n", Min: 1, Max: 2, Count: 100}); diagnostic.ExitCode(got) != 0 {
		t.Fatal(got)
	}
}

func TestNestedPatternAndUnsupportedCalls(t *testing.T) {
	for _, tc := range []struct {
		expr string
		want int
	}{
		{`alltrue([for k in var.x : can(regex("^a", k))])`, 0},
		{`alltrue([for k in var.x : can(regex("[", k))])`, 1},
		{`try(unsupported(var.x),true)`, 2},
	} {
		m := evalModule(t, tc.expr)
		m.Variables["x"].Type = cty.List(cty.String)
		c := Case{Variable: "x", Value: cty.ListVal([]cty.Value{cty.StringVal("api")}), Accept: true}
		result, _ := Evaluate(m, c)
		if diagnostic.ExitCode([]diagnostic.Result{result}) != tc.want {
			t.Fatal(result)
		}
	}
}
