package tui

import (
	"errors"
	"strings"
	"testing"

	"github.com/hashicorp/hcl/v2"
)

// sample has two gaps in the second rule of b, one of them without a proposal,
// and one gap in c.
func sample() state {
	abc, x := text("b", "abc", false), text("c", "x", true)
	rules := func(n int) []rule {
		return make([]rule, n)
	}
	s, _ := start("mod/tftest.yaml")
	s, _ = update(s, resized{100, 30})
	s, _ = update(s, readDone{run: s.run, files: files{path: "mod/tftest.yaml", exists: true},
		vars: []variable{{name: "a"}, {name: "b", rules: rules(2)}, {name: "c", rules: rules(1)}}})
	s, _ = update(s, searched{run: s.run, items: []item{
		{variable: "b", rule: 1, what: "no proposal", reason: "none found"},
		{variable: "b", rule: 1, what: "one", mark: hcl.Range{}, proposal: &abc},
		{variable: "c", what: "two", proposal: &x},
	}})
	return s
}

func press(t *testing.T, s state, keys ...string) (state, effect) {
	t.Helper()
	var e effect
	for _, k := range keys {
		s, e = update(s, pressed{k})
	}
	return s, e
}

func TestStartsAtTheFirstDecision(t *testing.T) {
	s := sample()
	if s.at != (position{1, 1, 1}) || s.waiting() != 2 || s.phase != idle {
		t.Fatalf("at %+v, %d waiting, phase %d", s.at, s.waiting(), s.phase)
	}
}

func TestMoving(t *testing.T) {
	for _, tc := range []struct {
		keys []string
		want position
	}{
		{[]string{"n"}, position{2, 0, 0}},
		{[]string{"n", "n"}, position{1, 1, 1}},
		{[]string{"tab"}, position{1, 1, 0}},
		{[]string{"left"}, position{1, 0, 0}},
		{[]string{"left", "left", "l"}, position{1, 1, 1}},
		{[]string{"right"}, position{1, 1, 1}},
		{[]string{"up", "up"}, position{0, 0, 0}},
		{[]string{"down", "j"}, position{2, 0, 0}},
		{[]string{"unknown"}, position{1, 1, 1}},
	} {
		if s, e := press(t, sample(), tc.keys...); s.at != tc.want || e != nil {
			t.Errorf("%v: at %+v, effect %T", tc.keys, s.at, e)
		}
	}
}

func TestDeclineWritesNothing(t *testing.T) {
	before := sample()
	s, e := press(t, before, "d")
	if e != nil || s.waiting() != 1 || s.at != (position{2, 0, 0}) {
		t.Fatalf("effect %T, %d waiting, at %+v", e, s.waiting(), s.at)
	}
	if before.waiting() != 2 {
		t.Error("the earlier state changed")
	}
	// It stays declined when the module is read again.
	s, _ = press(t, s, "r")
	s, _ = update(s, readDone{run: s.run, files: s.files, vars: s.vars})
	s, _ = update(s, searched{run: s.run, items: sample().items})
	if s.waiting() != 1 {
		t.Errorf("%d waiting after reading again", s.waiting())
	}
}

func TestAcceptSavesOnceThenReadsAgain(t *testing.T) {
	s, e := press(t, sample(), "a")
	w, ok := e.(writeSuite)
	if !ok || caseKey(w.proposal) != `b reject  "abc"` {
		t.Fatalf("effect %#v", e)
	}
	for _, k := range []string{"a", "d", "n", "r", "esc", "down", "q"} {
		if after, e := press(t, s, k); e != nil || after.at != s.at || after.phase != saving {
			t.Errorf("%s while saving gives %T at %+v", k, e, after.at)
		}
	}
	s, e = update(s, saved{run: w.run, line: 7})
	if _, ok := e.(readModule); !ok || s.say.bad || s.say.text == "" {
		t.Fatalf("effect %T, message %+v", e, s.say)
	}
	if _, e := press(t, s, "a"); e != nil {
		t.Errorf("a decision before the check is done gives %T", e)
	}
}

func TestFailedSaveKeepsTheDecision(t *testing.T) {
	s, e := press(t, sample(), "a", "q")
	if !s.leave || e != nil {
		t.Fatal("quitting did not wait for the save")
	}
	failed, e := update(s, saved{run: s.run, err: errors.New("disk full")})
	if e != nil || !failed.say.bad || failed.waiting() != 2 || failed.leave {
		t.Errorf("effect %T, %+v", e, failed.say)
	}
	if _, e = update(s, saved{run: s.run, line: 1}); e != (quit{}) {
		t.Errorf("after a good save: %T", e)
	}
}

func TestNewFileNeedsConfirmation(t *testing.T) {
	s := sample()
	s.files.exists = false
	s, e := press(t, s, "a")
	if e != nil || s.phase != confirming {
		t.Fatalf("effect %T, phase %d", e, s.phase)
	}
	for _, k := range []string{"n", "esc"} {
		if back, e := press(t, s, k); e != nil || back.phase != idle || back.waiting() != 2 {
			t.Errorf("%s: effect %T, phase %d", k, e, back.phase)
		}
	}
	if _, e := press(t, s, "a"); e != nil {
		t.Errorf("a second a gives %T", e)
	}
	if _, e := press(t, s, "y"); e == nil {
		t.Error("y does not save")
	}
}

func TestStopAndStaleAnswers(t *testing.T) {
	s, _ := press(t, sample(), "r")
	s, e := update(s, readDone{run: s.run, files: s.files, vars: s.vars})
	if _, ok := e.(search); !ok {
		t.Fatalf("effect %T", e)
	}
	old := s.run
	if _, e := update(s, ticked{old}); e != (tick{old}) {
		t.Errorf("no next beat: %T", e)
	}
	s, e = press(t, s, "esc")
	if e != (stopSearch{}) {
		t.Errorf("esc gives %T", e)
	}
	if s.phase != idle || !s.undid {
		t.Fatal("esc does not stop")
	}
	for _, late := range []event{searched{run: old, items: sample().items}, readDone{run: old}, saved{run: old}, ticked{old}} {
		if after, e := update(s, late); e != nil || len(after.items) != 0 || after.phase != idle {
			t.Errorf("%T of a stopped check was used", late)
		}
	}
	if _, e := press(t, s, "r"); e == nil {
		t.Error("r does not start again")
	}
}

func TestNoDecisionOnAnUnreadableScreen(t *testing.T) {
	s, _ := update(sample(), resized{60, 20})
	for _, k := range []string{"a", "d", "c"} {
		if after, e := press(t, s, k); e != nil || after.waiting() != 2 {
			t.Errorf("%s acts in a small window", k)
		}
	}
	if _, e := press(t, s, "q"); e != (quit{}) {
		t.Error("q does not quit")
	}
}

func TestCopy(t *testing.T) {
	_, e := press(t, sample(), "c")
	if c, ok := e.(copyText); !ok || c.text != "variables:\n  b:\n    reject: [abc]\n" {
		t.Errorf("effect %#v", e)
	}
}

func TestQuestionMarkExplains(t *testing.T) {
	s, e := press(t, sample(), "?")
	if e != nil || !strings.Contains(s.say.text, "a saves") || !strings.Contains(s.say.text, "last row") {
		t.Errorf("effect %T, %q", e, s.say.text)
	}
	s, _ = press(t, sample(), "tab", "?") // an item without a proposal
	if strings.Contains(s.say.text, "a saves") {
		t.Errorf("%q", s.say.text)
	}
}

// Ctrl-C is an interruption in every phase. Only q waits for a save by itself.
func TestCtrlCInterruptsInEveryPhase(t *testing.T) {
	for _, p := range []phase{idle, reading, searching, saving, confirming} {
		s := sample()
		s.phase = p
		if _, e := press(t, s, "ctrl+c"); e != (interrupt{}) {
			t.Errorf("phase %d: effect %T", p, e)
		}
	}
	small, _ := update(sample(), resized{10, 5})
	if _, e := press(t, small, "ctrl+c"); e != (interrupt{}) {
		t.Errorf("in a small window: effect %T", e)
	}
}
