package contract

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"
	"go.yaml.in/yaml/v3"
)

const (
	suiteStringTag = "!!str"
	suiteAccept    = "accept"
	suiteReject    = "reject"
	suiteInput     = "value"
	suiteOthers    = "given"
	suiteShort     = "variables"
	suiteLong      = "cases"
)

// suiteProblem reports a kind of problem and its place, never a value.
func suiteProblem(line int, problem string) error {
	return fmt.Errorf("invalid contract suite: line %d: %s", line, problem)
}

var yamlLine = regexp.MustCompile(`^yaml: line (\d+):`)

// ParseSuite decodes the deliberately small, strict YAML suite format.
// Errors do not include input values, which may contain secrets.
func ParseSuite(data []byte) (Suite, error) {
	root, err := suiteDocument(data)
	if err != nil {
		return Suite{}, err
	}
	fields, err := suiteFields(root, "module", suiteOthers, suiteShort, suiteLong)
	if err != nil {
		return Suite{}, err
	}
	var suite Suite
	if n, exists := fields["module"]; exists {
		if n.Kind != yaml.ScalarNode || n.Tag != suiteStringTag {
			return Suite{}, suiteProblem(n.Line, "module must be text")
		}
		suite.Module = n.Value
	}
	given, err := suiteGiven(fields[suiteOthers])
	if err != nil {
		return Suite{}, err
	}
	if n, exists := fields[suiteShort]; exists {
		if suite.Cases, err = suiteCases(n); err != nil {
			return Suite{}, err
		}
	}
	if n, exists := fields[suiteLong]; exists {
		cases, err := suiteEntries(n)
		if err != nil {
			return Suite{}, err
		}
		suite.Cases = append(suite.Cases, cases...)
	}
	if len(suite.Cases) == 0 {
		return Suite{}, suiteProblem(root.Line, "no cases; add variables or cases")
	}
	for i := range suite.Cases {
		c := &suite.Cases[i]
		if names(given, c.Variable) {
			return Suite{}, suiteProblem(suiteKeyLine(fields[suiteOthers], c.Variable), "given sets "+c.Variable+", which this suite also tests; set it in the given of single cases instead")
		}
		c.Given = mergeGiven(given, c.Given)
	}
	return suite, nil
}

// suiteDocument reads exactly one YAML document.
func suiteDocument(data []byte) (*yaml.Node, error) {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	var doc, extra yaml.Node
	err := dec.Decode(&doc)
	if err == io.EOF || (err == nil && len(doc.Content) != 1) {
		return nil, suiteProblem(1, "no cases; the file is empty")
	}
	if err == nil {
		if err = dec.Decode(&extra); err == io.EOF {
			return doc.Content[0], nil
		}
		if err == nil {
			return nil, suiteProblem(extra.Line, "more than one YAML document")
		}
	}
	// The YAML error can quote the file. Keep only its line number.
	if at := yamlLine.FindStringSubmatch(err.Error()); at != nil {
		return nil, errors.New("invalid contract suite: line " + at[1] + ": not valid YAML")
	}
	return nil, errors.New("invalid contract suite: not valid YAML")
}

// mergeGiven returns a map no other case shares, or nil when nothing is given.
func mergeGiven(suite, own map[string]cty.Value) map[string]cty.Value {
	if len(suite)+len(own) == 0 {
		return nil
	}
	merged := make(map[string]cty.Value, len(suite)+len(own))
	for name, v := range suite {
		if !names(own, name) {
			merged[name] = v
		}
	}
	maps.Copy(merged, own)
	return merged
}

// sameName compares names as cty does. It normalizes the keys of an object, so of
// two that differ only before that, the order of a Go map decides which one stays.
func sameName(a, b string) bool {
	return cty.NormalizeString(a) == cty.NormalizeString(b)
}

func names(given map[string]cty.Value, name string) bool {
	for n := range given {
		if sameName(n, name) {
			return true
		}
	}
	return false
}

// suiteGiven reads values for other variables. An absent mapping gives none.
func suiteGiven(node *yaml.Node) (map[string]cty.Value, error) {
	if node == nil {
		return nil, nil
	}
	fields, err := suiteFields(node)
	if err != nil {
		return nil, err
	}
	given := make(map[string]cty.Value, len(fields))
	for _, name := range slices.Sorted(maps.Keys(fields)) {
		if !hclsyntax.ValidIdentifier(name) {
			return nil, suiteProblem(suiteKeyLine(node, name), "given needs variable names")
		}
		if given[name], err = suiteValue(fields[name]); err != nil {
			return nil, err
		}
	}
	return given, nil
}

// suiteEntries reads the cases list in file order.
func suiteEntries(node *yaml.Node) ([]Case, error) {
	if node.Kind != yaml.SequenceNode || node.Tag != "!!seq" {
		return nil, suiteProblem(node.Line, "cases must be a list")
	}
	cases := make([]Case, 0, len(node.Content))
	for _, item := range node.Content {
		c, err := suiteEntry(item)
		if err != nil {
			return nil, err
		}
		cases = append(cases, c)
	}
	return cases, nil
}

func suiteEntry(node *yaml.Node) (Case, error) {
	fields, err := suiteFields(node, "variable", suiteInput, suiteOthers, "expect", messageCode)
	if err != nil {
		return Case{}, err
	}
	name, named := suiteText(fields["variable"])
	expect, _ := suiteText(fields["expect"])
	switch {
	case !named || !hclsyntax.ValidIdentifier(name):
		return Case{}, suiteProblem(node.Line, "a case needs variable with a variable name")
	case expect != suiteAccept && expect != suiteReject:
		return Case{}, suiteProblem(node.Line, "a case needs expect with accept or reject")
	case fields[suiteInput] == nil:
		return Case{}, suiteProblem(node.Line, "a case needs value")
	}
	c := Case{Variable: name, Accept: expect == suiteAccept}
	if n, exists := fields[messageCode]; exists {
		if c.Accept {
			return Case{}, suiteProblem(suiteKeyLine(node, messageCode), "message on a case that expects accept")
		}
		var ok bool
		if c.Message, ok = suiteText(n); !ok {
			return Case{}, suiteProblem(n.Line, "message must be nonempty text")
		}
	}
	if c.Value, err = suiteValue(fields[suiteInput]); err != nil {
		return Case{}, err
	}
	if c.Given, err = suiteGiven(fields[suiteOthers]); err != nil {
		return Case{}, err
	}
	if names(c.Given, name) {
		return Case{}, suiteProblem(suiteKeyLine(fields[suiteOthers], name), "given sets "+name+", the variable this case tests")
	}
	return c, nil
}

// suiteText reads a nonempty string scalar.
func suiteText(n *yaml.Node) (string, bool) {
	if n == nil || n.Kind != yaml.ScalarNode || n.Tag != suiteStringTag || n.Value == "" {
		return "", false
	}
	return n.Value, true
}

func suiteCases(node *yaml.Node) ([]Case, error) {
	var cases []Case
	vars, err := suiteFields(node)
	if err != nil {
		return nil, err
	}
	for _, name := range slices.Sorted(maps.Keys(vars)) {
		line := suiteKeyLine(node, name)
		if !hclsyntax.ValidIdentifier(name) {
			return nil, suiteProblem(line, "variables needs variable names")
		}
		fields, err := suiteFields(vars[name], suiteAccept, suiteReject, messageCode)
		if err != nil {
			return nil, err
		}
		message := ""
		if n, exists := fields[messageCode]; exists {
			var ok bool
			if message, ok = suiteText(n); !ok {
				return nil, suiteProblem(n.Line, "message must be nonempty text")
			}
			if fields[suiteReject] == nil || len(fields[suiteReject].Content) == 0 {
				return nil, suiteProblem(suiteKeyLine(vars[name], messageCode), "message on accept only; add a reject case")
			}
		}
		before := len(cases)
		for _, kind := range []string{suiteAccept, suiteReject} {
			n, exists := fields[kind]
			if !exists {
				continue
			}
			if n.Kind != yaml.SequenceNode {
				return nil, suiteProblem(n.Line, kind+" must be a list")
			}
			for _, item := range n.Content {
				v, err := suiteValue(item)
				if err != nil {
					return nil, err
				}
				c := Case{Variable: name, Value: v, Accept: kind == suiteAccept}
				if !c.Accept {
					c.Message = message
				}
				cases = append(cases, c)
			}
		}
		if len(cases) == before {
			return nil, suiteProblem(line, "no cases for "+name)
		}
	}
	return cases, nil
}

// suiteFields rejects duplicates, also those that are one name to sameName,
// non-string keys, aliases and merge keys. When names are allowed, it also rejects
// every other key.
func suiteFields(n *yaml.Node, allowed ...string) (map[string]*yaml.Node, error) {
	if n.Kind != yaml.MappingNode || n.Tag != "!!map" {
		return nil, suiteProblem(n.Line, "expected a mapping of names to values")
	}
	m := make(map[string]*yaml.Node, len(n.Content)/2)
	normalized := make(map[string]bool, len(n.Content)/2)
	for i := 0; i < len(n.Content); i += 2 {
		k := n.Content[i]
		if k.Kind != yaml.ScalarNode || k.Tag != suiteStringTag {
			return nil, suiteProblem(k.Line, "expected a text key; quote it if needed")
		}
		if _, exists := m[k.Value]; exists {
			return nil, suiteProblem(k.Line, "duplicate key")
		}
		same := cty.NormalizeString(k.Value)
		if normalized[same] {
			return nil, suiteProblem(k.Line, "duplicate key; an earlier one is the same text after Unicode normalization")
		}
		normalized[same] = true
		if len(allowed) > 0 && !slices.Contains(allowed, k.Value) {
			name := ""
			if hclsyntax.ValidIdentifier(k.Value) { // otherwise it is not a field someone meant
				name = " " + k.Value
			}
			return nil, suiteProblem(k.Line, "unknown field"+name+"; expected "+strings.Join(allowed, ", "))
		}
		m[k.Value] = n.Content[i+1]
	}
	return m, nil
}

func suiteKeyLine(mapping *yaml.Node, name string) int {
	for i := 0; i < len(mapping.Content); i += 2 {
		if sameName(mapping.Content[i].Value, name) {
			return mapping.Content[i].Line
		}
	}
	return mapping.Line
}

// hugeNumber recognizes a decimal number that the YAML library reads as text only
// because it does not fit a float64. As in the library, underscores can separate
// digits after a first digit or sign: _1 and .5_ are text. So is a hexadecimal
// number beyond 64 bits, which is more often an identifier.
func hugeNumber(s string) bool {
	if s != "" && strings.ContainsAny(s[:1], "+-0123456789") {
		s = strings.ReplaceAll(s, "_", "")
	}
	return numberText.MatchString(s)
}

// NumberVanishes reports whether text is a number that is not zero but becomes zero
// when cty or an engine reads it, such as 1e-1000000000.
func NumberVanishes(text string) bool {
	v, err := cty.ParseNumberVal(text)
	if err != nil || v.AsBigFloat().Sign() != 0 {
		return false
	}
	digits, _, _ := strings.Cut(strings.ToLower(text), "e")
	return strings.ContainsAny(digits, "123456789")
}

// suiteNumber reads the digits as written. The library's own number is a float64
// beyond 64 bits, which is too coarse.
func suiteNumber(n *yaml.Node) (cty.Value, error) {
	digits := strings.ReplaceAll(n.Value, "_", "")
	if textOutOfRange(digits) || len(digits) > maxNumberLength {
		return cty.NilVal, suiteProblem(n.Line, numberRange+"; quote it if it is text")
	}
	plain := *n
	if !numberText.MatchString(digits) {
		plain.Tag, plain.Style = "", 0 // the library rounds !!float 0x20000000000001 to a float64
	}
	var x any
	// The library refuses a whole number beyond 64 bits when it has a tag.
	whole := hugeNumber(n.Value) && !strings.ContainsAny(digits, ".eE")
	if n.Tag != suiteStringTag && plain.Decode(&x) != nil && !whole {
		return cty.NilVal, suiteProblem(n.Line, "not a number")
	}
	switch v := x.(type) {
	case int:
		return cty.NumberIntVal(int64(v)), nil
	case int64:
		return cty.NumberIntVal(v), nil
	case uint64:
		return cty.NumberUIntVal(v), nil
	case nil, float64:
	default:
		return cty.NilVal, suiteProblem(n.Line, "not a number")
	}
	if !numberText.MatchString(digits) { // .inf or .nan
		return cty.NilVal, suiteProblem(n.Line, "numbers must be finite")
	}
	v, err := cty.ParseNumberVal(digits)
	if err != nil { // the exponent itself is too long
		return cty.NilVal, suiteProblem(n.Line, numberRange+"; quote it if it is text")
	}
	return v, nil
}

func suiteValue(n *yaml.Node) (cty.Value, error) {
	switch n.Kind {
	case yaml.ScalarNode:
		if n.Tag == suiteStringTag && n.Style == 0 && hugeNumber(n.Value) {
			return suiteNumber(n)
		}
		switch n.Tag {
		case "!!null":
			return cty.NullVal(cty.DynamicPseudoType), nil
		case suiteStringTag:
			return cty.StringVal(n.Value), nil
		case "!!bool":
			var b bool
			if n.Decode(&b) != nil {
				return cty.NilVal, suiteProblem(n.Line, "not a boolean")
			}
			return cty.BoolVal(b), nil
		case "!!int", "!!float":
			return suiteNumber(n)
		}
	case yaml.SequenceNode:
		values := make([]cty.Value, 0, len(n.Content))
		for _, item := range n.Content {
			v, err := suiteValue(item)
			if err != nil {
				return cty.NilVal, err
			}
			values = append(values, v)
		}
		return cty.TupleVal(values), nil
	case yaml.MappingNode:
		if _, err := suiteFields(n); err != nil {
			return cty.NilVal, err
		}
		values := make(map[string]cty.Value, len(n.Content)/2)
		for i := 0; i < len(n.Content); i += 2 { // in file order, so that the first problem is the one reported
			v, err := suiteValue(n.Content[i+1])
			if err != nil {
				return cty.NilVal, err
			}
			values[n.Content[i].Value] = v
		}
		return cty.ObjectVal(values), nil
	}
	return cty.NilVal, suiteProblem(n.Line, "unsupported value; use text, numbers, booleans, null, lists or mappings")
}
