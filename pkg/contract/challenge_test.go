package contract

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Excoriate/tftest/pkg/diagnostic"
	"github.com/zclconf/go-cty/cty"
)

func suiteOf(t *testing.T, src string) Suite {
	t.Helper()
	s, err := ParseSuite([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// checkSuggestions proves each suggestion: it holds today and fails on the edit.
func checkSuggestions(t *testing.T, m *Module, survivors []Survivor) {
	t.Helper()
	for _, s := range survivors {
		if s.Suggestion == nil {
			if s.Reason == "" {
				t.Errorf("%s: neither suggestion nor reason", s.Mutant.subject())
			}
			continue
		}
		if r, _ := Evaluate(m, *s.Suggestion); r.Status != diagnostic.Pass {
			t.Errorf("%s: suggestion does not hold today: %v", s.Mutant.subject(), r)
		}
		if r, _ := Evaluate(s.Mutant.module, *s.Suggestion); r.Code != "mismatch" {
			t.Errorf("%s: suggestion does not expose the edit: %v", s.Mutant.subject(), r)
		}
	}
}

func survivorKinds(survivors []Survivor) []string {
	var out []string
	for _, s := range survivors {
		out = append(out, fmt.Sprintf("%s %d", s.Mutant.Kind, s.Mutant.Edge))
	}
	return out
}

func TestChallengeNamesExample(t *testing.T) {
	m, issues := Load("../../examples/names")
	data, err := os.ReadFile("../../examples/names/tftest.yaml")
	if err != nil || len(issues) > 0 {
		t.Fatal(err, issues)
	}
	s := suiteOf(t, string(data))
	results, survivors, _ := Challenge(t.Context(), m, s)
	if got := survivorKinds(survivors); !slices.Equal(got, []string{"anchor 1", "anchor 2"}) {
		t.Fatalf("survivors %v", got)
	}
	checkSuggestions(t, m, survivors)
	for _, r := range results {
		if strings.Contains(r.Message+r.Subject, "abc") {
			t.Errorf("a result shows an invented value: %v", r)
		}
	}
	for _, v := range survivors {
		s.Cases = append(s.Cases, *v.Suggestion)
	}
	if results, _, _ := Challenge(t.Context(), m, s); diagnostic.ExitCode(results) != 0 {
		t.Errorf("suggestions do not close the gaps: %v", results)
	}
}

func TestChallengeKeepsMutatesFindings(t *testing.T) {
	m := parsed(t, strVar(`length(var.x) >= 3 && length(var.x) <= 8`, `can(regex("^[a-z]+$", var.x))`))
	s := suiteOf(t, `variables: {x: {accept: [abcd], reject: [ab]}}`)
	results, _, _ := Challenge(t.Context(), m, s)
	found := map[string]diagnostic.Status{}
	for _, r := range results {
		found[r.Subject] = r.Status
	}
	for _, r := range Mutate(m, s) {
		if found[r.Subject] != r.Status {
			t.Errorf("%s: Mutate says %s, Challenge says %q", r.Subject, r.Status, found[r.Subject])
		}
	}
}

func TestChallengeEdits(t *testing.T) {
	const locals = `locals { ok = ["a", "b"] }` + "\n"
	for _, tt := range []struct{ name, src, suite, survivors string }{
		{"logic", strVar(`var.x == "a" || var.x == "b"`), `{accept: [a], reject: [c]}`, ""},
		{"logic unnoticed", strVar(`length(var.x) > 1 && length(var.x) < 5`), `{accept: [ab, abcd], reject: [a, abcde]}`, ""},
		{"inline literal", strVar(`contains(["a", "b"], var.x)`), `{accept: [a], reject: [c]}`, "literal 2"},
		{"literal in a local", locals + strVar(`contains(local.ok, var.x)`), `{accept: [b], reject: [c]}`, "literal 1"},
		{"number literal", declare("x", "number", "", `contains([1, 2], var.x)`), `{accept: [1], reject: [9]}`, "literal 2"},
		{"escaped dollar is no anchor", strVar(`can(regex("^a\\$", var.x))`), `{accept: ["a$"], reject: ["ba$"]}`, ""},
		{"trailing anchor", strVar(`can(regex("^a$", var.x))`), `{accept: [a], reject: [ba]}`, "anchor 2"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			m := parsed(t, tt.src)
			results, survivors, _ := Challenge(t.Context(), m, suiteOf(t, "variables: {x: "+tt.suite+"}"))
			for _, r := range results {
				if r.Status == diagnostic.Unknown {
					t.Errorf("an edit was not evaluated: %v", r)
				}
			}
			if got := strings.Join(survivorKinds(survivors), ","); got != tt.survivors {
				t.Errorf("survivors %q, want %q", got, tt.survivors)
			}
			for _, s := range survivors {
				if s.Suggestion == nil {
					t.Errorf("no suggestion: %s", s.Reason)
				}
			}
			checkSuggestions(t, m, survivors)
		})
	}
}

// A suggestion shows what the module does, even when the rule has a bug.
func TestSuggestionRecordsTodaysVerdict(t *testing.T) {
	m := parsed(t, strVar(`can(regex("^[a-z]+", var.x))`))
	_, survivors, _ := Challenge(t.Context(), m, suiteOf(t, `variables: {x: {accept: [abc]}}`))
	checkSuggestions(t, m, survivors)
	if r, _ := Evaluate(m, Case{Variable: "x", Value: cty.StringVal("abc!"), Accept: true}); r.Status != diagnostic.Pass {
		t.Fatal("the fixture should accept trailing text")
	}
	if len(survivors) == 0 {
		t.Fatal("expected survivors")
	}
}

func TestNoInputFoundIsNotCalledEquivalent(t *testing.T) {
	// The first test can never decide, so no input separates its edit.
	m := parsed(t, strVar(`length(var.x) > 0 && length(var.x) >= 1`))
	_, survivors, _ := Challenge(t.Context(), m, suiteOf(t, `variables: {x: {accept: [a], reject: [""]}}`))
	silent := 0
	for _, s := range survivors {
		if s.Suggestion == nil {
			silent++
			if !strings.Contains(s.Reason, "may still exist") || strings.Contains(s.Reason, "equivalent") {
				t.Errorf("reason %q", s.Reason)
			}
		}
	}
	if silent == 0 {
		t.Fatal("expected an edit without a suggestion")
	}
}

func TestChallengeReportsWhatItLeftOut(t *testing.T) {
	t.Parallel()
	values := make([]string, 400)
	for i := range values {
		values[i] = fmt.Sprintf("%q", fmt.Sprint("v", i))
	}
	m := parsed(t, strVar(`contains([`+strings.Join(values, ",")+`], var.x)`))
	results, _, _ := Challenge(t.Context(), m, suiteOf(t, `variables: {x: {accept: [v0], reject: [no]}}`))
	last := results[len(results)-1]
	if last.Status != diagnostic.Unknown || !strings.Contains(last.Message, "not tried") {
		t.Errorf("omitted edits are not reported: %v", last)
	}
}

func TestChallengeNeedsAPassingSuite(t *testing.T) {
	m := parsed(t, strVar(`var.x == "a"`))
	results, survivors, _ := Challenge(t.Context(), m, suiteOf(t, `variables: {x: {accept: [b]}}`))
	if diagnostic.ExitCode(results) != 1 || survivors != nil {
		t.Errorf("%v %v", results, survivors)
	}
}

// A part that always fails is no reason to stay silent, as it is none to hold back
// the suite's own cases. A suggestion must not be what makes a part fail.
func TestSuggestionsBesideAFailingPart(t *testing.T) {
	x := declare("x", "number", "1", "var.x >= 2 || var.x == 1")
	for name, tt := range map[string]struct {
		rest  string
		found bool
	}{
		"nothing fails":          {"", true},
		"an output always fails": {"output \"o\" {\n  value = [][0]\n}\n", true},
		"an output fails for it": {"output \"o\" {\n  value = var.x == 1 ? 1 : [][0]\n}\n", false},
		"a rule rejects it":      {declare("y", "number", "1", "var.y == 1 && var.x < 2"), false},
	} {
		m := parsed(t, x+tt.rest)
		_, survivors, _ := Challenge(t.Context(), m, suiteOf(t, `variables: {x: {accept: [1], reject: [0]}}`))
		found := slices.ContainsFunc(survivors, func(s Survivor) bool { return s.Suggestion != nil && s.Suggestion.Accept })
		if len(survivors) == 0 || found != tt.found {
			t.Errorf("%s: an accepted suggestion: %t, want %t: %+v", name, found, tt.found, survivors)
		}
	}
}

// The only accepted input that exposes the edit needs g above 1, which another
// variable's rule refuses.
func TestSuggestionsKeepOtherRules(t *testing.T) {
	src := declare("x", "number", "", "var.g < 2 || var.x >= 2") + declare("g", "number", "1")
	for rest, want := range map[string]bool{"": true, declare("y", "number", "1", "var.y > 0 && var.g < 2"): false} {
		_, survivors, _ := Challenge(t.Context(), parsed(t, src+rest), suiteOf(t, `cases:
  - {variable: x, value: 1, expect: accept}
  - {variable: x, value: 0, expect: reject, given: {g: 2}}
`))
		found := slices.ContainsFunc(survivors, func(s Survivor) bool { return s.Suggestion != nil && s.Suggestion.Accept })
		if len(survivors) == 0 || found != want {
			t.Errorf("an accepted suggestion: %t, want %t: %+v", found, want, survivors)
		}
	}
}

// A stopped search must never look like a clean one.
func TestChallengeStops(t *testing.T) {
	t.Parallel()
	m := parsed(t, strVar(`length(var.x) >= 3 && length(var.x) <= 8`, `can(regex("^[a-z]+$", var.x))`))
	s := suiteOf(t, `variables: {x: {accept: [abcd], reject: [ab]}}`)
	want, survivors, _ := Challenge(t.Context(), m, s)
	if len(survivors) < 3 {
		t.Fatalf("the fixture needs survivors: %d", len(survivors))
	}
	results, _, err := Challenge(t.Context(), m, s)
	if err != nil || !slices.Equal(results, want) {
		t.Errorf("an unused context changes the results: %v", err)
	}
	reason := errors.New("closed the view")
	for calls := range 400 {
		ctx := &countedContext{Context: t.Context(), left: calls, cause: reason}
		results, found, err := Challenge(ctx, m, s)
		if err == nil {
			if calls == 0 || len(found) != len(survivors) {
				t.Fatalf("after %d checks: complete with %d survivors", calls, len(found))
			}
			return
		}
		last := results[len(results)-1]
		if !errors.Is(err, reason) || last.Status != diagnostic.Unknown || last.Code != "stopped" || diagnostic.ExitCode(results) == 0 {
			t.Fatalf("after %d checks: %v %v", calls, err, last)
		}
		for _, v := range found {
			if v.Suggestion == nil && !strings.Contains(v.Reason, "stopped") {
				t.Fatalf("after %d checks: %q hides the stop", calls, v.Reason)
			}
		}
	}
	t.Fatal("the search never ran to the end")
}

// An edit that nobody could evaluate is not one the suite catches.
func TestUndecidedEditIsNotCaught(t *testing.T) {
	m := parsed(t, strVar(`var.x == null || length(var.x) > 2`))
	results, survivors, _ := Challenge(t.Context(), m, suiteOf(t, `variables: {x: {accept: [null]}}`))
	at := slices.IndexFunc(results, func(r diagnostic.Result) bool { return r.Subject == "x rule 1 logic 1" })
	if at < 0 || results[at].Status != diagnostic.Unknown {
		t.Errorf("the edit to && fails for null, so its result is unknown: %v", results)
	}
	if slices.ContainsFunc(survivors, func(s Survivor) bool { return s.Mutant.Kind == mutantLogic }) {
		t.Error("an edit that was not evaluated did not survive either")
	}
}

func TestSearchStopsBetweenInputs(t *testing.T) {
	m := parsed(t, strVar(`length(var.x) >= 3`))
	stop := false
	e := newEvaluator(m)
	s := search{from: e, to: e, name: "x", budget: budget{stop: func() bool { return stop }}}
	s.run(func(Case, verdict, verdict, []int) bool {
		stop = s.tried == 2
		return false
	})
	if s.tried != 2 {
		t.Errorf("tried %d inputs, want it to stop after 2", s.tried)
	}
}

// countedContext ends after a number of checks, which places the stop exactly.
type countedContext struct {
	context.Context
	left  int
	cause error
}

func (c *countedContext) Err() error {
	if c.left--; c.left < 0 {
		return c.cause
	}
	return nil
}

func TestChallengeReturnsSoon(t *testing.T) {
	m := parsed(t, strVar(`can(regex(".{0,1000}a.{0,1000}b", var.x)) || length(var.x) < 4000`))
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, _, err := Challenge(ctx, m, suiteOf(t, `variables: {x: {accept: [a]}}`))
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("got %v", err)
	}
	t.Logf("returned after %s", time.Since(start))
	if spent := time.Since(start); spent > 5*time.Second {
		t.Errorf("took %s to stop", spent)
	}
}
