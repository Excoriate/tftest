package contract

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Excoriate/tftest/pkg/diagnostic"
	"github.com/zclconf/go-cty/cty"
	ctyjson "github.com/zclconf/go-cty/cty/json"
)

// planAccepts asks an engine whether a plan with these variables works. The value
// is written as HCL, so nothing of this package touches it on the way.
func planAccepts(t *testing.T, engine, src string, vars map[string]string) bool {
	t.Helper()
	dir := t.TempDir()
	var values strings.Builder
	for name, v := range vars {
		values.WriteString(name + " = " + v + "\n")
	}
	for name, text := range map[string]string{"main.tf": src, "terraform.tfvars": values.String()} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cmd := engineCommand(t, engine, "plan", "-input=false", "-lock=false")
	cmd.Dir = dir
	return cmd.Run() == nil
}

// Each row starts from a module and a suite as a person writes them. Vars holds
// the same value for the engine. Accepted is what both engines answer to it. A
// plan that fails outside the tested rules is no reason to hold a verdict back.
func TestReviewInputs(t *testing.T) {
	t.Parallel()
	rule := func(typ, condition string) string { return declare("x", typ, "", condition) }
	message := func(src, text string) string { return strings.Replace(src, `"private text"`, text, 1) }
	broken := message(declare("x", "number", "1", "var.x > 0"), `var.x == 0 ? "Bad." : split("-", "x")[1]`)
	cross := rule("number", "var.x > 0") + declare("y", "number", "", "abs(var.y) > 2")
	secret := message(strings.Replace(rule("string", `var.x != ""`), "type", "sensitive = true\n  type", 1), `"Bad ${var.x}."`)
	for _, tt := range []struct {
		name, src, suite string
		want             diagnostic.Status
		code             string
		vars             map[string]string
		accepted         bool
	}{
		{"2 message fails on an accepted value", broken, `variables: {x: {accept: [1]}}`, diagnostic.Error, "message", map[string]string{"x": "1"}, false},
		{"2 the smaller example", message(rule("string", `var.x != ""`), `split("-", var.x)[1]`), `variables: {x: {accept: [ok]}}`, diagnostic.Error, "message", map[string]string{"x": `"ok"`}, false},
		{"2 the same message on a value it works for", message(rule("string", `var.x != ""`), `split("-", var.x)[1]`), `variables: {x: {accept: [o-k]}}`, diagnostic.Pass, "match", map[string]string{"x": `"o-k"`}, true},
		{"2 unsupported message", message(rule("number", "var.x > 0"), `"v ${abs(var.x)}"`), `variables: {x: {accept: [1]}}`, diagnostic.Unknown, "message", map[string]string{"x": "1"}, true},
		{"3 new case mapping", rule("string", "upper(var.x) != var.x"), `variables: {x: {accept: ["ɤ"]}}`, diagnostic.Unknown, "expression", map[string]string{"x": `"ɤ"`}, false},
		{"3 the same inside can", rule("string", "can(upper(var.x)) && try(upper(var.x) == var.x, false)"), `variables: {x: {accept: ["ɤ"]}}`, diagnostic.Unknown, "expression", map[string]string{"x": `"ɤ"`}, true},
		{"3 old case mapping", rule("string", "upper(var.x) != var.x"), `variables: {x: {accept: ["é"]}}`, diagnostic.Pass, "match", map[string]string{"x": `"é"`}, true},
		{"3 longer clusters", rule("string", "length(var.x) == 2"), `variables: {x: {accept: ["क्त"]}}`, diagnostic.Unknown, "expression", map[string]string{"x": `"क्त"`}, true},
		{"3 a class", rule("string", `can(regex("\\p{Ll}", var.x))`), `variables: {x: {accept: ["ʕ"]}}`, diagnostic.Unknown, "expression", map[string]string{"x": `"ʕ"`}, true},
		{"3 ignoring case", rule("string", `can(regex("(?i)^ɤ$", var.x))`), `variables: {x: {accept: ["Ɤ"]}}`, diagnostic.Unknown, "expression", map[string]string{"x": `"Ɤ"`}, false},
		{"3 ignoring the new case in the pattern", rule("string", `can(regex("(?i)^\ua7cb$", var.x))`), `variables: {x: {accept: ["ɤ"]}}`, diagnostic.Unknown, "expression", map[string]string{"x": `"ɤ"`}, false},
		{"3 a plain class", rule("string", `can(regex("^[^a-z]$", var.x))`), `variables: {x: {accept: ["ɤ"]}}`, diagnostic.Pass, "match", map[string]string{"x": `"ɤ"`}, true},
		{"3 composed later", rule("string", `var.x != "\U000105c9"`), `variables: {x: {accept: ["\U000105d2\u0307"]}}`, diagnostic.Unknown, "expression", map[string]string{"x": `"\U000105d2\u0307"`}, true},
		{"3 composed later, in the value alone", rule("string", `var.x != "a"`), `variables: {x: {accept: ["\U000105d2\u0307"]}}`, diagnostic.Unknown, "expression", map[string]string{"x": `"\U000105d2\u0307"`}, true},
		{"3 composed later, in the rule alone", rule("string", `var.x != "b\U000105d2\u0307"`), `variables: {x: {accept: [a]}}`, diagnostic.Unknown, "expression", map[string]string{"x": `"a"`}, true},
		{"3 composed later, by the rule", rule("string", `"${var.x}\u0307" != "z"`), `variables: {x: {accept: ["\U000105d2"]}}`, diagnostic.Unknown, "expression", map[string]string{"x": `"\U000105d2"`}, true},
		{"4 beyond a float64", rule("any", "var.x == 1e400"), `variables: {x: {accept: [1e400]}}`, diagnostic.Pass, "match", map[string]string{"x": "1e400"}, true},
		{"4 quoted is text", rule("any", "var.x == 1e400"), `variables: {x: {reject: ["1e400"]}}`, diagnostic.Pass, "match", map[string]string{"x": `"1e400"`}, false},
		{"4 digits kept", rule("any", "var.x == 123456789012345678901"), `variables: {x: {accept: [123_456_789_012_345_678_901]}}`, diagnostic.Pass, "match", map[string]string{"x": "123456789012345678901"}, true},
		{"4 long hexadecimal is text", rule("any", `var.x == "0x3ffffffffffffffff"`), `variables: {x: {accept: [0x3ffffffffffffffff]}}`, diagnostic.Pass, "match", map[string]string{"x": `"0x3ffffffffffffffff"`}, true},
		{"5 undecided rule of a given variable", cross, "given: {y: 1}\nvariables: {x: {accept: [1]}}", diagnostic.Unknown, "given", map[string]string{"x": "1", "y": "1"}, false},
		{"6 a local that fails", rule("number", "var.x > 0 || local.flag") + "locals {\n  flag = [][0]\n}\n", `variables: {x: {accept: [1]}}`, diagnostic.Error, "module", map[string]string{"x": "1"}, false},
		{"6 a local nobody reads", rule("number", "var.x > 0") + "locals {\n  flag = [][0]\n}\n", `variables: {x: {accept: [1]}}`, diagnostic.Pass, "match", map[string]string{"x": "1"}, false},
		{"6 an output that fails", rule("number", "var.x > 0") + "output \"o\" {\n  value = [][0]\n}\n", `variables: {x: {accept: [1]}}`, diagnostic.Pass, "match", map[string]string{"x": "1"}, false},
		{"6 an undeclared name", rule("number", "var.x > 0") + "locals {\n  a = can(var.gone)\n}\n", `variables: {x: {accept: [1]}}`, diagnostic.Error, "module", map[string]string{"x": "1"}, false},
		{"9 hidden message, accept", secret, `variables: {x: {accept: [""]}}`, diagnostic.Unknown, "message", map[string]string{"x": `""`}, false},
		{"9 hidden message, reject", secret, `variables: {x: {reject: [""]}}`, diagnostic.Unknown, "message", map[string]string{"x": `""`}, false},
		{"17 a text that looks like a number", rule("string", `var.x != "1e1001"`), `variables: {x: {accept: [ok]}}`, diagnostic.Pass, "match", map[string]string{"x": `"ok"`}, true},
		{"17 the same as the value", rule("string", `var.x == "1e1001"`), `variables: {x: {accept: ["1e1001"]}}`, diagnostic.Pass, "match", map[string]string{"x": `"1e1001"`}, true},
		{"17 text beside a number", rule("object({ s = string, n = number })", `var.x.s != ""`), `variables: {x: {accept: [{s: "1e1001", n: 1}]}}`, diagnostic.Pass, "match", map[string]string{"x": `{ s = "1e1001", n = 1 }`}, true},
		{"17 in a list of objects", rule("list(object({ s = string, n = number }))", `var.x[0].s != ""`), `variables: {x: {accept: [[{s: "1e1001", n: 1}]]}}`, diagnostic.Pass, "match", map[string]string{"x": `[{ s = "1e1001", n = 1 }]`}, true},
		{"17 in a tuple", rule("tuple([number, string])", `var.x[1] != ""`), `variables: {x: {accept: [[1, "1e1001"]]}}`, diagnostic.Pass, "match", map[string]string{"x": `[1, "1e1001"]`}, true},
		{"17 in a map beside one of numbers", rule("object({ a = map(string), b = map(number) })", `var.x.a["k"] != ""`), `variables: {x: {accept: [{a: {k: "1e1001"}, b: {k: 1}}]}}`, diagnostic.Pass, "match", map[string]string{"x": `{ a = { k = "1e1001" }, b = { k = 1 } }`}, true},
		{"17 an attribute the type drops", rule("object({ n = number })", `var.x.n > 0`), `variables: {x: {accept: [{s: "1e1001", n: 1}]}}`, diagnostic.Pass, "match", map[string]string{"x": `{ s = "1e1001", n = 1 }`}, true},
		{"17 the default of an attribute", rule(`object({ s = optional(string, "1e1001"), n = number })`, `var.x.s != ""`), `variables: {x: {accept: [{n: 1}]}}`, diagnostic.Pass, "match", map[string]string{"x": `{ n = 1 }`}, true},
		{"17 a default with both", declare("x", "object({ s = string, n = number })", `{ s = "1e1001", n = 1 }`, `var.x.s != ""`), `variables: {x: {accept: [{s: a, n: 1}]}}`, diagnostic.Pass, "match", nil, true},
		{"17 text where the number belongs", rule("object({ s = string, n = number })", `var.x.s != ""`), `variables: {x: {accept: [{s: a, n: "1e1001"}]}}`, diagnostic.Unknown, "number", map[string]string{"x": `{ s = "a", n = "1e1001" }`}, true},
		{"17 beside an unrelated sum", rule("string", `var.x == "1e1001" && 1 + 1 == 2`), `variables: {x: {accept: ["1e1001"]}}`, diagnostic.Pass, "match", map[string]string{"x": `"1e1001"`}, true},
		{"17 in a sum itself", rule("string", `var.x + 1 > 2`), `variables: {x: {accept: ["1e1001"]}}`, diagnostic.Unknown, "number", map[string]string{"x": `"1e1001"`}, true},
		{"17 a text default", declare("x", "string", `"1e1001"`, `var.x != ""`), `variables: {x: {accept: ["1e1001"]}}`, diagnostic.Pass, "match", nil, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			m, s := parsed(t, tt.src), suiteOf(t, tt.suite)
			got := TestInputs(m, s)[0]
			if strings.HasPrefix(tt.name, "3 ") && got.Status == diagnostic.Unknown && !strings.Contains(got.Message, "depends on the Unicode version of the engine") {
				t.Errorf("the reason is unclear: %s", got.Message)
			}
			if got.Status != tt.want || got.Code != tt.code {
				t.Errorf("got %v, want %s %s", got, tt.want, tt.code)
			}
			if len(enginesOrNone(t)) == 0 {
				return
			}
			for _, engine := range engines(t) {
				if accepted := planAccepts(t, engine.name, tt.src, tt.vars); accepted != tt.accepted && !engine.disputes(got.Status, tt.accepted) {
					t.Errorf("%s accepts: %t, recorded %t", engine.name, accepted, tt.accepted)
				}
			}
		})
	}
}

// Text converted inside a rule can be an extreme number that ParseSuite allowed.
func TestTextBecomesANumberOnlyWhereConverted(t *testing.T) {
	start := time.Now()
	for src, want := range map[string]diagnostic.Status{
		declare("x", "string", "", `var.x + 0 != 5`):                  diagnostic.Unknown,
		declare("x", "string", "", `can(var.x * 2 == 5)`):             diagnostic.Unknown,
		declare("x", "string", "", `length(var.x) > 2`):               diagnostic.Pass,
		declare("x", "string", "", `contains(["1e-9999999"], var.x)`): diagnostic.Pass,
	} {
		if got := TestInputs(parsed(t, src), suiteOf(t, `variables: {x: {accept: ["1e-9999999"]}}`))[0]; got.Status != want {
			t.Errorf("%s: %v", src, got)
		}
	}
	for _, src := range []string{declare("x", "number", "", `var.x > "1e-9999999"`), declare("x", "number", "", `var.x != -"1e1001"`), declare("x", "number", `"1e1001"`), "variable \"x\" { type = object({ a = optional(number, \"1e1001\") }) }"} {
		if _, issues := Parse("main.tf", []byte(src)); len(issues) != 1 || issues[0].Code != "number" {
			t.Errorf("%s: %v", src, issues)
		}
	}
	if spent := time.Since(start); spent > 10*time.Second {
		t.Errorf("took %s", spent)
	}
}

func TestNumberLimitsAreExact(t *testing.T) {
	for n, fits := range map[string]bool{
		"1e1000": true, "10e999": true, "0.1e1001": true, "1.01e1000": false, "1.000000000000000000001e1000": false, "9.99e999": true,
		"1e-1000": true, "0.1e-999": true, "6e-1001": false, "9.99999e-1001": false, "1.01e-1000": true, "-1.01e1000": false, "-1e1000": true, "0": true, "0e5000": true,
	} {
		_, err := ParseSuite([]byte("variables: {x: {accept: [" + n + "]}}"))
		if (err == nil) != fits {
			t.Errorf("suite value %s: %v", n, err)
		}
		if _, issues := Parse("main.tf", []byte(declare("x", "number", n))); (len(issues) == 0) != fits {
			t.Errorf("default %s: %v", n, issues)
		}
	}
}

func TestOnlyRegularFilesAreRead(t *testing.T) {
	good := declare("x", "number", "", "var.x > 0")
	dir := t.TempDir()
	target := filepath.Join(t.TempDir(), "elsewhere")
	if err := os.WriteFile(target, []byte(good), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(dir, "main.tf")); err != nil {
		t.Skip(err)
	}
	if m, issues := Load(dir); len(issues) > 0 || m.Variables["x"] == nil {
		t.Fatalf("a link to a regular file: %v", issues)
	}
	pipe := filepath.Join(t.TempDir(), "pipe")
	if err := exec.Command("mkfifo", pipe).Run(); err != nil {
		t.Skip("no pipes here")
	}
	for name, to := range map[string]string{"pipe": pipe, "device": "/dev/zero", "folder": t.TempDir()} {
		wanted := 2
		if name == "folder" {
			wanted = 1 // given directly, a link to a folder is a module
		}
		link := filepath.Join(dir, "odd.tf")
		if err := os.Symlink(to, link); err != nil {
			t.Fatal(err)
		}
		done := make(chan []diagnostic.Result, 2)
		go func() {
			_, inFolder := Load(dir)
			done <- inFolder
			_, direct := Load(link)
			done <- direct
		}()
		for range wanted {
			select {
			case issues := <-done:
				if diagnostic.ExitCode(issues) != 1 {
					t.Errorf("%s: %v", name, issues)
				}
			case <-time.After(10 * time.Second):
				t.Fatalf("%s: still reading", name)
			}
		}
		if err := os.Remove(link); err != nil {
			t.Fatal(err)
		}
	}
}

func TestReleaseSeesWhatAnEngineRefuses(t *testing.T) {
	t.Parallel()
	plain := declare("x", "string", `"a-b"`, `var.x != ""`)
	with := func(text string) string { return strings.Replace(plain, `"private text"`, text, 1) }
	set := func(attribute string) string { return strings.Replace(plain, "type", attribute+"\n  type", 1) }
	number := declare("x", "number", "1", "var.x > 0")
	for _, tt := range []struct{ name, old, new, want string }{
		{"a message starts to fail", plain, with(`split("-", var.x)[1]`), "x message 1"},
		{"for every call", number, strings.Replace(number, `"private text"`, `[][0]`, 1), "x message 1"},
		{"it already failed", with(`split("-", var.x)[1]`), with(`split("-", var.x)[1]`), ""},
		{"a message nobody can decide", plain, with(`format("%s", var.x)`), "?x 1"},
		{"other words", plain, with(`"Other words."`), ""},
		{"an input inserted, null fails", plain, with(`"Got ${var.x}."`), "x message 1"},
		{"an input inserted, never null", set("nullable = false"), strings.Replace(set("nullable = false"), `"private text"`, `"Got ${var.x}."`, 1), ""},
		{"no longer ephemeral", set("ephemeral = true"), plain, "x ephemeral 0"},
		{"now ephemeral", plain, set("ephemeral = true"), "?x 0"},
		{"now sensitive", plain, set("sensitive = true"), "?x 0"},
		{"no longer sensitive", set("sensitive = true"), plain, "?x 0"},
		{"a local fails", plain, plain + "locals {\n  a = [][0]\n}\n", "local.a value 0"},
		{"an output fails", plain + "output \"o\" {\n  value = 1\n}\n", plain + "output \"o\" {\n  value = [][0]\n}\n", "output.o value 0"},
		{"a count is not a number", plain, plain + "resource \"terraform_data\" \"r\" {\n  count = \"a\"\n}\n", "count value 0"},
		{"a for_each is a list", plain, plain + "resource \"terraform_data\" \"r\" {\n  for_each = [\"a\"]\n}\n", "for_each value 0"},
		{"a cycle", plain, plain + "locals {\n  a = local.b\n  b = local.a\n}\n", " module 0"},
		{"the old version never worked", plain + "locals {\n  a = local.b\n  b = local.a\n}\n", plain, "? 0"},
		{"a new input whose message fails", plain, plain + strings.Replace(declare("y", "number", "1", "var.y > 0"), `"private text"`, `[][0]`, 1), "y message 1"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			old, next := parsed(t, tt.old), parsed(t, tt.new)
			got := CheckRelease(old, next, Suite{})
			if s := summary(got); s != tt.want {
				t.Errorf("got %q, want %q", s, tt.want)
			}
			for _, b := range got.Breaks {
				if b.Kind == "ephemeral" {
					continue // only a caller with an ephemeral value notices
				}
				vars := map[string]string{}
				if b.Witness != nil {
					vars["x"] = hclText(t, b.Witness.Value)
				}
				for _, engine := range enginesOrNone(t) {
					if !planAccepts(t, engine, tt.old, vars) || planAccepts(t, engine, tt.new, vars) {
						t.Errorf("%s does not see this break: %v with %v", engine, b.Kind, vars)
					}
				}
			}
		})
	}
}

func hclText(t *testing.T, v cty.Value) string {
	t.Helper()
	text, err := ctyjson.Marshal(v, v.Type())
	if err != nil {
		t.Fatal(err)
	}
	return strings.NewReplacer("${", "$${", "%{", "%%{").Replace(string(text))
}
