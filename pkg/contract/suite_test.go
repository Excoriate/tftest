package contract

import (
	"strings"
	"testing"

	"github.com/Excoriate/tftest/pkg/diagnostic"
	"github.com/zclconf/go-cty/cty"
)

func TestParseSuiteValuesAndOrder(t *testing.T) {
	s, err := ParseSuite([]byte(`module: ./infra
variables:
  z:
    reject: [null]
    message: nope
  a:
    accept:
      - "001"
      - 12
      - [true, null, {key: value}]
    reject: [false]
`))
	if err != nil {
		t.Fatal(err)
	}
	if s.Module != "./infra" || len(s.Cases) != 5 {
		t.Fatalf("unexpected suite: %#v", s)
	}
	if s.Cases[0].Variable != "a" || !s.Cases[0].Value.RawEquals(cty.StringVal("001")) || !s.Cases[1].Value.RawEquals(cty.NumberIntVal(12)) {
		t.Fatal("wrong order or scalar types")
	}
	v := s.Cases[2].Value
	if !v.Index(cty.NumberIntVal(1)).IsNull() || v.Index(cty.NumberIntVal(2)).GetAttr("key").AsString() != "value" {
		t.Fatal("nested values lost")
	}
	if s.Cases[3].Accept || s.Cases[4].Message != "nope" || !s.Cases[4].Value.IsNull() {
		t.Fatal("reject data lost")
	}
}

func TestParseSuiteRejectsInvalidWithoutLeaking(t *testing.T) {
	for _, input := range []string{
		"", "variables: {x: {accept: [.inf]}}", "variables: {}", "variables: {x: {accept: []}}", "variables: {x: {accept: [secret], bogus: 1}}",
		"variables: {x: {accept: [secret], accept: [other]}}", "variables: {x: {accept: [{a: 1, a: 2}]}}",
		"variables: {x: {accept: [secret]}}\n---\nvariables: {}", "variables: {x: {accept: secret}}",
		"variables: {x: {accept: [secret]}}\nunknown: true", "variables: {x: {accept: [!custom secret]}}",
	} {
		if _, err := ParseSuite([]byte(input)); err == nil || strings.Contains(err.Error(), "secret") {
			t.Errorf("invalid suite accepted or leaked: %q, err=%v", input, err)
		}
	}
}

// The values v0.1.1 gives, recorded with `tftest generate`. Users have these suites.
// Only the last group differs from it, as the upgrade guide says.
func TestPlainScalars(t *testing.T) {
	number := cty.MustParseNumberVal
	want := map[string]cty.Value{}
	for _, same := range []string{
		"_1", "__1", "_1_", "_1_000", "_0", "_1.5", "_1e1", "_.5", "_+1", "_-1", "_0x1F", "_1e400", "._5", ".5_", ".5e_1", ".5e1_", ".__1", "._1_", ".1_0e400",
		"0x10000000000000000", "-0x10000000000000000", "0xdeadbeefdeadbeefdeadbeef", "0x1234_5678_9abc_def0_1234", "0o7777777777777777777777777", "0b" + strings.Repeat("1", 70),
		"yes", "no", "on", "off", "y", "N", "Yes", "0x", "0xG", "0x1.8", "0x1p4", "0o8", "0b2", "08_x", "1e", "1e+", "1e3.5", "1.2.3", "1.5.", "1..2", "+", "+-1", "--1", "...", ".", "_", "-_",
		"1e400x", "10.0.0.0/8", "12:30", "2026-12", "2026-13-45", "1 000", "_1 000", "inf", ".infinity", "nan", "1st", "5Gi", `"_1"`, `"1"`, "'1e400'", "!!str 1",
	} {
		want[same] = cty.StringVal(strings.Trim(strings.TrimPrefix(same, "!!str "), `"'`))
	}
	for spelling, digits := range map[string]string{
		"1_": "1", "1__0": "10", "+_1": "1", "-_1": "-1", "+1": "1", "-1_0": "-10", "1_000.5": "1000.5", "1_e3": "1000", "1e3_": "1000", "1E+_3": "1000", "+.5_": "0.5", "-._5": "-0.5",
		".5": "0.5", ".1_0": "0.1", ".5e1_0": "5e9", "+.5": "0.5", "5.": "5", "5._": "5", "1e3": "1000", "1E3": "1000", "1e-3": "0.001", "1.50": "1.5", "0.1": "0.1", "00.5": "0.5", "-0": "-0", "1e23": "1e23",
		"0x_1": "1", "0x1F": "31", "0X1F": "31", "-0x1F": "-31", "+0x1F": "31", "0x1_F": "31", "0_x1F": "31", "0xFFFFFFFFFFFFFFFF": "18446744073709551615",
		"0o7": "7", "0o17": "15", "0o-7": "-7", "0777": "511", "-017": "-15", "0_777": "511", "089": "89", "0b101": "5", "0b1_": "1", "0b-1": "-1", "0777777777777777777777777777": "777777777777777777777777777",
		"9223372036854775808": "9223372036854775808", "18446744073709551616": "18446744073709551616", "12345678901234567890123": "12345678901234567890123", "1e-400": "1e-400",
		"!!int 1_0": "10", "!!float 1": "1", "!!float 0x1F": "31", "!!float 0777": "777", "!!float 0b-1": "-1",
	} {
		want[spelling] = number(digits)
	}
	for spelling, digits := range map[string]string{
		"1e400": "1e400", "+1e400": "1e400", "-1e400": "-1e400", ".1e400": "1e399", "1_0e400": "1e401", "1e_400": "1e400", "1_0e-400": "1e-399",
		"123_456_789_012_345_678_901_234": "123456789012345678901234", "1_0.1234567890123456789012345": "10.1234567890123456789012345",
	} {
		want[spelling] = number(digits)
	}
	for _, null := range []string{"", "~", "null", "Null", "NULL"} {
		want[null] = cty.NullVal(cty.DynamicPseudoType)
	}
	want["true"], want["TRUE"], want["False"] = cty.True, cty.True, cty.False
	var all Suite
	for spelling, v := range want {
		s, err := ParseSuite([]byte("variables:\n  x:\n    accept:\n      - " + spelling + "\n      - {k: " + spelling + "}\n"))
		if err != nil {
			t.Errorf("%s: %v", spelling, err)
			continue
		}
		if got := s.Cases[0].Value; !got.RawEquals(v) || !s.Cases[1].Value.GetAttr("k").RawEquals(v) {
			t.Errorf("%s: got %#v, want %#v", spelling, got, v)
		}
		all.Cases = append(all.Cases, s.Cases...)
	}
	roundTrip(t, all)
	for _, refused := range []string{"2026-12-25", "2026-1-2", "2026-12-25T10:00:00Z", ".inf", "-.Inf", "+.INF", ".nan", "!!float .inf", "!!float 1e400", "!!float _1", "!!int 1e3", "!!int _1", "!!bool yes", "!x 1", "<<", "1e1001", "12e4567", "1e-1001"} {
		if _, err := ParseSuite([]byte("variables: {x: {accept: [" + refused + "]}}")); err == nil {
			t.Errorf("%s was accepted", refused)
		}
	}
}

// A tag changes no digit of a number, or the number is refused. A float64 holds 53 bits.
func TestTaggedNumbersKeepEveryDigit(t *testing.T) {
	const tag = "!!float "
	for written, want := range map[string]string{
		"0x20000000000001": "9007199254740993", "-0x20000000000001": "-9007199254740993", "+0X20_0000_0000_0001": "9007199254740993", "0x_20000000000001_": "9007199254740993",
		"0o400000000000000001": "9007199254740993", "-0o4_00000000000000001": "-9007199254740993", "0b100000000000000000000000000000000000000000000000000001": "9007199254740993",
		"0x7FFFFFFFFFFFFFFF": "9223372036854775807", "-0x8000000000000000": "-9223372036854775808", "0xFFFFFFFFFFFFFFFF": "18446744073709551615",
		"9007199254740993": "9007199254740993", "9_007_199_254_740_993": "9007199254740993", "123456789012345678901234567890.123456789": "123456789012345678901234567890.123456789",
		"9223372036854775808": "9223372036854775808", "18446744073709551615": "18446744073709551615", "-18_446_744_073_709_551_616": "-18446744073709551616", "+99999999999999999999999999999999": "99999999999999999999999999999999",
		"0777": "777", "-0777": "-777", "0.1": "0.1", "1e30": "1e30", "0": "0", "0x0": "0",
	} {
		for _, spelling := range []string{tag + written, tag + "'" + written + "'", tag + "&a " + written} {
			s, err := ParseSuite([]byte("variables: {x: {accept: [" + spelling + "]}}"))
			if err != nil || !SameValue(s.Cases[0].Value, cty.MustParseNumberVal(want)) {
				t.Errorf("%s: %#v, %v; want %s", spelling, s, err, want)
			}
		}
	}
	for _, written := range []string{"9223372036854775808", "-9223372036854775809", "18446744073709551616", "1_8446744073709551616"} {
		s, err := ParseSuite([]byte("variables: {x: {accept: [!!int " + written + "]}}"))
		if err != nil || !SameValue(s.Cases[0].Value, cty.MustParseNumberVal(strings.ReplaceAll(written, "_", ""))) {
			t.Errorf("!!int %s: %#v, %v", written, s, err)
		}
	}
	for written, why := range map[string]string{
		"!!int 18446744073709551616.0": "not a number", "!!int 1e30": "not a number", "!!int _18446744073709551616": "not a number", "!!float _18446744073709551616": "not a number",
		"!!float 0x10000000000000000": "not a number", "!!float -0x8000000000000001": "not a number", "!!int 0x10000000000000000": "not a number", "!!float 0xG": "not a number",
		"!!float 0x1.8p1": "not a number", "!!float abc": "not a number", "!!float true": "not a number", "!!float 2026-12-25": "not a number", "!!float _1": "not a number", "!!int 1.5": "not a number",
		"!!int true": "not a number", "!!float .inf": "numbers must be finite", "!!float -.INF": "numbers must be finite", "!!float .nan": "numbers must be finite", "!!float ~": "", "!!float ''": "", "!!int null": "",
	} {
		if s, err := ParseSuite([]byte("variables: {x: {accept: [" + written + "]}}")); err == nil || !strings.HasSuffix(err.Error(), why) {
			t.Errorf("%s: %#v, %v", written, s, err)
		}
	}
}

// cty normalizes the names of an object, and which of two equal ones it keeps
// follows the order of a Go map.
func TestSuiteRefusesKeysThatNormalizeAlike(t *testing.T) {
	for _, pair := range [][2]string{{"\u00e9", "e\u0301"}, {"K", "\u212a"}, {"\u00c5", "\u212b"}, {"\uac00", "\u1100\u1161"}, {"q\u0323\u0307", "q\u0307\u0323"}} {
		a, b := pair[0], pair[1]
		for _, src := range []string{
			"variables:\n  x:\n    accept:\n      - {" + a + ": 1,\n         " + b + ": 2}",
			"variables:\n  x:\n    reject:\n      - [1, {deep: {" + a + ": 1,\n         " + b + ": 2}}]",
			"variables:\n  x: {accept: [1]}\ngiven:\n  " + a + ": 1\n  " + b + ": 1",
			"variables:\n  x: {accept: [1]}\ngiven:\n  y: {" + a + ": 1,\n    " + b + ": 1}",
			"variables:\n\n\n  " + a + ": {accept: [1]}\n  " + b + ": {accept: [1]}",
			"cases:\n  - variable: x\n    expect: accept\n    value: {" + a + ": 1,\n       " + b + ": 1}",
			"cases:\n  - variable: x\n    expect: accept\n    value: 1\n    given: {" + a + ": 1, " + b + ": 1}",
			"cases:\n  - variable: x\n    expect: accept\n    value: 1\n    given: {y: {" + a + ": 1, " + b + ": 1}}",
		} {
			_, err := ParseSuite([]byte(src))
			if err == nil || err.Error() != "invalid contract suite: line 5: duplicate key; an earlier one is the same text after Unicode normalization" {
				t.Errorf("%s\n%v", src, err)
			}
		}
		for _, src := range []string{
			"variables:\n  " + a + ": {accept: [1]}\ngiven: {" + b + ": 1}",
			"cases: [{variable: " + a + ", value: 1, expect: accept, given: {" + b + ": 1}}]",
		} {
			if _, err := ParseSuite([]byte(src)); err == nil || !strings.Contains(err.Error(), "given sets") {
				t.Errorf("%s\n%v", src, err)
			}
		}
		// The case's own value wins under either spelling, and names stay as written:
		// a module may declare the variable in either.
		s := suiteOf(t, "given: {"+a+": 1}\ncases: [{variable: x, value: {"+b+": 1}, expect: accept, given: {"+b+": 2}}, {variable: x, value: 1, expect: accept}]")
		if given := s.Cases[0].Given; len(given) != 1 || !given[b].RawEquals(cty.NumberIntVal(2)) || !s.Cases[1].Given[a].RawEquals(cty.NumberIntVal(1)) {
			t.Errorf("given %v", s.Cases)
		}
		roundTrip(t, s)
	}
	suiteOf(t, "variables: {x: {accept: [{e: 1, E: 2, \u00e9: 3, \u00c9: 4, \ufb01: 5, fi: 6}]}}")
}

func TestSuiteErrorIsTheFirstInTheFile(t *testing.T) {
	src := []byte("variables:\n  x:\n    accept:\n      - z: .inf\n        a: 2026-12-25\n        m: !x 1\n        b: {k: 1, k: 2}\n")
	for range 50 {
		if _, err := ParseSuite(src); err == nil || err.Error() != "invalid contract suite: line 4: numbers must be finite" {
			t.Fatal(err)
		}
	}
}

// Text becomes a number where the type or an operator asks for one. A tiny one must
// not be judged as zero.
func TestTextThatVanishesIsNotZero(t *testing.T) {
	module := func(ty, condition string) *Module {
		m, issues := Parse("a.tf", []byte("variable \"x\" {\n  type = "+ty+"\n  validation {\n    condition = "+condition+"\n    error_message = \"Bad.\"\n  }\n}\nvariable \"y\" {\n  type = number\n  default = 0\n}\n"))
		if len(issues) > 0 {
			t.Fatal(issues)
		}
		return m
	}
	const tiny = "1e-1000000000"
	for _, tt := range []struct {
		name string
		m    *Module
		c    Case
		want diagnostic.Status
	}{
		{"number", module("number", "var.x == 0"), Case{Value: cty.StringVal(tiny)}, diagnostic.Unknown},
		{"negative", module("number", "var.x == 0"), Case{Value: cty.StringVal("-0.1E-1000000000")}, diagnostic.Unknown},
		{"zero", module("number", "var.x == 0"), Case{Value: cty.StringVal("0e-1000000000")}, diagnostic.Pass},
		{"list", module("list(number)", "var.x[0] == 0"), Case{Value: cty.TupleVal([]cty.Value{cty.StringVal(tiny)})}, diagnostic.Unknown},
		{"attribute", module("object({ n = number })", "var.x.n == 0"), Case{Value: cty.ObjectVal(map[string]cty.Value{"n": cty.StringVal(tiny)})}, diagnostic.Unknown},
		{"given", module("number", "var.x == 1 && var.y == 0"), Case{Value: cty.NumberIntVal(1), Given: map[string]cty.Value{"y": cty.StringVal(tiny)}}, diagnostic.Error},
		{"text stays text", module("string", "var.x == \""+tiny+"\""), Case{Value: cty.StringVal(tiny)}, diagnostic.Pass},
	} {
		tt.c.Variable, tt.c.Accept = "x", true
		if r, _ := Evaluate(tt.m, tt.c); r.Status != tt.want {
			t.Errorf("%s: %v", tt.name, r)
		}
	}
}

func TestEmptySuiteNeverPasses(t *testing.T) {
	m := &Module{Variables: map[string]*Variable{}}
	for _, results := range [][]diagnostic.Result{TestInputs(m, Suite{}), Coverage(m, Suite{})} {
		if diagnostic.ExitCode(results) == 0 {
			t.Fatal("empty suite passed")
		}
	}
}

// Comparing these takes seconds or never ends, in the engines as well.
func TestSuiteRefusesExtremeNumbers(t *testing.T) {
	long := strings.Repeat("7", maxNumberLength+1)
	// The last row reads as zero, which is in the range.
	for _, n := range []string{"1e-1001", "1e-9999999", "-1e-9999999", "1e9999999", "1e2000000000", long, "0." + long,
		"1e-1000000000", "-1e-99999999999", "+0.001E-999999999", ".5e-700000000", "1_0e-1000000000", "!!float 1e-1000000000"} {
		for _, src := range []string{
			"variables: {x: {accept: [" + n + "]}}", "variables: {x: {reject: [[1, {a: " + n + "}]]}}",
			"given: {y: " + n + "}\nvariables: {x: {accept: [1]}}", "cases: [{variable: x, value: " + n + ", expect: accept}]",
		} {
			_, err := ParseSuite([]byte(src))
			if err == nil || !strings.Contains(err.Error(), "outside the supported range") || strings.Contains(err.Error(), n) {
				t.Errorf("%.40s: %.200v", src, err)
			}
		}
	}
	for _, n := range []string{"1e-1000", "1e1000", "1e308", "5e-324", "0.1", "-0", "0e9999999", "0e-1000000000", "0E-1000000000", "-0.000e-99999999999", `"1e-1000000000"`, "123456789012345678901234567890", "0." + long[:maxNumberLength-2], `"1e-9999999"`, "1.2.3"} {
		if _, err := ParseSuite([]byte("variables: {x: {accept: [" + n + "]}}")); err != nil {
			t.Errorf("%.40s: %v", n, err)
		}
	}
}
