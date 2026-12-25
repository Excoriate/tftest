package tui

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/Excoriate/tftest/internal/terminal"
	"github.com/charmbracelet/x/ansi"
	"github.com/hashicorp/hcl/v2"
)

// The sixteen terminal colours, so the person's own theme decides the shades.
// Every colour repeats something the text already says.
var (
	strong  = lipgloss.NewStyle().Bold(true)
	quiet   = lipgloss.NewStyle().Faint(true)
	keyText = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("6"))
	good    = lipgloss.NewStyle().Foreground(lipgloss.Color("2"))
	warn    = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("3"))
	wrong   = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("1"))
)

const (
	margin     = 1
	gutter     = 3
	cut        = "…"
	proseWidth = 88 // longer lines are hard to read
	leastRule  = 5  // rows the middle pane keeps
)

func (s state) view() string {
	if s.width == 0 {
		return ""
	}
	if s.tooSmall() {
		return s.smallView()
	}
	width := s.width - 2*margin
	status := s.status(width)
	height := s.height - 3 - len(status)
	var body []string
	switch {
	case s.blocked != nil:
		body = s.blockedView(width, height)
	case len(s.vars) == 0 && s.undid:
		body = []string{"Stopped before the module was read.", "", key("r", "read it")}
	case len(s.vars) == 0:
		body = s.progress(width)
	default:
		body = s.panes(width, height)
	}
	body = append(body, make([]string, max(0, height-len(body)))...)
	rows := slices.Concat([]string{s.header(width), ""}, body[:height], status, []string{s.footer(width)})
	for i, r := range rows {
		rows[i] = strings.TrimRight(strings.Repeat(" ", margin)+r, " ")
	}
	return strings.Join(rows, "\n")
}

// status tells what the last key did, in one row or two.
func (s state) status(width int) []string {
	text := s.say.text
	if s.phase == saving {
		text = "Saving"
	}
	lines := prose(terminal.Clean(text), width)
	lines = lines[:min(len(lines), 2)]
	if s.say.bad {
		for i := range lines {
			lines[i] = wrong.Render(lines[i])
		}
	}
	return lines
}

func (s state) smallView() string {
	lines := []string{
		strong.Render("This window is too small"),
		fmt.Sprintf("It is %dx%d. The view needs %dx%d.", s.width, s.height, minWidth, minHeight),
		"",
		"Make it larger, or " + key("q", "quit") + " and run",
	}
	for i, l := range lines {
		lines[i] = ansi.Truncate(l, s.width, cut)
	}
	lines = append(lines, prose(commands(s.target, s.older), s.width)...)
	return strings.Join(lines[:min(len(lines), max(s.height, 1))], "\n")
}

func (s state) header(width int) string {
	right := ""
	switch n := s.waiting(); {
	case s.blocked != nil || len(s.vars) == 0:
	case s.phase == reading || s.phase == searching:
		right = "checking"
	case s.undid:
		right = "check stopped"
	case n > 0:
		right = fmt.Sprintf("%d to decide", n)
	case len(s.items) > 0:
		right = count(len(s.items), "gap") + " left"
	default:
		right = "no gaps"
	}
	name := terminal.Clean(s.target)
	if s.files.module != nil && !s.files.exists {
		name += " (not created yet)"
	}
	room := width - lipgloss.Width(right) - len("tftest  ") - 2
	if over := lipgloss.Width(name) - room; over > 0 {
		name = ansi.TruncateLeft(name, over+1, cut)
	}
	return pad(strong.Render("tftest")+"  "+name, width-lipgloss.Width(right)) + right
}

func (s state) footer(width int) string {
	var keys []string
	switch {
	case s.phase == saving:
	case s.phase == confirming:
		keys = append(keys, key("y", "create"), key("n", "go back"))
	case s.blocked != nil || len(s.vars) == 0:
		keys = append(keys, key("r", "read again"))
	default:
		keys = append(keys, key("↑↓", "variable"), key("←→", "rule"))
		if len(s.here()) > 1 {
			keys = append(keys, key("tab", "gap"))
		}
		if s.waiting() > 0 {
			keys = append(keys, key("n", "next"))
		}
		if it := s.current(); it != nil && it.proposal != nil {
			keys = append(keys, key("c", "copy"))
		}
		if s.phase == idle {
			keys = append(keys, key("r", "read again"))
		}
	}
	if s.phase == reading || s.phase == searching {
		keys = append(keys, key("esc", "stop"))
	}
	return ansi.Truncate(strings.Join(append(keys, key("q", "quit")), "   "), width, cut)
}

func key(name, does string) string { return keyText.Render(name) + " " + does }

func (s state) blockedView(width, height int) []string {
	out := []string{warn.Render(s.blocked.title), ""}
	next := prose(s.blocked.next, width)
	room := height - len(out) - len(next) - 1
	var detail []string
	for _, l := range s.blocked.lines {
		detail = append(detail, prose(terminal.Clean(l), width)...)
	}
	return slices.Concat(out, fit(detail, room, "line"), []string{""}, bolded(next))
}

func bolded(lines []string) []string {
	for i := range lines {
		lines[i] = strong.Render(lines[i])
	}
	return lines
}

// panes puts the variables on the left, and the rule above its proposal.
func (s state) panes(width, height int) []string {
	left := s.variablesView(width*2/5, height)
	side := 0
	for _, l := range left {
		side = max(side, lipgloss.Width(l))
	}
	room := width - side - gutter
	decision := squeeze(s.decision(room), height-leastRule-1)
	right := slices.Concat(s.ruleView(room, height-len(decision)-1), []string{""}, decision)

	out := make([]string, max(len(left), len(right)))
	for i := range out {
		l, r := "", ""
		if i < len(left) {
			l = left[i]
		}
		if i < len(right) {
			r = right[i]
		}
		out[i] = pad(l, side+gutter) + r
	}
	return out
}

func (s state) variablesView(width, height int) []string {
	const mark = 2
	health := make([]string, len(s.vars))
	names, states := len("Variables"), len("00 to decide") // the pane keeps its width as cases are added
	for i, v := range s.vars {
		health[i] = s.health(v)
		names = max(names, lipgloss.Width(v.name))
		states = max(states, lipgloss.Width(health[i]))
	}
	names = min(names, width-mark-2-states)
	out := []string{quiet.Render("Variables")}
	rows := height - 1
	from := 0
	if len(s.vars) > rows {
		rows--
		from = max(0, min(s.at.variable-rows/2, len(s.vars)-rows))
	}
	for i := from; i < min(len(s.vars), from+rows); i++ {
		name, lead := ansi.Truncate(s.vars[i].name, names, cut), "  "
		if i == s.at.variable {
			name, lead = strong.Render(name), keyText.Render("> ")
		}
		out = append(out, lead+pad(name, names)+"  "+health[i])
	}
	if len(s.vars) > rows {
		out = append(out, quiet.Render(fmt.Sprintf("  %d to %d of %d", from+1, from+rows, len(s.vars))))
	}
	return out
}

// health sums a variable up in a word or two.
func (s state) health(v variable) string {
	gaps := s.gaps(v.name)
	open := s.waitingIn(v.name)
	switch {
	case len(v.rules) == 0:
		return quiet.Render("no rules")
	case s.phase == reading || s.phase == searching:
		return quiet.Render("checking")
	case s.undid:
		return quiet.Render("not checked")
	case open > 0:
		return warn.Render(fmt.Sprintf("%d to decide", open))
	case len(gaps) == 0:
		return good.Render("no gaps")
	case !slices.ContainsFunc(gaps, func(i item) bool { return !i.unknown }):
		return warn.Render("undecided")
	}
	return warn.Render(count(len(gaps), "gap"))
}

func (s state) ruleView(width, height int) []string {
	v := s.vars[s.at.variable]
	if len(v.rules) == 0 {
		return append([]string{quiet.Render("Rule")}, prose("This variable has no validation block, so every value of its type is accepted.", width)...)
	}
	r := v.rules[s.at.rule]
	where := fmt.Sprintf("%s:%d", terminal.Clean(filepath.Base(r.at.Filename)), r.at.Start.Line)
	title := quiet.Render(fmt.Sprintf("Rule %d of %d", s.at.rule+1, len(v.rules)))
	out := []string{title + "  " + ansi.Truncate(where, width-lipgloss.Width(title)-2, cut)}

	cases := []string{quiet.Render("Cases for it")}
	if r.rejects == 0 {
		cases = []string{warn.Render(ansi.Truncate(noRejected, width, cut))}
	}
	var listed []string
	for _, c := range r.cases {
		listed = append(listed, "  "+shorten(c, width-2))
	}
	var mark hcl.Range
	if it := s.current(); it != nil {
		mark = it.mark
	}
	source, focus := sourceView(r, mark, width)
	room := height - len(out) - len(cases)
	if room > len(source)+min(len(listed), 2) {
		cases = append([]string{""}, cases...)
		room--
	}
	shown := around(source, focus, room-min(len(listed), max(2, room-len(source))))
	return slices.Concat(out, shown, cases, fit(listed, room-len(shown), "case"))
}

// row is one row of a rule: its line number, or nothing when the row continues
// the one above.
type row struct{ number, text string }

// sourceView numbers the lines of a rule, wraps the long ones and points at the
// marked part. Focus is the row that must stay visible.
func sourceView(r rule, mark hcl.Range, width int) (rows []row, focus int) {
	if len(r.source) == 0 {
		return []row{{"", quiet.Render("(source not available)")}}, 0
	}
	indent := -1
	for _, l := range r.source {
		if text := strings.TrimLeft(l.text, " \t"); text != "" && (indent < 0 || len(l.text)-len(text) < indent) {
			indent = len(l.text) - len(text)
		}
	}
	indent = max(indent, 0)
	digits := len(fmt.Sprint(r.source[len(r.source)-1].number))
	for _, l := range r.source {
		text := terminal.Clean(l.text[min(indent, len(l.text)):])
		from, to := -1, -1
		if mark.Filename == r.at.Filename && mark.Start.Line == l.number && mark.End.Line == l.number {
			cell := func(column int) int {
				runes := []rune(l.text)
				at := min(max(column-1, indent), len(runes))
				return lipgloss.Width(terminal.Clean(string(runes[min(indent, at):at])))
			}
			from, to = cell(mark.Start.Column), cell(mark.End.Column)
		}
		number, start := fmt.Sprintf("%*d", digits, l.number), 0
		for i, part := range split(text, width-digits-2) {
			lead := ""
			if i > 0 {
				number, lead = strings.Repeat(" ", digits), hang
			}
			end := start + lipgloss.Width(part)
			rows = append(rows, row{number, lead + part})
			if a, b := max(from, start), min(to, end); a < b {
				if from >= start {
					focus = len(rows) - 1
				}
				rows = append(rows, row{strings.Repeat(" ", digits), strings.Repeat(" ", len(lead)+a-start) + warn.Render(strings.Repeat("^", b-a))})
			}
			start = end
		}
	}
	return rows, focus
}

const hang = "    " // indents the rest of a wrapped line

// split breaks a line of code after a space where it can. Nothing is dropped.
func split(text string, room int) []string {
	var parts []string
	for lipgloss.Width(text) > room {
		part := ansi.Truncate(text, room, "")
		if at := strings.LastIndex(part, " ") + 1; lipgloss.Width(part[:at]) > room/2 {
			part = part[:at]
		}
		parts = append(parts, part)
		text = text[len(part):]
		if len(parts) == 1 {
			room -= len(hang)
		}
	}
	return append(parts, text)
}

// around keeps the rows near focus and the caret row below it. A cut shows as an
// ellipsis in place of the line number.
func around(rows []row, focus, room int) []string {
	room = max(room, 2)
	from := 0
	if len(rows) > room {
		from = max(0, min(focus-(room-2)/2, len(rows)-room))
	}
	to := min(len(rows), from+room)
	out := make([]string, 0, to-from)
	for i, r := range rows[from:to] {
		number := r.number
		if (i == 0 && from > 0) || (i == to-from-1 && to < len(rows)) {
			number = pad(cut, len(number))
		}
		out = append(out, quiet.Render(number)+"  "+r.text)
	}
	return out
}

// decision is the pane that asks for the next action.
func (s state) decision(width int) []string {
	it := s.current()
	switch {
	case s.phase == reading || s.phase == searching:
		return s.progress(width)
	case s.phase == confirming:
		return slices.Concat([]string{strong.Render("Create a new file?")},
			prose(terminal.Clean(s.files.path)+" does not exist. It will hold this one case.", width),
			[]string{"", key("y", "create it") + "      " + key("n", "go back")})
	case s.undid:
		return append(prose("The check was stopped, so TFTest cannot say what is unprotected.", width), "", key("r", "check again"))
	case it == nil:
		return s.nothingHere(width)
	case it.proposal == nil:
		title, why := "A gap without a proposal", "TFTest has no case to propose: "
		if it.unknown {
			title, why = "Not decided", "Reason: "
		}
		out := append([]string{strong.Render(title)}, prose(it.what, width)...)
		out = append(out, prose(why+terminal.Clean(it.reason)+".", width)...)
		return slices.Concat(out, prose("Write a case yourself if this matters to callers.", width), s.onwards(width))
	}
	return s.proposal(*it, width)
}

func (s state) proposal(it item, width int) []string {
	out := append([]string{strong.Render("Proposed case")}, prose(it.what, width)...)
	out = append(out, "")
	c := *it.proposal
	out = append(out, value(c.Variable+" = "+show(c.Value), width)...)
	if g := givens(c, nil); len(g) > 0 {
		out = append(out, value("given "+strings.Join(g, ", "), width)...)
	}
	today := "rejects"
	if c.Accept {
		today = "accepts"
	}
	out = append(out, "Today the module "+strong.Render(today)+" it.")
	if !s.open(it) {
		return slices.Concat(out, []string{"", "You have decided.  " + key("a", "save it anyway")}, s.onwards(width))
	}
	out = append(out, "", strong.Render("Is that right?")+"  "+key("a", "yes, save it")+"   "+key("d", "no, skip"))
	for _, l := range prose("A proposal records what the module does today, which may be the bug. Not sure? Skip it.", width) {
		out = append(out, quiet.Render(l))
	}
	return out
}

func (s state) nothingHere(width int) []string {
	v := s.vars[s.at.variable]
	what := "TFTest found no change to this rule that the cases would miss."
	if gaps := s.gaps(v.name); len(v.rules) == 0 {
		what = "There is nothing to protect here."
	} else if len(gaps) > 0 {
		what = fmt.Sprintf("No gap in this rule, but rule %d of this variable has one.", gaps[0].rule+1)
	}
	return append(prose(what, width), s.onwards(width)...)
}

// onwards names the one next step when this rule needs none.
func (s state) onwards(width int) []string {
	if n := s.waiting(); n > 0 {
		return []string{"", key("n", fmt.Sprintf("next of %d to decide", n))}
	}
	if len(s.items) == 0 {
		return []string{"", strong.Render("Nothing left to do.") + "  " + key("q", "quit")}
	}
	var names []string
	for _, i := range s.items {
		if !slices.Contains(names, i.variable) {
			names = append(names, i.variable)
		}
	}
	left := prose(fmt.Sprintf("Nothing left to decide, but %s left in %s.", count(len(s.items), "gap"), strings.Join(names, ", ")), width)
	if len(left) > 2 {
		left = append(left[:1:1], ansi.Truncate(left[1], width-1, "")+cut)
	}
	return append([]string{""}, append(bolded(left), key("q", "quit"))...)
}

func (s state) progress(width int) []string {
	what := "Reading the module"
	if s.phase == searching {
		what = "Looking for rule changes that no case would notice"
	}
	line := string(`|/-\`[s.beat%4]) + " " + what
	return append(prose(line, width), "", key("esc", "stop"))
}

// value shows a proposed value over at most two rows, and says how long a cut
// one is, because the person decides on it.
func value(text string, width int) []string {
	const rows = 2
	room := width - 2
	lines := strings.Split(ansi.Hardwrap(text, room, true), "\n")
	if len(lines) > rows {
		note := fmt.Sprintf("%s (%d characters, c copies all)", cut, len([]rune(text)))
		lines = append(lines[:rows-1:rows-1], ansi.Truncate(lines[rows-1], room-lipgloss.Width(note), "")+note)
	}
	for i := range lines {
		lines[i] = "  " + strong.Render(lines[i])
	}
	return lines
}

// shorten cuts a case and keeps its size visible.
func shorten(text string, width int) string {
	if lipgloss.Width(text) <= width {
		return text
	}
	note := fmt.Sprintf("%s (%d characters)", cut, len([]rune(text)))
	return ansi.Truncate(text, width-lipgloss.Width(note), "") + note
}

// squeeze gives up blank rows before any text.
func squeeze(lines []string, rows int) []string {
	for len(lines) > rows {
		i := slices.Index(lines, "")
		if i < 0 {
			return lines[:rows]
		}
		lines = slices.Delete(lines, i, i+1)
	}
	return lines
}

func fit(lines []string, rows int, noun string) []string {
	rows = max(rows, 0)
	if len(lines) <= rows {
		return lines
	}
	if rows == 0 {
		return nil
	}
	more := count(len(lines)-rows+1, "more "+noun)
	return append(lines[:rows-1:rows-1], quiet.Render("  and "+more))
}

func prose(text string, width int) []string {
	return strings.Split(ansi.Wrap(text, min(width, proseWidth), ""), "\n")
}

func pad(s string, width int) string {
	return s + strings.Repeat(" ", max(0, width-lipgloss.Width(s)))
}
