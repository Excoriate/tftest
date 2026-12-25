package ui

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/Excoriate/tftest/internal/terminal"
	"github.com/Excoriate/tftest/pkg/diagnostic"
	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
)

// opposite pairs each operator an edit replaces with what it becomes.
var opposite = map[string]string{"<": "<=", "<=": "<", ">": ">=", ">=": ">", "&&": "||", "||": "&&"}

// inWords says what it means that a suite does not notice an edit. Of the source
// it repeats only operators and anchors.
func inWords(kind, source string) string {
	other, operator := opposite[source]
	switch kind {
	case "disabled":
		return "No case needs this rule: without it, every case still passes."
	case "edge":
		if operator {
			return fmt.Sprintf("No case tells %s from %s here: add one exactly at the limit.", source, other)
		}
		return "No case sits exactly on one of this rule's limits."
	case "logic":
		if operator {
			return fmt.Sprintf("No case tells %s from %s here.", source, other)
		}
		return "No case tells && from || in this rule."
	case "anchor":
		if source == "^" || source == "$" {
			return fmt.Sprintf("No case needs the %s that anchors this pattern.", source)
		}
		return "No case needs an anchor of this pattern."
	case "literal":
		return "No case depends on this allowed value."
	}
	return ""
}

// gapInWords says what a missing coverage witness is. The view uses the same words.
func gapInWords(subject string) string {
	switch {
	case strings.HasSuffix(subject, " positive"):
		return "No case shows a value this variable must accept."
	case strings.HasSuffix(subject, " isolated rejection"):
		return "No case has a value that only this rule rejects."
	}
	return ""
}

// explained replaces the message of a coverage gap or a surviving edit, and points at the operator
// it changes. The subject only counts edits, as in "name rule 1 edge 2".
func (c check) explained(src []byte) check {
	if why := gapInWords(c.subject); why != "" && c.status == diagnostic.Fail && c.code == coverage {
		c.message = why
		return c
	}
	words := strings.Fields(c.subject)
	if c.status != diagnostic.Fail || c.code != mutation || len(words) < 2 {
		return c
	}
	kind, number := words[len(words)-1], 0
	if n, err := strconv.Atoi(kind); err == nil {
		kind, number = words[len(words)-2], n
	}
	source := slice(src, c.at)
	if at, ok := comparison(source, c.at, number); ok && kind == "edge" {
		c.at, c.location, source = at, place(at), slice(src, at)
	}
	why := inWords(kind, source)
	if why == "" {
		return c
	}
	_, search, _ := strings.Cut(c.message, "; ")
	if strings.HasPrefix(search, "no") { // the search came back without a case
		why += " Search: " + search + "."
	}
	c.message = why
	return c
}

func slice(src []byte, at hcl.Range) string {
	if at.Start.Byte < 0 || at.End.Byte < at.Start.Byte || at.End.Byte > len(src) {
		return ""
	}
	return string(src[at.Start.Byte:at.End.Byte])
}

// comparison finds the nth comparison of a condition, or the only one when the
// range already is that operator.
func comparison(source string, at hcl.Range, n int) (hcl.Range, bool) {
	tokens, diags := hclsyntax.LexExpression([]byte(source), at.Filename, at.Start)
	if source == "" || diags.HasErrors() {
		return at, false
	}
	seen := 0
	for _, t := range tokens {
		switch t.Type {
		case hclsyntax.TokenLessThan, hclsyntax.TokenLessThanEq, hclsyntax.TokenGreaterThan, hclsyntax.TokenGreaterThanEq:
			seen++
			if seen == n || string(t.Bytes) == source {
				return t.Range, true
			}
		}
	}
	return at, false
}

func place(at hcl.Range) string {
	s := terminal.Clean(at.Filename)
	if s != "" && at.Start.Line > 0 {
		s += fmt.Sprintf(":%d:%d", at.Start.Line, at.Start.Column)
	}
	return s
}
