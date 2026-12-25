package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/Excoriate/tftest/internal/baseline"
	"github.com/Excoriate/tftest/internal/disk"
	"github.com/Excoriate/tftest/pkg/contract"
	"github.com/Excoriate/tftest/pkg/diagnostic"
	"github.com/Excoriate/tftest/pkg/report"
	"github.com/zclconf/go-cty/cty"
	ctyjson "github.com/zclconf/go-cty/cty/json"
)

// ledger is an opened baseline file for one request.
type ledger struct {
	q       request
	file    string
	dir     string // of the file itself, not of a link to it
	seen    lists
	data    []byte
	exists  bool
	entries []baseline.Entry
}

// openLedger runs before any check, so a bad file is reported at once. It
// returns nil when the request names no baseline.
func (q request) openLedger() (*ledger, error) {
	l := &ledger{q: q, file: q.baseline, seen: lists{}}
	read := os.ReadFile // --baseline can name a pipe
	switch {
	case q.baseline != "" && q.writeBaseline != "":
		return nil, usageError{"choose --baseline or --write-baseline, not both", seeHelp(q.command.name)}
	case q.writeBaseline != "":
		l.file, read = q.writeBaseline, disk.Read
	case q.baseline == "":
		return nil, nil
	}
	if q.stdin || q.suite == "-" {
		return nil, usageError{"a baseline needs a module and suite on disk, not -", seeHelp(q.command.name)}
	}
	target, err := filepath.EvalSymlinks(l.file)
	if err != nil {
		target = l.file
	}
	l.dir = filepath.Dir(l.seen.place(target))
	if info, err := os.Stat(l.file); err == nil && info.Mode()&fs.ModeNamedPipe != 0 {
		l.dir = l.seen.place(".") // a pipe does not say where its text was kept
	}
	data, err := read(l.file)
	l.data, l.exists = data, err == nil
	if q.writeBaseline != "" {
		absent := errors.Is(err, fs.ErrNotExist)
		switch {
		case errors.Is(err, disk.ErrNotRegular), errors.Is(err, disk.ErrDangling):
			return nil, unwritableBaseline(l.file, err, "")
		case err == nil || absent:
			if err := disk.Check(l.file); err != nil {
				return nil, unwritableBaseline(l.file, err, "Check that its directory exists and is writable")
			}
		}
		if absent || (err == nil && len(data) == 0) {
			return l, nil
		}
	}
	if err != nil {
		return nil, usageError{"cannot read baseline " + l.file, "Create it with --write-baseline " + l.file}
	}
	if l.entries, err = baseline.Parse(data); err != nil {
		hint := "Restore it, or name a new file with --write-baseline"
		return nil, usageError{fmt.Sprintf("%s: %v", l.file, err), hint}
	}
	return l, nil
}

func unwritableBaseline(file string, why error, hint string) error {
	return usageError{fmt.Sprintf("cannot write baseline %s: %v", file, why), hint}
}

// save replaces the file that was read, and nothing else that is there by now.
func (l *ledger) save(ctx context.Context, entries []baseline.Entry) error {
	data, err := baseline.Encode(entries)
	switch {
	case err != nil:
	case l.exists:
		err = disk.Replace(ctx, l.file, l.data, data)
	default:
		if err = disk.Create(l.file, data); err == nil && ctx.Err() != nil {
			err = errors.Join(ctx.Err(), os.Remove(l.file))
		}
	}
	if err != nil {
		return unwritableBaseline(l.file, err, "The report is complete, but nothing was recorded. Run this again to record it.")
	}
	return nil
}

// resolve gives every spelling of a place one absolute path. A file is a name in
// its directory: where a link at the end leads does not matter.
func resolve(path string) string {
	path = disk.Follow(path)
	if info, err := os.Stat(path); err != nil || !info.IsDir() {
		if dir := filepath.Dir(path); dir != path {
			return filepath.Join(resolve(dir), filepath.Base(path))
		}
	}
	if target, err := filepath.EvalSymlinks(path); err == nil {
		path = target
	}
	if filepath.IsAbs(path) {
		return path
	}
	here, err := os.Getwd() // it can itself be spelled with a link
	if err == nil {
		here, err = filepath.EvalSymlinks(here)
	}
	if err != nil {
		return path
	}
	return filepath.Join(here, path)
}

// lists holds each directory that was read, because one run asks many times.
type lists map[string][]os.DirEntry

// place is resolve with every name as its directory lists it: a disk can ignore
// case.
func (seen lists) place(path string) string { return seen.spell(resolve(path)) }

func (seen lists) spell(path string) string {
	dir, name := filepath.Dir(path), filepath.Base(path)
	if dir == path {
		return path
	}
	dir = seen.spell(dir)
	path = filepath.Join(dir, name)
	entries, ok := seen[dir]
	if !ok {
		entries, _ = os.ReadDir(dir) // sorted; without a list the name stays
		seen[dir] = entries
	}
	if _, listed := slices.BinarySearchFunc(entries, name, func(e os.DirEntry, name string) int { return strings.Compare(e.Name(), name) }); listed {
		return path
	}
	named, err := os.Lstat(path)
	if err != nil {
		return path
	}
	var same []string
	for _, e := range entries {
		if info, err := e.Info(); err == nil && os.SameFile(info, named) {
			same = append(same, e.Name())
		}
	}
	if len(same) != 1 { // two names of one file are two places
		return path
	}
	return filepath.Join(dir, same[0])
}

func (l *ledger) relative(path string) (string, bool) {
	rel, err := filepath.Rel(l.dir, l.seen.place(path))
	return filepath.ToSlash(rel), err == nil
}

// recordable excludes ERROR and UNKNOWN, which are missing evidence. It also
// excludes a failing suite under mutate: no mutant ran, so nothing was checked.
func (l *ledger) recordable(r diagnostic.Result) bool {
	return r.Status == diagnostic.Fail && (l.q.command.name != mutateCmd || r.Code == "mutation")
}

// entry identifies a failure. One it cannot identify stays a new failure.
func (l *ledger) entry(v visit, r diagnostic.Result) (baseline.Entry, bool) {
	if !l.recordable(r) {
		return baseline.Entry{}, false
	}
	src, seen := v.read.source[r.Range.Filename]
	if !seen {
		return baseline.Entry{}, false
	}
	text, found := baseline.Source(src, r.Range)
	place, near := l.relative(v.place)
	// A suite can name another module, so its own place is not enough.
	file, inside := l.relative(r.Range.Filename)
	module := filepath.ToSlash(filepath.Dir(file))
	tested, exact := "", true
	if r.Code == "mismatch" {
		if l.q.command.readsSuite() {
			tested, exact = v.read.caseOf(r.Subject)
		} else {
			tested, exact = baseline.Default(src, r.Range)
		}
	}
	message := r.Message
	if r.Code == "mutation" {
		// The search result in the message changes when any case is added.
		message, _, _ = strings.Cut(message, ";")
		tested, exact = v.read.ruleOf(r)
	}
	return baseline.NewEntry(l.q.checkName(), place, r.Code, r.Subject, module, message, text, tested), found && near && inside && exact
}

// checkName keeps a thorough run apart: it makes more edits, so a plain run
// would call the extra ones stale.
func (q request) checkName() string {
	if q.thorough {
		return q.command.name + " --" + thoroughFlag.name
	}
	return q.command.name
}

// ruleOf returns the condition a surviving edit belongs to. An edit can point at
// a list in locals, which does not say which rule it was made for.
func (read evidence) ruleOf(r diagnostic.Result) (string, bool) {
	words := strings.Fields(r.Subject)
	if len(words) < 3 {
		return "", false
	}
	m := read.module
	n, err := strconv.Atoi(words[2])
	if err != nil || m == nil || m.Variables[words[0]] == nil || n < 1 || n > len(m.Variables[words[0]].Rules) {
		return "", false
	}
	at := m.Variables[words[0]].Rules[n-1].Condition.Range()
	src, seen := read.source[at.Filename]
	if !seen || at.End.Byte > len(src) {
		return "", false
	}
	return strings.ReplaceAll(string(src[at.Start.Byte:at.End.Byte]), "\r\n", "\n"), true
}

// caseOf spells out the case a result is about, so that another failing case in
// its position is new. The text holds values and must only be hashed.
func (read evidence) caseOf(subject string) (string, bool) {
	// As pkg/contract writes it: "name case 2 accept", counting per variable.
	words := strings.Fields(subject)
	if len(words) != 4 || words[1] != "case" {
		return "", false
	}
	left, err := strconv.Atoi(words[2])
	if err != nil {
		return "", false
	}
	for _, c := range read.suite.Cases {
		if c.Variable != words[0] {
			continue
		}
		left--
		if left == 0 {
			text, err := spell(c)
			return text, err == nil && c.Accept == (words[3] == "accept")
		}
	}
	return "", false
}

// spell writes a case in one way only. Types are included: 1 is not "1".
func spell(c contract.Case) (string, error) {
	value := func(v cty.Value) (json.RawMessage, error) { return ctyjson.Marshal(v, cty.DynamicPseudoType) }
	tested, err := value(c.Value)
	if err != nil {
		return "", err
	}
	given := map[string]json.RawMessage{}
	for name, v := range c.Given {
		if given[name], err = value(v); err != nil {
			return "", err
		}
	}
	text, err := json.Marshal([]any{c.Variable, c.Accept, c.Message, tested, given})
	return string(text), err
}

func under(dir, path string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && filepath.IsLocal(rel)
}

// opened returns the places whose suite and module a run read, and for each one
// whether nothing there is left undecided.
func (l *ledger) opened(t tour) map[string]bool {
	places := map[string]bool{}
	for _, v := range t.visits {
		if v.read.module != nil && !v.unloaded() {
			places[l.seen.place(v.place)] = v.idle || !slices.ContainsFunc(v.results, func(r diagnostic.Result) bool {
				return r.Status != diagnostic.Pass && !l.recordable(r)
			})
		}
	}
	return places
}

// unloaded reports a module that no check judged, because it could not be loaded.
// contract.Load then returns what it did read, so the module alone does not tell.
func (v visit) unloaded() bool {
	if v.idle || slices.ContainsFunc(v.results, func(r diagnostic.Result) bool {
		return r.Status == diagnostic.Pass || r.Status == diagnostic.Fail
	}) {
		return false // only a check says that
	}
	from := v.read.suite.Module
	if from == "" {
		from = v.place
	}
	_, issues := contract.Load(from)
	return len(issues) > 0
}

// covers says whether this run may replace an entry, and whether it may call it
// stale. That takes a run of the same command that opened the place, or a tree in
// which the place is gone.
func (l *ledger) covers(e baseline.Entry, opened map[string]bool) (replace, stale bool) {
	if e.Command != l.q.checkName() {
		return false, false
	}
	at := l.seen.place(filepath.Join(l.dir, filepath.FromSlash(e.Path)))
	if decided, ok := opened[at]; ok {
		return true, decided
	}
	root, tree := treeRoot(l.q.path)
	left := tree && under(l.seen.place(root), at) && l.gone(at)
	return left, left
}

// gone reports a file that is not there, or a directory without a module. A
// directory in the place of a suite is there, and cannot be read.
func (l *ledger) gone(place string) bool {
	info, err := os.Lstat(place)
	if err != nil {
		return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR)
	}
	if !info.IsDir() || l.q.command.readsSuite() {
		return false
	}
	entries, err := os.ReadDir(place)
	return err == nil && !slices.ContainsFunc(entries, func(e os.DirEntry) bool { return holdsModule(e.Name()) })
}

// match marks each failure that has an entry of its own, and returns the stale
// entries.
func (l *ledger) match(t tour) (known [][]bool, stale []baseline.Entry) {
	left := map[baseline.Entry]int{}
	for _, e := range l.entries {
		left[e]++
	}
	for _, v := range t.visits {
		marks := make([]bool, len(v.results))
		for i, r := range v.results {
			if e, ok := l.entry(v, r); ok && left[e] > 0 {
				left[e]--
				marks[i] = true
			}
		}
		known = append(known, marks)
	}
	opened := l.opened(t)
	for _, e := range l.entries {
		if left[e] == 0 {
			continue
		}
		if _, old := l.covers(e, opened); old {
			left[e]--
			stale = append(stale, e)
		}
	}
	return known, stale
}

const staleRows = 10

// apply compares a run with the file, or prepares to record the run in it. The
// file changes when save is called.
func (l *ledger) apply(t tour) (o outcome, save func(context.Context) error) {
	if l.q.writeBaseline != "" {
		o := collect(t, nil)
		entries, notes := l.record(t)
		o.baseline = notes
		return o, func(ctx context.Context) error { return l.save(ctx, entries) }
	}
	marks, stale := l.match(t)
	o = collect(t, marks)
	open, known := o.split()
	failed := 0
	for _, r := range open {
		if r.Status == diagnostic.Fail {
			failed++
		}
	}
	o.baseline = []string{fmt.Sprintf("Baseline: %d known, %d new, %d no longer found", len(known), failed, len(stale))}
	for i, e := range stale {
		if i == staleRows {
			o.baseline = append(o.baseline, fmt.Sprintf("  +%d more", len(stale)-i))
			break
		}
		o.baseline = append(o.baseline, fmt.Sprintf("  no longer found: %s %s: %s", e.Path, e.Subject, e.Code))
	}
	if len(stale) > 0 {
		o.baseline = append(o.baseline, "  Drop these with --write-baseline "+l.file)
	}
	return o, nil
}

// record replaces the covered entries. This run keeps its own exit code, so a
// script that always records can never look like a passing check.
func (l *ledger) record(t tour) (entries []baseline.Entry, notes []string) {
	opened := l.opened(t)
	entries = slices.DeleteFunc(slices.Clone(l.entries), func(e baseline.Entry) bool {
		replace, _ := l.covers(e, opened)
		return replace
	})
	recorded, others := 0, 0
	for _, v := range t.visits {
		if v.idle {
			continue
		}
		for _, r := range v.results {
			if r.Status == diagnostic.Pass {
				continue
			}
			if e, ok := l.entry(v, r); ok {
				entries = append(entries, e)
				recorded++
			} else {
				others++
			}
		}
	}
	notes = []string{fmt.Sprintf("Baseline: %d to record in %s; use it with --baseline", recorded, l.file)}
	if others > 0 {
		notes = append(notes, fmt.Sprintf("  %d not recorded: an error, an unknown or a check that could not run is never known", others))
	}
	return entries, notes
}

const knownMark = "; known, recorded in the baseline"

// report writes a machine format. The status stays FAIL because that is what was
// observed. JUnit and SARIF readers act on failures without seeing the exit code,
// so known ones use the skipped element and the suppression those formats have.
func (o outcome) report(w io.Writer, format string) error {
	if o.known == nil {
		return report.Write(w, format, o.results)
	}
	results := slices.Clone(o.results)
	for i := range results {
		if !o.known[i] {
			continue
		}
		results[i].Message += knownMark
		if format == formatJUnit {
			results[i].Status = diagnostic.Unknown // written as skipped
		}
	}
	var b bytes.Buffer
	if err := report.Write(&b, format, results); err != nil {
		return err
	}
	data := b.Bytes()
	switch format {
	case formatJUnit:
		data = bytes.ReplaceAll(data, []byte(knownMark+`" type="UNKNOWN"`), []byte(knownMark+`" type="FAIL"`))
	case "sarif":
		var err error
		if data, err = o.suppress(data); err != nil {
			return err
		}
	}
	_, err := w.Write(data)
	return err
}

// suppress marks known failures. SARIF wants suppressions on all results or none.
func (o outcome) suppress(data []byte) ([]byte, error) {
	var log map[string]any
	if err := json.Unmarshal(data, &log); err != nil {
		return nil, err
	}
	items := log["runs"].([]any)[0].(map[string]any)["results"].([]any)
	next := 0
	for i, r := range o.results {
		if r.Status == diagnostic.Pass {
			continue // not in the document
		}
		marks := []any{}
		if o.known[i] {
			marks = append(marks, map[string]string{"kind": "external", "justification": "Recorded in the baseline"})
		}
		items[next].(map[string]any)["suppressions"] = marks
		next++
	}
	data, err := json.Marshal(log)
	return append(data, '\n'), err
}
