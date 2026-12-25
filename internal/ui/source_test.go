package ui

import (
	"fmt"
	"strings"
	"testing"

	"github.com/Excoriate/tftest/pkg/diagnostic"
	"github.com/hashicorp/hcl/v2"
	"github.com/stretchr/testify/require"
)

// Every TOKEN is in a place that a report must not quote.
const marked = `variable "plain" {
  type    = string
  default = "TOKEN"
  validation {
    condition     = var.plain != "" && length(var.plain) < 9
    error_message = "TOKEN ${var.plain}"
  }
  validation {
    condition = var.plain != "a"
    error_message = join(" ", [
      "TOKEN",
    ])
  }
  validation {
    condition     = var.plain != "b"
    error_message = <<-EOT
      TOKEN
      TOKEN again
    EOT
  }
}
variable "list" {
  default = [
    "TOKEN",
  ]
}
variable "secret" {
  sensitive = true
  type      = string
  validation {
    condition     = var.secret != "TOKEN"
    error_message = "m"
  }
}
variable "short" {
  ephemeral = true
  validation {
    condition     = var.short != "TOKEN"
    error_message = "m"
  }
}
locals {
  copy = "TOKEN"
  many = ["x",
    "TOKEN"]
}
resource "terraform_data" "a" {
  count = var.plain == "" ? 0 : 1
  lifecycle {
    postcondition {
      condition     = self.id != ""
      error_message = "TOKEN"
    }
  }
}
check "c" {
  assert {
    condition     = true
    error_message = "TOKEN"
  }
}
`

var everyCommand = []string{inspect, lint, inputs, coverage, mutate, boundaries, "property", compare, computed, release, plan, verify, "test go", "report"}

// Results can point at any line, now or in a later version, so try them all.
func TestNoLineWithAValueIsQuoted(t *testing.T) {
	shown := map[int]bool{}
	// HCL allows one argument on a line, so only a file that does not parse can
	// hold a condition and its message together.
	together := strings.Replace(marked, "  validation {\n    condition     = var.plain != \"b\"", "  validation { condition = var.plain != \"b\" error_message = \"TOKEN\" }\n  validation {\n    condition     = var.plain != \"b\"", 1)
	require.NotEqual(t, marked, together)
	require.False(t, newSource([]byte(marked)).broken, "control: the whole file parses")
	for name, text := range map[string]string{"whole": marked, "torn": marked + "variable {", "cut": marked[:strings.Index(marked, "TOKEN again")], "one line": together} {
		for number := 1; number <= strings.Count(text, "\n")+1; number++ {
			at := hcl.Range{Filename: "a.tf", Start: hcl.Pos{Line: number, Column: 1}, End: hcl.Pos{Line: number, Column: 99}}
			var rs []diagnostic.Result
			for _, code := range []string{mismatch, "default", mutation, "number", message, "count"} {
				for _, status := range []diagnostic.Status{diagnostic.Fail, diagnostic.Error, diagnostic.Unknown} {
					rs = append(rs, diagnostic.New(status, code, "plain rule 1 edge 1", "m", at))
				}
			}
			for _, command := range everyCommand {
				got := render(t, command, rs, Options{Width: 120, Known: rs, Source: func(string) ([]byte, error) { return []byte(text), nil }})
				require.NotContains(t, got, "TOKEN", "%s, line %d", name, number)
				require.Contains(t, got, fmt.Sprintf("a.tf:%d:1", number), "the place is still named")
				if name == "whole" && strings.Contains(got, " | ") {
					shown[number] = true
				}
			}
		}
	}
	for _, text := range []string{`variable "plain"`, `length(var.plain) < 9`, "  validation {", "  count = "} {
		number := strings.Count(marked[:strings.Index(marked, text)], "\n") + 1
		require.True(t, shown[number], "line %d says nothing secret: %s", number, text)
	}
}

func TestRuleIsShownByItsCondition(t *testing.T) {
	number := strings.Count(marked[:strings.Index(marked, "  validation {")], "\n") + 1
	r := diagnostic.New(diagnostic.Fail, "coverage", "plain rule 1 positive", "witness missing", hcl.Range{Filename: "a.tf", Start: hcl.Pos{Line: number, Column: 3}, End: hcl.Pos{Line: number, Column: 13}})
	got := render(t, coverage, []diagnostic.Result{r}, Options{Width: 100, Source: func(string) ([]byte, error) { return []byte(marked), nil }})
	require.Contains(t, got, fmt.Sprintf("a.tf:%d:3\n", number))
	require.Contains(t, got, fmt.Sprintf(`%d | var.plain != "" && length(var.plain) < 9`, number+1))
}

func TestCoverageGapsAreExplained(t *testing.T) {
	for kind, want := range map[string]string{"positive": "a value this variable must accept", "isolated rejection": "a value that only this rule rejects"} {
		gap := diagnostic.New(diagnostic.Fail, coverage, "x rule 1 "+kind, "witness missing", hcl.Range{})
		got := render(t, coverage, []diagnostic.Result{gap}, Options{Width: 100})
		require.Contains(t, got, want)
		require.NotContains(t, got, "witness")
		gap.Status, gap.Message = diagnostic.Unknown, "witness not established; some cases could not be evaluated"
		require.Contains(t, render(t, coverage, []diagnostic.Result{gap}, Options{Width: 100}), "could not be evaluated")
	}
}

func TestEditsAreExplained(t *testing.T) {
	const text = "x = a < 1 && b >= 2 || can(regex(\"^q$\", c))\n"
	whole := hcl.Range{Filename: "a.tf", Start: hcl.Pos{Line: 1, Column: 5, Byte: 4}, End: hcl.Pos{Line: 1, Column: 44, Byte: 44}}
	part := func(s string) hcl.Range {
		i := strings.Index(text, s)
		return hcl.Range{Filename: "a.tf", Start: hcl.Pos{Line: 1, Column: i + 1, Byte: i}, End: hcl.Pos{Line: 1, Column: i + 1 + len(s), Byte: i + len(s)}}
	}
	const plainEnd = "survived; add a distinguishing case"
	for _, tt := range []struct {
		subject, message string
		at               hcl.Range
		want, place      string
	}{
		{"n rule 1 disabled", plainEnd, whole, "No case needs this rule", "a.tf:1:5"},
		{"n rule 1 edge 1", plainEnd, whole, "No case tells < from <= here", "a.tf:1:7"},
		{"n rule 1 edge 2", plainEnd, whole, "No case tells >= from > here", "a.tf:1:16"},
		{"n rule 1 edge 2", "survived; an input that exposes it exists", part(">="), "No case tells >= from > here", "a.tf:1:16"},
		{"n rule 1 edge 9", plainEnd, whole, "No case sits exactly on one", "a.tf:1:5"},
		{"n rule 1 logic 1", plainEnd, part("&&"), "No case tells && from || here", "a.tf:1:11"},
		{"n rule 1 anchor 1", plainEnd, part("^"), "No case needs the ^ that anchors", "a.tf:1:35"},
		{"n rule 1 literal 1", "survived; no input that exposes it found in 9 tries; one may still exist", part("q"), "allowed value. Search: no input that exposes it found in 9 tries; one may still exist.", ""},
		{"n rule 1 later 1", plainEnd, whole, plainEnd, "a.tf:1:5"}, // a kind this version does not know
	} {
		r := diagnostic.New(diagnostic.Fail, mutation, tt.subject, tt.message, tt.at)
		got := render(t, mutate, []diagnostic.Result{r}, Options{Width: 200, Source: func(string) ([]byte, error) { return []byte(text), nil }})
		joined := strings.Join(strings.Fields(got), " ")
		require.Contains(t, joined, tt.want, tt.subject)
		require.Contains(t, got, tt.place+"\n", tt.subject)
		require.Contains(t, got, "FAIL     "+tt.subject+"\n")
	}
	r := diagnostic.New(diagnostic.Pass, mutation, "n rule 1 edge 1", "killed by suite case 1", whole)
	require.NotContains(t, render(t, mutate, []diagnostic.Result{r}, Options{}), "No case")
}

func TestComputedShowsEveryAnswer(t *testing.T) {
	var rs []diagnostic.Result
	for i := range 30 {
		rs = append(rs, diagnostic.New(diagnostic.Pass, "can-wait", fmt.Sprintf("var.v%d rule 1", i), fmt.Sprintf("can wait %d", i), hcl.Range{}))
	}
	rs = append(rs, diagnostic.New(diagnostic.Pass, "must-be-known", "var.n for_each", "must be known at plan", hcl.Range{}),
		diagnostic.New(diagnostic.Unknown, "undecided", "var.o rule 2", "could not be decided", hcl.Range{}))
	for _, width := range []int{40, 80} {
		got := strings.Join(strings.Fields(render(t, computed, rs, Options{Width: width})), " ")
		for i := range 30 {
			require.Contains(t, got, fmt.Sprintf("var.v%d rule 1 can wait %d", i, i))
		}
		require.Contains(t, got, "var.n for_each must be known at plan")
		require.Contains(t, got, "could not be decided")
	}
}

// Every TOKEN is a value in a place that the first list does not have.
const hidingPlaces = `# TOKEN above
variable "one" { type = object({ k = optional(string, "TOKEN"), n = optional(number, 5) }) }
variable "deep" { # TOKEN
  description = "TOKEN"
  type = object({ // TOKEN
    a = string /* TOKEN */
    b = optional(object({ c = optional(string, "TOKEN") }), { c = "TOKEN" })
    d = optional(list(string), ["TOKEN",
      "TOKEN"])
    e = optional(string, <<-EOT
      TOKEN
    EOT
    )
    f = string
    g = optional(bool, true)
    h = optional(object({}), {})
    i = optional(number)
  })
  default = null
  nullable = "TOKEN"
  strange = ["TOKEN", 12]
  validation {
    condition = length(var.deep.a) > 3 && ( # TOKEN
      /* TOKEN
      TOKEN */ var.deep.a != "" ||
      var.deep.a != <<EOT
TOKEN
  ${var.deep.f} TOKEN
EOT
    )
    error_message = "m"
  }
}
output "o" {
  description = "TOKEN"
  value = { TOKEN = var.one, b = "TOKEN" }
}
output "keys" {
  value = { TOKEN = var.one }
}
output "p" {
  value = var.deep["TOKEN"].x
}
output "q" {
  value = [for k in ["a"] : "${k}TOKEN"]
}
resource "terraform_data" "many" {
  for_each = toset(["TOKEN"])
  input    = "TOKEN"
  triggers_replace = {
    "TOKEN" = 1
    (var.one.k) = "TOKEN"
  }
  provisioner "local-exec" {
    command = "TOKEN"
  }
  dynamic "x" {
    for_each = var.deep
    content { TOKEN = x.value }
  }
}
data "d" "d" {
  count = var.one == null ? 0 : 1
  query = f(["TOKEN"]).a["TOKEN"]
}
module "m" {
  source = "./m"
  name   = "TOKEN"
  other  = var.one
}
provider "p" {
  access_key = "TOKEN"
}
`

// Results can start and end anywhere, also with byte offsets only or columns only.
func TestNoRangeQuotesAValue(t *testing.T) {
	text := []byte(hidingPlaces)
	src := newSource(text)
	require.False(t, src.broken, "control: the file parses")
	shown := map[string]bool{}
	line, column := 1, 1
	for i, c := range text {
		for _, start := range []hcl.Pos{{Line: line, Column: column, Byte: i}, {Line: line, Column: column}} {
			for _, end := range []hcl.Pos{{Line: line, Column: column + 3, Byte: i + 3}, {Line: line + 40, Column: 1, Byte: len(text)}, {}} {
				r := diagnostic.New(diagnostic.Fail, "x", "s", "m", hcl.Range{Filename: "a.tf", Start: start, End: end})
				p := page{width: 300, source: func(string) sourceFile { return src }}
				p.problem([]check{newCheck(&r)})
				_, code, ok := strings.Cut(p.String(), " | ")
				if !ok {
					continue
				}
				code, _, _ = strings.Cut(code, "\n")
				shown[code] = true
				// The name of an argument is not a value.
				require.NotContains(t, strings.TrimPrefix(code, "TOKEN = x"), "TOKEN", "%+v", start)
				require.NotContains(t, code, "12", "%+v", start)
			}
		}
		column++
		if c == '\n' {
			line, column = line+1, 1
		}
	}
	// These hold a value that the marker cannot stand for.
	for _, hidden := range []string{"g = optional(bool, true)", "h = optional(object({}), {})", "default = null"} {
		require.Contains(t, hidingPlaces, hidden)
		require.False(t, shown[hidden], hidden)
	}
	for _, want := range []string{
		"i = optional(number)", `variable "one" {`, `variable "deep" {`, "type = object({", "a = string", "f = string", `var.deep.a != <<EOT`,
		"length(var.deep.a) > 3 && (", `output "o" {`, "count = var.one == null ? 0 : 1", "for_each = var.deep", "other  = var.one", `resource "terraform_data" "many" {`,
	} {
		require.True(t, shown[want], "says nothing secret: %s\n%v", want, shown)
	}
}

// Nothing says where a value ends in a file that does not parse.
func TestBrokenFileQuotesLittle(t *testing.T) {
	for text, want := range map[string]bool{
		"variable {": true, "variable \"a\" {": true, "  type = string)": true, "  condition = var.a >": true, "output \"x\"": true,
		"password = TOKEN": false, "  TOKEN": false, "variable \"a\" { x = TOKEN": false, "  type = \"TOKEN": false,
		"  condition = var.a > # TOKEN": false, "x = <<EOT\nvariable \"TOKEN\" {": false, "/*\ntype = TOKEN": false,
		"  type = optional(string, TOKEN": false, "description = \"\n  type = TOKEN": false, "variable \"a\" { # TOKEN": false,
	} {
		src := newSource([]byte(text + "\n}}}"))
		require.True(t, src.broken, text)
		number := strings.Count(text, "\n") + 1
		line, start, ok := sourceLine(src.text, number)
		require.True(t, ok)
		_, _, shown := src.quotable(line, start, 0)
		require.Equal(t, want, shown, text)
	}
}
