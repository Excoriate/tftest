package contract

import (
	"github.com/Excoriate/tftest/pkg/diagnostic"
	"testing"
)

func TestPatterns(t *testing.T) {
	cases := []struct {
		expr string
		want diagnostic.Status
	}{
		{`can(regex("(a)", var.x))`, diagnostic.Pass},
		{`can(regexall("(?P<n>a)(b)", var.x))`, diagnostic.Error},
		{`can(regex("[", var.x))`, diagnostic.Error},
		{`can(regex(local.pattern, var.x))`, diagnostic.Unknown},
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
	}
}
