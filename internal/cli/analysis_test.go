package cli

import (
	"strings"
	"testing"
)

// A report says what was found. What the engines answer to each of these modules is in
// the fifth review: a caller's known prefix settles the count on every version, no call
// that the rule accepts has a failing message, and the default of y is a good one.
func TestReportsClaimOnlyWhatWasFound(t *testing.T) {
	t.Chdir(t.TempDir())
	const count = "resource \"terraform_data\" \"b\" {\n  count = var.enabled || var.x%s ? 1 : 0\n}\nvariable \"enabled\" {\n  type = bool\n  default = true\n}\nvariable \"x\" {\n  type = %s\n}\n"
	module := func(test, ty string) string {
		return strings.Replace(strings.Replace(count, "%s", test, 1), "%s", ty, 1)
	}
	x := "variable \"x\" {\n  type = string\n  default = \"a\"\n}\n"
	y := func(condition, message string) string {
		return x + "variable \"y\" {\n  default = \"b\"\n  validation {\n    condition = " + condition + "\n    error_message = " + message + "\n  }\n}\n"
	}
	put(t, "text/main.tf", module(` != ""`, "any"), "text/tftest.yaml", "variables: {x: {accept: [id-a]}, enabled: {accept: [true]}}\n",
		"flag/main.tf", module("", "bool"), "flag/tftest.yaml", "variables: {x: {accept: [true]}, enabled: {accept: [true]}}\n",
		"old/main.tf", x,
		"message/main.tf", y(`var.x != null && var.y == "b"`, `"Bad ${var.x}"`),
		"condition/main.tf", y(`var.y == split("-", var.x)[1]`, `"No."`),
		"default/main.tf", y(`var.y == "c"`, `"No."`))
	const before = "before Terraform 1.12 and OpenTofu 1.10, plan "
	for _, tt := range []struct {
		name, command string
		code          int
		has, lacks    string
	}{
		{"a text can start in a known way", "computed text", 0, "PASS engine-dependent var.x count: depends on the version: " + before + "can fail to settle this count; the caller's value decides", "var.x count: depends on the version: " + before + "cannot"},
		{"also with older engines", "computed text --older-engines", 2, "UNKNOWN engine-dependent var.x count: the caller's value decides", "PASS engine-dependent var.x"},
		{"a boolean cannot", "computed flag", 0, "PASS engine-dependent var.x count: depends on the version: " + before + "cannot settle this count and fails", "the caller's value decides"},
		{"a message that fails with its condition", "release old --against message", 1, "FAIL break-message y rule 1: The error message of this rule fails, and the plan with it (", "accepts"},
		{"a condition that fails", "release old --against condition", 1, "FAIL break-value y rule 1: This expression fails", "default"},
		{"a default that is rejected", "release old --against default", 1, "FAIL break-default y rule 1: A rule rejects the default", "break-value"},
	} {
		code, out, _ := run(t, "", strings.Fields(tt.command)...)
		if code != tt.code || !strings.Contains(out, tt.has) || strings.Contains(out, tt.lacks) {
			t.Errorf("%s: exit %d\n%s", tt.name, code, out)
		}
	}
}
