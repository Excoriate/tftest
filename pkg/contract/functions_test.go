package contract

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/Excoriate/tftest/pkg/diagnostic"
	"github.com/zclconf/go-cty/cty"
	"github.com/zclconf/go-cty/cty/function/stdlib"
)

const consoleBatch = 300

// engineVariables gives the calls below values as a declared type produces them.
const engineVariables = `
variable "s" {
  type    = string
  default = "ab"
}
variable "snull" {
  type    = string
  default = null
}
variable "n" {
  type    = number
  default = 5
}
variable "nnull" {
  type    = number
  default = null
}
variable "b" {
  type    = bool
  default = true
}
variable "bnull" {
  type    = bool
  default = null
}
variable "ls" {
  type    = list(string)
  default = ["a", "b"]
}
variable "lse" {
  type    = list(string)
  default = []
}
variable "lsn" {
  type    = list(string)
  default = ["a", null]
}
variable "lnull" {
  type    = list(string)
  default = null
}
variable "lb" {
  type    = list(bool)
  default = [true, null, false]
}
variable "ln" {
  type    = list(number)
  default = [1, 2.5]
}
variable "ss" {
  type    = set(string)
  default = ["b", "a"]
}
variable "sse" {
  type    = set(string)
  default = []
}
variable "sb" {
  type    = set(bool)
  default = [true, null]
}
variable "m" {
  type    = map(string)
  default = { b = "2", a = "1" }
}
variable "me" {
  type    = map(string)
  default = {}
}
variable "mnull" {
  type    = map(string)
  default = null
}
variable "mb" {
  type    = map(bool)
  default = { a = true }
}
variable "o" {
  type    = object({ a = string, b = optional(number) })
  default = { a = "x" }
}
variable "onull" {
  type    = object({ a = string })
  default = null
}
variable "t" {
  type    = tuple([string, number])
  default = ["a", 1]
}
variable "any" {
  default = { a = [1, "x"], b = null }
}
variable "anyl" {
  type    = any
  default = ["a", 1, true]
}
variable "anynull" {
  default = null
}
variable "lo" {
  type    = list(object({ a = string }))
  default = [{ a = "p" }, { a = null }]
}
variable "so" {
  type    = set(object({ a = string }))
  default = [{ a = "p" }]
}
`

// undecidedAnswer marks a call that this package leaves undecided on purpose. The
// engines' answer follows it.
const undecidedAnswer = "undecided: "

// engineCalls records what terraform 1.14.6 and tofu 1.9.1 both answer, as JSON.
// "error" is a call that fails, which can and try may catch. A wrong entry turns
// into a wrong verdict there, so every call is also tested inside both.
var engineCalls = []struct{ call, want string }{
	// startswith, endswith and strcontains
	{`startswith("arn:aws", "arn")`, "true"},
	{`startswith("arn", "arn:aws")`, "false"},
	{`startswith("ARN", "arn")`, "false"},
	{`startswith("xarn", "arn")`, "false"},
	{`startswith("a", "")`, "true"},
	{`startswith("", "")`, "true"},
	{`startswith("", "a")`, "false"},
	{`startswith("a.c", "a.")`, "true"},
	{`startswith("abc", "a.")`, "false"},
	{`startswith("^a", "^")`, "true"},
	{`startswith("e\u0301a", "e")`, "false"},
	{`startswith("e\u0301a", "\u00e9")`, "true"},
	{`startswith(123, 12)`, "true"},
	{`startswith(1.50, "1.5")`, "true"},
	{`startswith(true, "t")`, "true"},
	{`startswith(null, "a")`, "error"},
	{`startswith("a", null)`, "error"},
	{`startswith(["a"], "a")`, "error"},
	{`endswith("file.tf", ".tf")`, "true"},
	{`endswith("file.tf", "tf.")`, "false"},
	{`endswith("file.TF", ".tf")`, "false"},
	{`endswith("tf", "file.tf")`, "false"},
	{`endswith("a", "")`, "true"},
	{`endswith("", "")`, "true"},
	{`endswith("a\n", "a")`, "false"},
	{`endswith("ae\u0301", "\u0301")`, "false"},
	{`endswith(10, 0)`, "true"},
	{`endswith(null, "a")`, "error"},
	{`endswith("a", null)`, "error"},
	{`endswith({}, "a")`, "error"},
	{`strcontains("hello", "ell")`, "true"},
	{`strcontains("hello", "ELL")`, "false"},
	{`strcontains("hello", "elo")`, "false"},
	{`strcontains("ell", "hello")`, "false"},
	{`strcontains("a", "")`, "true"},
	{`strcontains("", "")`, "true"},
	{`strcontains("", "a")`, "false"},
	{`strcontains("a.c", ".")`, "true"},
	{`strcontains("abc", ".")`, "false"},
	{`strcontains("caf\u00e9s", "e\u0301")`, "true"},
	{`strcontains("caf\u00e9s", "e")`, "false"},
	{`strcontains(2024, "02")`, "true"},
	{`strcontains(false, "als")`, "true"},
	{`strcontains(null, "a")`, "error"},
	{`strcontains("a", null)`, "error"},
	{`strcontains(["a"], "a")`, "error"},
	// length
	{`length("")`, `0`},
	{`length("e\u0301")`, `1`},
	{`length("\U0001f468\u200d\U0001f469\u200d\U0001f467")`, `1`},
	{`length(true)`, `error`},
	{`length(null)`, `error`},
	{`length(var.snull)`, `error`},
	{`length([])`, `0`},
	{`length([null])`, `1`},
	{`length({})`, `0`},
	{`length({a = 1})`, `1`},
	{`length({a = null})`, `1`},
	{`length(var.o)`, `2`},
	{`length(var.onull)`, `error`},
	{`length(var.m)`, `2`},
	{`length(var.sse)`, `0`},
	{`length(var.t)`, `2`},
	{`length(var.any)`, `2`},
	{`length(var.lnull)`, `error`},
	// alltrue and anytrue
	{`alltrue([])`, `true`},
	{`alltrue([true])`, `true`},
	{`alltrue(["true"])`, `true`},
	{`alltrue([null])`, `false`},
	{`alltrue([true, null])`, `false`},
	{`alltrue([null, true])`, `false`},
	{`alltrue([false, null])`, `false`},
	{`alltrue([null, false])`, `false`},
	{`alltrue([true, "x"])`, `error`},
	{`alltrue(["x", false])`, `error`},
	{`alltrue([false, "x"])`, `error`},
	{`alltrue([1])`, `error`},
	{`alltrue([[true]])`, `error`},
	{`alltrue({})`, `error`},
	{`alltrue(null)`, `error`},
	{`alltrue("a")`, `error`},
	{`alltrue(var.lb)`, `false`},
	{`alltrue(var.sb)`, `false`},
	{`alltrue(var.mb)`, `error`},
	{`alltrue(var.anyl)`, `error`},
	{`alltrue(var.lnull)`, `error`},
	{`anytrue([])`, `false`},
	{`anytrue([true])`, `true`},
	{`anytrue(["true"])`, `true`},
	{`anytrue([null])`, `false`},
	{`anytrue([true, null])`, `true`},
	{`anytrue([null, true])`, `true`},
	{`anytrue([false, null])`, `false`},
	{`anytrue([null, false])`, `false`},
	{`anytrue([true, "x"])`, `error`},
	{`anytrue(["x", false])`, `error`},
	{`anytrue([false, "x"])`, `error`},
	{`anytrue([1])`, `error`},
	{`anytrue([[true]])`, `error`},
	{`anytrue({})`, `error`},
	{`anytrue(null)`, `error`},
	{`anytrue("a")`, `error`},
	{`anytrue(var.lb)`, `true`},
	{`anytrue(var.sb)`, `true`},
	{`anytrue(var.mb)`, `error`},
	{`anytrue(var.anyl)`, `error`},
	{`anytrue(var.lnull)`, `error`},
	// contains
	{`contains(["a", null], "a")`, `true`},
	{`contains("a", var.snull)`, `error`},
	{`contains(var.m, var.snull)`, `error`},
	{`contains(var.lnull, var.snull)`, `error`},
	{`contains(var.ls, "a")`, `true`},
	{`contains(var.ss, "a")`, `true`},
	{`contains(var.m, "1")`, `error`},
	{`contains({}, "a")`, `error`},
	{`contains([1], "1")`, `false`},
	{`contains(var.ln, 2.5)`, `true`},
	{`contains(null, "a")`, `error`},
	{`contains("a", "a")`, `error`},
	{`contains(var.lo, {a = "p"})`, `true`},
	{`contains(var.t, 1)`, `true`},
	// text
	{`lower("\u00df")`, `"\u00df"`},
	{`lower("\u0130")`, `"i"`},
	{`lower(" a\t")`, `" a\t"`},
	{`lower("\u00a0a\u2003")`, `"\u00a0a\u2003"`},
	{`lower(true)`, `"true"`},
	{`lower(null)`, `error`},
	{`lower(var.snull)`, `error`},
	{`lower(["a"])`, `error`},
	{`upper("\u00df")`, `"\u00df"`},
	{`upper("\u0130")`, `"\u0130"`},
	{`upper(" a\t")`, `" A\t"`},
	{`upper("\u00a0a\u2003")`, `"\u00a0A\u2003"`},
	{`upper(true)`, `"TRUE"`},
	{`upper(null)`, `error`},
	{`upper(var.snull)`, `error`},
	{`upper(["a"])`, `error`},
	{`trimspace("\u00df")`, `"\u00df"`},
	{`trimspace("\u0130")`, `"\u0130"`},
	{`trimspace(" a\t")`, `"a"`},
	{`trimspace("\u00a0a\u2003")`, `"a"`},
	{`trimspace(true)`, `"true"`},
	{`trimspace(null)`, `error`},
	{`trimspace(var.snull)`, `error`},
	{`trimspace(["a"])`, `error`},
	// split and join
	{`split("", "a")`, `["a"]`},
	{`split("b,", "b,")`, `["",""]`},
	{`split("", "")`, `[]`},
	{`split(null, "a")`, `error`},
	{`split("a", var.snull)`, `error`},
	{`split(5, 5)`, `["",""]`},
	{`join(",", ["a", null])`, `error`},
	{`join(",", [])`, `""`},
	{`join(",", [1, "a"])`, `"1,a"`},
	{`join(",", [[1], [2]])`, `error`},
	{`join(",", null)`, `error`},
	{`join(",")`, `error`},
	{`join(",", var.ss)`, `"a,b"`},
	{`join(",", {})`, `error`},
	{`join(var.snull, ["a"])`, `error`},
	{`join(",", "a")`, `error`},
	{`join(",", ["a"], ["b"])`, `"a,b"`},
	// keys and values
	{`keys({})`, `[]`},
	{`keys({b = 2, a = [1]})`, `["a","b"]`},
	{`keys(var.m)`, `["a","b"]`},
	{`keys(var.me)`, `[]`},
	{`keys(var.mnull)`, `error`},
	{`keys(var.o)`, `["a","b"]`},
	{`keys([])`, `error`},
	{`keys(null)`, `error`},
	{`keys("a")`, `error`},
	{`values({})`, `[]`},
	{`values({b = 2, a = [1]})`, `[[1],2]`},
	{`values(var.m)`, `["1","2"]`},
	{`values(var.me)`, `[]`},
	{`values(var.mnull)`, `error`},
	{`values(var.o)`, `["x",null]`},
	{`values([])`, `error`},
	{`values(null)`, `error`},
	{`values("a")`, `error`},
	// patterns
	{`regex("a", "\u00e9")`, `error`},
	{`regex("^.$", "e\u0301")`, `"\u00e9"`},
	{`regex("(a)(b)?", "a")`, `["a",null]`},
	{`regex("(?P<x>a)(?P<y>b)?", "a")`, `{"x":"a","y":null}`},
	{`regex("(?<x>a)", "a")`, `{"x":"a"}`},
	{`regex("\\d+", 5)`, `"5"`},
	{`regex("a", null)`, `error`},
	{`regex("a", ["a"])`, `error`},
	{`regexall("x*", "ab")`, `["","",""]`},
	{`regexall("a", "")`, `[]`},
	{`regexall("(a)(b)?", "aab ba")`, `[["a",null],["a","b"],["a",null]]`},
	{`regexall("a", var.snull)`, `error`},
	// undecided
	{`regex("[", "a")`, `error`},
	{`regex("(?P<x>a)(b)", "ab")`, `error`},
	{`regex("(?!a)", "a")`, `error`},
	{`regex(5, 5)`, `"5"`},
	{`regex(null, "a")`, `error`},
	{`regex(var.s, "ab")`, undecidedAnswer + `"ab"`},
	{`regexall(var.s, "ab")`, undecidedAnswer + `["ab"]`},
	{`length()`, `error`},
	{`length("a", "b")`, `error`},
	{`contains(["a"])`, `error`},
	{`split("a")`, `error`},
	{`join()`, `error`},
	{`length(var.ls...)`, undecidedAnswer + `error`},
	{`can(nofunc("a"))`, undecidedAnswer + `false`},
	{`try(nofunc("a"), 1)`, undecidedAnswer + `1`},
	// try and can
	{`try(null)`, `null`},
	{`can(null)`, `true`},
	{`try(var.o.zz, "f")`, `"f"`},
	{`try([1, var.o.zz], "f")`, `"f"`},
	{`can(var.any.a[5])`, `false`},
	{`can({a = var.snull})`, `true`},
	{`try(var.snull)`, `null`},
	{`try("", 1)`, `""`},
	// operators
	{`1 + "5"`, `6`},
	{`1 + "a"`, `error`},
	{`1 + null`, `error`},
	{`1 + true`, `error`},
	{`5 % 0`, `5`},
	{`5.5 % 2`, `1.5`},
	{`-5 % 3`, `-2`},
	{`5 % -3`, `2`},
	{`"5" == 5`, `false`},
	{`true == "true"`, `false`},
	{`null == null`, `true`},
	{`var.snull == null`, `true`},
	{`null != var.anynull`, `false`},
	{`var.ls == ["a", "b"]`, `false`},
	{`var.o == {a = "x", b = null}`, `false`},
	{`var.t == ["a", 1]`, `true`},
	{`"\u00e9" == "e\u0301"`, `true`},
	{`"5" > 1`, `true`},
	{`"a" > 1`, `error`},
	{`null > 1`, `error`},
	{`var.nnull > 1`, `error`},
	{`!null`, `error`},
	{`!"true"`, `false`},
	{`!"a"`, `error`},
	{`!1`, `error`},
	{`-"5"`, `-5`},
	{`-null`, `error`},
	{`0.1 + 0.2 == 0.3`, `true`},
	{`1/3 == 1/3`, `true`},
	{`1 < 2 == true`, `true`},
	{`[] == var.lse`, `false`},
	{`{} == var.me`, `false`},
	{`"false" && true`, `false`},
	{`true && 1`, `error`},
	// conditionals and templates
	{`null ? 1 : 2`, `error`},
	{`"true" ? 1 : 2`, `1`},
	{`1 ? 1 : 2`, `error`},
	{`true ? 1 : "a"`, `"1"`},
	{`true ? [] : {}`, `error`},
	{`true ? {a = 1} : {b = 1}`, `{"a":1}`},
	{`true ? var.ls : null`, `["a","b"]`},
	{`"${null}"`, `null`},
	{`"a${null}"`, `error`},
	{`"x${var.b}y"`, `"xtruey"`},
	{`"${[1]}"`, `[1]`},
	{`"${1.50}"`, `1.5`},
	{`"${1/3}"`, `0.3333333333333333`},
	{`"%{ if var.bnull }t%{ else }f%{ endif }"`, `error`},
	{`"%{ for i in var.ls }[${i}]%{ endfor }"`, `"[a][b]"`},
	{`"%{ for i in null }[${i}]%{ endfor }"`, `error`},
	// indexes and splats
	{`var.ls[0]`, `"a"`},
	{`var.ls[5]`, `error`},
	{`var.ls[-1]`, `error`},
	{`var.ls["1"]`, `"b"`},
	{`var.ls[0.5]`, `error`},
	{`var.ls[null]`, `error`},
	{`var.lnull[0]`, `error`},
	{`var.ss[0]`, `error`},
	{`var.s[0]`, `error`},
	{`var.m["a"]`, `"1"`},
	{`var.m["zz"]`, `error`},
	{`var.m.a`, `"1"`},
	{`var.m.zz`, `error`},
	{`var.o["a"]`, `"x"`},
	{`var.o.zz`, `error`},
	{`var.onull.a`, `error`},
	{`var.t[1]`, `1`},
	{`var.s[*]`, `["ab"]`},
	{`var.lnull[*]`, `error`},
	{`var.m[*]`, `[{"a":"1","b":"2"}]`},
	{`var.lo[*].a`, `["p",null]`},
	{`var.lo[*].zz`, `error`},
	{`var.lse[*].zz`, `error`},
	{`var.so[*].a`, `["p"]`},
	// for expressions
	{`[for x in null : x]`, `error`},
	{`[for x in "a" : x]`, `error`},
	{`[for x in var.lnull : x]`, `error`},
	{`[for x in var.ss : x]`, `["a","b"]`},
	{`[for k, x in var.m : k]`, `["a","b"]`},
	{`[for k, x in var.o : k]`, `["a","b"]`},
	{`{for x in ["a", "a"] : x => 1}`, `error`},
	{`{for x in [null] : x => 1}`, `error`},
	{`{for x in [1] : x => 1}`, `{"1":1}`},
	{`[for x in [1] : x if null]`, `error`},
	{`[for x in [1] : x if "true"]`, `[1]`},
	{`[for x in [1] : x if 1]`, `error`},
	{`[for x in [] : var.o.zz]`, `[]`},
	{`{(null) = 1}`, `error`},
	{`{a = 1, a = 2}`, `{"a":2}`},
	// && and || that both engines settle alike
	{`"${false && 1/0 > 1}"`, `false`},
	{`false && "x"`, `error`},
	{`null || null`, `error`},
	{`null || false`, `error`},
	{`true && var.o.zz`, `error`},
	{`(true || 1/0 > 1) ? 1 : 2`, `1`},
}

// splitCalls depend on the version. Current engines settle && and || without a
// null or failed operand; older ones refuse it. Recorded with terraform 1.14.6 as
// current and tofu 1.9.1 as older. OpenTofu 1.10.0 and 1.13.13 answer as current.
var splitCalls = []struct{ call, current, older string }{
	{`var.snull == null || length(var.snull) > 1`, `true`, `error`},
	{`var.snull != null && length(var.snull) > 1`, `false`, `error`},
	{`length(var.lse) > 0 && var.lse[0] == "a"`, `false`, `error`},
	{`var.o.zz || true`, `true`, `error`},
	{`null && false`, `false`, `error`},
	{`true || null`, `true`, `error`},
	{`null && null`, `false`, `error`},
	{`var.bnull || true`, `true`, `error`},
	{`false && var.bnull`, `false`, `error`},
	{`alltrue([for x in var.lsn : x == null || length(x) > 0])`, `true`, `error`},
	{`[for x in var.lsn : x if x != null && length(x) > 0]`, `["a"]`, `error`},
}

var findsNullSince = map[string]int{"terraform": 16, "tofu": 13}

// nullItemCalls look for a null, which this package leaves undecided. Versions before
// those in findsNullSince refuse it. Later is what the others answer, or empty
// where the console shows no value because the null has no type.
var nullItemCalls = []struct{ call, later string }{
	{`contains(["a"], var.snull)`, `false`},
	{`contains(["a", var.snull], var.snull)`, `true`},
	{`contains(var.lsn, var.snull)`, `true`},
	{`contains(var.ss, var.snull)`, `false`},
	{`contains([], var.snull)`, `false`},
	{`contains(["a"], null)`, ``},
	{`contains([null], null)`, ``},
	{`contains([], null)`, ``},
}

func engineAnswer(t *testing.T, m *Module, call string) string {
	t.Helper()
	e := newEvaluator(m)
	v, f := e.walk(e.defaults(), nil).value(e.part(evalExpr(t, call)), "")
	switch f.state {
	case held:
	case failed:
		return "error"
	default:
		return "undecided"
	}
	text, err := stdlib.JSONEncodeFunc.Call([]cty.Value{v})
	if err != nil || !text.IsKnown() {
		return "undecided"
	}
	return text.AsString()
}

// wrapped returns a call plain, inside can and inside try, with the answers that
// follow from the plain one.
func wrapped(call, want string) (calls, answers [3]string) {
	calls = [3]string{call, "can(" + call + ")", "try(" + call + `, "fallback")`}
	if want == "error" {
		return calls, [3]string{want, "false", `"fallback"`}
	}
	return calls, [3]string{want, "true", want}
}

func TestEngineAnswersRecorded(t *testing.T) {
	for _, older := range []bool{false, true} {
		t.Run(fmt.Sprintf("older=%t", older), func(t *testing.T) {
			m := parsed(t, engineVariables)
			m.OlderEngines = older
			check := func(call, want string) {
				t.Helper()
				calls, answers := wrapped(call, want)
				for i, c := range calls {
					if want == "undecided" {
						answers[i] = want
					}
					if got := engineAnswer(t, m, c); !sameJSON(got, answers[i]) {
						t.Errorf("%s = %s, want %s", c, got, answers[i])
					}
				}
			}
			// These hold in every version, so the setting must not change them.
			for _, tt := range engineCalls {
				if strings.HasPrefix(tt.want, undecidedAnswer) {
					tt.want = "undecided"
				}
				check(tt.call, tt.want)
			}
			for _, tt := range splitCalls {
				if older {
					tt.current = "undecided"
				}
				check(tt.call, tt.current)
			}
			for _, tt := range nullItemCalls {
				check(tt.call, "undecided")
			}
		})
	}
}

func sameJSON(a, b string) bool {
	var x, y any
	if json.Unmarshal([]byte(a), &x) != nil || json.Unmarshal([]byte(b), &y) != nil {
		return a == b
	}
	return reflect.DeepEqual(x, y)
}

func TestEngineAnswersMatchConsole(t *testing.T) {
	for engine, current := range map[string]int{"terraform": 12, "tofu": 10} {
		t.Run(engine, func(t *testing.T) {
			if _, err := exec.LookPath(engine); err != nil {
				t.Skip("not on PATH")
			}
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "variables.tf"), []byte(engineVariables), 0o600); err != nil {
				t.Fatal(err)
			}
			run := func(input string, args ...string) ([]byte, error) {
				cmd := engineCommand(t, engine, args...)
				cmd.Dir, cmd.Stdin = dir, strings.NewReader(input)
				return cmd.Output()
			}
			text, err := run("", "version")
			if err != nil {
				t.Skip("on PATH, but it does not start")
			}
			var major, minor int
			if _, err := fmt.Sscanf(regexp.MustCompile(`v\d+\.\d+`).FindString(string(text)), "v%d.%d", &major, &minor); err != nil {
				t.Fatalf("no version in %q", text)
			}
			isCurrent := major > 1 || minor >= current
			t.Logf("%d.%d, current: %t", major, minor, isCurrent)
			var asked, want, tests []string
			add := func(call, answer string) {
				calls, answers := wrapped(call, answer)
				for i, c := range calls {
					asked, want = append(asked, c), append(want, answers[i])
					tests = append(tests, fmt.Sprintf(`try(jsonencode(%s), "error")`, c))
				}
			}
			for _, tt := range engineCalls {
				add(tt.call, strings.TrimPrefix(tt.want, undecidedAnswer))
			}
			for _, tt := range splitCalls {
				if isCurrent {
					add(tt.call, tt.current)
				} else {
					add(tt.call, tt.older)
				}
			}
			findsNull := major > 1 || minor >= findsNullSince[engine]
			for _, tt := range nullItemCalls {
				switch {
				case !findsNull:
					add(tt.call, "error")
				case tt.later != "":
					add(tt.call, tt.later)
				}
			}
			// The console reads one line, and a line has a limited length.
			for start := 0; start < len(tests); start += consoleBatch {
				end := min(start+consoleBatch, len(tests))
				out, err := run("jsonencode(["+strings.Join(tests[start:end], ", ")+"])\n", "console")
				if err != nil {
					t.Fatal(err)
				}
				var text string
				var got []string
				if json.Unmarshal(out, &text) != nil || json.Unmarshal([]byte(text), &got) != nil || len(got) != end-start {
					t.Fatalf("unexpected console output: %s", out)
				}
				for i, answer := range got {
					if !sameJSON(answer, want[start+i]) {
						t.Errorf("%s = %s in %s, recorded %s", asked[start+i], answer, engine, want[start+i])
					}
				}
			}
		})
	}
}

func TestOlderEngines(t *testing.T) {
	const condition = "var.x == null || length(var.x) > 1"
	guard := strVar(condition)
	local := "locals { ok = var.y == null || length(var.y) > 1 }\n" + declare("y", "string", "null") + strVar(`var.x == null || local.ok`)
	message := strings.Replace(strVar(`var.x != null`), `"private text"`, `"guard: ${`+condition+`}"`, 1)
	null := cty.NullVal(cty.String)
	for _, tt := range []struct {
		name, src      string
		value          cty.Value
		current, older diagnostic.Status
	}{
		{"null behind a guard", guard, null, diagnostic.Pass, diagnostic.Unknown},
		{"null refused by a guard", strVar(`var.x != null && length(var.x) > 1`), null, diagnostic.Fail, diagnostic.Unknown},
		{"hidden by can", strVar(`can(` + condition + `)`), null, diagnostic.Pass, diagnostic.Unknown},
		{"hidden by try", strVar(`try(` + condition + `, false)`), null, diagnostic.Pass, diagnostic.Unknown},
		{"inside a local", local, cty.StringVal("a"), diagnostic.Pass, diagnostic.Unknown},
		{"inside a message", message, null, diagnostic.Fail, diagnostic.Unknown},
		{"a value past the guard", guard, cty.StringVal("ab"), diagnostic.Pass, diagnostic.Pass},
		{"a rejected value", guard, cty.StringVal("a"), diagnostic.Fail, diagnostic.Fail},
		{"a conditional instead", strVar(`var.x == null ? true : length(var.x) > 1`), null, diagnostic.Pass, diagnostic.Pass},
	} {
		for _, older := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/older=%t", tt.name, older), func(t *testing.T) {
				m := parsed(t, tt.src)
				m.OlderEngines = older
				want := tt.current
				if older {
					want = tt.older
				}
				r, _ := Evaluate(m, Case{Variable: "x", Value: tt.value, Accept: true})
				if r.Status != want || (want == diagnostic.Unknown && !strings.Contains(r.Message, "before Terraform 1.12 and OpenTofu 1.10")) {
					t.Errorf("%s %s, want %s", r.Status, r.Message, want)
				}
			})
		}
	}
}

// Each function below copies the module. A copy without the setting would answer
// for current engines only.
func TestOlderEnginesReachesEveryCopy(t *testing.T) {
	load := func(src string, older bool) *Module {
		m := parsed(t, src)
		m.OlderEngines = older
		return m
	}
	t.Run("mutants", func(t *testing.T) {
		m := load("locals { ok = [\"ab\"] }\n"+strVar(`contains(local.ok, var.x) || (length(var.x) >= 3 && contains(["abc"], var.x)) || can(regex("^b$", var.x))`), true)
		mutants, skipped := mutate(m, "x", 0, maxEdits)
		kinds := map[string]bool{}
		for _, e := range mutants {
			kinds[e.Kind] = true
			if !e.module.OlderEngines {
				t.Errorf("%s lost it", e.subject())
			}
		}
		if len(kinds) != 5 || len(skipped) > 0 {
			t.Errorf("kinds %v, skipped %v", kinds, skipped)
		}
	})
	t.Run("computed", func(t *testing.T) {
		src := strVar(`var.x == null || length(var.x) > 1`)
		s := suiteOf(t, `variables: {x: {accept: [ab]}}`)
		if m := load(src, true); !newTimingLogic().module(m, true).OlderEngines || !newTimingLogic().module(m, false).OlderEngines {
			t.Error("lost")
		}
		current, older := ComputedInputs(load(src, false), s), ComputedInputs(load(src, true), s)
		if len(current) == 0 || !reflect.DeepEqual(current, older) {
			t.Errorf("the setting changes the answers: %v, %v", current, older)
		}
	})
	for older, want := range map[bool]struct{ release, uncovered, lint string }{
		false: {"x rule 1", "", "PASS"}, true: {"?x 1", "x", "UNKNOWN"},
	} {
		t.Run(fmt.Sprintf("release, starter and lint/older=%t", older), func(t *testing.T) {
			was, is := load(strVar(`var.x == null || length(var.x) < 9`), older), load(strVar(`var.x != null && length(var.x) < 9`), older)
			if got := summary(CheckRelease(was, is, Suite{})); got != want.release {
				t.Errorf("release check: %q, want %q", got, want.release)
			}
			_, uncovered := StarterSuite(load(strVar(`var.x != null && length(var.x) >= 0`), older))
			if got := strings.Join(uncovered, ","); got != want.uncovered {
				t.Errorf("starter suite leaves out %q, want %q", got, want.uncovered)
			}
			lint := Lint(load(declare("x", "string", "null", `var.x == null || length(var.x) > 3`), older))
			if len(lint) != 1 || string(lint[0].Status) != want.lint {
				t.Errorf("lint: %v, want %s", lint, want.lint)
			}
		})
	}
}

func TestObjectLengthInsideTry(t *testing.T) {
	r, _ := Evaluate(parsed(t, strVar(`try(length(var.x) > 0, false)`)), Case{Variable: "x", Value: cty.StringVal("a"), Accept: true})
	if r.Status != diagnostic.Pass {
		t.Errorf("text: %v", r)
	}
	r, _ = Evaluate(parsed(t, "variable \"x\" {\n  validation {\n    condition     = try(length(var.x) > 0, false)\n    error_message = \"m\"\n  }\n}\n"), Case{Variable: "x", Value: cty.ObjectVal(map[string]cty.Value{"a": cty.StringVal("a")}), Accept: true})
	if r.Status != diagnostic.Pass {
		t.Errorf("an object with one attribute: %v", r)
	}
}
