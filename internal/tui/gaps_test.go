package tui

import (
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Excoriate/tftest/pkg/contract"
	"github.com/Excoriate/tftest/pkg/diagnostic"
	"github.com/charmbracelet/x/ansi"
	"github.com/zclconf/go-cty/cty"
)

// failing names the variables for which Coverage or Challenge has a result that
// did not pass. They are asked here on their own, as the commands do.
func failing(t *testing.T, dir string) map[string]bool {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, suiteName))
	if err != nil {
		t.Fatal(err)
	}
	s, err := contract.ParseSuite(data)
	if err != nil {
		t.Fatal(err)
	}
	m, _ := contract.Load(dir)
	results, _, _ := contract.Challenge(t.Context(), m, s)
	bad := map[string]bool{}
	for _, r := range append(results, contract.Coverage(m, s)...) {
		if r.Status != diagnostic.Pass {
			name, _, _ := strings.Cut(r.Subject, " ")
			bad[name] = true
		}
	}
	return bad
}

func checkHonest(t *testing.T, s state, dir string) (complete bool) {
	t.Helper()
	bad := failing(t, dir)
	for _, v := range s.vars {
		if len(v.rules) == 0 {
			continue
		}
		if says := ansi.Strip(s.health(v)); (says == "no gaps") == bad[v.name] {
			t.Errorf("%s: the view says %q; do Coverage and Challenge fail: %v", v.name, says, bad[v.name])
		}
	}
	screen := plain(s)
	if strings.Contains(screen, "Nothing left to do.") != (len(bad) == 0) {
		t.Errorf("with %v failing the screen is\n%s", bad, screen)
	}
	if t.Failed() {
		suite, _ := os.ReadFile(filepath.Join(dir, suiteName))
		t.Fatalf("suite:\n%s", suite)
	}
	return len(bad) == 0
}

// The view says that nothing is missing exactly when Coverage and Challenge both
// pass, on opening, after each save and after each refusal.
func TestNoGapsMeansBothChecksPass(t *testing.T) {
	kinds := []struct {
		typ, conditions string // separated by |
		values          []cty.Value
	}{
		{"string", `can(regex("^10\\.", var.X))|length(var.X) <= 9|var.X != "10.9"`, texts("10.1", "10.123456", "10.1234567", "11.1", "", "10.9", "x10.")},
		{"string", `contains(["dev", "acc", "prod"], var.X)|length(var.X) > 2 \|\| var.X == "p"`, texts("dev", "acc", "prod", "p", "test")},
		{"number", `var.X >= 1 && var.X <= 10|var.X != 5|var.X > 0`, []cty.Value{cty.NumberIntVal(0), cty.NumberIntVal(1), cty.NumberIntVal(5), cty.NumberIntVal(7), cty.NumberIntVal(10), cty.NumberIntVal(11)}},
		{"string", `var.X == var.X|length(var.X) < 4`, texts("a", "long text")},               // no value breaks the first rule
		{"string", `length(var.X) > 5|length(var.X) > 2`, texts("a", "abc", "abcdef")},        // the second never fails alone
		{"string", `length(var.X) > 5 && length(var.X) < 3`, texts("a", "abcd", "abcdefghi")}, // no value is accepted
		// Swapping || leaves an edit that cannot be evaluated when only null is tested.
		{"string", `var.X == null \|\| length(var.X) > 2`, append(texts("abc"), cty.NullVal(cty.String))},
	}
	var complete, incomplete atomic.Int32
	t.Cleanup(func() {
		t.Logf("%d complete and %d incomplete suites", complete.Load(), incomplete.Load())
		if complete.Load() < 5 || incomplete.Load() < 5 {
			t.Errorf("only %d complete and %d incomplete suites were seen", complete.Load(), incomplete.Load())
		}
	})
	for seed := range uint64(randomModules) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			random := rand.New(rand.NewPCG(seed, 1)) //nolint:gosec // repeatable on purpose
			var tf strings.Builder
			var pool []contract.Case
			finishes := seed%2 == 1 // every rule can get all its cases, and does
			drawn := kinds
			if finishes {
				drawn = kinds[:3]
			}
			for i := range 1 + random.IntN(3) {
				k := drawn[random.IntN(len(drawn))]
				name := string(rune('a' + i))
				fmt.Fprintf(&tf, "variable \"%s\" {\n  type = %s\n  default = null\n", name, k.typ)
				conditions := strings.Split(strings.ReplaceAll(k.conditions, `\|`, "\x00"), "|")
				random.Shuffle(len(conditions), func(i, j int) { conditions[i], conditions[j] = conditions[j], conditions[i] })
				used := random.IntN(len(conditions) + 1)
				if finishes {
					used = 1 // a second rule can make the first one impossible to break alone
				}
				for _, c := range conditions[:used] {
					c = strings.NewReplacer("\x00", "|", "var.X", "var."+name).Replace(c)
					fmt.Fprintf(&tf, "  validation {\n    condition = %s\n    error_message = \"no\"\n  }\n", c)
				}
				tf.WriteString("}\n")
				for _, v := range k.values {
					pool = append(pool, contract.Case{Variable: name, Value: v}, contract.Case{Variable: name, Value: v, Accept: true})
				}
			}
			dir := module(t, tf.String(), "")
			m, issues := contract.Load(dir)
			if len(issues) > 0 {
				t.Fatal(issues, tf.String())
			}
			var suite contract.Suite
			var passing []contract.Case
			for _, c := range pool {
				if r, _ := contract.Evaluate(m, c); r.Status == diagnostic.Pass {
					passing = append(passing, c)
				}
			}
			if len(passing) == 0 {
				t.Skip("no rules")
			}
			for _, c := range passing {
				if random.IntN(3) == 0 {
					suite.Cases = append(suite.Cases, c)
				}
			}
			if len(suite.Cases) == 0 {
				suite.Cases = passing[:1]
			}
			text, err := contract.FormatSuite(suite)
			if err != nil {
				t.Fatal(err)
			}
			put(t, filepath.Join(dir, suiteName), string(text))
			walk(t, dir, func() bool { return !finishes && random.IntN(3) == 0 }, &complete, &incomplete)
		})
	}
}

func texts(all ...string) []cty.Value {
	var out []cty.Value
	for _, s := range all {
		out = append(out, cty.StringVal(s))
	}
	return out
}

// walk decides on every proposal, saving those it does not decline, and checks
// each screen.
func walk(t *testing.T, dir string, decline func() bool, complete, incomplete *atomic.Int32) {
	t.Helper()
	s := settledOn(t, dir, 80, 24)
	if s.blocked != nil {
		return // no rules
	}
	for range 100 {
		checkFits(t, s)
		if checkHonest(t, s, dir) {
			complete.Add(1)
		} else {
			incomplete.Add(1)
		}
		if s.waiting() == 0 {
			return
		}
		if decline() {
			s, _ = press(t, s, "d")
			continue
		}
		if s, _ = press(t, s, "a"); s.phase != saving {
			t.Fatalf("a does not save:\n%s", plain(s))
		}
		line, err := write(s.files, *s.current().proposal)
		if err != nil {
			t.Fatal(err)
		}
		skipped := s.settled
		s, _ = update(s, saved{s.run, line, err})
		s = settledOn(t, dir, 80, 24)
		s.settled = skipped
		s = s.next()
	}
	t.Fatal("the proposals never end")
}

// Coverage wants an accepted case even when no edit of the rule needs one.
func TestAcceptedCaseIsProposedWithASuite(t *testing.T) {
	dir := module(t, "variable \"cidr\" {\n  type = string\n  validation {\n    condition = can(regex(\"^10\\\\.\", var.cidr))\n    error_message = \"x\"\n  }\n}\n",
		"variables:\n  cidr:\n    reject: ['9', 'a10.']\n")
	s := settledOn(t, dir, 80, 24)
	if s.waiting() != 1 || !s.current().proposal.Accept || !strings.Contains(plain(s), noAccepted) {
		t.Fatal(plain(s))
	}
}

// A gap nobody can propose a case for stays on the screen by name.
func TestGapWithoutProposalIsNamed(t *testing.T) {
	dir := module(t, "variable \"a\" {\n  type = string\n  validation {\n    condition = length(var.a) > 5 && length(var.a) < 3\n    error_message = \"x\"\n  }\n}\n",
		"variables:\n  a:\n    reject: [abcd]\n")
	s := settledOn(t, dir, 80, 24)
	for s.waiting() > 0 {
		s, _ = press(t, s, "d")
	}
	got := plain(s)
	if !strings.Contains(got, "Nothing left to decide, but") || !strings.Contains(got, "left in a.") {
		t.Errorf("not named:\n%s", got)
	}
	if !strings.Contains(got, noAccepted) {
		s, _ = press(t, s, "tab")
	}
	if !strings.Contains(plain(s)+got, noAccepted) {
		t.Errorf("not explained:\n%s", plain(s))
	}
}
