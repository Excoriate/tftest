package contract

import (
	"bytes"
	"errors"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"syscall"

	"github.com/Excoriate/tftest/internal/disk"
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

// moreFiles reports a file of the module that Load did not read: one beside a file
// loaded by itself, or a .tofu file, which only OpenTofu reads.
func moreFiles(dir string, read []string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return true // nobody knows
	}
	return slices.ContainsFunc(entries, func(entry os.DirEntry) bool {
		n := entry.Name()
		if entry.IsDir() || strings.HasPrefix(n, ".") || strings.HasSuffix(n, "~") || slices.Contains(read, disk.Join(dir, n)) {
			return false
		}
		return strings.HasSuffix(n, ".tf") || strings.HasSuffix(n, ".tf.json") || strings.HasSuffix(n, ".tofu") || strings.HasSuffix(n, ".tofu.json")
	})
}

// Load reads a single native Terraform file or the immediate files in a module
// directory. A name that is not declared is an error only when the whole module was
// read, so not for one file of several and not beside .tofu files.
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
				paths = append(paths, disk.Join(path, n))
			}
		}
		sort.Strings(paths)
		m.partial = moreFiles(path, paths)
	} else {
		paths = []string{path}
		file := disk.Follow(path)
		m.partial = moreFiles(filepath.Dir(file), []string{filepath.Clean(file)})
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
		b, e := readRegular(p)
		if e != nil {
			message := "Cannot read file"
			if errors.Is(e, errNotRegular) {
				message = "Not a regular file"
			}
			results = append(results, issue(diagnostic.Error, "load", "module", message, hcl.Range{Filename: p}))
			continue
		}
		results = append(results, parseInto(m, p, b)...)
	}
	return m, results
}

// Parse reads an in-memory native HCL file as a whole module. Check returned issues
// before use. A name without .tf, such as <stdin>, may be one file of several, as in
// Load.
func Parse(name string, src []byte) (*Module, []diagnostic.Result) {
	m := emptyModule()
	n := filepath.Base(name)
	m.partial = !strings.HasSuffix(n, ".tf")
	if strings.HasSuffix(n, ".tf.json") || n == "override.tf" || strings.HasSuffix(n, "_override.tf") {
		return m, []diagnostic.Result{issue(diagnostic.Unknown, "unsupported_file", "module", "JSON and override files are not supported", hcl.Range{Filename: name})}
	}
	return m, parseInto(m, name, src)
}

func parseInto(m *Module, name string, src []byte) []diagnostic.Result {
	if at, found := unreadableNumber(name, src); found {
		return []diagnostic.Result{issue(diagnostic.Unknown, numberCode, "module", undecided+numberRange, at)}
	}
	file, diags := hclsyntax.ParseConfig(src, name, hcl.Pos{Line: 1, Column: 1})
	if diags.HasErrors() {
		r := hcl.Range{Filename: name}
		if diags[0].Subject != nil {
			r = *diags[0].Subject
		}
		return []diagnostic.Result{issue(diagnostic.Error, "parse", "module", "Malformed Terraform configuration", r)}
	}
	m.files = append(m.files, sourceFile{name: name, src: bytes.Clone(src)})
	body := file.Body.(*hclsyntax.Body)
	var out []diagnostic.Result
	add := func(code, subject, msg string, r hcl.Range) {
		out = append(out, issue(diagnostic.Error, code, subject, msg, r))
	}
	for _, b := range body.Blocks {
		if at, found := extremeNumber(newLogic(), b); found { // before anything is evaluated
			out = append(out, issue(diagnostic.Unknown, numberCode, strings.Join(append([]string{b.Type}, b.Labels...), " "), undecided+numberRange, at))
			continue
		}
		m.recordReferences(b)
		switch b.Type {
		case "variable":
			parseVariable(m, b, add)
		case localsBlock:
			for _, n := range slices.Sorted(maps.Keys(b.Body.Attributes)) {
				a := b.Body.Attributes[n]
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
			if a := b.Body.Attributes["value"]; a != nil {
				m.values = append(m.values, repeat{name: "output." + n, expr: a.Expr})
			}
		case resourceBlock, dataBlock, moduleBlock:
			count, each := b.Body.Attributes[metaCount], b.Body.Attributes[metaForEach]
			for _, a := range []*hclsyntax.Attribute{count, each} {
				if a != nil {
					m.repeats = append(m.repeats, repeat{name: a.Name, expr: a.Expr, both: count != nil && each != nil})
				}
			}
		}
	}
	return out
}

// extremeNumber finds one in the parts of a block this package evaluates.
func extremeNumber(l *logic, b *hclsyntax.Block) (at hcl.Range, found bool) {
	switch b.Type {
	case "variable":
		if at, found = l.extreme(b); !found {
			return defaultOutOfRange(b)
		}
	case localsBlock:
		return l.extreme(b)
	default:
		for _, name := range []string{metaCount, metaForEach, dependsOn, providerWord, "alias"} {
			if a := b.Body.Attributes[name]; a != nil && !found {
				at, found = l.extreme(a)
			}
		}
		for _, inner := range b.Body.Blocks {
			if b.Type == "check" && !found {
				at, found = extremeNumber(l, inner)
			}
		}
	}
	return at, found
}

// defaultOutOfRange finds such a number in the default or the attribute defaults
// of a variable, where text is converted by the declared type.
func defaultOutOfRange(b *hclsyntax.Block) (at hcl.Range, found bool) {
	ty := cty.DynamicPseudoType
	if a := b.Body.Attributes["type"]; a != nil {
		declared, defaults, ds := variableType(a.Expr)
		if ds.HasErrors() {
			return at, false
		}
		ty = declared
		if attributeDefaultsOutOfRange(defaults) {
			return a.Range(), true
		}
	}
	if a := b.Body.Attributes["default"]; a != nil {
		if v, ds := a.Expr.Value(nil); !ds.HasErrors() && valueOutOfRange(v, ty) {
			return a.Range(), true
		}
	}
	return at, false
}

// readRegular reads a regular file, also through a link. Anything else is an
// error at once: opening a pipe would wait for a writer, and a device never ends.
func readRegular(path string) (data []byte, err error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	if info, err := f.Stat(); err != nil || !info.Mode().IsRegular() {
		return nil, errors.Join(err, errNotRegular)
	}
	return io.ReadAll(f)
}

var errNotRegular = errors.New("not a regular file")

// unreadableNumber finds a number that has to be refused before the file is parsed:
// one that takes too long to parse, and one that parsing would turn into zero. Both
// show only in the tokens, which are not converted.
func unreadableNumber(name string, src []byte) (at hcl.Range, found bool) {
	tokens, _ := hclsyntax.LexConfig(src, name, hcl.InitialPos)
	for _, tok := range tokens {
		if tok.Type == hclsyntax.TokenNumberLit && (len(tok.Bytes) > maxNumberLength || NumberVanishes(string(tok.Bytes))) {
			return tok.Range, true
		}
	}
	return at, false
}

// variableType reads a type constraint. The engines know two short forms that the
// HCL library does not, and only as the whole constraint: list and map.
func variableType(expr hclsyntax.Expression) (cty.Type, *typeexpr.Defaults, hcl.Diagnostics) {
	switch hcl.ExprAsKeyword(expr) {
	case "list":
		return cty.List(cty.DynamicPseudoType), nil, nil
	case "map":
		return cty.Map(cty.DynamicPseudoType), nil, nil
	}
	return typeexpr.TypeConstraintWithDefaults(expr)
}

// readSettings reads the arguments that the engines evaluate without names or
// functions, convert to a fixed type, and refuse when they are null.
func readSettings(v *Variable, attributes hclsyntax.Attributes, add func(string, string, string, hcl.Range)) {
	for _, s := range []struct {
		name string
		flag *bool // nil for a text, which is only checked
	}{{"nullable", &v.Nullable}, {"sensitive", &v.sensitive}, {"ephemeral", &v.ephemeral}, {"description", nil}, {"deprecated", nil}} {
		a := attributes[s.name]
		if a == nil {
			continue
		}
		ty, kind := cty.String, "string"
		if s.flag != nil {
			ty, kind = cty.Bool, "boolean"
		}
		val, ds := a.Expr.Value(nil)
		if !ds.HasErrors() {
			var err error
			if val, err = convert.Convert(val, ty); err == nil && val.IsKnown() && !val.IsNull() {
				if s.flag != nil {
					*s.flag = val.True()
				}
				continue
			}
		}
		add(s.name, v.Name, strings.ToUpper(s.name[:1])+s.name[1:]+" must be a constant "+kind, a.Range())
	}
}

// reservedNames mean something else in a module block, so no engine lets a variable
// have one.
var reservedNames = []string{"source", "version", "providers", metaCount, metaForEach, dependsOn, "lifecycle", localsBlock, providerWord, "_"}

// emptyMessages reports each constant message that is empty, null or no text. The
// engines accept one until the rule rejects a value, so it is advice for lint and no
// error of the module.
func emptyMessages(v *Variable) []diagnostic.Result {
	var out []diagnostic.Result
	for _, r := range v.Rules {
		if r.Message == nil {
			continue
		}
		if text, ds := r.Message.Value(nil); !ds.HasErrors() && (text.IsNull() || text.Type() != cty.String || strings.TrimSpace(text.AsString()) == "") {
			out = append(out, issue(diagnostic.Error, messageCode, v.Name, "Expected a non-empty error message", r.messageAt))
		}
	}
	return out
}

func parseVariable(m *Module, b *hclsyntax.Block, add func(string, string, string, hcl.Range)) {
	if len(b.Labels) != 1 || !hclsyntax.ValidIdentifier(b.Labels[0]) {
		add("declaration", "variable", "Variable requires one name", b.DefRange())
		return
	}
	n := b.Labels[0]
	if slices.Contains(reservedNames, n) {
		add("declaration", n, "This name is reserved and cannot be a variable", b.DefRange())
		return
	}
	if _, ok := m.Variables[n]; ok {
		add("duplicate", n, "Duplicate variable declaration", b.DefRange())
		return
	}
	v := &Variable{Name: n, Range: b.DefRange(), Type: cty.DynamicPseudoType, Default: cty.NilVal, Nullable: true}
	m.Variables[n] = v
	for _, key := range slices.Sorted(maps.Keys(b.Body.Attributes)) {
		switch key {
		// deprecated needs OpenTofu 1.10 or Terraform 1.15, ephemeral Terraform 1.10 or OpenTofu 1.11.
		case "type", "default", "nullable", "description", "sensitive", "ephemeral", "deprecated":
		default:
			add("attribute", n, "Unexpected variable attribute: "+key, b.Body.Attributes[key].Range())
		}
	}

	if a := b.Body.Attributes["type"]; a != nil {
		ty, d, ds := variableType(a.Expr)
		if ds.HasErrors() {
			add("type", n, "Invalid type constraint", a.Range())
		} else {
			v.Type = ty
			v.defaults = d
		}
	}
	readSettings(v, b.Body.Attributes, add)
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
		if !found {
			add("reference", n, "Validation condition must reference its variable", c.Range())
		}
		v.Rules = append(v.Rules, Rule{Condition: c.Expr, Message: msg.Expr, Range: rb.DefRange(), messageAt: msg.Range()})
	}
}
