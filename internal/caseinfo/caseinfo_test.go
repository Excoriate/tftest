package caseinfo

import (
	"fmt"
	"testing"

	"github.com/Excoriate/tftest/pkg/contract"
	"github.com/zclconf/go-cty/cty"
)

func parse(t *testing.T, src string) *contract.Module {
	t.Helper()
	m, issues := contract.Parse("main.tf", []byte(src))
	if len(issues) > 0 {
		t.Fatal(issues)
	}
	return m
}

func TestWritableFollowsTheDeclaredType(t *testing.T) {
	m := parse(t, "variable \"any\" {\n  type = any\n}\nvariable \"list\" {\n  type = list(number)\n}\nvariable \"set\" {\n  type = set(string)\n}\n")
	list := cty.ListVal([]cty.Value{cty.NumberIntVal(1)})
	tuple := cty.TupleVal([]cty.Value{cty.NumberIntVal(1)})
	set := cty.SetVal([]cty.Value{cty.StringVal("b"), cty.StringVal("a")})
	for i, tt := range []struct {
		c    contract.Case
		want bool
	}{
		{contract.Case{Variable: "any", Value: tuple}, true},
		{contract.Case{Variable: "any", Value: list}, false},
		{contract.Case{Variable: "list", Value: list}, true},
		{contract.Case{Variable: "set", Value: set}, true},
		{contract.Case{Variable: "any", Value: set}, false},
		{contract.Case{Variable: "list", Value: list, Given: map[string]cty.Value{"any": list}}, false},
		{contract.Case{Variable: "any", Value: cty.NullVal(cty.DynamicPseudoType)}, true},
		{contract.Case{Variable: "ghost", Value: list}, false},
	} {
		if got := Writable(m, tt.c); got != tt.want {
			t.Errorf("row %d, %s: %v", i+1, tt.c.Variable, got)
		}
	}
}

func TestMissingInputs(t *testing.T) {
	m := parse(t, "variable \"size\" {\n  default = 3\n}\nvariable \"l\" {}\nvariable \"none\" {\n  default = null\n}\nvariable \"a\" {}\n")
	list := cty.TupleVal([]cty.Value{cty.StringVal("x")})
	lacks := contract.Case{Variable: "size", Value: cty.NumberIntVal(5), Accept: true}
	for _, tt := range []struct {
		name, want string
		c          contract.Case
	}{
		{"two missing", "[a l]", lacks},
		{"one given", "[a]", contract.Case{Variable: "size", Value: cty.NumberIntVal(5), Given: map[string]cty.Value{"l": list}}},
		{"a given null counts", "[]", contract.Case{Variable: "a", Given: map[string]cty.Value{"l": cty.NullVal(cty.DynamicPseudoType)}}},
		{"the tested variable has a value", "[a]", contract.Case{Variable: "l", Value: list}},
	} {
		if got := fmt.Sprint(MissingInputs(m, tt.c)); got != tt.want {
			t.Errorf("%s: got %s, want %s", tt.name, got, tt.want)
		}
	}
	if MissingInputs(nil, lacks) != nil {
		t.Error("no module, no answer")
	}
}
