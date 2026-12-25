package contract

import (
	"math"
	"math/big"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Excoriate/tftest/pkg/diagnostic"
	"github.com/zclconf/go-cty/cty"
)

func roundTrip(t *testing.T, s Suite) string {
	t.Helper()
	text, err := FormatSuite(s)
	if err != nil {
		t.Fatal(err)
	}
	back := suiteOf(t, string(text))
	if back.Module != s.Module || !slices.EqualFunc(back.Cases, s.Cases, sameCase) {
		t.Fatalf("changed by a round trip:\n%s", text)
	}
	return string(text)
}

func TestFormatSuiteExamples(t *testing.T) {
	found := 0
	for _, pattern := range []string{"../../examples/*.yaml", "../../examples/*/*.yaml"} {
		paths, _ := filepath.Glob(pattern)
		for _, path := range paths {
			found++
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if text := roundTrip(t, suiteOf(t, string(data))); strings.Contains(text, "\ncases:") && !strings.Contains(string(data), "\ncases:") {
				t.Errorf("%s lost its short form:\n%s", path, text)
			}
		}
	}
	if found < 6 {
		t.Fatalf("only %d example suites found", found)
	}
}

func TestFormatSuiteValues(t *testing.T) {
	texts := []string{
		"001", "1e9999999", "1e400", "true", "null", "~", "yes", "off", "1e3", "0x1f", "1_000", ".inf", "2026-12-25", "<<", "=", "", " ", " a ", "a: b", "# no", "- x",
		"line one\nline two\n", "\n", "tab\there", "\r\n", "\x00\x1b", "é", "\u2028", "\ufeff", "${x}", `back\slash "quote"`, "[a]", "{a}", "*a", "&a", "!a", "%a", "@a", "`a", strings.Repeat("long ", 60),
	}
	var values []cty.Value
	for _, s := range texts {
		values = append(values, cty.StringVal(s), cty.ObjectVal(map[string]cty.Value{s: cty.StringVal(s)}))
	}
	values = append(values,
		cty.True, cty.NullVal(cty.DynamicPseudoType), cty.EmptyTupleVal, cty.EmptyObjectVal,
		cty.NumberIntVal(0), cty.NumberIntVal(-7), cty.NumberIntVal(math.MaxInt64), cty.NumberUIntVal(math.MaxUint64), cty.MustParseNumberVal("123456789012345678901234567890"),
		cty.MustParseNumberVal("0.1"), cty.MustParseNumberVal("1e-9"), cty.MustParseNumberVal("1e100"), cty.MustParseNumberVal("-0"),
		cty.NumberFloatVal(0.5), cty.NumberFloatVal(-1234.0625), cty.NumberFloatVal(1<<60), cty.NumberFloatVal(1e23), cty.NumberFloatVal(1e50), cty.NumberFloatVal(-1e300),
		cty.NumberVal(big.NewFloat(0.1).SetPrec(512)), // its own decimals, all of them
		cty.TupleVal([]cty.Value{cty.TupleVal([]cty.Value{cty.EmptyTupleVal, cty.StringVal("a\nb")}), cty.False}),
	)
	var short, long Suite
	for _, v := range values {
		short.Cases = append(short.Cases, Case{Variable: "x", Value: v, Accept: true})
		long.Cases = append(long.Cases, Case{Variable: "x", Value: cty.True, Message: "a\nb", Given: map[string]cty.Value{"y": v, "null": v}})
	}
	long.Cases = append(long.Cases, short.Cases[0])
	short.Module = "true"
	roundTrip(t, short)
	roundTrip(t, long)
}

func TestFormatSuiteForms(t *testing.T) {
	x := func(v string, accept bool, message string) Case {
		return Case{Variable: "x", Value: cty.StringVal(v), Accept: accept, Message: message}
	}
	given := map[string]cty.Value{"mode": cty.StringVal("b")}
	with := func(c Case, g map[string]cty.Value) Case { c.Given = g; return c }
	before := Case{Variable: "a", Value: cty.True, Accept: true}
	for _, tt := range []struct {
		name  string
		cases []Case
		want  string
	}{
		{"short", []Case{x("a", true, ""), x("b", false, "no")}, "variables:\n  x:\n    accept: [a]\n    reject: [b]\n    message: no\n"},
		{"shared given", []Case{with(x("a", true, ""), given), with(x("b", false, ""), given)}, "given: {mode: b}\nvariables:\n  x:\n    accept: [a]\n    reject: [b]\n"},
		{"one given", []Case{x("a", true, ""), with(x("b", false, ""), given)}, "variables:\n  x:\n    accept: [a]\ncases:\n  - variable: x\n    value: b\n    given: {mode: b}\n    expect: reject\n"},
		{"order the short form cannot keep", []Case{x("a", false, ""), x("b", true, ""), before}, "variables:\n  x:\n    reject: [a]\ncases:\n  - variable: x\n    value: b\n    expect: accept\n  - variable: a\n    value: true\n    expect: accept\n"},
		{"variables out of order", []Case{x("a", true, ""), before}, "variables:\n  x:\n    accept: [a]\ncases:\n  - variable: a\n    value: true\n    expect: accept\n"},
		{"text like a number", []Case{x("_1", true, ""), x(".5_", true, ""), x("0x10000000000000000", true, ""), x("1e400", true, ""), x("_x", true, "")}, "variables:\n  x:\n    accept: [\"_1\", \".5_\", \"0x10000000000000000\", \"1e400\", _x]\n"},
		{"two messages", []Case{x("a", false, "one"), x("b", false, "two")}, "variables:\n  x:\n    reject: [a]\n    message: one\ncases:\n  - variable: x\n    value: b\n    expect: reject\n    message: two\n"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := roundTrip(t, Suite{Cases: tt.cases}); got != tt.want {
				t.Errorf("got\n%swant\n%s", got, tt.want)
			}
		})
	}
}

// A float64 is seldom the decimal it prints as, and a rule with < can tell. Saved as
// that decimal, a wrong expectation about it could become right.
func TestFormatSuiteRefusesRoundedNumbers(t *testing.T) {
	const reason = "the suite has a value that YAML cannot hold exactly; make its numbers from decimal text, as cty.ParseNumberVal does"
	m, issues := Parse("a.tf", []byte("variable \"x\" {\n  type = number\n  validation {\n    condition = var.x > 0.1\n    error_message = \"Bad.\"\n  }\n}\n"))
	if len(issues) > 0 {
		t.Fatal(issues)
	}
	wrong := Case{Variable: "x", Value: cty.NumberFloatVal(0.1)}
	if r, _ := Evaluate(m, wrong); r.Status != diagnostic.Fail {
		t.Fatalf("control: %v", r)
	}
	third := new(big.Float).SetPrec(600).Quo(big.NewFloat(1), big.NewFloat(3))
	long := new(big.Int).Lsh(big.NewInt(1), 600)
	for _, v := range []cty.Value{wrong.Value, cty.NumberFloatVal(1e-9), cty.NumberFloatVal(1.0 / 3), cty.NumberVal(third), cty.NumberVal(new(big.Float).SetInt(long.Add(long, big.NewInt(1))))} {
		for name, c := range map[string]Case{
			"value":  {Variable: "x", Value: v},
			"nested": {Variable: "x", Value: cty.TupleVal([]cty.Value{cty.ObjectVal(map[string]cty.Value{"a": v})})},
			"set":    {Variable: "x", Value: cty.SetVal([]cty.Value{v})},
			"given":  {Variable: "x", Value: cty.True, Given: map[string]cty.Value{"y": v}},
		} {
			if text, err := FormatSuite(Suite{Cases: []Case{c}}); err == nil || err.Error() != reason {
				t.Errorf("%s %#v: %v\n%s", name, v, err, text)
			}
		}
	}
}

func TestSameValue(t *testing.T) {
	one, text := cty.NumberIntVal(1), cty.StringVal("a")
	for i, tt := range []struct {
		a, b cty.Value
		want bool
	}{
		{cty.ListVal([]cty.Value{one}), cty.TupleVal([]cty.Value{one}), true},
		{cty.SetVal([]cty.Value{text}), cty.TupleVal([]cty.Value{text}), true},
		{cty.MapVal(map[string]cty.Value{"k": one}), cty.ObjectVal(map[string]cty.Value{"k": one}), true},
		{cty.NullVal(cty.String), cty.NullVal(cty.DynamicPseudoType), true},
		{cty.NumberFloatVal(1), one, true},
		{cty.MustParseNumberVal("-0"), cty.Zero, true},
		{cty.NumberFloatVal(0.1), cty.MustParseNumberVal("0.1"), false},
		{one, cty.StringVal(one.AsBigFloat().Text('p', 0)), false},
		{one, cty.StringVal("1"), false},
		{cty.TupleVal([]cty.Value{one}), cty.TupleVal([]cty.Value{one, one}), false},
		{one, cty.NilVal, false},
		{cty.UnknownVal(cty.Number), cty.UnknownVal(cty.Number), false},
		{text.Mark("m"), text.Mark("m"), false},
	} {
		if SameValue(tt.a, tt.b) != tt.want || SameValue(tt.b, tt.a) != tt.want {
			t.Errorf("row %d: %#v and %#v, want %v", i+1, tt.a, tt.b, tt.want)
		}
	}
}

// What the search proposes has to fit in a file, whatever numbers the rules hold.
func TestFormatSuiteTakesEveryProposal(t *testing.T) {
	limits := []string{"0.1", "1/3", "0.1 + 0.2", "1e-300", "1e30 + 0.5", "9007199254740993", "9007199254740993.5", "123456789.123456789123456789", "2.5e-7 * 3", "1e999", "-0.7", "1e18 / 7", "100 % 0.3"}
	written := 0
	parse := func(src string) *Module {
		m, issues := Parse("a.tf", []byte(src))
		if len(issues) > 0 {
			t.Fatal(src, issues)
		}
		return m
	}
	check := func(from string, c Case) {
		written++
		if _, err := FormatSuite(Suite{Cases: []Case{c}}); err != nil {
			t.Errorf("%s: %#v given %#v: %v", from, c.Value, c.Given, err)
		}
	}
	for i, limit := range limits {
		other := limits[(i+1)%len(limits)]
		for _, rule := range []string{"VAL >= " + limit, "VAL > " + limit + " && VAL < 2 * (" + limit + ") + 1", "VAL * 3 <= " + limit, "VAL != " + limit, "abs(VAL) > 0 || VAL > " + limit, "VAL > var.y"} {
			module := func(limit string) string {
				value, ty := "var.x", "number"
				if i%3 == 1 {
					value, ty = "var.x.n", "object({ n = number })"
				}
				return "variable \"y\" {\n  type = number\n  default = " + other + "\n}\nvariable \"x\" {\n  type = " + ty + "\n  validation {\n    condition = " + strings.ReplaceAll(rule, "VAL", value) + "\n    error_message = \"Bad.\"\n  }\n}\n"
			}
			m := parse(strings.Replace(module(limit), "default = "+other, "default = "+strings.Fields(other + " ")[0], 1))
			starter, _ := StarterSuite(m)
			for _, c := range starter.Cases {
				check("starter", c)
			}
			if len(starter.Cases) == 0 {
				continue
			}
			_, survivors, err := Challenge(t.Context(), m, Suite{Cases: starter.Cases[:1]})
			if err != nil {
				t.Fatal(err)
			}
			for _, s := range survivors {
				if s.Suggestion != nil {
					check("challenge", *s.Suggestion)
				}
			}
			next := parse("variable \"y\" {\n  type = number\n  default = 1\n}\nvariable \"x\" {\n  type = " + map[bool]string{true: "object({ n = number })", false: "number"}[i%3 == 1] + "\n}\n")
			for _, pair := range [][2]*Module{{m, next}, {next, m}} {
				report := CheckRelease(pair[0], pair[1], Suite{})
				for _, b := range slices.Concat(report.Breaks, report.Loosened) {
					if b.Witness != nil {
						check("release", *b.Witness)
					}
				}
			}
		}
	}
	if written < 200 {
		t.Errorf("only %d proposals", written)
	}
}

func TestFormatSuiteRefuses(t *testing.T) {
	const secret = "s3cret"
	value := cty.StringVal(secret)
	for name, c := range map[string]Case{
		"message on accept":    {Variable: "x", Value: value, Accept: true, Message: secret},
		"unknown value":        {Variable: "x", Value: cty.UnknownVal(cty.String)},
		"no value":             {Variable: "x"},
		"marked value":         {Variable: "x", Value: value.Mark("sensitive")},
		"infinite number":      {Variable: "x", Value: cty.PositiveInfinity},
		"endless number":       {Variable: "x", Value: cty.True, Given: map[string]cty.Value{"y": cty.TupleVal([]cty.Value{cty.MustParseNumberVal("1e-9999999")})}},
		"bad name":             {Variable: "not a name", Value: value},
		"given names the test": {Variable: "x", Value: value, Given: map[string]cty.Value{"x": value}},
		"invalid text":         {Variable: "x", Value: cty.StringVal(secret + "\xff")},
	} {
		if text, err := FormatSuite(Suite{Cases: []Case{c}}); err == nil {
			t.Errorf("%s: wrote\n%s", name, text)
		} else if strings.Contains(err.Error(), secret) {
			t.Errorf("%s: the error shows the value", name)
		}
	}
	if _, err := FormatSuite(Suite{}); err == nil || err.Error() != "the suite has no cases" {
		t.Errorf("an empty suite: %v", err)
	}
}
