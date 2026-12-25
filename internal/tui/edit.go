package tui

import (
	"bytes"
	"cmp"
	"errors"
	"maps"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/Excoriate/tftest/pkg/contract"
	"github.com/Excoriate/tftest/pkg/diagnostic"
	"github.com/zclconf/go-cty/cty"
	"go.yaml.in/yaml/v3"
)

var (
	errPresent = errors.New("the suite already has this case")
	errNoPlace = errors.New("this file has no place where the case fits without changing other lines")
	errNotUTF8 = errors.New("the file is not UTF-8 text")
)

// addCase inserts one case into the text of a suite. The result is src with a
// single run of bytes added, and it reads back as the old cases plus c. Encoding
// the parsed file again would lose the person's layout.
func addCase(src []byte, m *contract.Module, c contract.Case) (out []byte, line int, err error) {
	old, err := contract.ParseSuite(src)
	if err != nil {
		return nil, 0, err
	}
	if !utf8.Valid(src) || bytes.IndexByte(src, 0) >= 0 { // YAML also reads UTF-16
		return nil, 0, errNotUTF8
	}
	c, err = asRead(c)
	if err != nil {
		return nil, 0, err
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(src, &doc); err != nil || len(doc.Content) != 1 {
		return nil, 0, errNoPlace
	}
	root := doc.Content[0]
	shared := keys(child(root, "given"))
	if slices.ContainsFunc(old.Cases, func(o contract.Case) bool { return fulfils(o, c, shared) }) {
		return nil, 0, errPresent
	}
	places, err := newLayout(src, root).places(c)
	if err != nil {
		return nil, 0, err
	}
	for _, p := range places {
		out := slices.Concat(src[:p.at], []byte(p.text), src[p.at:])
		if adds(out, old, m, c, shared) {
			at := p.at
			for n := breakAt(out, at); n > 0; n = breakAt(out, at) {
				at += n
			}
			return out, len(lineStarts(out[:at])), nil
		}
	}
	return nil, 0, errNoPlace
}

// asRead returns c with the types ParseSuite gives it.
func asRead(c contract.Case) (contract.Case, error) {
	b, err := contract.FormatSuite(contract.Suite{Cases: []contract.Case{c}})
	if err != nil {
		return c, err
	}
	s, err := contract.ParseSuite(b)
	if err != nil {
		return c, err
	}
	return s.Cases[0], nil
}

// adds reports whether out holds the old cases in their order, plus one that is
// c and that the module satisfies.
func adds(out []byte, old contract.Suite, m *contract.Module, c contract.Case, shared []string) bool {
	s, err := contract.ParseSuite(out)
	if err != nil || s.Module != old.Module || len(s.Cases) != len(old.Cases)+1 {
		return false
	}
	at := 0
	for at < len(old.Cases) && same(s.Cases[at], old.Cases[at]) {
		at++
	}
	if !slices.EqualFunc(s.Cases[at+1:], old.Cases[at:], same) || !fulfils(s.Cases[at], c, shared) {
		return false
	}
	r, _ := contract.Evaluate(m, s.Cases[at])
	return r.Status == diagnostic.Pass
}

func same(a, b contract.Case) bool {
	return a.Variable == b.Variable && a.Accept == b.Accept && a.Message == b.Message &&
		a.Value.RawEquals(b.Value) && maps.EqualFunc(a.Given, b.Given, cty.Value.RawEquals)
}

// fulfils reports whether got is want. The file's shared given values may add to
// what want gives, because they apply to every case in it.
func fulfils(got, want contract.Case, shared []string) bool {
	given := maps.Clone(got.Given)
	maps.DeleteFunc(given, func(name string, _ cty.Value) bool {
		_, asked := want.Given[name]
		return !asked && slices.Contains(shared, name)
	})
	got.Given = given
	return same(got, want)
}

func child(m *yaml.Node, key string) *yaml.Node {
	if m == nil || m.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1]
		}
	}
	return nil
}

func keys(m *yaml.Node) []string {
	var names []string
	if m != nil && m.Kind == yaml.MappingNode {
		for i := 0; i < len(m.Content); i += 2 {
			names = append(names, m.Content[i].Value)
		}
	}
	return names
}

// place is a candidate insertion. addCase checks each one by reading the result
// back, so a wrong guess about the file's layout costs nothing.
type place struct {
	at   int
	text string
}

type layout struct {
	src   []byte
	root  *yaml.Node
	order []*yaml.Node // every node, in the order of the file
	lines []int        // byte offset of each line, and of the end
}

// breakAt returns the length of the line break at i, or 0. These are the breaks
// that YAML counts lines by: more than an editor may show.
func breakAt(src []byte, i int) int {
	for _, b := range []string{"\r\n", "\n", "\r", "\u0085", "\u2028", "\u2029"} {
		if bytes.HasPrefix(src[i:], []byte(b)) {
			return len(b)
		}
	}
	return 0
}

// lineStarts returns the offset of every line. The last one is empty when the
// text ends with a break.
func lineStarts(src []byte) []int {
	starts := []int{0}
	for i := 0; i < len(src); {
		n := breakAt(src, i)
		i += max(n, 1)
		if n > 0 {
			starts = append(starts, i)
		}
	}
	return starts
}

// newlineBefore returns the break that ends the line above at, or else the first
// one in the file, so an insertion looks like its surroundings.
func (l layout) newlineBefore(at int) string {
	first := ""
	for i := 0; i < len(l.src); {
		n := breakAt(l.src, i)
		if n > 0 && first == "" {
			first = string(l.src[i : i+n])
		}
		if n > 0 && i+n == at {
			return string(l.src[i : i+n])
		}
		i += max(n, 1)
	}
	return cmp.Or(first, "\n")
}

func newLayout(src []byte, root *yaml.Node) layout {
	l := layout{src: src, root: root, lines: lineStarts(src)}
	if l.lines[len(l.lines)-1] != len(src) {
		l.lines = append(l.lines, len(src))
	}
	var visit func(*yaml.Node)
	visit = func(n *yaml.Node) {
		l.order = append(l.order, n)
		for _, c := range n.Content {
			visit(c)
		}
	}
	visit(root)
	return l
}

// places lists insertions from the most to the least natural for the file.
func (l layout) places(c contract.Case) ([]place, error) {
	value, err := inline(c.Value)
	if err != nil {
		return nil, err
	}
	kind := "reject"
	if c.Accept {
		kind = "accept"
	}
	entry := []string{"- variable: " + c.Variable, "  value: " + value}
	if len(c.Given) > 0 {
		given, err := inline(cty.ObjectVal(c.Given))
		if err != nil {
			return nil, err
		}
		entry = append(entry, "  given: "+given)
	}
	entry = append(entry, "  expect: "+kind)

	var out []place
	variables, cases := child(l.root, "variables"), child(l.root, "cases")
	variable := child(variables, c.Variable)
	list := child(variable, kind)
	switch {
	case list == nil:
	case list.Style&yaml.FlowStyle != 0:
		out = append(out, l.inFlow(list, value)...)
	default:
		out = append(out, l.after(list, column(list), "- "+value))
	}
	if list == nil && isBlock(variable) {
		out = append(out, l.after(variable, column(variable.Content[0]), kind+": ["+value+"]"))
	}
	if variable == nil && isBlock(variables) {
		out = append(out, l.after(variables, column(variables.Content[0]), c.Variable+":", "  "+kind+": ["+value+"]"))
	}
	switch {
	case isBlock(cases):
		out = append(out, l.after(cases, column(cases), entry...))
	case cases == nil && isBlock(l.root):
		for i := range entry {
			entry[i] = "  " + entry[i]
		}
		out = append(out, l.after(l.root, column(l.root.Content[0]), append([]string{"cases:"}, entry...)...))
	}
	return out, nil
}

func isBlock(n *yaml.Node) bool {
	return n != nil && n.Style&yaml.FlowStyle == 0 && len(n.Content) > 0
}

func column(n *yaml.Node) int { return max(n.Column-1, 0) }

// lineOf returns an index into lines. It stays in range even if YAML ever counts
// lines in another way: reading the result back then refuses the place.
func (l layout) lineOf(n *yaml.Node) int { return max(0, min(n.Line, len(l.lines))-1) }

// after inserts whole lines below a block node, above any comment that leads to
// whatever comes next.
func (l layout) after(n *yaml.Node, indent int, text ...string) place {
	size := 0
	var count func(*yaml.Node)
	count = func(n *yaml.Node) {
		size++
		for _, c := range n.Content {
			count(c)
		}
	}
	count(n)
	first := slices.Index(l.order, n)
	line := len(l.lines) - 1 // counted from 0; this one is the end of the file
	if next := first + size; next < len(l.order) {
		line = l.lineOf(l.order[next])
	}
	for floor := l.lineOf(l.order[first+size-1]) + 1; line > floor; line-- {
		above := bytes.TrimSpace(l.src[l.lines[line-1]:l.lines[line]])
		if len(above) > 0 && above[0] != '#' {
			break
		}
	}
	at := l.lines[line]
	newline := l.newlineBefore(at)
	var b strings.Builder
	if starts := lineStarts(l.src[:at]); starts[len(starts)-1] != at {
		b.WriteString(newline)
	}
	for _, t := range text {
		b.WriteString(strings.Repeat(" ", indent) + t + newline)
	}
	return place{at: at, text: b.String()}
}

// inFlow inserts behind the last item of a list written as [a, b].
func (l layout) inFlow(list *yaml.Node, value string) []place {
	open := l.lines[l.lineOf(list)]
	for range list.Column - 1 {
		_, size := utf8.DecodeRune(l.src[open:])
		open += size
	}
	depth, last := 0, open
	spaced := false // what came before i is a space or a line break
	for i := open; i < len(l.src); i++ {
		b := l.src[i]
		if n := breakAt(l.src, i); n > 0 || b == ' ' || b == '\t' {
			spaced = true
			i += max(n, 1) - 1
			continue
		}
		comment := b == '#' && spaced
		spaced = false
		switch {
		case comment:
			for i+1 < len(l.src) && breakAt(l.src, i+1) == 0 {
				i++
			}
			continue
		case (b == '"' || b == '\'') && strings.IndexByte("[{,:", l.src[last]) >= 0:
			i = closing(l.src, i)
		case b == '[' || b == '{':
			depth++
		case b == ']' || b == '}':
			depth--
			if depth > 0 {
				break
			}
			switch l.src[last] {
			case '[':
				return []place{{last + 1, value}}
			case ',':
				return []place{{last + 1, " " + value}}
			}
			return []place{{last + 1, ", " + value}}
		}
		last = i
	}
	return nil
}

// closing returns where the quoted text that starts at i ends.
func closing(src []byte, i int) int {
	quote := src[i]
	for i++; i < len(src); i++ {
		switch {
		case src[i] == '\\' && quote == '"':
			i++
		case src[i] == quote && quote == '\'' && i+1 < len(src) && src[i+1] == quote:
			i++
		case src[i] == quote:
			return i
		}
	}
	return len(src) - 1
}

// inline writes a value as one line of YAML, quoted the way FormatSuite does.
func inline(v cty.Value) (string, error) {
	const name = "v"
	b, err := contract.FormatSuite(contract.Suite{Cases: []contract.Case{{Variable: name, Value: v, Accept: true}}})
	if err != nil {
		return "", err
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(b, &doc); err != nil {
		return "", errNoPlace
	}
	n := child(child(child(doc.Content[0], "variables"), name), "accept").Content[0]
	var flow func(*yaml.Node)
	flow = func(n *yaml.Node) {
		if n.Kind != yaml.ScalarNode {
			n.Style = yaml.FlowStyle
		}
		for _, c := range n.Content {
			flow(c)
		}
	}
	flow(n)
	b, err = yaml.Marshal(n)
	line := strings.TrimSuffix(string(b), "\n")
	if err != nil || strings.Contains(line, "\n") {
		return "", errNoPlace
	}
	return line, nil
}
