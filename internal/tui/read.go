package tui

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/Excoriate/tftest/internal/disk"
	"github.com/Excoriate/tftest/pkg/contract"
	"github.com/Excoriate/tftest/pkg/diagnostic"
	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"
)

const suiteName = "tftest.yaml"

var errModule = errors.New("the module changed since it was read")

// load reads the suite and its module. Without a suite file, the module is the
// directory the file would be in.
func load(path string, older bool) (f files, vars []variable, blocked *notice) {
	f = files{path: path, older: older, parsed: contract.Suite{Module: filepath.Dir(path)}}
	data, err := disk.Read(path)
	switch {
	case err == nil:
		f.suite, f.exists = data, true
		if f.parsed, err = contract.ParseSuite(data); err != nil {
			return f, nil, &notice{"The suite cannot be read", []string{path, err.Error()}, "Fix the file, then press r."}
		}
		f.parsed.Module = disk.Join(filepath.Dir(path), f.parsed.Module)
	case !errors.Is(err, fs.ErrNotExist):
		return f, nil, &notice{"The suite cannot be read", []string{path, disk.Reason(err).Error()}, "Fix the file, then press r."}
	}

	texts := disk.Sources(f.parsed.Module)
	m, issues := f.loadModule()
	if len(issues) > 0 {
		return f, nil, &notice{"The module cannot be read", list(issues), "Fix the module, then press r."}
	}
	f.module, f.source = m, disk.Unchanged(texts)
	rules := 0
	for _, v := range m.Variables {
		rules += len(v.Rules)
	}
	if rules == 0 {
		return f, nil, &notice{
			"No rules to protect",
			[]string{f.parsed.Module, fmt.Sprintf("%s, and none has a validation block, so every value of the right type is accepted.", count(len(m.Variables), "variable"))},
			"Add a validation block to a variable, then press r.",
		}
	}
	if f.exists {
		var bad []diagnostic.Result
		for _, r := range contract.TestInputs(m, f.parsed) {
			if r.Status != diagnostic.Pass {
				bad = append(bad, r)
			}
		}
		if len(bad) > 0 {
			return f, nil, &notice{"The suite does not pass yet", list(bad), "Decide whether the case or the rule is wrong, fix it, then press r."}
		}
	}
	return f, describe(f), nil
}

// loadModule is the only way in, so no reading forgets the engines asked for.
func (f files) loadModule() (*contract.Module, []diagnostic.Result) {
	m, issues := contract.Load(f.parsed.Module)
	if m != nil {
		m.OlderEngines = f.older
	}
	return m, issues
}

func list(results []diagnostic.Result) []string {
	var out []string
	for _, r := range results {
		line := string(r.Status) + "  " + r.Subject + ": " + r.Message
		if r.Range.Filename != "" {
			line += "  " + r.Range.Filename
			if r.Range.Start.Line > 0 {
				line += ":" + strconv.Itoa(r.Range.Start.Line)
			}
		}
		out = append(out, line)
	}
	return out
}

func count(n int, noun string) string {
	if n != 1 {
		noun += "s"
	}
	return fmt.Sprintf("%d %s", n, noun)
}

// describe gathers what the first two panes show.
func describe(f files) []variable {
	hidden := sensitive(f)
	var out []variable
	for _, name := range slices.Sorted(maps.Keys(f.module.Variables)) {
		v := variable{name: name}
		for _, r := range f.module.Variables[name].Rules {
			v.rules = append(v.rules, rule{at: r.Range, source: block(f.source[r.Range.Filename], r)})
		}
		for _, c := range f.parsed.Cases {
			if c.Variable != name {
				continue
			}
			text := describeCase(c, hidden)
			_, held := contract.Evaluate(f.module, c)
			for i := range min(len(held), len(v.rules)) {
				// A case that breaks two rules still fails when one is lost.
				alone := !c.Accept && !held[i] && !slices.Contains(slices.Delete(slices.Clone(held), i, i+1), false)
				switch {
				case c.Accept:
					v.rules[i].cases = append(v.rules[i].cases, text)
				case alone:
					v.rules[i].cases = slices.Insert(v.rules[i].cases, v.rules[i].rejects, text)
					v.rules[i].rejects++
				}
			}
		}
		out = append(out, v)
	}
	return out
}

// sensitive finds the variables whose case values stay off the screen. Anything
// but a plain false may be sensitive, and so may one whose declaration is not in
// the text at hand.
func sensitive(f files) map[string]bool {
	names := map[string]bool{}
	for name := range f.module.Variables {
		names[name] = true
	}
	for file, src := range f.source {
		parsed, _ := hclsyntax.ParseConfig(src, file, hcl.InitialPos)
		if parsed == nil {
			continue
		}
		for _, b := range parsed.Body.(*hclsyntax.Body).Blocks {
			if b.Type != "variable" || len(b.Labels) != 1 {
				continue
			}
			plain := true
			if mark := b.Body.Attributes["sensitive"]; mark != nil {
				v, ds := mark.Expr.Value(nil)
				plain = !ds.HasErrors() && v.RawEquals(cty.False)
			}
			names[b.Labels[0]] = !plain
		}
	}
	return names
}

// block returns the lines of a validation block.
func block(src []byte, r contract.Rule) []sourceLine {
	lines := bytes.Split(src, []byte{'\n'})
	last := max(r.Condition.Range().End.Line, r.Message.Range().End.Line) + 1
	var out []sourceLine
	for n := r.Range.Start.Line; n >= 1 && n <= min(last, len(lines)); n++ {
		out = append(out, sourceLine{n, string(bytes.TrimRight(lines[n-1], "\r"))})
	}
	return out
}

const disabled = "disabled" // the kind of an edit that removes the whole rule

// explain says which edit to a rule no case would notice.
func explain(m contract.Mutant, src []byte) string {
	was := ""
	if m.Range.CanSliceBytes(src) {
		was = string(m.Range.SliceBytes(src))
	}
	became := map[string]string{">=": ">", ">": ">=", "<=": "<", "<": "<=", "&&": "||", "||": "&&"}[was]
	edit := "a small part of this rule changed"
	switch {
	case m.Kind == disabled:
		edit = "this rule were removed"
	case became != "":
		edit = "the marked " + was + " became " + became
	case m.Kind == "anchor" && (was == "^" || was == "$"):
		edit = "the marked " + was + " were dropped"
	case m.Kind == "anchor":
		edit = "a ^ or $ were dropped from the pattern"
	case m.Kind == "literal":
		edit = "the marked value were a different one"
	}
	return "If " + edit + ", no case would notice."
}

func outcome(c contract.Case) string {
	if c.Accept {
		return "accept"
	}
	return "reject"
}

func describeCase(c contract.Case, hidden map[string]bool) string {
	text := outcome(c) + "  " + unlessHidden(c.Variable, c.Value, hidden)
	if len(c.Given) > 0 {
		text += "  given " + strings.Join(givens(c, hidden), ", ")
	}
	return text
}

func givens(c contract.Case, hidden map[string]bool) []string {
	var out []string
	for _, name := range slices.Sorted(maps.Keys(c.Given)) {
		out = append(out, name+" = "+unlessHidden(name, c.Given[name], hidden))
	}
	return out
}

func unlessHidden(name string, v cty.Value, hidden map[string]bool) string {
	if hidden[name] {
		return "(sensitive, not shown)"
	}
	return show(v)
}

func caseKey(c contract.Case) string { return c.Variable + " " + describeCase(c, nil) }

// show writes a value on one line. Quoting makes spaces, control characters and
// invisible characters visible, and keeps escape sequences out of the terminal.
func show(v cty.Value) string {
	if v == cty.NilVal || !v.IsKnown() {
		return "?"
	}
	switch t := v.Type(); {
	case v.IsNull():
		return "null"
	case t == cty.String:
		return strconv.Quote(v.AsString())
	case t == cty.Bool:
		return strconv.FormatBool(v.True())
	case t == cty.Number:
		if f := v.AsBigFloat(); !f.IsInt() {
			return f.Text('g', -1)
		}
		return v.AsBigFloat().Text('f', 0)
	case t.IsMapType() || t.IsObjectType():
		var parts []string
		fields := v.AsValueMap()
		for _, k := range slices.Sorted(maps.Keys(fields)) {
			name := k
			if !hclsyntax.ValidIdentifier(k) {
				name = strconv.Quote(k)
			}
			parts = append(parts, name+": "+show(fields[k]))
		}
		return "{" + strings.Join(parts, ", ") + "}"
	case v.CanIterateElements():
		var parts []string
		for _, e := range v.AsValueSlice() {
			parts = append(parts, show(e))
		}
		return "[" + strings.Join(parts, ", ") + "]"
	}
	return "?"
}

// snippet is a case as a small suite, to paste elsewhere.
func snippet(c contract.Case) (string, error) {
	b, err := contract.FormatSuite(contract.Suite{Cases: []contract.Case{c}})
	return string(b), err
}

// write saves one accepted case and returns the line it is on. The person may
// have fixed a rule since the case was proposed, so the module is read again.
func write(f files, c contract.Case) (line int, err error) {
	m, issues := f.loadModule()
	if len(issues) > 0 {
		return 0, errModule
	}
	if r, _ := contract.Evaluate(m, c); r.Status != diagnostic.Pass {
		return 0, errModule
	}
	if !f.exists {
		b, err := contract.FormatSuite(contract.Suite{Cases: []contract.Case{c}})
		if err != nil {
			return 0, err
		}
		return 1, disk.Create(f.path, b)
	}
	out, line, err := addCase(f.suite, m, c)
	if err != nil {
		return 0, err
	}
	// A save that has begun lands, also when the view is interrupted.
	return line, disk.Replace(context.Background(), f.path, f.suite, out)
}

func savedAt(f files, c contract.Case, line int) string {
	verb := "Added"
	if !f.exists {
		verb = "Created the suite with"
	}
	return fmt.Sprintf("%s one %s case for %s, line %d of %s.", verb, outcome(c), c.Variable, line, filepath.Base(f.path))
}

func remedy(err error) string {
	switch {
	case errors.Is(err, disk.ErrChanged), errors.Is(err, disk.ErrAppeared), errors.Is(err, errPresent), errors.Is(err, errModule):
		return "Press r to read it again."
	case errors.Is(err, errNoPlace):
		return "Press c to copy the case and add it yourself."
	case errors.Is(err, errNotUTF8):
		return "Convert it to UTF-8, then press r."
	}
	return "Nothing was changed."
}
