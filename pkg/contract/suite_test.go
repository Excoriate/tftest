package contract

import (
	"strings"
	"testing"

	"github.com/Excoriate/tftest/pkg/diagnostic"
	"github.com/zclconf/go-cty/cty"
)

func TestParseSuiteValuesAndOrder(t *testing.T) {
	s, err := ParseSuite([]byte(`module: ./infra
variables:
  z:
    reject: [null]
    message: nope
  a:
    accept:
      - "001"
      - 12
      - [true, null, {key: value}]
    reject: [false]
`))
	if err != nil {
		t.Fatal(err)
	}
	if s.Module != "./infra" || len(s.Cases) != 5 {
		t.Fatalf("unexpected suite: %#v", s)
	}
	if s.Cases[0].Variable != "a" || !s.Cases[0].Value.RawEquals(cty.StringVal("001")) || !s.Cases[1].Value.RawEquals(cty.NumberIntVal(12)) {
		t.Fatal("wrong order or scalar types")
	}
	v := s.Cases[2].Value
	if !v.Index(cty.NumberIntVal(1)).IsNull() || v.Index(cty.NumberIntVal(2)).GetAttr("key").AsString() != "value" {
		t.Fatal("nested values lost")
	}
	if s.Cases[3].Accept || s.Cases[4].Message != "nope" || !s.Cases[4].Value.IsNull() {
		t.Fatal("reject data lost")
	}
}

func TestParseSuiteRejectsInvalidWithoutLeaking(t *testing.T) {
	for _, input := range []string{
		"", "variables: {x: {accept: [.inf]}}", "variables: {}", "variables: {x: {accept: []}}", "variables: {x: {accept: [secret], bogus: 1}}",
		"variables: {x: {accept: [secret], accept: [other]}}", "variables: {x: {accept: [{a: 1, a: 2}]}}",
		"variables: {x: {accept: [secret]}}\n---\nvariables: {}", "variables: {x: {accept: secret}}",
		"variables: {x: {accept: [secret]}}\nunknown: true", "variables: {x: {accept: [!custom secret]}}",
	} {
		if _, err := ParseSuite([]byte(input)); err == nil || strings.Contains(err.Error(), "secret") {
			t.Errorf("invalid suite accepted or leaked: %q, err=%v", input, err)
		}
	}
}

func TestEmptySuiteNeverPasses(t *testing.T) {
	m := &Module{Variables: map[string]*Variable{}}
	for _, results := range [][]diagnostic.Result{TestInputs(m, Suite{}), Coverage(m, Suite{})} {
		if diagnostic.ExitCode(results) == 0 {
			t.Fatal("empty suite passed")
		}
	}
}
