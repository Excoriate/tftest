package contract

import (
	"fmt"
	"regexp"
	"regexp/syntax"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/zclconf/go-cty/cty"
)

// strVar declares x as a string with one validation per condition.
func strVar(conditions ...string) string { return declare("x", "string", "", conditions...) }

func declare(name, typ, def string, conditions ...string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "variable %q {\n  type = %s\n", name, typ)
	if def != "" {
		fmt.Fprintf(&b, "  default = %s\n", def)
	}
	for _, c := range conditions {
		fmt.Fprintf(&b, "  validation {\n    condition     = %s\n    error_message = \"private text\"\n  }\n", c)
	}
	return b.String() + "}\n"
}

func parsed(t *testing.T, src string) *Module {
	t.Helper()
	m, issues := Parse("test.tf", []byte(src))
	if len(issues) > 0 {
		t.Fatalf("%v in\n%s", issues, src)
	}
	return m
}

func tryTexts(t *testing.T, src string) []string {
	t.Helper()
	m, work := parsed(t, src), budget{left: searchWork}
	var out []string
	for _, v := range candidates(newEvaluator(m), newEvaluator(m), "x", nil, &work) {
		if !v.IsNull() && v.Type() == cty.String {
			out = append(out, v.AsString())
		}
	}
	return out
}

func TestCandidatesReachEveryEdge(t *testing.T) {
	for _, tt := range []struct {
		name, src string
		want      []string
	}{
		{"both ends of each class range and their neighbors", strVar(`can(regex("^[b-dp-r]$", var.x))`), []string{"b", "d", "p", "r", "a", "e", "o", "s"}},
		{"lengths around a repetition", strVar(`can(regex("^[a-z]{3,12}$", var.x))`), []string{"ab", "abc", "abcd", "abcdefghijk", "abcdefghijkl", "abcdefghijklm"}},
		{"lengths above eight", strVar(`length(var.x) <= 63`), []string{word(62), word(63), word(64)}},
		{"text after or before a match", strVar(`can(regex("^[a-z]+$", var.x))`), []string{"abc!", "!abc"}},
		{"a character outside a negated class", strVar(`can(regex("^[^ _]+$", var.x))`), []string{"_", " "}},
		{"every branch", strVar(`can(regex("^(dev|stg)-[0-9]{2}$", var.x))`), []string{"dev-01", "stg-01"}},
		{"a match at a length another rule needs", strVar(`length(var.x) >= 10`, `can(regex("^[a-z-]+$", var.x))`), []string{"abcdefghij", "abcdefghi-"}},
		{"constants reached through a local", `locals { ok = ["blue"] }` + "\n" + strVar(`contains(local.ok, var.x)`), []string{"blue"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got := tryTexts(t, tt.src)
			for _, want := range tt.want {
				if !slices.Contains(got, want) {
					t.Errorf("%q is never tried", want)
				}
			}
			if again := tryTexts(t, tt.src); !slices.Equal(got, again) {
				t.Error("the order is not fixed")
			}
			if len(got) > maxValues {
				t.Errorf("%d inputs, limit %d", len(got), maxValues)
			}
		})
	}
}

func TestGrowMatchesItsPattern(t *testing.T) {
	for _, p := range []string{`^[a-z]+$`, `^(dev|stg)-[a-z]{2,4}-\d{2}$`, `^(-[a-z]+)*x?$`, `^\p{L}{3}.$`, `^[a-z]{1000}$`, `^((ab){2}c){3}$`} {
		re, err := syntax.Parse(p, syntax.Perl)
		if err != nil {
			t.Fatal(err)
		}
		for _, size := range []int{0, 1, 7, 40} {
			if s := grow(re, size); !regexp.MustCompile(p).MatchString(s) {
				t.Errorf("%s at size %d gives %q", p, size, s)
			}
		}
	}
	re, _ := syntax.Parse(`^[a-z][a-z0-9-]*$`, syntax.Perl)
	if got := len(grow(re, 63)); got != 63 {
		t.Errorf("length %d, want 63", got)
	}
}

// The limit counts work, so this holds on any machine; the deadline only stops
// a hang. result.md of the task that added it has the measured times.
func TestHostileRulesStayWithinTheLimit(t *testing.T) {
	t.Parallel()
	alternatives := make([]string, 5000)
	for i := range alternatives {
		alternatives[i] = fmt.Sprintf("q%dz", i*7919%100003)
	}
	for name, condition := range map[string]string{
		"huge repetition":   `can(regex("^([a-z]{1,1000})$", var.x)) && length(var.x) <= 4096`,
		"nested repetition": `can(regex("^(([a-z]{0,30}){0,30}x?){0,1}$", var.x))`,
		"many alternatives": `can(regex("^(` + strings.Join(alternatives, "|") + `)$", var.x))`,
		"many live states":  `can(regex(".{0,1000}a.{0,1000}b", var.x)) || length(var.x) < 4000`,
		"long allowed list": `contains(["` + strings.Join(alternatives, `","`) + `"], var.x)`,
		"huge bound":        `length(var.x) <= 999999999999`,
	} {
		t.Run(name, func(t *testing.T) {
			m := parsed(t, strVar(condition))
			e := newEvaluator(m)
			s := search{from: e, to: e, name: "x"}
			accepted := false
			s.run(func(_ Case, today, _ verdict, _ []int) bool {
				accepted = accepted || today == verdictAccepted
				return false
			})
			if s.left < 0 || s.tried == 0 || s.tried > 2*maxValues || !accepted {
				t.Errorf("left %d, tried %d, accepted %t", s.left, s.tried, accepted)
			}
			start := time.Now()
			suite, _ := StarterSuite(m)
			if len(suite.Cases) == 0 {
				t.Error("no starter case")
			}
			if spent := time.Since(start); spent > 30*time.Second {
				t.Errorf("took %s", spent)
			}
		})
	}
}
