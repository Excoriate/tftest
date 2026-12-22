package contract

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"slices"

	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"
	"go.yaml.in/yaml/v3"
)

const (
	suiteStringTag = "!!str"
	suiteAccept    = "accept"
	suiteReject    = "reject"
)

// ParseSuite decodes the deliberately small, strict YAML suite format.
// Errors do not include input values, which may contain secrets.
func ParseSuite(data []byte) (Suite, error) {
	invalid := func() (Suite, error) { return Suite{}, errors.New("invalid contract suite") }
	dec := yaml.NewDecoder(bytes.NewReader(data))
	var doc yaml.Node
	if err := dec.Decode(&doc); err != nil {
		return invalid()
	}
	var extra yaml.Node
	if err := dec.Decode(&extra); err != io.EOF {
		return invalid()
	}
	if len(doc.Content) != 1 {
		return invalid()
	}
	root, ok := suiteMapping(doc.Content[0])
	if !ok {
		return invalid()
	}
	for k := range root {
		if k != "module" && k != "variables" {
			return invalid()
		}
	}
	var suite Suite
	if n, exists := root["module"]; exists {
		if n.Kind != yaml.ScalarNode || n.Tag != suiteStringTag {
			return invalid()
		}
		suite.Module = n.Value
	}
	cases, err := suiteCases(root["variables"])
	if err != nil {
		return invalid()
	}
	suite.Cases = cases
	return suite, nil
}

func suiteCases(node *yaml.Node) ([]Case, error) {
	var cases []Case
	vars, ok := suiteMapping(node)
	if !ok || len(vars) == 0 {
		return nil, errors.New("invalid contract suite")
	}
	for _, name := range slices.Sorted(maps.Keys(vars)) {
		if !hclsyntax.ValidIdentifier(name) {
			return nil, errors.New("invalid contract suite")
		}
		fields, valid := suiteMapping(vars[name])
		if !valid {
			return nil, errors.New("invalid contract suite")
		}
		for k := range fields {
			if k != suiteAccept && k != suiteReject && k != "message" {
				return nil, errors.New("invalid contract suite")
			}
		}
		message := ""
		if n, exists := fields["message"]; exists {
			if n.Kind != yaml.ScalarNode || n.Tag != suiteStringTag || n.Value == "" || fields[suiteReject] == nil || len(fields[suiteReject].Content) == 0 {
				return nil, errors.New("invalid contract suite")
			}
			message = n.Value
		}
		before := len(cases)
		for _, kind := range []string{suiteAccept, suiteReject} {
			n, exists := fields[kind]
			if !exists {
				continue
			}
			if n.Kind != yaml.SequenceNode {
				return nil, errors.New("invalid contract suite")
			}
			for _, item := range n.Content {
				v, err := suiteValue(item)
				if err != nil {
					return nil, errors.New("invalid contract suite")
				}
				c := Case{Variable: name, Value: v, Accept: kind == suiteAccept}
				if !c.Accept {
					c.Message = message
				}
				cases = append(cases, c)
			}
		}
		if len(cases) == before {
			return nil, errors.New("invalid contract suite")
		}
	}
	return cases, nil
}

// suiteMapping rejects duplicates, non-string keys, aliases and merge keys.
func suiteMapping(n *yaml.Node) (map[string]*yaml.Node, bool) {
	if n == nil || n.Kind != yaml.MappingNode || n.Tag != "!!map" {
		return nil, false
	}
	m := make(map[string]*yaml.Node, len(n.Content)/2)
	for i := 0; i < len(n.Content); i += 2 {
		k := n.Content[i]
		if k.Kind != yaml.ScalarNode || k.Tag != suiteStringTag {
			return nil, false
		}
		if _, exists := m[k.Value]; exists {
			return nil, false
		}
		m[k.Value] = n.Content[i+1]
	}
	return m, true
}

func suiteValue(n *yaml.Node) (cty.Value, error) {
	switch n.Kind {
	case yaml.ScalarNode:
		switch n.Tag {
		case "!!null":
			return cty.NullVal(cty.DynamicPseudoType), nil
		case suiteStringTag:
			return cty.StringVal(n.Value), nil
		case "!!bool":
			var b bool
			if err := n.Decode(&b); err != nil {
				return cty.NilVal, err
			}
			return cty.BoolVal(b), nil
		case "!!int", "!!float":
			// YAML accepts numeric spellings such as hexadecimal and underscores.
			// Decode integral values first to avoid converting them through float64.
			var x any
			if err := n.Decode(&x); err != nil {
				return cty.NilVal, err
			}
			switch v := x.(type) {
			case int:
				return cty.NumberIntVal(int64(v)), nil
			case int64:
				return cty.NumberIntVal(v), nil
			case uint64:
				return cty.ParseNumberVal(fmt.Sprint(v))
			case float64:
				if math.IsInf(v, 0) || math.IsNaN(v) {
					return cty.NilVal, errors.New("non-finite number")
				}
				if n.Tag == "!!float" {
					if v, err := cty.ParseNumberVal(n.Value); err == nil {
						return v, nil
					}
				}
				return cty.ParseNumberVal(fmt.Sprint(v))
			}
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
		fields, ok := suiteMapping(n)
		if !ok {
			break
		}
		values := make(map[string]cty.Value, len(fields))
		for k, item := range fields {
			v, err := suiteValue(item)
			if err != nil {
				return cty.NilVal, err
			}
			values[k] = v
		}
		return cty.ObjectVal(values), nil
	}
	return cty.NilVal, errors.New("unsupported suite value")
}
