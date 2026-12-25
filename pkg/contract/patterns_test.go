package contract

import (
	"strings"
	"testing"

	"github.com/Excoriate/tftest/pkg/diagnostic"
)

func TestPatternsOfAnIncompleteVariable(t *testing.T) {
	for want, v := range map[string]*Variable{"a variable": nil, "x": {Name: "x", Rules: []Rule{{}}}} {
		got := Patterns(v)
		if len(got) != 1 || got[0].Status != diagnostic.Unknown || got[0].Subject != want || !strings.Contains(got[0].Message, "the declaration of "+want+" is missing") {
			t.Errorf("%s: %#v", want, got)
		}
	}
}

func TestPatterns(t *testing.T) {
	cases := []struct {
		expr string
		want diagnostic.Status
	}{
		{`can(regex("(a)", var.x))`, diagnostic.Pass},
		{`can(regexall("(?P<n>a)(b)", var.x))`, diagnostic.Error},
		{`can(regex("[", var.x))`, diagnostic.Error},
		{`can(regex(local.pattern, var.x))`, diagnostic.Unknown},
		// The engines turn a number or boolean into text first.
		{`can(regex(1, var.x))`, diagnostic.Pass},
		{`can(regexall(1.5, var.x))`, diagnostic.Pass},
		{`can(regex(true, var.x))`, diagnostic.Pass},
		{`can(regex(1/0, var.x))`, diagnostic.Error}, // "+Inf" repeats nothing
		{`can(regex(null, var.x))`, diagnostic.Error},
		{`can(regex([], var.x))`, diagnostic.Error},
		{`can(regex("x")) && var.x != ""`, diagnostic.Error},
		{`can(regex(["a", var.x]...)) && var.x != ""`, diagnostic.Unknown},
	}
	for _, tc := range cases {
		src := "variable \"x\" {\n validation {\n condition = " + tc.expr + "\n error_message = \"no\"\n }\n}"
		m, ds := Parse("x.tf", []byte(src))
		if len(ds) != 0 {
			t.Fatalf("%s: %#v", tc.expr, ds)
		}
		got := Patterns(m.Variables["x"])
		if len(got) != 1 || got[0].Status != tc.want || got[0].Range.Filename != "x.tf" {
			t.Errorf("%s: %#v", tc.expr, got)
		}
		if noText := strings.Contains(tc.expr, "null") || strings.Contains(tc.expr, "[],"); noText != (got[0].Message == "Regex pattern must be a string") {
			t.Errorf("%s: %s", tc.expr, got[0].Message)
		}
	}
}
