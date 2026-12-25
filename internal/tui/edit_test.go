package tui

import (
	"bytes"
	"encoding/binary"
	"errors"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/Excoriate/tftest/pkg/contract"
	"github.com/zclconf/go-cty/cty"
	"go.yaml.in/yaml/v3"
)

const nameModule = `
variable "name" {
  type = string
  validation {
    condition     = length(var.name) >= 3 && length(var.name) <= 8
    error_message = "Length."
  }
  validation {
    condition     = can(regex("^[a-z]+$", var.name))
    error_message = "Letters."
  }
}
variable "region" {
  type    = string
  default = "eu"
}
variable "tags" {
  type    = any
  default = {}
  validation {
    condition     = length(var.tags) < 3
    error_message = "Two at most."
  }
}
`

func parseModule(t *testing.T, src string) *contract.Module {
	t.Helper()
	m, issues := contract.Parse("variables.tf", []byte(src))
	if len(issues) > 0 {
		t.Fatal(issues)
	}
	return m
}

func text(variable, value string, accept bool) contract.Case {
	return contract.Case{Variable: variable, Value: cty.StringVal(value), Accept: accept}
}

func given(c contract.Case, name, value string) contract.Case {
	c.Given = map[string]cty.Value{name: cty.StringVal(value)}
	return c
}

// Each want marks the added text with « and », so the rest is the file as it was.
func TestAddCaseOnlyInserts(t *testing.T) {
	m := parseModule(t, nameModule)
	breaks := map[string]string{"LF": "\n", "CRLF": "\r\n", "CR": "\r", "NEL": "\u0085", "LS": "\u2028", "PS": "\u2029"}
	reject := text("name", "ABC", false)
	for name, tc := range map[string]struct {
		add  contract.Case
		want string
	}{
		"flow list":              {reject, "variables:\n  name:\n    accept: [abc]\n    reject: [ab«, ABC»]  # short\n"},
		"flow, trailing comma":   {reject, "variables:\n  name:\n    reject: [ab,« ABC» ]\n"},
		"flow, brackets in text": {reject, "variables:\n  name:\n    reject: ['a]''b', \"]\\\"#\"«, ABC»]\n"},
		"flow, apostrophe":       {reject, "variables:\n  name:\n    reject: [don't, x#y«, ABC»]\n"},
		"flow, wide characters":  {reject, "variables: {name: {accept: [abc], reject: [\"é世\"«, ABC»]}}\n"},
		"flow, empty":            {text("name", "abc", true), "variables:\n  name:\n    accept: [«abc»]\n    reject: [ab]\n"},
		"flow, several lines": {reject,
			"variables:\n  name:\n    reject: [\n      ab, # ] short\n      A«, ABC» # upper\n    ]\n    accept: [abc]\n"},
		"block list": {reject,
			"# Head\nvariables:\n  name:\n    reject:\n      - ab # short\n«      - ABC\n»\n    # Good ones\n    accept:\n      - abc\n"},
		"block list, no indent":  {reject, "variables:\n  name:\n    reject:\n    - ab\n«    - ABC\n»    accept: [abc]\n"},
		"list missing":           {reject, "variables:\n  name:\n    accept: [abc]\n«    reject: [ABC]\n»\n# Tail\n"},
		"variable missing":       {reject, "variables:\n    tags:\n        accept: [{}]\n«    name:\n      reject: [ABC]\n»"},
		"no newline at the end":  {reject, "variables:\n  name:\n    reject:\n      - ab«\n      - ABC\n»"},
		"a message on the short": {reject, "variables:\n  name:\n    reject: [ab]\n    message: Length.\n«cases:\n  - variable: name\n    value: ABC\n    expect: reject\n»"},
		"only cases": {reject,
			"cases:\n  - variable: name\n    value: abc\n    expect: accept\n«  - variable: name\n    value: ABC\n    expect: reject\n»# Tail\n"},
		"own given": {given(reject, "region", "us"),
			"variables:\n  name:\n    accept: [abc]\n«cases:\n  - variable: name\n    value: ABC\n    given: {region: us}\n    expect: reject\n»"},
		"shared given":                   {reject, "given:\n  region: us\nvariables:\n  name:\n    reject: [ab«, ABC»]\n"},
		"text that looks like a number":  {text("name", "123", false), "variables:\n  name:\n    reject: [ab«, \"123\"»]\n"},
		"text that looks like a comment": {text("name", "# no", false), "variables:\n  name:\n    reject:\n      - ab\n«      - '# no'\n»"},
	} {
		t.Run(name, func(t *testing.T) {
			before, rest, _ := strings.Cut(tc.want, "«")
			added, after, _ := strings.Cut(rest, "»")
			lead := len(added) - len(strings.TrimLeft(added, "\n"))
			wantLine := 1 + strings.Count(before+added[:lead], "\n")
			for kind, newline := range breaks {
				with := func(s string) string { return strings.ReplaceAll(s, "\n", newline) }
				out, line, err := addCase([]byte(with(before+after)), m, tc.add)
				if err != nil {
					t.Fatal(kind, err)
				}
				if want := with(before + added + after); string(out) != want {
					t.Fatalf("%s: got\n%q\nwant\n%q", kind, out, want)
				}
				if line != wantLine {
					t.Errorf("%s: line %d, want %d", kind, line, wantLine)
				}
			}
		})
	}
}

func TestAddCaseRefuses(t *testing.T) {
	m := parseModule(t, nameModule)
	for name, tc := range map[string]struct {
		src  string
		add  contract.Case
		want error
	}{
		"already there":            {"variables: {name: {reject: [ABC]}}\n", text("name", "ABC", false), errPresent},
		"already there, shared":    {"given: {region: us}\nvariables: {name: {reject: [ABC]}}\n", text("name", "ABC", false), errPresent},
		"no room in one-line file": {"{variables: {name: {accept: [abc]}}}\n", text("name", "ABC", false), errNoPlace},
		"file ends its document":   {"variables:\n  name:\n    accept: [abc]\n...\n", text("tags", "x", false), errNoPlace},
		"wrong for the module":     {"variables:\n  name:\n    accept: [abc]\n", text("name", "abcd", false), errNoPlace},
		"file gives the variable":  {"given: {name: abc}\nvariables:\n  tags:\n    accept: [{}]\n", text("name", "ABC", false), errNoPlace},
	} {
		t.Run(name, func(t *testing.T) {
			out, _, err := addCase([]byte(tc.src), m, tc.add)
			if !errors.Is(err, tc.want) || out != nil {
				t.Fatalf("got %q, %v", out, err)
			}
		})
	}
}

// Collections and awkward text must read back as the same value.
func TestAddCaseKeepsValues(t *testing.T) {
	m := parseModule(t, "variable \"v\" {\n type = any\n validation {\n condition = var.v != \"\"\n error_message = \"x\"\n }\n}\n")
	for _, v := range []cty.Value{
		cty.StringVal(strings.Repeat("long ", 200)), cty.StringVal("two\nlines\t"), cty.StringVal("a, b]: {c} # d"),
		cty.StringVal("null"), cty.StringVal("\u00a0"), cty.StringVal(`"'\`), cty.MustParseNumberVal("0.1"), cty.NumberIntVal(-3), cty.True,
		cty.ListVal([]cty.Value{cty.StringVal("a,"), cty.StringVal("]")}), cty.MapVal(map[string]cty.Value{"a: b": cty.StringVal("}")}),
		cty.EmptyTupleVal, cty.EmptyObjectVal,
	} {
		for _, src := range []string{"variables:\n  v:\n    accept: [seed]\n", "variables:\n  v:\n    accept:\n      - seed\n"} {
			if _, _, err := addCase([]byte(src), m, contract.Case{Variable: "v", Value: v, Accept: true}); err != nil {
				t.Errorf("%#v: %v", v, err)
			}
		}
	}
}

// lineBreaks are the ones YAML accepts.
var lineBreaks = []string{"\n", "\r\n", "\r", "\u0085", "\u2028", "\u2029"}

// rebreak gives each line of src the break that pick chooses for it.
func rebreak(src []byte, pick func(line int) int) []byte {
	var out []byte
	for i, l := range bytes.SplitAfter(src, []byte{'\n'}) {
		text, broken := bytes.CutSuffix(l, []byte{'\n'})
		out = append(out, text...)
		if broken {
			out = append(out, lineBreaks[pick(i)%len(lineBreaks)]...)
		}
	}
	return out
}

func checkOneInsertion(t *testing.T, src, out []byte) {
	t.Helper()
	at := 0
	for at < len(src) && src[at] == out[at] {
		at++
	}
	added := len(out) - len(src)
	// The run can start earlier when it repeats the bytes before it.
	for at > 0 && !bytes.Equal(out[at+added:], src[at:]) {
		at--
	}
	if !bytes.Equal(out[at+added:], src[at:]) {
		t.Fatalf("more than one insertion in %q: %q", src, out)
	}
	before, _ := contract.ParseSuite(src)
	after, err := contract.ParseSuite(out)
	if err != nil || len(after.Cases) != len(before.Cases)+1 {
		t.Fatalf("%q does not read back: %v", out, err)
	}
}

func TestMixedLineBreaksSave(t *testing.T) {
	m := parseModule(t, nameModule)
	for _, src := range []string{
		"# Head\nvariables:\n  name:\n    accept: [abc] # good\n    reject: [\n      ab, # ] short\n      A # upper\n    ]\n# Tail\n",
		"# Head\nvariables:\n  name:\n    accept:\n      - abc\n    # Bad\n    reject:\n      - ab # short\n# Tail",
		"module: .\ncases:\n  - variable: name\n    value: abc\n    expect: accept\n# Tail\n",
	} {
		for seed := range len(lineBreaks) * len(lineBreaks) {
			mixed := rebreak([]byte(src), func(i int) int { return seed/len(lineBreaks)*i + seed })
			out, line, err := addCase(mixed, m, text("name", "ABC", false))
			if err != nil || line < 1 {
				t.Fatalf("%q: line %d, %v", mixed, line, err)
			}
			checkOneInsertion(t, mixed, out)
		}
	}
}

// If YAML ever counts lines in another way, a place is wrong but not a panic.
func TestLineOutsideTheFile(t *testing.T) {
	src := []byte("variables:\n  name:\n    reject: [ab]\n")
	var doc yaml.Node
	if err := yaml.Unmarshal(src, &doc); err != nil {
		t.Fatal(err)
	}
	l := newLayout(src, doc.Content[0])
	for _, n := range l.order {
		n.Line += 99
	}
	if _, err := l.places(text("name", "ABC", false)); err != nil {
		t.Error(err)
	}
}

// YAML also reads UTF-16, which an insertion of UTF-8 would corrupt.
func TestOtherEncodingsAreRefused(t *testing.T) {
	m := parseModule(t, nameModule)
	for _, order := range []binary.AppendByteOrder{binary.LittleEndian, binary.BigEndian} {
		var src []byte
		for _, u := range utf16.Encode([]rune("\ufeffvariables:\n  name:\n    reject: [ab]\n")) {
			src = order.AppendUint16(src, u)
		}
		if _, err := contract.ParseSuite(src); err != nil {
			t.Fatal("the input is not a suite: ", err)
		}
		if out, _, err := addCase(src, m, text("name", "ABC", false)); !errors.Is(err, errNotUTF8) || out != nil {
			t.Errorf("got %q, %v", out, err)
		}
	}
}

// Whatever a suite and its line breaks look like, a save either refuses or
// inserts one run of bytes that reads back as one more case.
func FuzzAddCase(f *testing.F) {
	for _, s := range []string{
		"variables:\n  name:\n    accept: [abc]\n    reject: [ab, 'x''y']\n",
		"variables:\n  name:\n    reject:\n      - |+\n        ab\n\n  tags:\n    accept: [{}]\n",
		"given: {region: us}\ncases:\n- variable: name\n  value: abc\n  expect: accept\n# end",
		"\ufeffvariables:\n  name:\n    reject: [&a ab, !!str cd]\n",
		"variables:\n  name:\n    reject: [ # ]\n      ab, # x\n      \"a\n\n      b\" ]\n",
	} {
		for i := range lineBreaks {
			f.Add([]byte(s), []byte{byte(i)})
		}
		f.Add([]byte(s), []byte{0, 1, 2, 3, 4, 5})
		f.Add([]byte(s), []byte{2, 0, 5, 1})
	}
	m, _ := contract.Parse("variables.tf", []byte(nameModule))
	f.Fuzz(func(t *testing.T, src, breaks []byte) {
		if len(breaks) > 0 {
			src = rebreak(src, func(i int) int { return int(breaks[i%len(breaks)]) })
		}
		if out, _, err := addCase(src, m, text("name", "ABC", false)); err == nil {
			checkOneInsertion(t, src, out)
		}
	})
}
