package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Excoriate/tftest/internal/caseinfo"
	"github.com/Excoriate/tftest/pkg/contract"
	"github.com/Excoriate/tftest/pkg/diagnostic"
	"github.com/Excoriate/tftest/pkg/native"
)

// opposite pairs each operator an edit replaces with what it becomes.
var opposite = map[string]string{"<": "<=", "<=": "<", ">": ">=", ">=": ">", "&&": "||", "||": "&&"}

// editInWords says what a suite misses. Source is the text the edit replaces.
func editInWords(e contract.Mutant, source string) string {
	other, operator := opposite[source]
	switch {
	case e.Kind == "disabled":
		return "no case needs this rule"
	case (e.Kind == "edge" || e.Kind == "logic") && operator:
		return fmt.Sprintf("no case tells %q from %q", source, other)
	case e.Kind == "anchor" && (source == "^" || source == "$"):
		return fmt.Sprintf("no case needs the %q that anchors the pattern", source)
	case e.Kind == "literal":
		return "no case depends on one of the allowed values"
	}
	return "no case notices a change of kind " + e.Kind
}

const unwritable = "a case for it was found, but YAML would change the type of its value"

func (read evidence) describeEdit(e contract.Mutant) string {
	source := ""
	src := read.source[e.Range.Filename]
	if from, to := e.Range.Start.Byte, e.Range.End.Byte; from >= 0 && from <= to && to <= len(src) {
		source = string(src[from:to])
	}
	return fmt.Sprintf("%s rule %d (%s:%d): %s.", e.Variable, e.Rule, e.Range.Filename, e.Range.Start.Line, editInWords(e, source))
}

func suggest(q request, in io.Reader) (document, error) {
	read, issues, err := q.readBoth(in)
	if err != nil {
		hint := seeHelp(q.command.name)
		var none noSuiteError
		if q.suite == "" && errors.As(err, &none) {
			hint = "Draft one with tftest init " + pathWord(q.path)
		}
		return document{}, usageError{err.Error(), hint}
	}
	if len(issues) > 0 {
		return blocked("the module cannot be checked", issues), nil
	}
	return read.suggest(q)
}

func (read evidence) suggest(q request) (document, error) {
	m, s := read.module, read.suite
	if r := contract.TestInputs(m, s); diagnostic.ExitCode(r) != 0 {
		return blocked("the suite must pass before suggest can search", r), nil
	}
	results, survivors, _ := contract.Challenge(context.Background(), m, s) // nothing stops it
	var remarks []remark
	var missing []string
	at := map[string]int{}
	for _, v := range survivors {
		why := read.describeEdit(v.Mutant)
		if v.Suggestion == nil {
			missing = append(missing, strings.TrimSuffix(why, ".")+"; "+v.Reason)
			continue
		}
		if !caseinfo.Writable(m, *v.Suggestion) {
			missing = append(missing, strings.TrimSuffix(why, ".")+"; "+unwritable)
			continue
		}
		// One input can expose several edits.
		key, err := spell(*v.Suggestion)
		if err != nil {
			return document{}, errUnwritable
		}
		i, seen := at[key]
		if !seen {
			i = len(remarks)
			at[key] = i
			remarks = append(remarks, remark{c: *v.Suggestion})
		}
		remarks[i].lines = append(remarks[i].lines, why)
	}
	for _, r := range results {
		if r.Status == diagnostic.Unknown || r.Status == diagnostic.Error {
			missing = append(missing, r.Subject+": "+r.Message)
		}
	}
	d := document{}
	switch {
	case len(remarks) > 0:
		text, err := commented([]string{
			"Suggested by tftest. Each case notices an edit to a rule that your suite misses.",
			"expect is what the module does today, and that may be a bug: decide for each case whether it is right before you copy it into your suite.",
		}, q.moduleField(s), remarks)
		if err != nil {
			return document{}, err
		}
		d.text = text
		d.notes = []string{count(len(remarks), "case") + " suggested; decide whether each expect is right before you keep it"}
	case len(missing) > 0:
		d.notes = []string{"no case to suggest"}
	default:
		d.notes = []string{"nothing to suggest: the suite notices every edit that was tried"}
	}
	suggested := make([]contract.Case, len(remarks))
	for i, r := range remarks {
		suggested[i] = r.c
	}
	d.notes = append(d.notes, engineNeeds(m, suggested)...)
	if len(missing) > 0 {
		d.code = 2
		d.notes = append(d.notes, fmt.Sprintf("%d without a suggestion:", len(missing)))
		d.notes = append(d.notes, missing...)
	}
	return d, nil
}

func draft(q request, in io.Reader) (document, error) {
	read, issues := q.readSource(in)
	if len(issues) > 0 {
		return blocked("the module cannot be checked", issues), nil
	}
	m := read.module
	s, uncovered := contract.StarterSuite(m)
	s.Cases = slices.DeleteFunc(s.Cases, func(c contract.Case) bool {
		lost := !caseinfo.Writable(m, c)
		if lost && !slices.Contains(uncovered, c.Variable) {
			uncovered = append(uncovered, c.Variable)
		}
		return lost
	})
	if len(s.Cases) == 0 && len(uncovered) == 0 {
		return document{notes: []string{"nothing to write: no variable has a validation rule"}, code: 2}, nil
	}
	d := document{}
	if len(s.Cases) > 0 {
		body, err := contract.FormatSuite(s)
		if err != nil {
			return document{}, err
		}
		d.text = comment("", "Drafted by tftest init. It records what the module does today, bugs included.") +
			comment("", "Review every value: accept must be what you want to allow, and reject what you want to refuse.") +
			string(body)
		d.notes = []string{fmt.Sprintf("%s drafted from what the module does today; review each one, then save it as %s beside the module", count(len(s.Cases), "case"), suiteFile)}
	} else {
		d.notes = []string{"no case found to write"}
	}
	d.notes = append(d.notes, engineNeeds(m, s.Cases)...)
	if len(uncovered) > 0 {
		d.code = 2
		d.notes = append(d.notes, "rules without a full set of cases, write them yourself: "+strings.Join(uncovered, ", "))
	}
	return d, nil
}

func importTests(q request, in io.Reader) (document, error) {
	name, src, err := q.readTestFile(in)
	if err != nil {
		return document{}, err
	}
	dir, assumed := q.module, false
	if dir == "" {
		if dir, err = moduleOf(name); err != nil {
			return document{}, err
		}
		assumed = true
	}
	var notes []string
	if assumed {
		notes = append(notes, fmt.Sprintf("assumed the module is %s; name another with --module", dir))
	}
	m, err := q.testedModule(dir)
	if err != nil {
		return document{}, err
	}
	got, err := native.Import(name, src, m)
	if err != nil {
		return document{}, usageError{err.Error(), seeHelp(q.command.name)}
	}
	s, skipped := got.Suite, got.Skipped
	if m == nil {
		notes = append(notes, "no readable module with variables in "+dir+", so no case was checked against it")
	}
	if len(got.Untested) > 0 {
		notes = append(notes, "only given, not tested, as variables without rules: "+strings.Join(got.Untested, ", "))
	}
	if len(got.Undeclared) > 0 {
		notes = append(notes, "left out, as the module does not declare them: "+strings.Join(got.Undeclared, ", "))
	}
	notes = append(notes, engineNeeds(m, s.Cases)...)
	places := []string{filepath.Dir(name)}
	if resolve(places[0]) != resolve(dir) {
		places = append(places, dir)
	}
	for _, place := range places {
		if files := valueFiles(place); len(files) > 0 {
			notes = append(notes, "values in these files are not read: "+strings.Join(files, ", "))
		}
	}
	d := document{}
	if len(skipped) > 0 {
		d.code = 2
		notes = append(notes, fmt.Sprintf("%d not fully imported:", len(skipped)))
		for _, k := range skipped {
			notes = append(notes, fmt.Sprintf("run %q: %s", k.Run, k.Reason))
		}
	}
	if len(s.Cases) == 0 {
		d.code = 2
		d.notes = append([]string{"no case to write from " + name}, notes...)
		return d, nil
	}
	s.Module = "."
	body, err := contract.FormatSuite(s)
	if err != nil {
		return document{}, err
	}
	d.text = comment("", "Imported by tftest from "+name+". Save it in the module directory.") + string(body)
	d.notes = append([]string{fmt.Sprintf("%s imported; save as %s", count(len(s.Cases), "case"), filepath.Join(dir, suiteFile))}, notes...)
	return d, nil
}

func (q request) readTestFile(in io.Reader) (name string, src []byte, err error) {
	if q.stdin {
		src, err = io.ReadAll(in)
		name = "<stdin>"
	} else {
		src, err = os.ReadFile(q.path)
		name = q.path
	}
	if err != nil {
		return "", nil, usageError{"cannot read " + name, "Example: " + q.command.example}
	}
	return name, src, nil
}

// moduleOf follows the engines: they look for test files beside the module and
// in its tests directory.
func moduleOf(file string) (string, error) {
	dir := filepath.Dir(file)
	abs, err := filepath.Abs(dir)
	if err != nil || filepath.Base(abs) != "tests" {
		return dir, nil
	}
	// By name, also when tests is a link: the engines run in the directory that
	// holds the link and judge its module. Inside the link, .. leads elsewhere.
	module := filepath.Join(dir, "..")
	if resolve(module) != resolve(filepath.Dir(abs)) {
		return "", usageError{"cannot tell which module " + file + " tests: the working directory was reached through a link", "Name the module directory with --module"}
	}
	return module, nil
}

// testedModule returns nil when dir holds no module to check the cases against.
func (q request) testedModule(dir string) (*contract.Module, error) {
	m, issues := contract.Load(dir)
	if len(issues) == 0 && len(m.Variables) > 0 {
		return m, nil
	}
	if q.module != "" && len(issues) > 0 && diagnostic.ExitCode(issues) == 1 {
		return nil, usageError{"cannot read the module " + dir, "Name the module directory with --module"}
	}
	return nil, nil
}

// engineNeeds names what test plan and verify would miss. The offline commands
// run these cases as they are.
func engineNeeds(m *contract.Module, cases []contract.Case) []string {
	missing := map[string]bool{}
	for _, c := range cases {
		for _, name := range caseinfo.MissingInputs(m, c) {
			missing[name] = true
		}
	}
	if len(missing) == 0 {
		return nil
	}
	names := strings.Join(slices.Sorted(maps.Keys(missing)), ", ")
	return []string{"before test plan or verify can run every case, add a value under given where a case has none for: " + names}
}

func valueFiles(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		if name := e.Name(); !e.IsDir() && (strings.HasSuffix(name, ".tfvars") || strings.HasSuffix(name, ".tfvars.json")) {
			out = append(out, filepath.Join(dir, name))
		}
	}
	return out
}
