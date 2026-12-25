package tui

import (
	"maps"
	"slices"

	"github.com/Excoriate/tftest/pkg/contract"
	"github.com/hashicorp/hcl/v2"
)

// The smallest window in which every part of the view fits.
const (
	minWidth  = 80
	minHeight = 24
)

// state is everything the view shows. It is a value: update returns a new one
// and never changes what an earlier one refers to.
type state struct {
	target        string
	older         bool // hold rules to older engines too
	width, height int

	files   files
	blocked *notice
	vars    []variable
	items   []item
	settled map[string]bool // cases declined, or already saved, in this session

	at    position
	phase phase
	run   int // the current read or search; answers to an older one are dropped
	beat  int
	undid bool // the search was cancelled
	leave bool // quit once the save is done
	say   message
}

type phase int

const (
	idle phase = iota
	reading
	searching
	saving
	confirming // a new file needs a yes
)

// files is what was read from disk, and what a save must still find there.
type files struct {
	path   string // the suite
	suite  []byte
	exists bool
	older  bool
	module *contract.Module
	source map[string][]byte // the text module was read from, by file
	parsed contract.Suite
}

type variable struct {
	name  string
	rules []rule
}

type rule struct {
	at      hcl.Range
	source  []sourceLine
	cases   []string // the ones that protect it, first those only it rejects
	rejects int
}

type sourceLine struct {
	number int
	text   string
}

// item is one gap: a result of Coverage or Challenge that did not pass, with a
// proposed case when there is one. A variable without items has no gaps.
type item struct {
	variable string
	unknown  bool // TFTest could not decide, so it may not be a gap
	rule     int  // from 0
	what     string
	mark     hcl.Range
	proposal *contract.Case
	reason   string // why there is no proposal
}

func (i item) key() string {
	if i.proposal == nil {
		return ""
	}
	return caseKey(*i.proposal)
}

// position selects a variable, one of its rules and one of that rule's items.
type position struct{ variable, rule, item int }

type notice struct {
	title string
	lines []string
	next  string
}

type message struct {
	text string
	bad  bool
}

// Events.
type (
	resized  struct{ width, height int }
	pressed  struct{ key string }
	ticked   struct{ run int }
	readDone struct {
		run     int
		files   files
		vars    []variable
		blocked *notice
	}
	searched struct {
		run   int
		items []item
	}
	saved struct {
		run  int
		line int
		err  error
	}
)

type event interface{ isEvent() }

func (resized) isEvent()  {}
func (pressed) isEvent()  {}
func (ticked) isEvent()   {}
func (readDone) isEvent() {}
func (searched) isEvent() {}
func (saved) isEvent()    {}

// Effects. A nil effect does nothing.
type (
	readModule struct{ run int }
	search     struct {
		run   int
		files files
	}
	tick       struct{ run int }
	writeSuite struct {
		run      int
		files    files
		proposal contract.Case
	}
	stopSearch struct{}
	copyText   struct{ text string }
	quit       struct{}
	interrupt  struct{} // as a signal does
)

type effect interface{ isEffect() }

func (readModule) isEffect() {}
func (search) isEffect()     {}
func (tick) isEffect()       {}
func (writeSuite) isEffect() {}
func (stopSearch) isEffect() {}
func (copyText) isEffect()   {}
func (quit) isEffect()       {}
func (interrupt) isEffect()  {}

func start(target string) (state, effect) {
	return state{target: target, settled: map[string]bool{}}.read()
}

func (s state) read() (state, effect) {
	s.run++
	s.phase, s.undid = reading, false
	return s, readModule{s.run}
}

func update(s state, e event) (state, effect) {
	switch e := e.(type) {
	case resized:
		s.width, s.height = e.width, e.height
	case pressed:
		return s.press(e.key)
	case ticked:
		if e.run == s.run && s.phase != idle && s.phase != confirming {
			s.beat++
			return s, tick(e)
		}
	case readDone:
		if e.run != s.run || s.phase != reading {
			return s, nil
		}
		s.files, s.vars, s.blocked, s.items = e.files, e.vars, e.blocked, nil
		s = s.moveTo(s.at)
		if s.blocked != nil {
			s.phase = idle
			return s, nil
		}
		s.phase = searching
		return s, search{s.run, s.files}
	case searched:
		if e.run != s.run || s.phase != searching {
			return s, nil
		}
		s.phase, s.items = idle, e.items
		s = s.moveTo(s.at)
		if s.current() == nil || !s.open(*s.current()) {
			s = s.next()
		}
	case saved:
		return s.wrote(e)
	}
	return s, nil
}

func (s state) wrote(e saved) (state, effect) {
	if e.run != s.run || s.phase != saving {
		return s, nil
	}
	s.phase = idle
	it := s.current()
	switch {
	case e.err != nil:
		s.say = message{"Not saved: " + e.err.Error() + ". " + remedy(e.err), true}
		if s.leave {
			s.leave = false // the person has to see this
		}
		return s, nil
	case it != nil:
		s = s.settle(it.key())
		s.say = message{savedAt(s.files, *it.proposal, e.line), false}
	}
	if s.leave {
		return s, quit{}
	}
	return s.read()
}

func (s state) press(key string) (state, effect) {
	switch key {
	case "ctrl+c":
		return s, interrupt{}
	case "q":
		if s.phase == saving {
			s.leave = true
			return s, nil
		}
		return s, quit{}
	case "r":
		if s.phase == idle {
			s.say = message{}
			return s.read()
		}
		return s, nil
	case "esc":
		switch s.phase {
		case confirming:
			s.phase, s.say = idle, message{"No file was created.", false}
		case reading, searching:
			s.phase, s.undid, s.items = idle, true, nil
			s.run++
			return s, stopSearch{}
		}
		return s, nil
	}
	if s.tooSmall() || s.blocked != nil || len(s.vars) == 0 {
		return s, nil
	}
	if s.phase == confirming {
		switch key {
		case "y":
			return s.save()
		case "n":
			s.phase, s.say = idle, message{"No file was created.", false}
		}
		return s, nil
	}
	return s.browse(key)
}

func (s state) browse(key string) (state, effect) {
	if s.phase == saving {
		return s, nil
	}
	to := s.at
	switch key {
	case "up", "k":
		to = position{variable: max(to.variable-1, 0)}
	case "down", "j":
		to = position{variable: to.variable + 1}
	case "left", "h":
		to = position{variable: to.variable, rule: max(to.rule-1, 0)}
	case "right", "l":
		to = position{variable: to.variable, rule: to.rule + 1}
	case "tab":
		if n := len(s.here()); n > 0 {
			to.item = (to.item + 1) % n
		}
		s.at, s.say = to, message{}
		return s, nil
	case "n":
		s.say = message{}
		return s.next(), nil
	case "?":
		s.say = message{"The last row lists the keys that work here.", false}
		if it := s.current(); s.phase == idle && it != nil && it.proposal != nil {
			s.say.text = "a saves the proposed case, d skips it. The last row lists the other keys."
		}
		return s, nil
	case "a", "d", "c":
		return s.decide(key)
	default:
		return s, nil
	}
	s.say = message{}
	return s.moveTo(to), nil
}

func (s state) decide(key string) (state, effect) {
	it := s.current()
	if s.phase != idle || it == nil || it.proposal == nil {
		return s, nil
	}
	switch key {
	case "c":
		text, err := snippet(*it.proposal)
		if err != nil {
			s.say = message{"Not copied: " + err.Error() + ".", true}
			return s, nil
		}
		s.say = message{"Copied as YAML, if this terminal allows programs to copy.", false}
		return s, copyText{text}
	case "d":
		s = s.settle(it.key())
		s.say = message{"Skipped. Nothing was written.", false}
		return s.next(), nil
	}
	if !s.files.exists {
		s.phase, s.say = confirming, message{}
		return s, nil
	}
	return s.save()
}

func (s state) save() (state, effect) {
	s.phase, s.say = saving, message{}
	s.run++
	return s, writeSuite{s.run, s.files, *s.current().proposal}
}

func (s state) settle(key string) state {
	s.settled = maps.Clone(s.settled)
	s.settled[key] = true
	return s
}

func (s state) tooSmall() bool { return s.width < minWidth || s.height < minHeight }

// open reports whether an item still waits for a decision.
func (s state) open(i item) bool { return i.proposal != nil && !s.settled[i.key()] }

// waiting counts the cases to decide on. One case can close several gaps.
func (s state) waiting() int { return s.waitingIn("") }

func (s state) waitingIn(name string) int {
	cases := map[string]bool{}
	for _, i := range s.items {
		if (name == "" || i.variable == name) && s.open(i) { // the name first: a key is slow to build
			cases[i.key()] = true
		}
	}
	return len(cases)
}

// gaps lists what is open in one variable.
func (s state) gaps(name string) []item {
	var out []item
	for _, i := range s.items {
		if i.variable == name {
			out = append(out, i)
		}
	}
	return out
}

// here lists the items of the selected rule.
func (s state) here() []item {
	if s.at.variable >= len(s.vars) {
		return nil
	}
	return s.itemsOf(s.vars[s.at.variable].name, s.at.rule)
}

func (s state) itemsOf(name string, rule int) []item {
	var out []item
	for _, i := range s.items {
		if i.variable == name && i.rule == rule {
			out = append(out, i)
		}
	}
	return out
}

func (s state) current() *item {
	here := s.here()
	if s.at.item >= len(here) {
		return nil
	}
	return &here[s.at.item]
}

// moveTo selects the nearest rule that exists, and in it the first item to decide.
func (s state) moveTo(p position) state {
	p.variable = max(0, min(p.variable, len(s.vars)-1))
	p.item = 0
	if len(s.vars) == 0 {
		s.at = position{}
		return s
	}
	p.rule = max(0, min(p.rule, len(s.vars[p.variable].rules)-1))
	s.at = p
	s.at.item = max(0, slices.IndexFunc(s.here(), s.open))
	return s
}

// next selects the next item to decide, in the order of the variables, and
// starts again from the top. It stays put when there is none.
func (s state) next() state {
	var found []position
	for v := range s.vars {
		for r := range s.vars[v].rules {
			for i, it := range s.itemsOf(s.vars[v].name, r) {
				if s.open(it) {
					found = append(found, position{v, r, i})
				}
			}
		}
	}
	if len(found) == 0 {
		return s
	}
	i := slices.IndexFunc(found, func(p position) bool {
		return p.variable > s.at.variable || (p.variable == s.at.variable &&
			(p.rule > s.at.rule || (p.rule == s.at.rule && p.item > s.at.item)))
	})
	s.at = found[max(i, 0)]
	return s
}
