package contract

import (
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/Excoriate/tftest/pkg/diagnostic"
	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/ext/typeexpr"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"
	"github.com/zclconf/go-cty/cty/convert"
)

func emptyModule() *Module {
	return &Module{Variables: map[string]*Variable{}, Locals: map[string]hclsyntax.Expression{}, Outputs: map[string]hcl.Range{}}
}
func issue(status diagnostic.Status, code, subject, message string, r hcl.Range) diagnostic.Result {
	return diagnostic.New(status, code, subject, message, r)
}

// Load reads a single native Terraform file or the immediate files in a module directory.
func Load(path string) (*Module, []diagnostic.Result) {
	m := emptyModule()
	info, err := os.Stat(path)
	if err != nil {
		return nil, []diagnostic.Result{issue(diagnostic.Error, "load", "module", "Cannot read module", hcl.Range{Filename: path})}
	}
	var paths []string
	if info.IsDir() {
		entries, e := os.ReadDir(path)
		if e != nil {
			return nil, []diagnostic.Result{issue(diagnostic.Error, "load", "module", "Cannot read module", hcl.Range{Filename: path})}
		}
		for _, entry := range entries {
			n := entry.Name()
			if entry.IsDir() || strings.HasPrefix(n, ".") || strings.HasSuffix(n, "~") {
				continue
			}
			if strings.HasSuffix(n, ".tf") || strings.HasSuffix(n, ".tf.json") {
				paths = append(paths, filepath.Join(path, n))
			}
		}
		sort.Strings(paths)
	} else {
		paths = []string{path}
	}
	var results []diagnostic.Result
	for _, p := range paths {
		n := filepath.Base(p)
		if strings.HasSuffix(n, ".tf.json") || n == "override.tf" || strings.HasSuffix(n, "_override.tf") {
			results = append(results, issue(diagnostic.Unknown, "unsupported_file", "module", "JSON and override files are not supported", hcl.Range{Filename: p}))
			continue
		}
		if !strings.HasSuffix(n, ".tf") {
			results = append(results, issue(diagnostic.Unknown, "unsupported_file", "module", "Only native Terraform files are supported", hcl.Range{Filename: p}))
			continue
		}
		b, e := os.ReadFile(p)
		if e != nil {
			results = append(results, issue(diagnostic.Error, "load", "module", "Cannot read file", hcl.Range{Filename: p}))
			continue
		}
		results = append(results, parseInto(m, p, b)...)
	}
	return m, results
}

// Parse reads an in-memory native HCL file. Check returned issues before use.
func Parse(name string, src []byte) (*Module, []diagnostic.Result) {
	m := emptyModule()
	n := filepath.Base(name)
	if strings.HasSuffix(n, ".tf.json") || n == "override.tf" || strings.HasSuffix(n, "_override.tf") {
		return m, []diagnostic.Result{issue(diagnostic.Unknown, "unsupported_file", "module", "JSON and override files are not supported", hcl.Range{Filename: name})}
	}
	return m, parseInto(m, name, src)
}

func parseInto(m *Module, name string, src []byte) []diagnostic.Result {
	file, diags := hclsyntax.ParseConfig(src, name, hcl.Pos{Line: 1, Column: 1})
	if diags.HasErrors() {
		r := hcl.Range{Filename: name}
		if diags[0].Subject != nil {
			r = *diags[0].Subject
		}
		return []diagnostic.Result{issue(diagnostic.Error, "parse", "module", "Malformed Terraform configuration", r)}
	}
	body := file.Body.(*hclsyntax.Body)
	var out []diagnostic.Result
	add := func(code, subject, msg string, r hcl.Range) {
		out = append(out, issue(diagnostic.Error, code, subject, msg, r))
	}
	for _, b := range body.Blocks {
		switch b.Type {
		case "variable":
			parseVariable(m, b, src, add)
		case "locals":
			for n, a := range b.Body.Attributes {
				if _, ok := m.Locals[n]; ok {
					add("duplicate", n, "Duplicate local declaration", a.Range())
					continue
				}
				m.Locals[n] = a.Expr
			}
		case "output":
			if len(b.Labels) != 1 {
				add("declaration", "output", "Output requires one name", b.DefRange())
				continue
			}
			n := b.Labels[0]
			if _, ok := m.Outputs[n]; ok {
				add("duplicate", n, "Duplicate output declaration", b.DefRange())
				continue
			}
			m.Outputs[n] = b.DefRange()
		}
	}
	return out
}

func parseVariable(m *Module, b *hclsyntax.Block, src []byte, add func(string, string, string, hcl.Range)) {
	if len(b.Labels) != 1 || !hclsyntax.ValidIdentifier(b.Labels[0]) {
		add("declaration", "variable", "Variable requires one name", b.DefRange())
		return
	}
	n := b.Labels[0]
	if _, ok := m.Variables[n]; ok {
		add("duplicate", n, "Duplicate variable declaration", b.DefRange())
		return
	}
	v := &Variable{Name: n, Range: b.DefRange(), Type: cty.DynamicPseudoType, Default: cty.NilVal, Nullable: true}
	m.Variables[n] = v
	for key, a := range b.Body.Attributes {
		switch key {
		case "type", "default", "nullable", "description", "sensitive", "ephemeral":
		default:
			add("attribute", n, "Unexpected variable attribute: "+key, a.Range())
		}
	}

	if a := b.Body.Attributes["type"]; a != nil {
		ty, d, ds := typeexpr.TypeConstraintWithDefaults(a.Expr)
		if ds.HasErrors() {
			add("type", n, "Invalid type constraint", a.Range())
		} else {
			v.Type = ty
			v.defaults = d
		}
	}
	if a := b.Body.Attributes["nullable"]; a != nil {
		val, ds := a.Expr.Value(nil)
		if ds.HasErrors() || !val.IsKnown() || val.IsNull() || val.Type() != cty.Bool {
			add("nullable", n, "Nullable must be a constant boolean", a.Range())
		} else {
			v.Nullable = val.True()
		}
	}
	if a := b.Body.Attributes["default"]; a != nil {
		val, ds := a.Expr.Value(nil)
		if ds.HasErrors() || !val.IsWhollyKnown() {
			add("default", n, "Default must be a constant", a.Range())
		} else {
			if v.defaults != nil {
				val = v.defaults.Apply(val)
			}
			val, err := convert.Convert(val, v.Type)
			switch {
			case err != nil:
				add("default", n, "Default does not match the type constraint", a.Range())
			case val.IsNull() && !v.Nullable:
				add("default", n, "A non-nullable variable cannot default to null", a.Range())
			default:
				v.Default = val
			}
		}
	}
	for _, rb := range b.Body.Blocks {
		if rb.Type != "validation" {
			add("block", n, "Unexpected nested variable block", rb.DefRange())
			continue
		}
		if len(rb.Body.Blocks) > 0 || len(rb.Body.Attributes) > 2 {
			add("validation", n, "Unexpected validation attribute or block", rb.DefRange())
			continue
		}
		if len(rb.Labels) != 0 {
			add("validation", n, "Validation must not have labels", rb.DefRange())
			continue
		}
		c, msg := rb.Body.Attributes["condition"], rb.Body.Attributes["error_message"]
		if c == nil || msg == nil {
			add("validation", n, "Validation requires condition and error_message", rb.DefRange())
			continue
		}
		found := false
		for _, tr := range c.Expr.Variables() {
			if len(tr) >= 2 {
				root, ok := tr[0].(hcl.TraverseRoot)
				attr, ok2 := tr[1].(hcl.TraverseAttr)
				if ok && ok2 && root.Name == "var" && attr.Name == n {
					found = true
				}
			}
		}
		if text, d := msg.Expr.Value(nil); !d.HasErrors() && (text.IsNull() || text.Type() != cty.String || strings.TrimSpace(text.AsString()) == "") {
			add("message", n, "Expected a non-empty error message", msg.Range())
		}
		if !found {
			add("reference", n, "Validation condition must reference its variable", c.Range())
		}
		v.Rules = append(v.Rules, Rule{source: string(c.Expr.Range().SliceBytes(src)), Condition: c.Expr, Message: msg.Expr, Range: rb.DefRange()})
	}
}
