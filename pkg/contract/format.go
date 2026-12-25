package contract

import (
	"bytes"
	"errors"
	"maps"
	"math/big"
	"regexp"
	"slices"
	"strings"

	"github.com/zclconf/go-cty/cty"
	"go.yaml.in/yaml/v3"
)

// FormatSuite writes a suite that ParseSuite reads back as the same cases in the
// same order. It uses the short form for as many leading cases as that order
// allows. YAML has one kind of list and one of mapping, so sets and lists come
// back as tuples and maps as objects. A suite YAML cannot hold is an error that
// does not quote its values.
func FormatSuite(s Suite) ([]byte, error) {
	if len(s.Cases) == 0 {
		return nil, errors.New("the suite has no cases")
	}
	for _, c := range s.Cases {
		for _, v := range append(slices.Collect(maps.Values(c.Given)), c.Value) {
			if valueOutOfRange(v, cty.NilType) {
				return nil, errors.New("the suite has " + numberRange)
			}
		}
	}
	root := mapping()
	if s.Module != "" {
		put(root, "module", text(s.Module))
	}
	cases, shared := s.Cases, sharedGiven(s.Cases)
	if shared != nil {
		given, err := mappingNode(shared)
		if err != nil {
			return nil, err
		}
		put(root, "given", given)
	}
	short, err := shorthand(cases, shared != nil)
	if err != nil {
		return nil, err
	}
	if short.cases > 0 {
		put(root, "variables", short.node)
	}
	if rest := cases[short.cases:]; len(rest) > 0 {
		list := &yaml.Node{Kind: yaml.SequenceNode}
		for _, c := range rest {
			entry, err := entryNode(c, shared != nil)
			if err != nil {
				return nil, err
			}
			list.Content = append(list.Content, entry)
		}
		put(root, "cases", list)
	}
	var out bytes.Buffer
	enc := yaml.NewEncoder(&out)
	enc.SetIndent(2)
	if err := errors.Join(enc.Encode(root), enc.Close()); err != nil {
		return nil, errors.New("cannot write the suite as YAML")
	}
	// Reading it back is the only proof that YAML kept every value.
	back, err := ParseSuite(out.Bytes())
	if err != nil || back.Module != s.Module {
		return nil, errors.New("the suite has a case that YAML cannot hold")
	}
	if !slices.EqualFunc(back.Cases, s.Cases, sameCase) {
		return nil, errors.New("the suite has a value that YAML cannot hold exactly; make its numbers from decimal text, as cty.ParseNumberVal does")
	}
	return out.Bytes(), nil
}

func sameCase(a, b Case) bool {
	return a.Variable == b.Variable && a.Accept == b.Accept && a.Message == b.Message &&
		SameValue(a.Value, b.Value) && maps.EqualFunc(a.Given, b.Given, SameValue)
}

// SameValue reports whether two known values differ at most in the types that a
// file cannot hold: a list or set is the same as a tuple, a map as an object, and a
// null as any other. Numbers must be the same to the last digit.
func SameValue(a, b cty.Value) bool {
	x, errA := untyped(a)
	y, errB := untyped(b)
	if errA != nil || errB != nil || !x.RawEquals(y) {
		return false
	}
	x, errA = cty.Transform(x, allDigits)
	y, errB = cty.Transform(y, allDigits)
	return errA == nil && errB == nil && x.RawEquals(y)
}

// allDigits writes out a number. The float64 0.1 is above 0.1, though cty takes the
// two for equal.
func allDigits(_ cty.Path, v cty.Value) (cty.Value, error) {
	if v.Type() != cty.Number || v.IsNull() || v.AsBigFloat().Sign() == 0 { // minus zero is zero
		return v, nil
	}
	return cty.StringVal(v.AsBigFloat().Text('p', 0)), nil
}

// untyped returns a value as ParseSuite would build it.
func untyped(v cty.Value) (cty.Value, error) {
	if v == cty.NilVal || v.ContainsMarked() || !v.IsWhollyKnown() {
		return cty.NilVal, errors.New("a case value is missing or unknown")
	}
	t := v.Type()
	switch {
	case v.IsNull():
		return cty.NullVal(cty.DynamicPseudoType), nil
	case t.IsPrimitiveType():
		return v, nil
	case t.IsMapType() || t.IsObjectType():
		fields := map[string]cty.Value{}
		for name, e := range v.AsValueMap() {
			u, err := untyped(e)
			if err != nil {
				return cty.NilVal, err
			}
			fields[name] = u
		}
		return cty.ObjectVal(fields), nil
	case t.IsListType() || t.IsSetType() || t.IsTupleType():
		var items []cty.Value
		for _, e := range v.AsValueSlice() {
			u, err := untyped(e)
			if err != nil {
				return cty.NilVal, err
			}
			items = append(items, u)
		}
		return cty.TupleVal(items), nil
	}
	return cty.NilVal, errors.New("a case value has a type YAML cannot hold")
}

// sharedGiven returns the given values when every case has the same ones.
func sharedGiven(cases []Case) map[string]cty.Value {
	if len(cases) == 0 || len(cases[0].Given) == 0 {
		return nil
	}
	for _, c := range cases {
		if !maps.EqualFunc(c.Given, cases[0].Given, SameValue) {
			return nil
		}
	}
	return cases[0].Given
}

type shortForm struct {
	node  *yaml.Node
	cases int
}

// shorthand covers the longest run of leading cases that the short form reads
// back in order: variables by name, accepted before rejected, and one message
// for all of a variable's rejected cases.
func shorthand(cases []Case, shared bool) (shortForm, error) {
	out := shortForm{node: mapping()}
	last := ""
	for out.cases < len(cases) {
		name := cases[out.cases].Variable
		if name <= last {
			break
		}
		var accept, reject []Case
		for _, c := range cases[out.cases:] {
			if c.Variable != name || (len(c.Given) > 0 && !shared) || (c.Accept && (len(reject) > 0 || c.Message != "")) ||
				(!c.Accept && len(reject) > 0 && c.Message != reject[0].Message) {
				break
			}
			if c.Accept {
				accept = append(accept, c)
			} else {
				reject = append(reject, c)
			}
		}
		if len(accept)+len(reject) == 0 {
			break
		}
		fields := mapping()
		for _, group := range []struct {
			key   string
			cases []Case
		}{{suiteAccept, accept}, {suiteReject, reject}} {
			if len(group.cases) == 0 {
				continue
			}
			values := make([]cty.Value, len(group.cases))
			for i, c := range group.cases {
				values[i] = c.Value
			}
			list, err := listNode(values)
			if err != nil {
				return out, err
			}
			put(fields, group.key, list)
		}
		if len(reject) > 0 && reject[0].Message != "" {
			put(fields, messageCode, text(reject[0].Message))
		}
		put(out.node, name, fields)
		out.cases += len(accept) + len(reject)
		last = name
	}
	return out, nil
}

func entryNode(c Case, shared bool) (*yaml.Node, error) {
	value, err := valueNode(c.Value)
	if err != nil {
		return nil, err
	}
	entry := mapping()
	put(entry, "variable", text(c.Variable))
	put(entry, suiteInput, value)
	if len(c.Given) > 0 && !shared {
		given, err := mappingNode(c.Given)
		if err != nil {
			return nil, err
		}
		put(entry, "given", given)
	}
	expect := suiteReject
	if c.Accept {
		expect = suiteAccept
	}
	put(entry, "expect", text(expect))
	if c.Message != "" {
		put(entry, messageCode, text(c.Message))
	}
	return entry, nil
}

func mapping() *yaml.Node { return &yaml.Node{Kind: yaml.MappingNode} }

func put(m *yaml.Node, key string, value *yaml.Node) {
	m.Content = append(m.Content, text(key), value)
}

var wholeNumber = regexp.MustCompile(`^[-+]?0(x[0-9a-fA-F]+|o[0-7]+|b[01]+)$`)

// text writes a string. The tag makes the encoder quote words such as 001 and yes.
// It leaves other text bare that a person or another YAML reader could take for a
// number, and 1e400, which ParseSuite reads as one.
func text(s string) *yaml.Node {
	n := &yaml.Node{Kind: yaml.ScalarNode, Tag: suiteStringTag, Value: s}
	if digits := strings.ReplaceAll(s, "_", ""); numberText.MatchString(digits) || wholeNumber.MatchString(digits) {
		n.Style = yaml.DoubleQuotedStyle
	}
	return n
}

func number(v cty.Value) string {
	f := v.AsBigFloat()
	if f.IsInt() {
		if whole := f.Text('f', 0); len(whole) <= 40 {
			return whole
		}
		f = new(big.Float).SetPrec(512).Set(f) // of a float64 the shortest text is another number
	}
	return f.Text('g', -1)
}

func valueNode(v cty.Value) (*yaml.Node, error) {
	v, err := untyped(v)
	if err != nil {
		return nil, err
	}
	scalar := func(tag, s string) (*yaml.Node, error) {
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: tag, Value: s}, nil
	}
	switch t := v.Type(); {
	case v.IsNull():
		return scalar("!!null", "null")
	case t == cty.String:
		return text(v.AsString()), nil
	case t == cty.Bool:
		if v.True() {
			return scalar("!!bool", "true")
		}
		return scalar("!!bool", "false")
	case t == cty.Number:
		return scalar("", number(v))
	case t.IsObjectType():
		return mappingNode(v.AsValueMap())
	}
	return listNode(v.AsValueSlice())
}

// mappingNode keeps the names as they are. Given values are not made an object
// first: that would normalize the name of a variable, and the module may not.
func mappingNode(fields map[string]cty.Value) (*yaml.Node, error) {
	m := mapping()
	for _, k := range slices.Sorted(maps.Keys(fields)) {
		e, err := valueNode(fields[k])
		if err != nil {
			return nil, err
		}
		put(m, k, e)
	}
	m.Style = flowIfShort(m)
	return m, nil
}

func listNode(values []cty.Value) (*yaml.Node, error) {
	list := &yaml.Node{Kind: yaml.SequenceNode}
	for _, v := range values {
		e, err := valueNode(v)
		if err != nil {
			return nil, err
		}
		list.Content = append(list.Content, e)
	}
	list.Style = flowIfShort(list)
	return list, nil
}

// flowIfShort puts a collection on one line when a person can read it there.
func flowIfShort(n *yaml.Node) yaml.Style {
	size := 0
	for _, e := range n.Content {
		if e.Kind != yaml.ScalarNode && len(e.Content) > 0 && e.Style != yaml.FlowStyle {
			return 0
		}
		size += width(e)
	}
	if size > 70 {
		return 0
	}
	return yaml.FlowStyle
}

func width(n *yaml.Node) int {
	size := len(n.Value) + 2
	for _, e := range n.Content {
		size += width(e)
	}
	return size
}
