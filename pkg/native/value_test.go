package native

import (
	"fmt"
	"math/big"
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/Excoriate/tftest/pkg/contract"
	"github.com/Excoriate/tftest/pkg/diagnostic"
	"github.com/hashicorp/hcl/v2/hclwrite"
	"github.com/zclconf/go-cty/cty"
)

var (
	one    = cty.NumberIntVal(1)
	two    = cty.NumberIntVal(2)
	text   = cty.StringVal("a")
	object = cty.ObjectVal(map[string]cty.Value{"a": one})
)

// typed values have a type that no literal has. A variable of the declared type
// gives it back.
var typed = []struct {
	declared string
	value    cty.Value
}{
	{"set(number)", cty.SetVal([]cty.Value{one})},
	{"set(number)", cty.SetVal([]cty.Value{two, one})},
	{"set(number)", cty.SetValEmpty(cty.Number)},
	{"list(number)", cty.ListVal([]cty.Value{one})},
	{"list(string)", cty.ListValEmpty(cty.String)},
	{"list(string)", cty.ListVal([]cty.Value{text, cty.NullVal(cty.String)})},
	{"list(set(number))", cty.ListVal([]cty.Value{cty.SetVal([]cty.Value{one}), cty.SetVal([]cty.Value{two})})},
	{"map(number)", cty.MapVal(map[string]cty.Value{"a": one})},
	{"map(number)", cty.MapVal(map[string]cty.Value{"for": one, "a b": two})},
	{"map(bool)", cty.MapValEmpty(cty.Bool)},
	{"list(object({ a = number }))", cty.ListVal([]cty.Value{object})},
	{"object({ a = number, l = optional(list(string)) })", cty.ObjectVal(map[string]cty.Value{"a": one, "l": cty.ListValEmpty(cty.String)})},
	{"object({ a = optional(number, 5), b = optional(string, \"d\") })", cty.ObjectVal(map[string]cty.Value{"a": cty.NullVal(cty.Number)})},
	{"tuple([list(string), set(list(bool))])", cty.TupleVal([]cty.Value{cty.ListValEmpty(cty.String), cty.SetValEmpty(cty.List(cty.Bool))})},
	{"number", cty.NullVal(cty.Number)},
	{"list(number)", cty.NullVal(cty.List(cty.Number))},
	{"object({ n = optional(number, 5) })", cty.NullVal(cty.ObjectWithOptionalAttrs(map[string]cty.Type{"n": cty.Number}, []string{"n"}))},
}

// literal values are the same in HCL and in the case.
var literal = []cty.Value{
	one, text, object, cty.True, cty.NullVal(cty.DynamicPseudoType), cty.EmptyTupleVal, cty.EmptyObjectVal,
	cty.TupleVal([]cty.Value{one}), cty.TupleVal([]cty.Value{one, text, cty.NullVal(cty.DynamicPseudoType)}),
	cty.NumberFloatVal(0.5), cty.NumberFloatVal(1 << 60), cty.MustParseNumberVal("0.1"),
}

func suiteFor(v cty.Value) contract.Suite {
	return contract.Suite{Cases: []contract.Case{{Variable: "x", Value: v, Accept: true}}}
}

func noLiteral(name string) string {
	return "case 1: a test file has no literal for the type of " + name + "; use a tuple, an object or an untyped null, as a suite file does"
}

func TestGenerateRefusesTypesWithoutALiteral(t *testing.T) {
	for _, tt := range typed {
		if src, err := Generate(suiteFor(tt.value)); err == nil || err.Error() != noLiteral("x") {
			t.Errorf("%#v: %v\n%s", tt.value, err, src)
		}
		s := suiteFor(one)
		s.Cases[0].Given = map[string]cty.Value{"other": tt.value}
		if src, err := Generate(s); err == nil || err.Error() != noLiteral("other") {
			t.Errorf("given %#v: %v\n%s", tt.value, err, src)
		}
	}
	for _, v := range literal {
		if _, err := Generate(suiteFor(v)); err != nil {
			t.Errorf("%#v: %v", v, err)
		}
	}
}

func TestGenerateRefusesWhatNoFileHolds(t *testing.T) {
	for name, v := range map[string]cty.Value{
		"unknown":        cty.UnknownVal(cty.String),
		"unknown inside": cty.ListVal([]cty.Value{cty.UnknownVal(cty.String)}),
		"any":            cty.DynamicVal,
		"marked":         text.Mark("secret"),
		"marked inside":  cty.SetVal([]cty.Value{text.Mark("secret")}),
		"none":           cty.NilVal,
		"infinite":       cty.PositiveInfinity,
		"huge":           cty.MustParseNumberVal("1e9999999"),
		"tiny":           cty.TupleVal([]cty.Value{cty.MustParseNumberVal("1e-9999999")}),
	} {
		if src, err := Generate(suiteFor(v)); err == nil || err.Error() != "case 1: unsupported input value" {
			t.Errorf("%s: %v\n%.300s", name, err, src)
		}
		s := suiteFor(one)
		s.Cases[0].Given = map[string]cty.Value{"other": v}
		if src, err := Generate(s); err == nil || err.Error() != "case 1: unsupported given value" {
			t.Errorf("given %s: %v\n%.300s", name, err, src)
		}
	}
}

// The float64 0.1 equals 0.1 and is above it. A number in HCL is one or the other.
func TestGenerateKeepsNumbers(t *testing.T) {
	for f, want := range map[float64]string{0.5: "0.5", -2.5: "-2.5", 3: "3", 1 << 60: "1152921504606846976", 1e23: "99999999999999991611392"} {
		src, err := Generate(suiteFor(cty.NumberFloatVal(f)))
		if err != nil || !strings.Contains(string(src), "x = "+want+"\n") {
			t.Errorf("%v: %v\n%s", f, err, src)
		}
	}
	const reason = "case 1: a test file cannot hold the exact value of x; make its numbers from decimal text"
	third := new(big.Float).SetPrec(2000).Quo(big.NewFloat(1), big.NewFloat(3))
	for _, v := range []cty.Value{cty.NumberFloatVal(0.1), cty.TupleVal([]cty.Value{cty.NumberFloatVal(1e-9)}), cty.NumberVal(third)} {
		if src, err := Generate(suiteFor(v)); err == nil || err.Error() != reason {
			t.Errorf("%#v: %v\n%s", v, err, src)
		}
	}
}

// The values a suite file can hold are written as they always were.
func TestGenerateWritesLiteralsAsBefore(t *testing.T) {
	numbers := []string{"0.1", "1e-1000", "1e1000", "-0", "123456789.123456789123456789", "1e40", "1e200", "12345678901234567890123", "18446744073709551615", "9223372036854775807"}
	r := rand.New(rand.NewPCG(7, 8))
	for i := range 2000 {
		v := randomValue(r, 3, false)
		if i < len(numbers) {
			v = cty.MustParseNumberVal(numbers[i])
		}
		got, sent, err := valueTokens(v)
		if err != nil || !sent.RawEquals(v) {
			t.Fatalf("%#v: %#v, %v", v, sent, err)
		}
		if want := quoteForKeys(hclwrite.TokensForValue(v)); string(got.Bytes()) != string(want.Bytes()) {
			t.Fatalf("got\n%s\nwant\n%s", got.Bytes(), want.Bytes())
		}
	}
}

// Each value is sent as it is, or known not to be.
func TestGenerateKnowsWhatItSends(t *testing.T) {
	r := rand.New(rand.NewPCG(9, 10))
	kept, doubted := 0, 0
	for range 5000 {
		v := randomValue(r, 3, true)
		_, doubts, err := generate(suiteFor(v))
		if err != nil {
			t.Fatalf("%#v: %v", v, err)
		}
		if whole := literalOnly(v.Type()); whole != (len(doubts) == 0) {
			t.Fatalf("%#v: literal %v, %v", v, whole, doubts)
		}
		if len(doubts) == 0 {
			kept++
		} else {
			doubted++
		}
	}
	if kept < 1000 || doubted < 1000 {
		t.Errorf("%d kept, %d doubted", kept, doubted)
	}
}

// literalOnly says whether a value of this type can be a literal. The null of a type
// is marked by its type alone.
func literalOnly(ty cty.Type) bool {
	if ty.IsCollectionType() {
		return false
	}
	if ty.IsTupleType() {
		for _, item := range ty.TupleElementTypes() {
			if !literalOnly(item) {
				return false
			}
		}
	}
	if ty.IsObjectType() {
		for _, item := range ty.AttributeTypes() {
			if !literalOnly(item) {
				return false
			}
		}
	}
	return true
}

func randomValue(r *rand.Rand, depth int, typed bool) cty.Value {
	leaves := []cty.Value{one, two, cty.MustParseNumberVal("-0.25"), text, cty.StringVal("${x}\n\""), cty.StringVal(""), cty.True, cty.NullVal(cty.DynamicPseudoType)}
	if depth == 0 || r.IntN(3) == 0 {
		return leaves[r.IntN(len(leaves))]
	}
	items := make([]cty.Value, r.IntN(3))
	fields := map[string]cty.Value{}
	for i := range items {
		items[i] = randomValue(r, depth-1, typed)
		fields[[]string{"for", "a", "a b", "null", "é", "1"}[r.IntN(6)]] = items[i]
	}
	kind := r.IntN(2)
	if typed && len(items) > 0 {
		kind = r.IntN(5)
	}
	switch kind {
	case 0:
		return cty.TupleVal(items)
	case 1:
		return cty.ObjectVal(fields)
	case 2:
		return cty.ListVal(items[:1])
	case 3:
		return cty.SetVal(items[:1])
	}
	return cty.MapVal(map[string]cty.Value{"k": items[0], "for": items[0]})
}

// kinds tell values and their types apart, each in a way that both engines and the
// offline check can evaluate.
var kinds = []string{
	"VAR == [1]", "VAR == toset([1])", "can(VAR[0])", "can(VAR.a)", "VAR == { a = 1 }", "try(VAR.a == 5, false)", "try(length(VAR) == 0, false)", "try(VAR > 0.1, false)",
}

// The offline check judges each value. In both engines every plan has that outcome.
func TestTypedValuesReachRealEngines(t *testing.T) {
	var module strings.Builder
	var cases []contract.Case
	add := func(declared string, v cty.Value) {
		for _, kind := range kinds {
			name := fmt.Sprint("x", len(cases))
			fmt.Fprintf(&module, "variable %q {\n  type    = %s\n  default = null\n  validation {\n    condition     = var.%[1]s == null || (%[3]s)\n    error_message = \"Bad.\"\n  }\n}\n", name, declared, strings.ReplaceAll(kind, "VAR", "var."+name))
			cases = append(cases, contract.Case{Variable: name, Value: v, Accept: true})
		}
	}
	for _, tt := range typed {
		add(tt.declared, tt.value)
	}
	for _, v := range literal {
		add("any", v)
	}
	dir := writeModule(t, module.String())
	m, issues := contract.Load(dir)
	if len(issues) > 0 {
		t.Fatal(issues)
	}
	verdicts, undecided := map[bool]int{}, map[string]int{}
	var s contract.Suite
	for _, c := range cases {
		result, _ := contract.Evaluate(m, c)
		if result.Status != diagnostic.Pass && result.Status != diagnostic.Fail {
			undecided[result.Message]++
			continue
		}
		c.Accept = result.Status == diagnostic.Pass
		verdicts[c.Accept]++
		s.Cases = append(s.Cases, c)
	}
	if verdicts[true] < 40 || verdicts[false] < 40 {
		t.Fatalf("too few verdicts to compare: %v, undecided %v", verdicts, undecided)
	}
	for _, engine := range []Engine{Terraform, Tofu} {
		t.Run(string(engine), func(t *testing.T) {
			results := PlanWith(t.Context(), dir, s, engine)
			if results[0].Code == "init" {
				t.Skip("no standalone binary on PATH")
			}
			if len(results) != len(s.Cases) {
				t.Fatal(results)
			}
			for i, r := range results {
				if r.Status != diagnostic.Pass {
					t.Errorf("%s with %#v: offline accepts %v; %v", s.Cases[i].Variable, s.Cases[i].Value, s.Cases[i].Accept, r)
				}
			}
		})
	}
}

// In a variable of type any nothing gives the type back, so no engine is asked.
func TestAnyNeedsALiteral(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	for _, given := range []bool{false, true} {
		for _, tt := range typed {
			dir := writeModule(t, "variable \"x\" {\n  type = any\n}\nvariable \"y\" {\n  type    = number\n  default = 1\n  validation {\n    condition     = var.y == 1\n    error_message = \"Bad.\"\n  }\n}\n")
			s := suiteFor(tt.value)
			if given {
				s.Cases[0] = contract.Case{Variable: "y", Value: one, Accept: true, Given: map[string]cty.Value{"x": tt.value}}
			}
			for name, got := range map[string][]diagnostic.Result{"plan": PlanWith(t.Context(), dir, s, Terraform), "verify": Verify(t.Context(), dir, s, Tofu)} {
				if len(got) != 1 || got[0].Status != diagnostic.Error || got[0].Code != "generate" || got[0].Message != noLiteral("x") {
					t.Errorf("%s of %#v: %v", name, tt.value, got)
				}
			}
		}
	}
}
