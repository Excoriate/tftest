package contract

import (
	"fmt"
	"strings"
	"testing"

	"github.com/Excoriate/tftest/pkg/diagnostic"
	"github.com/zclconf/go-cty/cty"
)

const crossModule = `
variable "mode" {
  type    = string
  default = "a"
  validation {
    condition     = contains(["a", "b"], var.mode)
    error_message = "mode"
  }
}
variable "limit" {
  type     = number
  default  = 5
  nullable = false
  validation {
    condition     = var.limit > 0
    error_message = "limit"
  }
}
variable "taken" {
  type    = number
  default = 0
  validation {
    condition     = var.taken != var.size
    error_message = "taken"
  }
}
variable "opaque" {
  type    = string
  default = "x"
  validation {
    condition     = cidrhost(var.opaque, 1) != ""
    error_message = "opaque"
  }
}
variable "key" {
  type    = string
  default = "arn"
  validation {
    condition     = local.free || startswith(var.key, "arn")
    error_message = "key only with mode b"
  }
}
variable "size" {
  type    = number
  default = 1
  validation {
    condition     = var.size <= var.limit
    error_message = "size"
  }
}
locals { free = var.mode != "b" }
`

func parseModule(t *testing.T, src string) *Module {
	t.Helper()
	m, ds := Parse("test.tf", []byte(src))
	if len(ds) > 0 {
		t.Fatal(ds)
	}
	return m
}

func given(pairs ...any) map[string]cty.Value {
	values := map[string]cty.Value{}
	for i := 0; i < len(pairs); i += 2 {
		values[pairs[i].(string)] = pairs[i+1].(cty.Value)
	}
	return values
}

func TestEvaluateGiven(t *testing.T) {
	m := parseModule(t, crossModule)
	str, num := cty.StringVal, cty.NumberIntVal
	null := cty.NullVal(cty.DynamicPseudoType)
	for _, tt := range []struct {
		name     string
		variable string
		value    cty.Value
		given    map[string]cty.Value
		accept   bool
		status   diagnostic.Status
		code     string
		message  string
	}{
		{"default without given", "key", str("x"), nil, true, diagnostic.Pass, "match", ""},
		{"given changes the verdict", "key", str("x"), given("mode", str("b")), false, diagnostic.Pass, "match", ""},
		{"given keeps acceptance", "key", str("arn:1"), given("mode", str("b")), true, diagnostic.Pass, "match", ""},
		{"given equal to the default", "key", str("x"), given("mode", str("a")), true, diagnostic.Pass, "match", ""},
		{"given is converted", "size", num(9), given("limit", str("10")), true, diagnostic.Pass, "match", ""},
		{"null uses a non-nullable default", "size", num(5), given("limit", null), true, diagnostic.Pass, "match", ""},
		{"null default still bounds", "size", num(6), given("limit", null), false, diagnostic.Pass, "match", ""},
		{"undeclared", "key", str("x"), given("nope", str("secret")), false, diagnostic.Error, "given", "nope is not declared"},
		{"not a name", "key", str("x"), given("secret value", str("secret")), false, diagnostic.Error, "given", "undeclared"},
		{"cannot convert", "size", num(1), given("limit", str("secret")), true, diagnostic.Error, "given", "limit does not fit"},
		{"unknown value", "size", num(1), given("limit", cty.UnknownVal(cty.Number)), true, diagnostic.Error, "given", "limit does not fit"},
		{"rejected by its own rule", "key", str("x"), given("mode", str("secret")), false, diagnostic.Error, "given", "mode is rejected"},
		{"rejected because of the tested value", "size", num(7), given("limit", num(9), "taken", num(7)), true, diagnostic.Error, "given", "taken is rejected"},
		{"own rule undecided", "key", str("x"), given("opaque", str("y"), "mode", str("b")), false, diagnostic.Unknown, "given", "opaque could not be checked"},
		{"names the tested variable", "key", str("x"), given("key", str("secret")), false, diagnostic.Error, "given", "tested variable"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r, truth := Evaluate(m, Case{Variable: tt.variable, Value: tt.value, Accept: tt.accept, Given: tt.given})
			if r.Status != tt.status || r.Code != tt.code || !strings.Contains(r.Message, tt.message) {
				t.Fatalf("got %#v", r)
			}
			if strings.Contains(r.Message+r.Subject, "secret") {
				t.Fatalf("leaked: %#v", r)
			}
			if (truth != nil) != (tt.status == diagnostic.Pass) {
				t.Fatalf("truth = %v", truth)
			}
		})
	}
}

// The witness and the kill exist only if the given value reaches Evaluate.
func TestGivenReachesEveryCommand(t *testing.T) {
	m := parseModule(t, `
variable "mode" {
  type    = string
  default = "a"
}
variable "key" {
  type = string
  validation {
    condition     = var.mode != "b" || var.key == "arn"
    error_message = "key"
  }
}`)
	loose := parseModule(t, `
variable "mode" {
  type    = string
  default = "a"
}
variable "key" {
  type = string
  validation {
    condition     = var.mode != "b" || var.key != ""
    error_message = "key"
  }
}`)
	accept := Case{Variable: "key", Value: cty.StringVal("x"), Accept: true}
	reject := Case{Variable: "key", Value: cty.StringVal("x"), Given: given("mode", cty.StringVal("b"))}
	full, blind := Suite{Cases: []Case{accept, reject}}, Suite{Cases: []Case{accept}}
	for name, run := range map[string]func(Suite) []diagnostic.Result{
		"test":     func(s Suite) []diagnostic.Result { return TestInputs(m, s) },
		"coverage": func(s Suite) []diagnostic.Result { return Coverage(m, s) },
		"mutate":   func(s Suite) []diagnostic.Result { return Mutate(m, s) },
	} {
		if got := run(full); diagnostic.ExitCode(got) != 0 {
			t.Errorf("%s lost the given value: %v", name, got)
		}
		if got := run(blind); name != "test" && diagnostic.ExitCode(got) != 1 {
			t.Errorf("%s passed without the given case: %v", name, got)
		}
	}
	if got := Compare(m, loose, full); got[0].Status != diagnostic.Pass || got[1].Code != "changed" {
		t.Errorf("compare lost the given value: %v", got)
	}
}

func TestParseSuiteGiven(t *testing.T) {
	s, err := ParseSuite([]byte(`module: .
given: {mode: b, size: 1}
variables:
  name: {accept: [dev], reject: [DEV], message: lower}
cases:
  - variable: key
    value: arn
    given: {mode: a}
    expect: reject
    message: key only with mode b
  - {variable: name, value: null, expect: accept}
  - {variable: alpha, value: [1], expect: reject}
`))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, c := range s.Cases {
		got = append(got, fmt.Sprintf("%s %t %q %s %s", c.Variable, c.Accept, c.Message, c.Given["mode"].AsString(), c.Given["size"].AsBigFloat().String()))
	}
	want := []string{`name true "" b 1`, `name false "lower" b 1`, `key false "key only with mode b" a 1`, `name true "" b 1`, `alpha false "" b 1`}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("got\n%s", strings.Join(got, "\n"))
	}
	if !s.Cases[3].Value.IsNull() {
		t.Error("explicit null lost")
	}
	s.Cases[0].Given["mode"] = cty.StringVal("changed")
	if s.Cases[1].Given["mode"].AsString() != "b" {
		t.Error("cases share one given map")
	}
	old, err := ParseSuite([]byte("variables: {x: {accept: [1]}}"))
	if err != nil || old.Cases[0].Given != nil {
		t.Errorf("a suite without given values changed: %v %v", old, err)
	}
	if _, err := ParseSuite([]byte("cases: [{variable: x, value: 1, expect: accept}]")); err != nil {
		t.Error("cases alone must be enough")
	}
}

func TestParseSuiteGivenIsStrict(t *testing.T) {
	const ok = "variables: {x: {accept: [1]}}\n"
	entry := func(fields string) string { return "cases: [{" + fields + "}]" }
	for _, input := range []string{
		"given: {mode: secret}", "cases: []", "variables: {}\ncases: []", "cases: {}", "cases: null", "cases: [secret]",
		ok + "given: [secret]", ok + "given: null", ok + "given: {mode: a, mode: secret}", ok + "given: {not a name: secret}",
		ok + "given: {mode: .nan}", ok + "given: {x: secret}", ok + "given: {1: secret}",
		"variables: {x: {accept: [&v secret]}}\ngiven: {mode: *v}",
		entry("value: secret, expect: accept"), entry("variable: x, expect: accept"), entry("variable: x, value: secret"),
		entry("variable: x, value: secret, expect: maybe"), entry("variable: x, value: secret, expect: true"),
		entry("variable: var.x, value: secret, expect: accept"), entry("variable: x, value: secret, expect: accept, note: secret"),
		entry("variable: x, value: secret, value: secret, expect: accept"),
		entry("variable: x, value: secret, expect: accept, message: secret"),
		entry("variable: x, value: secret, expect: reject, message: ''"),
		entry("variable: x, value: secret, expect: reject, given: {x: secret}"),
		entry("variable: x, value: secret, expect: reject, given: null"),
	} {
		if _, err := ParseSuite([]byte(input)); err == nil || strings.Contains(err.Error(), "secret") {
			t.Errorf("accepted or leaked: %q, err=%v", input, err)
		}
	}
}

func TestGivenChecksWhatTheCaseNeeds(t *testing.T) {
	m := parseModule(t, `
variable "mode" {
  type    = string
  default = "a"
}
variable "region" {
  type    = string
  default = "eu"
  validation {
    condition     = local.anywhere || var.region == "us"
    error_message = "region"
  }
}
variable "broken" {
  type    = string
  default = "x"
  validation {
    condition     = var.mode != "d" || cidrhost(var.broken, 1) != ""
    error_message = "broken"
  }
}
variable "unset" {
  type = string
  validation {
    condition     = var.unset != ""
    error_message = "unset"
  }
}
variable "key" {
  type = string
  validation {
    condition     = var.key != "" && var.mode != "z"
    error_message = "key"
  }
}
locals { anywhere = var.mode != "c" }
`)
	str := cty.StringVal
	for _, tt := range []struct {
		name   string
		given  map[string]cty.Value
		status diagnostic.Status
		text   string
	}{
		{"nothing given", nil, diagnostic.Pass, ""},
		{"harmless", given("mode", str("b")), diagnostic.Pass, ""},
		{"breaks a default nothing here reads", given("mode", str("c")), diagnostic.Pass, ""},
		{"breaks and repairs", given("mode", str("c"), "region", str("us")), diagnostic.Pass, ""},
		{"breaks a given value", given("mode", str("c"), "region", str("secret")), diagnostic.Error, "Given value for region is rejected"},
		{"undecided rule", given("mode", str("d")), diagnostic.Pass, ""},
		{"only the tested rule rejects", given("mode", str("z")), diagnostic.Fail, "expected acceptance"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r, _ := Evaluate(m, Case{Variable: "key", Value: str("x"), Accept: true, Given: tt.given})
			if r.Status != tt.status || !strings.Contains(r.Message, tt.text) || strings.Contains(r.Message, "secret") || (r.Status == diagnostic.Error && r.Code != "given") {
				t.Fatalf("got %#v", r)
			}
		})
	}
}

func TestParseSuiteNamesTheProblem(t *testing.T) {
	for _, tt := range []struct{ input, want string }{
		{"given:\n  key: secret\nvariables:\n  key: {accept: [secret]}", "line 2: given sets key, which this suite also tests"},
		{"cases:\n  - variable: key\n    value: secret\n    expect: reject\n    given:\n      key: secret", "line 6: given sets key, the variable this case tests"},
		{"modul: secret", "line 1: unknown field modul; expected module, given, variables, cases"},
		{"variables:\n  key:\n    acept: [secret]", "line 3: unknown field acept; expected accept, reject, message"},
		{"cases:\n  - {variable: key, value: secret, expect: accept}\n  - variable: key\n    note: secret", "line 4: unknown field note"},
		{"variables:\n  key: {accept: [1]}\n\"secret text\": 1", "line 3: unknown field; expected"},
		{"variables:\n  key: {accept: [secret]}\n  key: {accept: [secret]}", "line 3: duplicate key"},
		{"variables:\n  key:\n    accept:\n      - secret: 1\n        secret: 2", "line 5: duplicate key"},
		{"cases:\n  - variable: key\n    value: secret\n    expect: accept\n    message: secret", "line 5: message on a case that expects accept"},
		{"variables:\n  key:\n    accept: [secret]\n    message: secret", "line 4: message on accept only"},
		{"module: secret", "line 1: no cases"},
		{"", "line 1: no cases"},
		{"variables:\n  other: {accept: [1]}\n  key: {accept: []}", "line 3: no cases for key"},
		{"variables:\n  key: {accept: [secret]}\n---\nsecret: 1", "line 3: more than one YAML document"},
		{"variables:\n  key: [secret", "not valid YAML"},
		{"variables:\n  key:\n    accept: [*secret]", "not valid YAML"},
		{"variables:\n  key:\n    accept:\n      - !custom secret", "line 4: unsupported value"},
	} {
		_, err := ParseSuite([]byte(tt.input))
		if err == nil || !strings.HasPrefix(err.Error(), "invalid contract suite: ") || !strings.Contains(err.Error(), tt.want) || strings.Contains(err.Error(), "secret") {
			t.Errorf("%q\n got %v\nwant %s", tt.input, err, tt.want)
		}
	}
}
