package contract

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Excoriate/tftest/pkg/diagnostic"
	"github.com/hashicorp/hcl/v2"
	"github.com/zclconf/go-cty/cty"
)

// Every operator, function and kind of expression, with X as the input. Before an
// engine knows any input, X is unknown and only its type is there.
var firstForms = []string{
	"X", "[X]", "{ a = X }", `"${X}"`, `"v ${X}"`, "X[0]", `X["a"]`, "X.a", "X[*]", "[for i in X : i]", "{ for k, v in X : k => v }", `[for i in ["a"] : i if X]`,
	"(X ? 1 : 2)", "(X == null ? 1 : 2)", "(true ? X : 1)", "(false ? X : 1)", `(true ? "a" : X)`, "[1][X]", "{ a = 1 }[X]",
	"!X", "-X", "(X && true)", "(X && false)", "(false && X)", "(true && X)", "(X || true)", "(X || false)", "(true || X)", "(false || X)", "(X && null)", "(null || X)", "(X || [][0])", "([][0] && X)",
	"(X == X)", `(X == "a")`, `(X != "a")`, "(X == null)", "(null != X)", "(X == [])", "(X == { a = 1 })", "({ a = X } == { a = 1 })", "([X, 1] == [1, 2])",
	"(X > 1)", "(1 >= X)", "(X < X)", `(X <= "z")`, "(X > null)", "(X + 1)", "(1 - X)", "(X * 0)", "(X / 0)", "(1 % X)", `("z" + X)`, "(X + null)",
	`contains(X, "a")`, "contains([1], X)", "contains([], X)", "contains([X], 1)", "contains(X, X)", "contains(X, null)", "length(X)", "length([X])", "length({ a = X })",
	"alltrue(X)", "alltrue([X])", "alltrue([X, false])", "alltrue([false, X])", "anytrue(X)", "anytrue([X, true])", "anytrue([X, null])", "alltrue([null, X])",
	`regex("a", X)`, `regexall("a", X)`, `regex("(a)(b)", X)`, `regex("(?P<n>a)", X)`, "lower(X)", "upper(X)", "trimspace(X)",
	`join(",", X)`, `join(X, ["a"])`, `join(",", [X])`, `split(",", X)`, `split(X, "a")`, "keys(X)", "values(X)", "keys({ a = X })", "values({ a = X })",
	`startswith(X, "a")`, `startswith("a", X)`, `startswith(X, "")`, `endswith(X, "a")`, `endswith("a", X)`, `strcontains(X, "a")`, `strcontains("a", X)`,
	"can(X)", "can(X.a)", "can(X + 1)", "try(X, 1)", "try(X.a, 1)", "try(X + 1, null)", "try([][0], X)",
}

var firstTypes = []struct{ name, text string }{
	{"string", "string"}, {"number", "number"}, {"bool", "bool"}, {"any", "any"}, {"list", "list(string)"}, {"set", "set(string)"}, {"map", "map(string)"},
	{"object", "object({ a = string, b = optional(number, 3) })"}, {"tuple", "tuple([string, bool])"},
}

// Each form is asked whether it can fail, whether it is known to be not null, and
// whether its text is known already.
var firstQuestions = []string{"can(%s)", "null == %s", `"${%s}" == "nothing"`}

const firstRecord = "testdata/engine/first.tsv"

// firstModule asks everything about a form at once: x0 to x26.
func firstModule(form string) string {
	var src strings.Builder
	for i, ty := range firstTypes {
		for j, question := range firstQuestions {
			name := fmt.Sprintf("x%d", i*len(firstQuestions)+j)
			condition := fmt.Sprintf(question, strings.ReplaceAll(form, "X", varNode(name)))
			// Validation has to name its variable; can(true) would not.
			fmt.Fprintf(&src, "variable %q {\n  type = %s\n  validation {\n    condition     = %s\n    error_message = \"No.\"\n  }\n}\n", name, ty.text, condition)
		}
	}
	return src.String()
}

// firstAnswers writes one letter for each variable: E for an error, F for a rule
// that is false, a dot when the engine goes on, and ? where this package makes no
// claim.
func firstAnswers(w *walk, count int) string {
	out := make([]byte, count)
	for i := range out {
		name := fmt.Sprintf("x%d", i)
		w.variable(name)
		switch r := w.rules[name][0]; {
		case r.condition.state == failed:
			out[i] = 'E'
		case r.condition.state != held:
			out[i] = '?'
		case r.refuses():
			out[i] = 'F'
		default:
			out[i] = '.'
		}
	}
	return string(out)
}

func TestFirstPassMatchesRecord(t *testing.T) {
	src, err := os.ReadFile(firstRecord)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(src)), "\n")[1:]
	if len(lines) != len(firstForms) {
		t.Fatalf("%d forms recorded, %d asked", len(lines), len(firstForms))
	}
	for i, form := range firstForms {
		want := strings.Split(lines[i], "\t")
		if len(want) != 3 || want[2] != form {
			t.Fatalf("line %d is not about %s", i+2, form)
		}
		m := parsed(t, firstModule(form))
		m.OlderEngines = true
		e := newEvaluator(m)
		for k, engine := range []string{"terraform", "tofu"} {
			got := firstAnswers(e.blank[k], len(firstTypes)*len(firstQuestions))
			for j := range got {
				ty, question := firstTypes[j/len(firstQuestions)].name, fmt.Sprintf(firstQuestions[j%len(firstQuestions)], form)
				// OpenTofu 1.9 waits here for the value, and then fails as well.
				if engine == "tofu" && form == "X[0]" && ty == "object" {
					continue
				}
				// Later versions accept the null, so this package makes no claim.
				if form == "contains(X, null)" && got[j] == '?' && slices.Contains([]string{"list", "set", "tuple"}, ty) {
					continue
				}
				if got[j] != want[k][j] {
					t.Errorf("%s, X is %s: %c, but %s says %c", question, ty, got[j], engine, want[k][j])
				}
			}
		}
	}
}

// Set TFTEST_UPDATE to write the record again.
func TestFirstPassRecordIsCurrent(t *testing.T) {
	if len(enginesOrNone(t)) < 2 {
		t.Skip("needs both engines")
	}
	// An engine quotes the source for each error, so one large file takes minutes.
	size := len(firstTypes) * len(firstQuestions)
	ask := func(engine, form string) string {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "main.tf"), []byte(firstModule(form)), 0o600); err != nil {
			t.Fatal(err)
		}
		cmd := engineCommand(t, engine, "validate", "-json")
		cmd.Dir = dir
		text, _ := cmd.Output() // it fails, since many rules do
		var result struct {
			Diagnostics []struct {
				engineError
				Summary string
			}
		}
		if err := json.Unmarshal(text, &result); err != nil {
			t.Fatalf("%s: %v\n%s", engine, err, text)
		}
		out := []byte(strings.Repeat(".", size))
		for _, d := range result.Diagnostics {
			var number int
			if _, err := fmt.Sscanf(d.cause(), "var.x%d", &number); err != nil {
				t.Fatalf("%s: an error without a variable: %+v", engine, d)
			}
			if d.Severity != "error" || out[number] == 'E' {
				continue
			}
			out[number] = 'E'
			if d.Summary == "Invalid value for variable" {
				out[number] = 'F'
			}
		}
		return string(out)
	}
	lines := make([]string, len(firstForms))
	t.Run("ask", func(t *testing.T) {
		for i, form := range firstForms {
			t.Run(form, func(t *testing.T) {
				t.Parallel()
				lines[i] = ask("terraform", form) + "\t" + ask("tofu", form) + "\t" + form + "\n"
			})
		}
	})
	record := "# terraform 1.14.6\ttofu 1.9.1\tform. For each type in firstTypes, the answers to firstQuestions when validating\n" + strings.Join(lines, "")
	if os.Getenv("TFTEST_UPDATE") != "" {
		if err := os.WriteFile(firstRecord, []byte(record), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	old, err := os.ReadFile(firstRecord)
	if err != nil {
		t.Fatal(err)
	}
	was := strings.Split(string(old), "\n")[1:]
	for i, form := range firstForms {
		recorded := strings.Split(was[i], "\t")
		for _, engine := range engines(t) {
			column := map[string]int{"terraform": 0, "tofu": 1}[engine.name]
			want := recorded[column]
			if engine.current {
				want = recorded[0] // the record holds a current terraform and an older tofu
			}
			if form == "contains(X, null)" && engine.findsNull {
				want = strings.Repeat(".", size) // it waits for the input
			}
			if got := strings.Split(lines[i], "\t")[column]; got != want {
				t.Errorf("%s: %s now says %s, recorded %s", form, engine.name, got, want)
			}
		}
	}
}

// A rule can fail before an engine knows any input, and then it does for every
// caller. Accepts is what current engines make of the value, and older what OpenTofu
// 1.9 does.
func TestRulesBeforeInputs(t *testing.T) {
	t.Parallel()
	const never = "try(null == (var.x > 2), true)" // false without inputs, true for "a"
	message := func(src, text string) string { return strings.Replace(src, `"private text"`, text, 1) }
	x := declare("x", "string", "", never)
	readsY := declare("x", "string", "", `var.x != "" && var.y != ""`)
	badY := func(def string) string {
		return declare("y", "string", def, strings.ReplaceAll(never, "var.x", "var.y"))
	}
	for _, tt := range []struct {
		name, src      string
		value          cty.Value
		given          map[string]cty.Value
		want, wantOld  diagnostic.Status
		accepts, older bool
	}{
		{name: "null against a comparison", src: x, want: diagnostic.Fail, wantOld: diagnostic.Fail},
		{name: "a message with the value", src: message(x, `"v ${var.x}"`), want: diagnostic.Pass, wantOld: diagnostic.Pass, accepts: true, older: true},
		{name: "a message that is no text", src: message(x, `[var.x]`), want: diagnostic.Error, wantOld: diagnostic.Error},
		{name: "a number as message", src: message(x, `42`), want: diagnostic.Fail, wantOld: diagnostic.Fail},
		{name: "one engine knows the message", src: message(x, `var.x != null || true ? "a" : var.x`), want: diagnostic.Fail, wantOld: diagnostic.Unknown, older: true},
		{name: "a failure beside a true operand", src: declare("x", "string", "", `[][0] || var.x == "a"`), want: diagnostic.Unknown, wantOld: diagnostic.Unknown},
		{name: "a failure in the message", src: message(declare("x", "string", "", `var.x == "a"`), `[][0]`), want: diagnostic.Error, wantOld: diagnostic.Error},
		{name: "a failure in a message nobody needs", src: message(declare("x", "string", "", `var.x != "" || true`), `[][0]`), want: diagnostic.Error, wantOld: diagnostic.Error},
		{name: "no boolean behind a guard", src: declare("x", "string", "", `var.x == "a" ? true : [1]`), want: diagnostic.Unknown, wantOld: diagnostic.Unknown},
		{name: "a second rule", src: declare("x", "string", "", `var.x != ""`, never), want: diagnostic.Fail, wantOld: diagnostic.Fail},
		{name: "older engines meet the wrong type", src: declare("x", "string", "", `length(var.x) == 1 || length(var.x > 2) == 1`), want: diagnostic.Pass, wantOld: diagnostic.Unknown, accepts: true},
		{name: "a constant beside the input", src: declare("x", "string", "", `var.x == "a" && false`), want: diagnostic.Fail, wantOld: diagnostic.Fail},

		// The variables and locals it depends on.
		{name: "the default of another", src: readsY + badY(`"b"`), want: diagnostic.Error, wantOld: diagnostic.Error},
		{name: "a required one left out", src: readsY + badY(""), want: diagnostic.Error, wantOld: diagnostic.Error},
		{name: "a given value", src: readsY + badY(`"b"`), given: given("y", cty.StringVal("c")), want: diagnostic.Error, wantOld: diagnostic.Error},
		{name: "a given value it does not read", src: declare("x", "string", "", `var.x != ""`) + badY(`"b"`), given: given("y", cty.StringVal("c")), want: diagnostic.Error, wantOld: diagnostic.Error},
		{name: "a local", src: readsY + declare("y", "string", `"b"`, `local.l == 1 || var.y != ""`) + declare("z", "string", `"b"`) + "locals {\n  l = " + strings.ReplaceAll(never, "var.x", "var.z") + " ? 1 : [][0]\n}\n", want: diagnostic.Error, wantOld: diagnostic.Error},
		{name: "another that it does not read", src: declare("x", "string", "", `var.x != ""`) + badY(`"b"`), want: diagnostic.Pass, wantOld: diagnostic.Pass},

		// Good rules that look alike.
		{name: "a null guard", src: declare("x", "string", "", `var.x == null || length(var.x) > 0`), want: diagnostic.Pass, wantOld: diagnostic.Pass, accepts: true, older: true},
		{name: "a null guard for null", src: declare("x", "string", "", `var.x == null ? true : length(var.x) > 0`), value: cty.NullVal(cty.String), want: diagnostic.Pass, wantOld: diagnostic.Pass, accepts: true, older: true},
		{name: "a true operand", src: declare("x", "string", "", `true || var.x == "b"`), want: diagnostic.Pass, wantOld: diagnostic.Pass, accepts: true, older: true},
		{name: "a constant operand", src: declare("x", "string", "", `!(var.x == "a" && false)`), want: diagnostic.Pass, wantOld: diagnostic.Pass, accepts: true, older: true},
		{name: "an optional attribute", src: declare("x", "object({ a = string, b = optional(number, 3) })", "", `var.x.b == 3 && !can(var.x.c)`), value: cty.ObjectVal(map[string]cty.Value{"a": cty.StringVal("q")}), want: diagnostic.Pass, wantOld: diagnostic.Pass, accepts: true, older: true},
		{name: "an optional attribute in a branch", src: declare("x", "object({ a = string, b = optional(number, 3) })", "", `var.x == { a = "q", b = 3 } && (var.x != null ? var.x : { a = "q", b = 1 }).a == "q"`), value: cty.ObjectVal(map[string]cty.Value{"a": cty.StringVal("q")}), want: diagnostic.Pass, wantOld: diagnostic.Pass, accepts: true, older: true},
		{name: "try for another type", src: declare("x", "string", "", `try(tonumber("1"), 1) == 1 || try(var.x > 2, true)`), want: diagnostic.Unknown, wantOld: diagnostic.Unknown, accepts: true, older: true},
		{name: "an object of inputs", src: declare("x", "string", "", `{ a = var.x, b = var.y } == { a = "a", b = "b" }`) + declare("y", "string", `"b"`), want: diagnostic.Pass, wantOld: diagnostic.Pass, accepts: true, older: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			m := parsed(t, tt.src)
			value := cty.StringVal("a")
			if tt.value != cty.NilVal {
				value = tt.value
			}
			c := Case{Variable: "x", Value: value, Accept: true, Given: tt.given}
			if r, _ := Evaluate(m, c); r.Status != tt.want {
				t.Errorf("got %v, want %s", r, tt.want)
			}
			m.OlderEngines = true
			if r, _ := Evaluate(m, c); r.Status != tt.wantOld {
				t.Errorf("with older engines: got %v, want %s", r, tt.wantOld)
			}
			if len(enginesOrNone(t)) == 0 {
				return
			}
			vars := map[string]string{"x": hclText(t, value)}
			for name, v := range tt.given {
				vars[name] = hclText(t, v)
			}
			for _, engine := range engines(t) {
				want := tt.accepts
				if !engine.current {
					want = tt.older
				}
				if got := planAccepts(t, engine.name, tt.src, vars); got != want {
					t.Errorf("%s accepts: %t, recorded %t", engine.name, got, want)
				}
			}
		})
	}
}

// shownMessages plans a module and returns the text of every refused rule.
func shownMessages(t *testing.T, engine, src string) map[string]bool {
	t.Helper()
	dir := t.TempDir()
	for name, text := range map[string]string{"main.tf": src, "terraform.tfvars": "x = \"a\"\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cmd := engineCommand(t, engine, "plan", "-json", "-input=false", "-lock=false")
	cmd.Dir = dir
	out, _ := cmd.Output() // a refused rule fails the plan
	shown := map[string]bool{}
	for _, line := range strings.Split(string(out), "\n") {
		var entry struct {
			Diagnostic struct{ Summary, Detail string }
		}
		if json.Unmarshal([]byte(line), &entry) == nil && entry.Diagnostic.Summary == "Invalid value for variable" {
			text, _, _ := strings.Cut(entry.Diagnostic.Detail, "\n\nThis was checked by")
			shown[text] = true
		}
	}
	return shown
}

// Terraform shows the message of every rule that is false at the point where it stops,
// OpenTofu only the first. This package answers as Terraform does. Shown lists the rules that speak for x = "a", for each.
func TestMessagesThatEnginesShow(t *testing.T) {
	t.Parallel()
	const no, yes, early, newOnly = `var.x == "z"`, `var.x == "a"`, "try(null == (var.x > 2), true)", `var.x == "z" && local.off`
	const waits = `"%s ${var.x}"`
	type rule struct{ condition, message string }
	for _, tt := range []struct {
		name            string
		rules           []rule
		current, before string
		older           diagnostic.Status // of a case that expects acceptance, with older engines
	}{
		{"one rule", []rule{{no, ""}}, "1", "1", diagnostic.Fail},
		{"two false", []rule{{no, ""}, {no, ""}}, "12", "1", diagnostic.Fail},
		{"a true one before", []rule{{yes, ""}, {no, ""}, {no, ""}}, "23", "2", diagnostic.Fail},
		{"a true one between", []rule{{no, ""}, {yes, ""}, {no, ""}}, "13", "1", diagnostic.Fail},
		{"early first", []rule{{early, ""}, {no, ""}}, "1", "1", diagnostic.Fail},
		{"early last", []rule{{no, ""}, {early, ""}}, "2", "2", diagnostic.Fail},
		{"two early", []rule{{early, ""}, {early, ""}}, "12", "1", diagnostic.Fail},
		{"early for one family", []rule{{newOnly, ""}, {no, ""}}, "1", "1", diagnostic.Fail},
		{"early last for one family", []rule{{no, ""}, {newOnly, ""}}, "2", "1", diagnostic.Fail},
		{"a message with the value", []rule{{no, waits}, {no, ""}}, "12", "1", diagnostic.Fail},
		{"early, but it cannot say so", []rule{{early, waits}, {no, ""}}, "2", "2", diagnostic.Fail},
		{"early behind one that cannot say so", []rule{{early, waits}, {early, ""}}, "2", "", diagnostic.Unknown},
		{"early before one that cannot say so", []rule{{early, ""}, {early, waits}}, "1", "1", diagnostic.Fail},
	} {
		t.Run(tt.name, func(t *testing.T) {
			src := "locals {\n  off = false\n}\nvariable \"x\" {\n  type = string\n"
			texts := make([]string, len(tt.rules))
			for i, r := range tt.rules {
				texts[i] = fmt.Sprintf("M%d", i+1)
				message := `"` + texts[i] + `"`
				if r.message != "" {
					message = fmt.Sprintf(r.message, texts[i])
					texts[i] += " a"
				}
				src += "  validation {\n    condition     = " + r.condition + "\n    error_message = " + message + "\n  }\n"
			}
			src += "}\n"
			m := parsed(t, src)
			older := *m
			older.OlderEngines = true
			for i, text := range texts {
				c := Case{Variable: "x", Value: cty.StringVal("a"), Message: text}
				number := fmt.Sprint(i + 1)
				current, before := strings.Contains(tt.current, number), strings.Contains(tt.before, number)
				if r, _ := Evaluate(m, c); (r.Status == diagnostic.Pass) != current || r.Status == diagnostic.Unknown {
					t.Errorf("%s: %v, shown %t", text, r, current)
				}
				want := diagnostic.Fail
				switch {
				case current && before:
					want = diagnostic.Pass
				case current || before || tt.older == diagnostic.Unknown:
					want = diagnostic.Unknown
				}
				if r, _ := Evaluate(&older, c); r.Status != want {
					t.Errorf("%s with older engines: %v, want %s", text, r, want)
				}
			}
			if r, _ := Evaluate(&older, Case{Variable: "x", Value: cty.StringVal("a"), Accept: true}); r.Status != tt.older {
				t.Errorf("accepted with older engines: %v, want %s", r, tt.older)
			}
			if len(enginesOrNone(t)) == 0 {
				return
			}
			for _, engine := range engines(t) {
				want := tt.before
				if engine.current && (engine.name == "terraform" || tt.name == "early last for one family") {
					want = tt.current
				}
				shown := shownMessages(t, engine.name, src)
				for i, text := range texts {
					if shown[text] != strings.Contains(want, fmt.Sprint(i+1)) {
						t.Errorf("%s shows %v, recorded %q", engine.name, shown, want)
					}
				}
			}
		})
	}
}

// The engines cut white space at both ends of a message, keep it inside, and have words
// of their own for one that is empty or null.
func TestMessagesAsTheyArePrinted(t *testing.T) {
	t.Parallel()
	const none = "Failed to evaluate condition error message."
	for name, tt := range map[string]struct{ written, printed string }{
		"heredoc": {"<<EOT\n  Required.\nEOT\n", "Required."}, "indented heredoc": {"<<-EOT\n    A.\n      B.\n\n    EOT\n", "A.\n  B."},
		"both ends": {`" No. "`, "No."}, "inside": {`"A  b\tc\n\n d."`, "A  b\tc\n\n d."}, "tabs and lines": {`"\t\r\nA.\n\t"`, "A."}, "wide spaces": {`"\u00a0\u2028A.\u3000"`, "A."},
		"no space at all": {`"\u200bA.\ufeff"`, "\u200bA.\ufeff"}, "with a value": {`" ${var.x} "`, "a"}, "a number": {"5", "5"},
		"blank": {`"   "`, none}, "empty": {`""`, none}, "null": {"null", none}, "null by the value": {`var.x == "a" ? null : "b"`, none},
	} {
		src := "variable \"x\" {\n  type = string\n  validation {\n    condition = var.x != \"a\"\n    error_message = " + tt.written + "\n  }\n}\n"
		m := parsed(t, src)
		older := *m
		older.OlderEngines = true
		for _, m := range []*Module{m, &older} {
			for text, want := range map[string]diagnostic.Status{tt.printed: diagnostic.Pass, " " + tt.printed: diagnostic.Pass, tt.printed + "\n": diagnostic.Pass, "   ": diagnostic.Fail} {
				if r, _ := Evaluate(m, Case{Variable: "x", Value: cty.StringVal("a"), Message: text}); r.Status != want {
					t.Errorf("%s, %q: %v, want %s", name, text, r, want)
				}
			}
		}
		for _, engine := range enginesOrNone(t) {
			if shown := shownMessages(t, engine, src); len(shown) != 1 || !shown[tt.printed] {
				t.Errorf("%s: %s prints %v", name, engine, shown)
			}
		}
	}
}

// What a default's rule makes of a call or reference that is a mistake. Engines treat
// such a call as any other failure. Accepts is what both answer.
func TestMistakesInAnotherRule(t *testing.T) {
	t.Parallel()
	type answers struct {
		want    diagnostic.Status
		accepts bool
	}
	call := [3]answers{{diagnostic.Error, false}, {diagnostic.Error, false}, {diagnostic.Pass, true}}
	name := [3]answers{{diagnostic.Unknown, false}, {diagnostic.Unknown, false}, {diagnostic.Unknown, false}}
	fine := [3]answers{{diagnostic.Pass, true}, {diagnostic.Pass, true}, {diagnostic.Pass, true}}
	for _, tt := range []struct {
		text string
		want [3]answers // plain, inside can and inside try
	}{
		{`regex("[", var.y)`, call}, {`regexall("(", var.y)`, call}, {`regex("(?P<a>a)(b)", var.y)`, call}, {`regex(null, var.y)`, call}, {`regex([1], var.y)`, call},
		{`regex("a")`, call}, {`length()`, call}, {`length(var.y, 1)`, call}, {`try()`, call}, {`can(var.y, 1)`, call}, {`startswith(var.y)`, call}, {`local.l`, name},
		{`var["y"]`, name}, {`each.key`, name}, {`count.index`, name}, {`self.id`, name}, {`foo`, name},
		{`regex("a", var.y)`, fine}, {`path.module`, fine}, {`abspath(var.y)`, fine},
	} {
		for i, form := range []string{`%s != "zz"`, "can(%s)", `try(%s, true) != "zz"`} {
			src := declare("x", "string", "", "var.x == var.y") + declare("y", "string", `"a"`, "var.y != null && "+fmt.Sprintf(form, tt.text)) + "locals {\n  l = [][0]\n}\n"
			if tt.text == "local.l" {
				src = strings.Replace(src, "[][0]", `regex("[", "a")`, 1)
			} else {
				src = strings.Replace(src, "[][0]", "1", 1)
			}
			c, want := Case{Variable: "x", Value: cty.StringVal("a"), Accept: true}, tt.want[i].want
			if tt.text == "local.l" {
				want = diagnostic.Error
			}
			m := parsed(t, src)
			if r, _ := Evaluate(m, c); r.Status != want {
				t.Errorf("%s: %v, want %s", fmt.Sprintf(form, tt.text), r, want)
			}
			m.OlderEngines = true
			if r, _ := Evaluate(m, c); r.Status != want {
				t.Errorf("%s with older engines: %v, want %s", fmt.Sprintf(form, tt.text), r, want)
			}
			for _, engine := range enginesOrNone(t) {
				if accepts := planAccepts(t, engine, src, map[string]string{"x": `"a"`}); accepts != tt.want[i].accepts {
					t.Errorf("%s accepts %s: %t", engine, fmt.Sprintf(form, tt.text), accepts)
				}
			}
		}
	}
}

// The tested rule names a call that always fails as undecided. That must not hide a local
// that fails, which stops every plan, nor lose the name of a mistake elsewhere.
func TestMistakeAndFailingLocal(t *testing.T) {
	const bad, y = "locals {\n  bad = [][0]\n}\n", `var.x == var.y`
	message := func(text string) string {
		return strings.Replace(declare("x", "string", "", `var.x == "a"`), `"private text"`, text, 1)
	}
	for _, tt := range []struct {
		name, src string
		want      diagnostic.Status
		text      string
	}{
		{"no boolean", declare("x", "string", "", `var.x == "b" ? true : null`), diagnostic.Unknown, "Undecided: the result has the wrong type or is null"},
		{"unsupported", declare("x", "string", "", `abspath(var.x) != ""`), diagnostic.Unknown, "Undecided: function abspath is not supported offline"},
		{"unsupported, and a local fails", declare("x", "string", "", `abspath(var.x) != "" && local.bad == 1`) + bad, diagnostic.Error, "local.bad fails for this case: evaluation failed for this case"},
		{"a mistake", declare("x", "string", "", `var.x != "" && can(length())`), diagnostic.Unknown, "Undecided: function length has the wrong number of arguments"},
		{"a mistake in the message", message(`"v ${length()}"`), diagnostic.Unknown, "Undecided: in error_message, function length has the wrong number of arguments"},
		{"unsupported message, and a local fails", message(`"${abspath(var.x)} ${local.bad}"`) + bad, diagnostic.Unknown, "Undecided: in error_message, local.bad could not be computed"},
		{"a mistake in a default's rule", declare("x", "string", "", y) + declare("y", "string", `"a"`, `var.y != "" && length() == 1`), diagnostic.Error, "Default of y makes its own validation fail: function length has the wrong number of arguments"},
	} {
		if r, _ := Evaluate(parsed(t, tt.src), Case{Variable: "x", Value: cty.StringVal("a"), Accept: true}); r.Status != tt.want || r.Message != tt.text {
			t.Errorf("%s: got %v, want %s %s", tt.name, r, tt.want, tt.text)
		}
	}
}

// ComputedInputs says that a count must be known only if no type of an unknown value
// could settle it, so readsType has to name every form that some type does settle.
func TestOnlyNamedFormsReadAType(t *testing.T) {
	item := cty.Object(map[string]cty.Type{"foo": cty.Tuple([]cty.Type{cty.Number})})
	types := []cty.Type{
		cty.String, cty.Number, cty.Bool, cty.EmptyTuple, cty.EmptyObject, item, cty.Tuple([]cty.Type{cty.String}), cty.Tuple([]cty.Type{item, cty.Bool}), cty.List(item), cty.Set(cty.Bool), cty.Map(item),
		cty.List(cty.String), cty.Map(cty.Number), cty.DynamicPseudoType,
	}
	for _, ty := range slices.Clone(types) {
		types = append(types, cty.Object(map[string]cty.Type{"a": ty}))
	}
	logic, settles := newTimingLogic(), 0
	forms := append(slices.Clone(firstForms), "toset(X)", "(1 + X.a)", `"${X.a}"`, "(X.a ? 1 : 2)", "-X.a", `contains(["a"], X.a)`, "{ a = 1, b = 2 }[X.a]", "toset(X.a)", "X[0].a", `lower(X["a"])`,
		// contains compares the types of what a list holds, which can be unknown.
		"contains([X.a.foo], 1)", "contains([{ k = 1 }], { k = X.a.foo })", `contains([for i in ["a"] : X.a.foo], 1)`)
	for _, form := range forms {
		expr := logic.current.replace(evalExpr(t, strings.ReplaceAll(form, "X", "var.x")))
		settled := func(ty cty.Type) bool {
			x := cty.UnknownVal(ty)
			if ty != cty.DynamicPseudoType {
				x = x.RefineNotNull()
			}
			value, diags := expr.Value(&hcl.EvalContext{Functions: logic.functions, Variables: map[string]cty.Value{"var": cty.ObjectVal(map[string]cty.Value{"x": x})}})
			return !diags.HasErrors() && value.IsKnown()
		}
		if slices.ContainsFunc(append(triedTypes(cty.DynamicPseudoType), cty.DynamicPseudoType), settled) {
			continue // asker sees this without knowing the form
		}
		if at := slices.IndexFunc(types, settled); at >= 0 {
			settles++
			if !logic.readsType(expr) {
				t.Errorf("%s settles for %s", form, types[at].FriendlyName())
			}
		}
	}
	if settles < 3 {
		t.Errorf("only %d forms settle, which tests little", settles)
	}
}

// An engine that refuses a rule before it knows the inputs shows the messages of that
// moment, and no command may count on the value being judged.
func TestCommandsKnowARuleThatNeverHolds(t *testing.T) {
	m := parsed(t, `variable "x" {
  type = string
  validation {
    condition     = var.x != "b"
    error_message = "Two."
  }
  validation {
    condition     = try(null == (var.x > 2), true)
    error_message = "One."
  }
}
`)
	for message, want := range map[string]diagnostic.Status{"": diagnostic.Pass, "One.": diagnostic.Pass, "Two.": diagnostic.Fail} {
		if r, _ := Evaluate(m, Case{Variable: "x", Value: cty.StringVal("b"), Message: message}); r.Status != want {
			t.Errorf("message %q: %v, want %s", message, r, want)
		}
	}
	if r, _ := Evaluate(m, Case{Variable: "x", Value: cty.StringVal("a"), Accept: true}); r.Message != "rejected, whatever the value is; expected acceptance" {
		t.Errorf("the reason is unclear: %v", r)
	}
	required := parsed(t, declare("x", "string", "", `var.x != var.y`)+declare("y", "string", "", `try(null == (var.y > 2), true)`))
	if r, _ := Evaluate(required, Case{Variable: "x", Value: cty.StringVal("a"), Accept: true}); r.Message != "Any value for y is rejected by its own validation" {
		t.Errorf("the reason is unclear: %v", r)
	}
	suite, uncovered := StarterSuite(m)
	if slices.ContainsFunc(suite.Cases, func(c Case) bool { return c.Accept }) || !slices.Equal(uncovered, []string{"x"}) {
		t.Errorf("drafted %v, uncovered %v", suite.Cases, uncovered)
	}
	if results := Coverage(m, suiteOf(t, `variables: {x: {accept: [a], reject: [b]}}`)); diagnostic.ExitCode(results) != 1 {
		t.Errorf("coverage: %v", results)
	}
	if got := summary(CheckRelease(parsed(t, declare("x", "string", "", `var.x != "b"`)), m, Suite{})); got != "x rule 2" {
		t.Errorf("release: %q", got)
	}
}
