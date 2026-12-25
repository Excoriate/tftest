package ui

import (
	"bytes"
	"regexp"
	"slices"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"
)

const (
	variableBlock = "variable"
	defaultValue  = "default" // the argument, and the code of a problem with it
)

// sourceFile says what a report may quote of one file. Everything else may hold a
// value, so it is not quoted.
type sourceFile struct {
	text   []byte
	shown  []hcl.Range       // block headers and arguments
	masked []hcl.Range       // values inside them
	notes  []hcl.Range       // comments
	limits []hcl.Range       // variables with a rule that compares sizes
	rules  map[int]hcl.Range // conditions by the line of their validation block
	broken bool
}

// telling replaces the first line of a validation block, which is the same for
// every rule, by the condition.
func (s sourceFile) telling(at hcl.Range) hcl.Range {
	if condition, ok := s.rules[at.Start.Line]; ok {
		return condition
	}
	return at
}

// cached reads each file once. An unreadable file only costs the excerpt.
func cached(read func(string) ([]byte, error)) func(string) sourceFile {
	files := map[string]sourceFile{}
	return func(name string) sourceFile {
		if read == nil || name == "" {
			return sourceFile{}
		}
		src, seen := files[name]
		if !seen {
			if b, err := read(name); err == nil {
				src = newSource(b)
			}
			files[name] = src
		}
		return src
	}
}

// newSource finds what a report may quote: the header of a block, the condition of
// a rule, and other arguments apart from the literals in them.
func newSource(text []byte) sourceFile {
	file, diags := hclsyntax.ParseConfig(text, "", hcl.InitialPos)
	src := sourceFile{text: text, rules: map[int]hcl.Range{}, broken: diags.HasErrors()}
	if src.broken {
		return src
	}
	tokens, _ := hclsyntax.LexConfig(text, "", hcl.InitialPos)
	var opened hcl.Range
	for _, t := range tokens {
		switch t.Type {
		case hclsyntax.TokenComment:
			src.notes = append(src.notes, t.Range)
		case hclsyntax.TokenOHeredoc:
			opened = t.Range
		case hclsyntax.TokenCHeredoc:
			src.masked = append(src.masked, hcl.Range{Start: opened.End, End: t.Range.Start})
		}
	}
	body := file.Body.(*hclsyntax.Body)
	src.arguments(body, "")
	for _, b := range body.Blocks {
		src.block(b)
	}
	return src
}

func (s *sourceFile) block(b *hclsyntax.Block) {
	switch b.Type {
	case "locals":
		return
	case variableBlock:
		if flagged(b, "sensitive") || flagged(b, "ephemeral") {
			return
		}
		if comparesSizes(b, s.text) {
			s.limits = append(s.limits, b.Range())
		}
		for _, rule := range b.Body.Blocks {
			if a := rule.Body.Attributes["condition"]; a != nil {
				s.rules[rule.Range().Start.Line] = a.Expr.Range()
			}
		}
	}
	end := b.OpenBraceRange.End
	if len(b.Body.Attributes)+len(b.Body.Blocks) == 0 {
		end = b.CloseBraceRange.End
	}
	s.shown = append(s.shown, hcl.Range{Start: b.TypeRange.Start, End: end})
	s.arguments(b.Body, b.Type)
	for _, inner := range b.Body.Blocks {
		s.block(inner)
	}
}

func (s *sourceFile) arguments(body *hclsyntax.Body, block string) {
	for name, a := range body.Attributes {
		switch name {
		case defaultValue, "description", "error_message":
			continue
		}
		s.shown = append(s.shown, a.Range())
		if block == "validation" && name == "condition" {
			continue // a person cannot read a rule without its literals
		}
		s.mask(a.Expr, block == variableBlock && name == "type")
	}
}

// mask finds the values written in an expression. What says nothing about an
// input stays: null, true, false, "", 0 and 1. In a type, the names of attributes
// stay too, but no default does.
func (s *sourceFile) mask(expr hclsyntax.Expression, isType bool) {
	hide := func(r hcl.Range) { s.masked = append(s.masked, r) }
	_ = hclsyntax.VisitAll(expr, func(node hclsyntax.Node) hcl.Diagnostics {
		switch n := node.(type) {
		case *hclsyntax.LiteralValueExpr:
			if !harmless(n.Val) {
				hide(n.Range())
			}
		case *hclsyntax.ObjectConsKeyExpr:
			if !isType {
				hide(n.Range())
			}
		case *hclsyntax.FunctionCallExpr:
			if isType && n.Name == "optional" && len(n.Args) > 1 {
				hide(hcl.RangeBetween(n.Args[1].Range(), n.Args[len(n.Args)-1].Range()))
			}
		case *hclsyntax.ScopeTraversalExpr:
			s.maskKeys(n.Traversal)
		case *hclsyntax.RelativeTraversalExpr:
			s.maskKeys(n.Traversal)
		}
		return nil
	})
}

func (s *sourceFile) maskKeys(steps hcl.Traversal) {
	for _, step := range steps {
		if index, ok := step.(hcl.TraverseIndex); ok && !harmless(index.Key) {
			s.masked = append(s.masked, index.SrcRange)
		}
	}
}

func harmless(v cty.Value) bool {
	switch {
	case v.IsNull(), v.Type() == cty.Bool:
		return true
	case v.Type() == cty.String:
		return v.AsString() == ""
	}
	return v.RawEquals(cty.NumberIntVal(0)) || v.RawEquals(cty.NumberIntVal(1))
}

// flagged reports an attribute that is anything but a plain false.
func flagged(b *hclsyntax.Block, name string) bool {
	a := b.Body.Attributes[name]
	if a == nil {
		return false
	}
	v, diags := a.Expr.Value(nil)
	return diags.HasErrors() || !v.RawEquals(cty.False)
}

func comparesSizes(b *hclsyntax.Block, text []byte) bool {
	return slices.ContainsFunc(b.Body.Blocks, func(rule *hclsyntax.Block) bool {
		condition := rule.Body.Attributes["condition"]
		if condition == nil {
			return false
		}
		at := condition.Expr.Range()
		_, found := comparison(slice(text, at), at, 1)
		return found
	})
}

func covers(ranges []hcl.Range, line int) bool {
	return slices.ContainsFunc(ranges, func(r hcl.Range) bool { return r.Start.Line <= line && line <= r.End.Line })
}

var (
	// opening marks start a part that may hold a value. When a file does not
	// parse, nothing says where that part ends.
	opening = [][]byte{
		[]byte("error_message"), []byte("description"), []byte("default"), []byte("locals"), []byte("optional"),
		[]byte("<<"), []byte("/*"),
	}
	// plainLine is what may be quoted of such a file.
	plainLine = regexp.MustCompile(`^\s*(variable|output|validation|resource|data|module)[\s\w"-]*\{?\s*$|^\s*type\s*=[^"#/]*$|^\s*condition\s*=[^#/]*$`)
)

// quotable returns the part of a line around an offset that may be quoted. A part
// with a value in it is not quoted at all, and one with a comment up to there.
func (s sourceFile) quotable(line []byte, start, at int) (from, to int, ok bool) {
	if s.broken {
		has := func(text []byte) func([]byte) bool {
			return func(word []byte) bool { return bytes.Contains(text, word) }
		}
		return 0, len(line), plainLine.Match(line) && !slices.ContainsFunc(opening, has(s.text[:start+len(line)])) &&
			!slices.ContainsFunc([][]byte{[]byte("sensitive"), []byte("ephemeral")}, has(s.text))
	}
	overlap := func(r hcl.Range) (int, int, bool) {
		a, b := max(r.Start.Byte-start, from), min(r.End.Byte-start, to)
		return a, b, a < b
	}
	for _, r := range s.shown {
		from, to = 0, len(line)
		if from, to, ok = overlap(r); !ok {
			continue
		}
		if len(bytes.TrimSpace(line[:from])) == 0 {
			from = 0
		}
		for _, note := range s.notes {
			if a, _, found := overlap(note); found {
				to = a
			}
		}
		hidden := slices.ContainsFunc(s.masked, func(r hcl.Range) bool { _, _, found := overlap(r); return found })
		if from <= at && at <= to && from < to && !hidden {
			return from, to, true
		}
	}
	return 0, 0, false
}
