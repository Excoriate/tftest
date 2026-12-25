// Package ui presents check results to a person at a terminal.
package ui

import (
	"bytes"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"github.com/Excoriate/tftest/internal/terminal"
	"github.com/Excoriate/tftest/pkg/diagnostic"
	"github.com/hashicorp/hcl/v2"
)

const (
	defaultWidth  = 80
	defaultHeight = 24
	minWidth      = 20
	proseWidth    = 100 // longer lines of prose are hard to read
	labelWidth    = len(diagnostic.Unknown) + 2
	compactRows   = 10
)

// Options are decided by the caller; Render never inspects the environment.
type Options struct {
	Color  bool
	Width  int                                   // columns; 0 means 80
	Height int                                   // rows; 0 means 24
	Source func(filename string) ([]byte, error) // nil hides source lines

	// Target is the arguments that selected the module: a path, or --suite and a
	// file. Suggested commands repeat it.
	Target []string
	Known  []diagnostic.Result // failures a baseline sets aside; not in results
	Notes  []string            // lines for beside the verdict
}

// known labels failures that a baseline sets aside. It is never a pass.
const known diagnostic.Status = "KNOWN"

// check is a result that is safe to print. at keeps the original filename for
// reading the source; location is its printable form.
type check struct {
	status                 diagnostic.Status
	code, subject, message string
	location               string
	at                     hcl.Range
}

func newCheck(r *diagnostic.Result) check {
	c := check{status: r.Status, code: terminal.Clean(r.Code), subject: terminal.Clean(r.Subject), message: terminal.Clean(r.Message), at: r.Range}
	switch c.status {
	case diagnostic.Pass, diagnostic.Fail, diagnostic.Error:
	default:
		c.status = diagnostic.Unknown
	}
	if c.subject == "" {
		c.subject = c.code
	}
	c.location = place(r.Range)
	return c
}

type page struct {
	bytes.Buffer
	palette
	command string
	width   int
	source  func(string) sourceFile
	target  []string
}

// Render writes results for a person. It never decides the exit code.
func Render(w io.Writer, command string, results []diagnostic.Result, opt Options) error {
	p := page{palette: palette(opt.Color), command: terminal.Clean(command), width: opt.Width, source: cached(opt.Source), target: opt.Target}
	if p.width <= 0 {
		p.width = defaultWidth
	}
	p.width = max(p.width, minWidth)

	// Failures first, then errors, then unknowns, each in input order.
	by := map[diagnostic.Status][]check{}
	for i := range results {
		c := newCheck(&results[i])
		by[c.status] = append(by[c.status], c.explained(p.source(c.at.Filename).text))
	}
	for i := range opt.Known {
		c := newCheck(&opt.Known[i])
		by[known] = append(by[known], c.explained(p.source(c.at.Filename).text))
	}
	nothing := len(results)+len(opt.Known) == 0
	passed := by[diagnostic.Pass]
	problems := slices.Concat(by[diagnostic.Fail], by[diagnostic.Error], by[diagnostic.Unknown])

	for _, group := range grouped(problems) {
		p.problem(group)
	}
	p.setAside(by[known])
	p.passes(passed, len(problems) > 0)
	if nothing {
		problems = []check{{status: diagnostic.Unknown, code: "empty"}}
	}
	p.nextStep(problems)
	details := p.take()

	switch {
	case nothing:
		p.text(0, "Nothing was checked, so this is not a pass.")
	case len(by[diagnostic.Unknown]) > 0:
		p.text(0, "Unknown is not a pass: TFTest could not decide those checks either way.")
	}
	for _, note := range opt.Notes {
		p.text(0, terminal.Clean(note))
	}
	notes := p.take()
	p.verdict(by)
	verdict := p.take()

	// The end is beside the prompt. Only a report longer than the screen also
	// starts with the verdict, for a person who scrolls back.
	short := slices.Concat(bytes.TrimPrefix(details, []byte{'\n'}), []byte{'\n'}, notes, verdict)
	if nothing {
		short = slices.Concat(verdict, notes, details)
	}
	height := opt.Height
	if height <= 0 {
		height = defaultHeight
	}
	if bytes.Count(short, []byte{'\n'}) < height { // one row is left for the prompt
		p.Write(short)
	} else {
		p.Write(slices.Concat(verdict, notes, details, []byte{'\n'}, verdict))
	}

	n, err := w.Write(p.Bytes())
	if err == nil && n != p.Len() {
		err = io.ErrShortWrite
	}
	return err
}

// take returns what was written so far and starts again.
func (p *page) take() []byte {
	b := bytes.Clone(p.Bytes())
	p.Reset()
	return b
}

func (p *page) verdict(by map[diagnostic.Status][]check) {
	status := diagnostic.Unknown
	var counts []string
	for _, c := range []struct {
		status    diagnostic.Status
		one, many string
	}{
		{diagnostic.Pass, "passed", "passed"},
		{known, "known failure", "known failures"},
		{diagnostic.Unknown, "unknown", "unknown"},
		{diagnostic.Error, "error", "errors"},
		{diagnostic.Fail, "failed", "failed"},
	} {
		n := len(by[c.status])
		if n == 0 {
			continue
		}
		status = c.status // the worst one present is last
		noun := c.many
		if n == 1 {
			noun = c.one
		}
		counts = append(counts, fmt.Sprintf("%d %s", n, noun))
	}
	slices.Reverse(counts)
	line := strings.Join(counts, ", ")
	if line == "" {
		line = "no checks ran"
	}
	if p.command != "" {
		line = p.command + ": " + line
	}
	p.labelled(status, line)
}

// labelled writes a status, then text that wraps clear of it.
func (p *page) labelled(s diagnostic.Status, text string) {
	label := p.status(s, pad(string(s), labelWidth))
	for i, line := range wrap(text, p.width-labelWidth) {
		if i > 0 {
			label = strings.Repeat(" ", labelWidth)
		}
		fmt.Fprintf(p, "%s%s\n", label, p.paint(bold, line))
	}
}

func (p *page) text(indent int, s string) {
	for _, line := range wrap(s, min(p.width, proseWidth)-indent) {
		fmt.Fprintf(p, "%s%s\n", strings.Repeat(" ", indent), line)
	}
}

// grouped joins problems that share a cause and a place, so a source line is
// shown once. Every subject is still printed.
func grouped(checks []check) [][]check {
	type cause struct {
		status        diagnostic.Status
		code, message string
		at            hcl.Range
	}
	index := map[cause]int{}
	var groups [][]check
	for _, c := range checks {
		k := cause{c.status, c.code, c.message, c.at}
		i, ok := index[k]
		if !ok {
			i = len(groups)
			index[k] = i
			groups = append(groups, nil)
		}
		groups[i] = append(groups[i], c)
	}
	return groups
}

func (p *page) problem(group []check) {
	p.WriteByte('\n')
	for _, c := range group {
		p.labelled(c.status, c.subject)
	}
	c := group[0]
	p.text(labelWidth, c.message)
	if c.status == diagnostic.Unknown && !strings.HasPrefix(c.message, "Undecided: ") {
		p.text(labelWidth, reasons[c.code]) // the message does not say why
	}
	if c.location == "" {
		return
	}
	// Never wrap a location: terminals make an intact one clickable.
	indent := strings.Repeat(" ", labelWidth)
	fmt.Fprintf(p, "%s%s\n", indent, p.paint(cyan, c.location))
	src := p.source(c.at.Filename)
	at := src.telling(c.at)
	line, start, ok := sourceLine(src.text, at.Start.Line)
	if !ok || c.code == defaultValue {
		return
	}
	from, to := lineOffset(line, start, at.Start), len(line)
	if at.End.Line <= at.Start.Line {
		to = lineOffset(line, start, at.End)
	}
	first, last, ok := src.quotable(line, start, from)
	if !ok {
		return
	}
	if at != c.at { // only the condition itself, not "condition ="
		first = from
	}
	line, from, to = bytes.TrimRight(line[first:last], " \t"), from-first, min(to, last)-first
	number := strconv.Itoa(at.Start.Line)
	code, marks := excerpt(line, from, to, p.width-labelWidth-len(number)-3)
	fmt.Fprintf(p, "%s%s%s\n", indent, p.paint(dim, number+" | "), code)
	fmt.Fprintf(p, "%s%s%s\n", indent, p.paint(dim, strings.Repeat(" ", len(number))+" | "), p.status(c.status, marks))
}

// setAside keeps known failures in view, below the ones that need attention.
func (p *page) setAside(checks []check) {
	if len(checks) == 0 {
		return
	}
	fmt.Fprintf(p, "\n%s\n", p.status(known, fmt.Sprintf("Known (%d)", len(checks))))
	p.text(2, "Recorded in the baseline. They still fail, but do not fail this run.")
	for _, c := range checks[:min(len(checks), compactRows)] {
		p.text(2, c.subject+": "+c.message)
	}
	if hidden := len(checks) - compactRows; hidden > 0 {
		p.text(2, fmt.Sprintf("+%d more; --format text lists every check", hidden))
	}
}

// headings name the passing rows of commands that report what they saw: each row
// is an answer, and "rejected" can be the right one.
var headings = map[string]string{inspect: observed, boundaries: observed, property: observed, computed: "Answers", release: "Differences that break no call"}

const observed = "Observed"

func (p *page) passes(passed []check, problems bool) {
	if len(passed) == 0 {
		return
	}
	heading, answers := headings[p.command]
	if !answers || passed[0].code == "no_break" {
		heading = "Passed"
	}
	fmt.Fprintf(p, "\n%s\n", p.status(diagnostic.Pass, fmt.Sprintf("%s (%d)", heading, len(passed))))
	// A person runs computed and release for these rows, so a problem beside them
	// does not shorten the list.
	if answers && (!problems || len(passed) <= compactRows || p.command == computed || p.command == release) {
		p.observations(passed, p.command == inspect) // as in "variable" or "output"
		return
	}
	p.compact(passed)
}

func (p *page) observations(passed []check, withCode bool) {
	names := make([]string, len(passed))
	column := 0
	for i, c := range passed {
		names[i] = c.subject
		if withCode {
			names[i] = pad(c.code, len("variable")) + " " + c.subject
		}
		column = max(column, cells(names[i]))
	}
	column = min(column, p.width/2)
	for i, c := range passed {
		lines := wrap(c.message, p.width-column-4)
		name := names[i]
		if cells(name) > column { // too long to share a line
			p.text(2, name)
			name = ""
		}
		for _, line := range lines {
			fmt.Fprintf(p, "  %s  %s\n", pad(name, column), line)
			name = ""
		}
	}
}

// compact spends one line on each input and a bounded number of lines overall.
func (p *page) compact(passed []check) {
	var order []string
	items := map[string][]string{}
	column := 0
	for _, c := range passed {
		name, item, _ := strings.Cut(c.subject, " ")
		if item == "" {
			item = c.code
		}
		if _, seen := items[name]; !seen {
			order = append(order, name)
		}
		items[name] = append(items[name], item)
	}
	shown := order[:min(len(order), compactRows)]
	for _, name := range shown {
		column = max(column, cells(name))
	}
	column = min(column, p.width/3)
	for _, name := range shown {
		label := name
		if cells(name) > column {
			label = wrap(name, column-len(ellipsis))[0] + ellipsis
		}
		fmt.Fprintf(p, "  %s  %s\n", pad(label, column), list(items[name], p.width-column-4))
	}
	if hidden := len(order) - len(shown); hidden > 0 {
		p.text(2, fmt.Sprintf("+%d more; --format text lists every check", hidden))
	}
}

// list joins as many items as fit and counts the rest.
func list(items []string, room int) string {
	for n := len(items); n > 0; n-- {
		s := strings.Join(items[:n], ", ")
		if n < len(items) {
			s += fmt.Sprintf(", +%d more", len(items)-n)
		}
		if cells(s) <= room {
			return s
		}
	}
	return fmt.Sprintf("%d checks", len(items))
}

// nextStep gives one thing to do, for the most serious problem. A second run shows
// what is left.
func (p *page) nextStep(problems []check) {
	if len(problems) == 0 {
		return
	}
	why, line := p.next(problems[0])
	fmt.Fprintf(p, "\n%s\n", p.paint(bold, "Next"))
	p.text(2, why)
	if line != "" {
		fmt.Fprintf(p, "    %s\n", p.paint(cyan, line)) // never wrapped: it is meant to be copied
	}
}
