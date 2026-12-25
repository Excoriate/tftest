package contracttest

import (
	"fmt"
	"math"
	"math/big"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Excoriate/tftest/pkg/contract"
	"github.com/zclconf/go-cty/cty"
)

const probeModule = `
variable "name" {
  type = string
  validation {
    condition     = var.name != "never"
    error_message = "First rule."
  }
  validation {
    condition     = length(var.name) >= 3
    error_message = "Too short."
  }
}
variable "mode" {
  type    = string
  default = "a"
  validation {
    condition     = contains(["a", "b"], var.mode)
    error_message = "Mode is a or b."
  }
}
variable "key" {
  type = string
  validation {
    condition     = var.mode != "b" || startswith(var.key, "arn:")
    error_message = "Mode b needs an ARN."
  }
}
variable "undecided" {
  type = string
  validation {
    condition     = cidrhost(var.undecided, 1) != ""
    error_message = "Bad range."
  }
}
variable "disk" {
  type = object({ size = optional(number, 10), tags = optional(map(string), {}) })
  validation {
    condition     = var.disk.size >= 10
    error_message = "Too small."
  }
}
`

type disk struct {
	Size int               `json:"size"`
	Tags map[string]string `json:"tags,omitempty"`
}

func TestRun(t *testing.T) {
	Run(t, parse(t, probeModule),
		Accept("name", "long-enough"),
		Reject("name", "ab"),
		Reject("name", "ab", Message("Too short.")),
		Accept("key", "plain"),
		Reject("key", "plain", Given("mode", "b"), Message("Mode b needs an ARN.")),
		Accept("key", "arn:x", Given("mode", "a"), Given("mode", "b")),
		Accept("key", "arn:x", Given("mode", make(chan int)), Given("mode", "b")),
		Reject("key", "plain", Given("mode", make(chan int)), Given("mode", "b")),
		Reject("name", "ab", Message(""), Message("Too short.")),
		Accept("disk", disk{Size: 10, Tags: map[string]string{"team": "core"}}),
		Accept("disk", &disk{Size: 10}),
		Reject("disk", map[string]any{"size": 9}),
	)
}

var probes = map[string]func(*testing.T, *contract.Module){
	"accept": func(t *testing.T, m *contract.Module) {
		Run(t, m,
			Accept("name", "long-enough"),
			Accept("name", "xq"), // at:accept
		)
	},
	"reject": func(t *testing.T, m *contract.Module) {
		Run(t, m, Reject("name", "secret-value")) // at:reject
	},
	"message": func(t *testing.T, m *contract.Module) {
		Run(t, m, Reject("name", "xq", Message("Something secret."))) // at:message
	},
	"undecided": func(t *testing.T, m *contract.Module) {
		Run(t, m, Accept("undecided", "secret-value")) // at:undecided
	},
	"allowed": func(t *testing.T, m *contract.Module) {
		Run(t, m, Accept("undecided", "secret-value", AllowUnknown())) // at:allowed
	},
	"allowed-wrong": func(t *testing.T, m *contract.Module) {
		Run(t, m, Accept("name", "xq", AllowUnknown())) // at:allowed-wrong
	},
	"unconvertible": func(t *testing.T, m *contract.Module) {
		Run(t, m, Accept("name", map[string]any{"secret-key": func() {}}, AllowUnknown())) // at:unconvertible
	},
	"given": func(t *testing.T, m *contract.Module) {
		Run(t, m, Accept("key", "secret-value", Given("mode", make(chan int)))) // at:given
	},
	"given-last-bad": func(t *testing.T, m *contract.Module) {
		Run(t, m, Accept("key", "secret-value", Given("mode", "a"), Given("mode", make(chan int)))) // at:given-last-bad
	},
	"given-other-bad": func(t *testing.T, m *contract.Module) {
		Run(t, m, Accept("key", "secret-value", Given("name", make(chan int)), Given("mode", "a"))) // at:given-other-bad
	},
	"message-last-empty": func(t *testing.T, m *contract.Module) {
		Run(t, m, Reject("name", "xq", Message("Too short."), Message(""))) // at:message-last-empty
	},
	"value-and-given": func(t *testing.T, m *contract.Module) {
		Run(t, m, Accept("key", make(chan int), Given("mode", make(chan int)), Given("mode", "a"))) // at:value-and-given
	},
	"given-typo": func(t *testing.T, m *contract.Module) {
		Run(t, m, Accept("key", "secret-value", Given("mdoe", "b"))) // at:given-typo
	},
	"given-rejected": func(t *testing.T, m *contract.Module) {
		Run(t, m, Reject("key", "secret-value", Given("mode", "secret-mode"))) // at:given-rejected
	},
	"undeclared": func(t *testing.T, m *contract.Module) {
		Run(t, m, Reject("nmae", "secret-value")) // at:undeclared
	},
	"message-on-accept": func(t *testing.T, m *contract.Module) {
		Run(t, m, Accept("name", "secret-value", Message("Something secret."))) // at:message-on-accept
	},
	"empty-message": func(t *testing.T, m *contract.Module) {
		Run(t, m, Reject("name", "xq", Message(""))) // at:empty-message
	},
	"continues": func(t *testing.T, m *contract.Module) {
		Run(t, m, Reject("name", "secret-value"), Reject("name", "ab"), Accept("name", "xq")) // at:continues
	},
	"no-cases": func(t *testing.T, m *contract.Module) {
		Run(t, m) // at:no-cases
	},
	"no-module": func(t *testing.T, _ *contract.Module) {
		Run(t, nil, Accept("name", "secret-value", AllowUnknown())) // at:no-module
	},
	"load-missing": func(t *testing.T, _ *contract.Module) {
		Load(t, "testdata/absent") // at:load-missing
	},
	"load-empty": func(t *testing.T, _ *contract.Module) {
		Load(t, t.TempDir()) // at:load-empty
	},
	"load-override": func(t *testing.T, _ *contract.Module) {
		dir := t.TempDir()
		for _, name := range []string{"main.tf", "override.tf"} {
			if err := os.WriteFile(filepath.Join(dir, name), []byte("variable \"name\" {}\n"), 0o600); err != nil {
				t.Error(err)
			}
		}
		Load(t, dir) // at:load-override
	},
}

// TestProbe holds failures on purpose. TestFailures runs it in a child process.
func TestProbe(t *testing.T) {
	probe := probes[os.Getenv("CONTRACTTEST_PROBE")]
	if probe == nil {
		t.Skip("run by TestFailures")
	}
	probe(t, parse(t, probeModule))
}

func TestFailures(t *testing.T) {
	for _, want := range []struct{ probe, subtest, text string }{
		{"accept", "name/accept/2", "name: rejected; expected acceptance (probe.tf:8)"},
		{"reject", "name/reject/1", "name: accepted; expected rejection (probe.tf:2)"},
		{"message", "name/reject/1", "name: rejection message did not match (probe.tf:8)"},
		{"undecided", "undecided/accept/1", "undecided: Undecided: function cidrhost is not supported offline (probe.tf:30)"},
		{"allowed-wrong", "name/accept/1", "name: rejected; expected acceptance (probe.tf:8)"},
		{"unconvertible", "name/accept/1", "name: cannot convert a Go value of type map[string]interface {}: func() has no Terraform equivalent"},
		{"given", "key/accept/1", "key: given mode: cannot convert a Go value of type chan int: chan int has no Terraform equivalent"},
		{"given-last-bad", "key/accept/1", "key: given mode: cannot convert a Go value of type chan int"},
		{"given-other-bad", "key/accept/1", "key: given name: cannot convert a Go value of type chan int"},
		{"message-last-empty", "name/reject/1", "name: Message needs a rejected case and some text"},
		{"value-and-given", "key/accept/1", "key: cannot convert a Go value of type chan int"},
		{"given-typo", "key/accept/1", "key: Given variable mdoe is not declared"},
		{"given-rejected", "key/reject/1", "key: Given value for mode is rejected by its own validation (probe.tf:16)"},
		{"undeclared", "nmae/reject/1", "nmae: Variable not declared"},
		{"message-on-accept", "name/accept/1", "name: Message needs a rejected case and some text"},
		{"empty-message", "name/reject/1", "name: Message needs a rejected case and some text"},
		{"continues", "name/accept/1", "name: rejected; expected acceptance (probe.tf:8)"},
		{"no-cases", "", "Run needs a module and at least one case"},
		{"no-module", "", "Run needs a module and at least one case"},
		{"load-missing", "", "cannot test this module:"},
		{"load-empty", "", "declares no Terraform variables"},
		{"load-override", "", "cannot test this module:"},
	} {
		t.Run(want.probe, func(t *testing.T) {
			out, passed := runProbe(t, want.probe)
			if passed {
				t.Errorf("a wrong case passed:\n%s", out)
			}
			wantLine := MarkedLine(t, "contracttest_test.go", want.probe) + ": "
			if want.probe == "load-empty" {
				wantLine += os.TempDir()
			} else {
				wantLine += want.text
			}
			for _, text := range []string{wantLine, want.text, strings.TrimSuffix("--- FAIL: TestProbe/"+want.subtest, "/")} {
				if !strings.Contains(out, text) {
					t.Errorf("missing %q:\n%s", text, out)
				}
			}
			for _, hidden := range []string{"secret", "xq"} {
				if strings.Contains(out, hidden) {
					t.Errorf("output shows an input:\n%s", out)
				}
			}
		})
	}
}

func TestAllowUnknownSkipsVisibly(t *testing.T) {
	out, passed := runProbe(t, "allowed")
	reason := MarkedLine(t, "contracttest_test.go", "allowed") + ": undecided: Undecided: function cidrhost is not supported offline"
	if !passed || !strings.Contains(out, "--- SKIP: TestProbe/undecided/accept/1") || !strings.Contains(out, reason) {
		t.Errorf("passed = %v:\n%s", passed, out)
	}
}

func TestSelectOneCase(t *testing.T) {
	out, passed := runProbe(t, "continues", "-test.run=^TestProbe$/name/reject/2$")
	if !passed || !strings.Contains(out, "--- PASS: TestProbe/name/reject/2") || strings.Contains(out, "name/reject/1") {
		t.Errorf("passed = %v:\n%s", passed, out)
	}
}

func TestFullPath(t *testing.T) {
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	out, _ := runProbe(t, "accept", "-test.fullpath")
	if want := filepath.Join(dir, MarkedLine(t, "contracttest_test.go", "accept")) + ": name"; !strings.Contains(out, want) {
		t.Errorf("missing %q:\n%s", want, out)
	}
}

func TestToValue(t *testing.T) {
	type base struct {
		ID string `json:"id"`
	}
	type server struct {
		base
		Name    *string `json:"name"`
		Comment []byte  `json:"-"`
		Zone    *string `json:"zone,omitempty"`
		Size    *int    `json:"size,omitempty"`
	}
	null := cty.NullVal(cty.DynamicPseudoType)
	text := "x"
	for name, test := range map[string]struct {
		in   any
		want cty.Value
	}{
		"nil":         {nil, null},
		"nil pointer": {(*string)(nil), null},
		"nil slice":   {[]string(nil), null},
		"nil map":     {map[string]int(nil), null},
		"pointer":     {&text, cty.StringVal("x")},
		"markup":      {"<&>\u2028", cty.StringVal("<&>\u2028")},
		"decomposed":  {"e\u0301", cty.StringVal("\u00e9")},
		"bool":        {true, cty.True},
		"largest int": {uint64(math.MaxUint64), cty.MustParseNumberVal("18446744073709551615")},
		"decimal":     {0.1, cty.MustParseNumberVal("0.1")},
		"float32":     {float32(0.1), cty.MustParseNumberVal("0.1")},
		"big int":     {new(big.Int).Lsh(big.NewInt(1), 80), cty.MustParseNumberVal("1208925819614629174706176")},
		"empty slice": {[]string{}, cty.EmptyTupleVal},
		"array":       {[2]int{1, 2}, cty.TupleVal([]cty.Value{cty.NumberIntVal(1), cty.NumberIntVal(2)})},
		"mixed slice": {[]any{"x", nil, 1}, cty.TupleVal([]cty.Value{cty.StringVal("x"), null, cty.NumberIntVal(1)})},
		"map":         {map[string]any{"a": []int{1}}, cty.ObjectVal(map[string]cty.Value{"a": cty.TupleVal([]cty.Value{cty.NumberIntVal(1)})})},
		"struct":      {server{base: base{ID: "i"}, Comment: []byte("c"), Size: new(int)}, cty.ObjectVal(map[string]cty.Value{"id": cty.StringVal("i"), "name": null, "size": cty.Zero})},
		"pointer method": {&struct {
			ID onPointer `json:"id"`
		}{}, cty.ObjectVal(map[string]cty.Value{"id": cty.StringVal("made")})},
		"text marshaler": {netip.MustParsePrefix("10.0.0.0/8"), cty.StringVal("10.0.0.0/8")},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := toValue(test.in)
			if err != nil || !got.RawEquals(test.want) {
				t.Errorf("got %#v, %v; want %#v", got, err, test.want)
			}
		})
	}
}

type optional struct {
	N int `json:"n,omitempty"`
}

type onPointer struct{ Unused chan int }

func (*onPointer) MarshalJSON() ([]byte, error) { return []byte(`"made"`), nil }

type secretError struct{}

func (secretError) MarshalJSON() ([]byte, error) { return nil, fmt.Errorf("cannot encode secret") }

func TestToValueFailures(t *testing.T) {
	type named string
	cycle := map[string]any{}
	cycle["secret"] = cycle
	for name, test := range map[string]struct {
		in   any
		want string
	}{
		"function":       {func() {}, "type func(): func() has no"},
		"complex":        {[]any{complex(1, 2)}, "type []interface {}: complex128 has no"},
		"infinity":       {math.Inf(1), "type float64: it holds a cycle or a number"},
		"nan":            {math.NaN(), "type float64: it holds a cycle or a number"},
		"cycle":          {cycle, "it holds a cycle or a number"},
		"marshaler":      {secretError{}, "secretError: its JSON encoding failed"},
		"bytes":          {[]byte("secret"), "[]uint8 is ambiguous"},
		"invalid text":   {[]string{"secret\xff"}, "not valid UTF-8"},
		"invalid key":    {map[string]int{"secret\xff": 1}, "not valid UTF-8"},
		"untagged field": {[]any{struct{ SizeGB int }{7}}, "field SizeGB of struct { SizeGB int } needs a json tag"},
		"only options": {map[string]any{"a": &struct {
			Size int `json:",omitempty"`
		}{7}}, "field Size of"},
		"omitted number": {struct {
			N int `json:"n,omitempty"`
		}{}, "field N of struct"},
		"omitted text": {[]any{struct {
			Zone string `json:"zone,omitempty"`
		}{}}, "its json tag leaves it out, so the module would use its default"},
		"omitted false": {struct {
			On bool `json:"on,omitzero"`
		}{}, "field On of struct"},
		"omitted empty list": {struct {
			IDs []string `json:"ids,omitempty"`
		}{[]string{}}, "field IDs of struct"},
		"omitted by IsZero": {struct {
			CIDR netip.Prefix `json:"cidr,omitzero"`
		}{}, "field CIDR of struct"},
		"omitted in embedded": {struct {
			*optional
		}{&optional{}}, "field N of contracttest.optional"},
		"name json refuses": {struct {
			Size int `json:"size gb!\\"`
		}{7}, "field Size of struct"},
		"unexported field":  {struct{ size int }{7}, "field size of struct { size int } is unexported"},
		"embedded nonfield": {struct{ named }{"secret"}, "is unexported"},
		"big int by value":  {*big.NewInt(7), "of big.Int is unexported"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := toValue(test.in)
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("got %v, want %q", err, test.want)
			}
			if strings.Contains(strings.ReplaceAll(err.Error(), "secretError", ""), "secret") {
				t.Errorf("error shows the value: %v", err)
			}
		})
	}
}

func parse(t *testing.T, src string) *contract.Module {
	t.Helper()
	m, results := contract.Parse("probe.tf", []byte(src))
	if len(results) > 0 {
		t.Fatal(results)
	}
	return m
}

func runProbe(t *testing.T, name string, args ...string) (output string, passed bool) {
	t.Helper()
	if len(args) == 0 {
		args = []string{"-test.run=^TestProbe$"}
	} else if !strings.HasPrefix(args[0], "-test.run") {
		args = append(args, "-test.run=^TestProbe$")
	}
	//nolint:gosec // The test binary runs itself.
	cmd := exec.Command(os.Args[0], append(args, "-test.v")...)
	cmd.Env = append(os.Environ(), "CONTRACTTEST_PROBE="+name)
	out, err := cmd.CombinedOutput()
	return string(out), err == nil
}

// MarkedLine returns the file:line that ends with the comment "at:marker".
func MarkedLine(t *testing.T, file, marker string) string {
	t.Helper()
	src, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	for i, line := range strings.Split(string(src), "\n") {
		if strings.HasSuffix(line, "// at:"+marker) {
			return fmt.Sprintf("%s:%d", file, i+1)
		}
	}
	t.Fatalf("no line of %s is marked %s", file, marker)
	return ""
}
