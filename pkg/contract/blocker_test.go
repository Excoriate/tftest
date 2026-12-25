package contract

import (
	"strings"
	"testing"

	"github.com/Excoriate/tftest/pkg/diagnostic"
	"github.com/zclconf/go-cty/cty"
)

func TestUndecidedNamesItsCause(t *testing.T) {
	const prelude = `
variable "unset" { type = string }
variable "o" {
  type    = object({ n = number })
  default = { n = null }
}
locals {
  host   = cidrhost(var.o.n, 1)
  via    = local.host
  needs  = "${var.unset}-a"
}
`
	for _, tt := range []struct {
		condition, cause string
		gate             bool // stopped before evaluation
	}{
		{`cidrhost(var.x, 1) == ""`, "function cidrhost is not supported offline", true},
		{`can(cidrhost(var.x, 1))`, "function cidrhost is not supported offline", true},
		{`try(tonumber(var.x), 0) == 0`, "function tonumber is not supported offline", true},
		{`var.x == "a" || can(local.via)`, "function cidrhost is not supported offline", true},
		{`can(length([var.x]...))`, "function length is not supported offline with expanded arguments", true},
		{`can(length(var.x, var.x))`, "function length has the wrong number of arguments", true},
		{`can(startswith(var.x))`, "function startswith has the wrong number of arguments", true},
		{`var.x != data.aws_ami.this["secret"].id`, "reference data.aws_ami.this is not supported offline", true},
		{`var.x != path.module`, "reference path.module is not supported offline", true},
		{`var.x != var.unset`, "var.unset has no value", false},
		{`can(startswith(var.unset, var.x))`, "var.unset has no value", false},
		{`var.x != local.needs`, "var.unset has no value", false},
		{`regex("z", var.x) == "z"`, "function regex failed for this case", false},
		{`var.x != "" && var.o.n > 1`, "evaluation failed at var.o.n", false},
		{`var.x`, "the result has the wrong type or is null", false},
	} {
		t.Run(tt.condition, func(t *testing.T) {
			m := parseModule(t, prelude+"variable \"x\" {\n type = string\n validation {\n condition = "+tt.condition+"\n error_message = \"m\"\n }\n}")
			r, _ := Evaluate(m, Case{Variable: "x", Value: cty.StringVal("secret")})
			if r.Status != diagnostic.Unknown || r.Code != "expression" || r.Message != "Undecided: "+tt.cause {
				t.Fatalf("got %#v", r)
			}
			lint := Lint(m)
			if tt.gate != (len(lint) == 1 && lint[0].Message == r.Message && lint[0].Code == "expression") {
				t.Fatalf("lint disagrees with the gate: %v", lint)
			}
		})
	}
}

func TestUndecidedMessageNamesItsCause(t *testing.T) {
	for message, cause := range map[string]string{
		`format("%s", var.x)`:     "function format is not supported offline",
		`"${regex("z", var.x)}!"`: "function regex failed for this case",
	} {
		m := parseModule(t, "variable \"x\" {\n type = string\n validation {\n condition = var.x == \"\"\n error_message = "+message+"\n }\n}")
		r, _ := Evaluate(m, Case{Variable: "x", Value: cty.StringVal("secret")})
		status, text := diagnostic.Unknown, "Undecided: in error_message, "
		if strings.Contains(cause, "failed") { // an engine reports the failure, whatever the condition says
			status, text = diagnostic.Error, "The validation fails in error_message, "
		}
		if r.Status != status || r.Code != "message" || r.Message != text+cause {
			t.Errorf("got %#v", r)
		}
	}
}

// A value nobody set does not block a rule that is decided without it.
func TestMissingValueBlocksOnlyWhenNeeded(t *testing.T) {
	m := parseModule(t, `
variable "unset" { type = string }
variable "x" {
  type = string
  validation {
    condition     = var.x == "a" || var.x == var.unset
    error_message = "m"
  }
}`)
	if r, _ := Evaluate(m, Case{Variable: "x", Value: cty.StringVal("a"), Accept: true}); r.Status != diagnostic.Pass {
		t.Errorf("decided rule blocked: %v", r)
	}
	r, _ := Evaluate(m, Case{Variable: "x", Value: cty.StringVal("b"), Accept: true})
	if r.Status != diagnostic.Unknown || !strings.Contains(r.Message, "var.unset") {
		t.Errorf("got %v", r)
	}
	r, _ = Evaluate(m, Case{Variable: "x", Value: cty.StringVal("b"), Accept: true, Given: given("unset", cty.StringVal("b"))})
	if r.Status != diagnostic.Pass {
		t.Errorf("given value did not settle the rule: %v", r)
	}
	// Nor does it hold back a rule that only reads a default beside it.
	m = parseModule(t, declare("unset", "string", "")+declare("y", "string", `"a"`, `var.y != var.unset`)+declare("x", "string", "", `var.x != var.y`))
	if r, _ := Evaluate(m, Case{Variable: "x", Value: cty.StringVal("b"), Accept: true}); r.Status != diagnostic.Pass {
		t.Errorf("a value missing for the rule of a default: %v", r)
	}
}

func TestHiddenMessageIsUndecided(t *testing.T) {
	for _, tt := range []struct {
		message, cause string
	}{
		{`"got ${var.pw}"`, "var.pw is sensitive and Terraform refuses to show it"},
		{`"got ${local.outer}"`, "var.pw is sensitive and Terraform refuses to show it"},
		{`"size ${length(var.pw)}"`, "var.pw is sensitive and Terraform refuses to show it"},
		{`"got ${nonsensitive(var.pw)}"`, "function nonsensitive is not supported offline"},
		{`"got ${var.token}"`, "var.token is ephemeral and Terraform refuses to show it"},
		{`"got ${var.open}"`, ""},
	} {
		m := parseModule(t, `
variable "pw" {
  type      = string
  default   = "secret"
  sensitive = true
}
variable "token" {
  type      = string
  default   = "secret"
  ephemeral = true
}
variable "open" {
  type      = string
  default   = "o"
  sensitive = false
}
variable "x" {
  type = string
  validation {
    condition     = var.x != "bad" && var.pw != ""
    error_message = `+tt.message+`
  }
}
locals {
  outer = local.inner
  inner = "${var.pw}!"
}`)
		r, _ := Evaluate(m, Case{Variable: "x", Value: cty.StringVal("bad")})
		a, _ := Evaluate(m, Case{Variable: "x", Value: cty.StringVal("bad"), Accept: true})
		if tt.cause == "" && a.Status != diagnostic.Fail || tt.cause != "" && a != r {
			t.Errorf("%s: the expectation changes what an engine reports: %#v", tt.message, a)
		}
		if tt.cause == "" {
			if r.Status != diagnostic.Pass {
				t.Errorf("%s: %#v", tt.message, r)
			}
			continue
		}
		if r.Status != diagnostic.Unknown || r.Code != "message" || r.Message != "Undecided: in error_message, "+tt.cause {
			t.Errorf("%s: %#v", tt.message, r)
		}
	}
	// The engine shows no message for an accepted value.
	m := parseModule(t, "variable \"x\" {\n type = string\n sensitive = true\n validation {\n condition = var.x != \"bad\"\n error_message = \"no ${var.x}\"\n }\n}")
	if r, _ := Evaluate(m, Case{Variable: "x", Value: cty.StringVal("ok"), Accept: true}); r.Status != diagnostic.Pass {
		t.Errorf("accepted value: %#v", r)
	}
}
