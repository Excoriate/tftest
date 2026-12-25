package contract

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"math/rand/v2"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/Excoriate/tftest/pkg/diagnostic"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"
)

// installed is an engine on PATH. Current ones settle && and || without a failed
// operand; see Module.OlderEngines.
type installed struct {
	name         string
	current      bool
	findsNull    bool // contains accepts a null item
	laterUnicode bool // newer tables than engineUnicode
}

// disputes reports a recorded plan that an engine with newer Unicode tables may
// contradict: this package makes no claim, or passes a rule beside a problem that the
// rule does not read. Any other verdict has to hold there too.
func (e installed) disputes(got diagnostic.Status, accepts bool) bool {
	return e.laterUnicode && (got == diagnostic.Unknown || got == diagnostic.Pass && !accepts)
}

func engines(t *testing.T) []installed {
	t.Helper()
	var found []installed
	for name, minor := range map[string]int{"terraform": 12, "tofu": 10} {
		out, err := engineCommand(t, name, "version").Output()
		if err != nil {
			continue
		}
		var a, b int
		if _, err := fmt.Sscanf(regexp.MustCompile(`v\d+\.\d+`).FindString(string(out)), "v%d.%d", &a, &b); err != nil {
			t.Fatalf("no version in %q", out)
		}
		since := func(minor int) bool { return a > 1 || b >= minor }
		found = append(found, installed{name, since(minor), since(findsNullSince[name]), name == "tofu" && since(13)})
	}
	if len(found) == 0 {
		t.Skip("no engine on PATH")
	}
	return found
}

// snippet is one building block. Offline is false where this package cannot
// evaluate it.
type snippet struct {
	name, text string
	offline    bool
}

var messageSnippets = []snippet{
	{"plain", `"Bad."`, true},
	{"fails", `split("-", "x")[1]`, true},
	{"fails when it holds", `var.x > 0 ? split("-", "x")[1] : "Bad."`, true},
	{"fails when it does not", `var.x > 0 ? "Bad." : split("-", "x")[1]`, true},
	{"null", `var.x > 5 ? "a" : null`, true},
	{"blank", `var.x > 5 ? "a" : " "`, true},
	{"number", `var.x + 5`, true},
	{"list", `[var.x]`, true},
	{"sensitive", `"v ${var.secret}"`, true},
	{"sensitive length", `"v ${length(var.secret)}"`, true},
	{"skips an operand", `"v ${var.x > 0 || [][0]}"`, true},
	{"unsupported", `"v ${abs(var.x)}"`, false},
	{"unsupported failure", `"v ${parseint("z", 10)}"`, false},
	{"doubtful", `upper("ɤ") == "ɤ" ? [][0] : "Bad."`, true},
	{"doubtful when it holds", `var.x > 0 ? (upper("ɤ") == "ɤ" ? [][0] : "a") : "Bad."`, true},
	{"doubtful but whole", `"v ${upper("ɤ")}"`, true},
}

var localSnippets = []snippet{
	{"none", "", true},
	{"plain", `1`, true},
	{"fails", `[][0]`, true},
	{"wrong type", `"a" + 1`, true},
	{"skips an operand", `true || [][0]`, true},
	{"skips a branch", `false ? [][0] : 1`, true},
	{"reads y", `var.y`, true},
	{"fails for y", `var.y > 0 ? [][0] : 1`, true},
	{"reads x", `var.x`, true},
	{"fails for a good x", `var.x > 0 ? [][0] : 1`, true},
	{"fails for a bad x", `var.x > 0 ? 1 : [][0]`, true},
	{"unsupported", `abs(1)`, false},
	{"unsupported failure", `parseint("z", 10)`, false},
	{"doubtful", `upper("ɤ") == "ɤ" ? [][0] : 1`, true},
	{"doubtful inside a list", `length([length("क्त") == 1 ? 1 : [][0]])`, true},
	{"doubtful in y", `var.y > 0 && lower("Ɤ") == "Ɤ" ? [][0] : 1`, true},
	{"a doubt it does not need", `true ? 1 : length(upper("ɤ"))`, true},
}

// placeSnippets use local.l; %s in a condition or message is the block's own text.
var placeSnippets = []string{"nowhere", "condition", "condition after or", "condition in can", "message", "condition of y", "message of y", "another local", "output", "count"}

var otherSnippets = []snippet{
	{"none", "", true},
	{"holds", `var.y > 0`, true},
	{"rejects", `var.y > 5`, true},
	{"fails", `[][0] == var.y`, true},
	{"null", `var.y > 0 ? null : true`, true},
	{"reads x", `var.y > 0 && var.x > 0`, true},
	{"fails for a good x", `var.y > 0 && (var.x > 0 ? [][0] : true)`, true},
	{"fails for a bad x", `var.y > 0 && (var.x > 0 ? true : [][0])`, true},
	{"unsupported", `abs(var.y) > 0`, false},
	{"unsupported rejection", `abs(var.y) > 5`, false},
	{"fails whatever x is", `var.y > 0 && [var.x][1] > 0`, true},
	{"doubtful rejection", `var.y > 0 && upper("ɤ") != "ɤ"`, true},
	{"a doubt it does not need", `var.y > 0 || upper("ɤ") == "A"`, true},
}

var otherMessages = []snippet{
	{"plain", `"Y."`, true}, {"fails", `split("-", "x")[1]`, true}, {"sensitive", `"v ${var.secret}"`, true}, {"unsupported", `"v ${abs(1)}"`, false},
	{"doubtful", `upper("ɤ") == "ɤ" ? [][0] : "Y."`, true},
}

var positions = []string{"default", "given", "given and required", "beside a given value"}

// generated is one module, with the values for y and g.
type generated struct {
	key, src string
	given    map[string]string
	// scope names what the rules and messages of x and of the given variables
	// depend on. Excused names what is not held against a verdict even there:
	// something unsupported that neither x nor a given variable uses.
	scope, excused map[string]bool
}

type choice struct{ message, local, place, other, otherMessage, position int }

func (c choice) build() generated {
	message, local, other, otherMessage := messageSnippets[c.message], localSnippets[c.local], otherSnippets[c.other], otherMessages[c.otherMessage]
	place, position := placeSnippets[c.place], positions[c.position]
	var src strings.Builder
	condition, text, yCondition, yText := "var.x > 0", message.text, other.text, otherMessage.text
	if local.text != "" {
		fmt.Fprintf(&src, "locals {\n  l = %s\n}\n", local.text)
		switch place {
		case "condition":
			condition += " && local.l != 2"
		case "condition after or":
			condition += " || local.l == 2"
		case "condition in can":
			condition += " && can(local.l)"
		case "message":
			text = `"v ${local.l}"`
		case "condition of y":
			yCondition = "var.y > 0 && local.l != 2"
		case "message of y":
			yCondition, yText = "var.y > 0", `"v ${local.l}"`
		case "another local":
			src.WriteString("locals {\n  m = can(local.l)\n}\n")
		case "output":
			src.WriteString("output \"o\" {\n  value = local.l\n}\n")
		case "count":
			src.WriteString("resource \"terraform_data\" \"r\" {\n  count = local.l\n}\n")
		}
	}
	given := map[string]string{}
	block := func(name, def, condition, message string) {
		fmt.Fprintf(&src, "variable %q {\n  type = number\n", name)
		if def != "" {
			fmt.Fprintf(&src, "  default = %s\n", def)
		}
		if condition != "" {
			fmt.Fprintf(&src, "  validation {\n    condition     = %s\n    error_message = %s\n  }\n", condition, message)
		}
		src.WriteString("}\n")
	}
	block("x", "1", condition, text)
	switch position {
	case "default":
		block("y", "1", yCondition, yText)
	case "given":
		block("y", "9", yCondition, yText)
		given["y"] = "1"
	case "given and required":
		block("y", "", yCondition, yText)
		given["y"] = "1"
	case "beside a given value":
		block("y", "1", yCondition, yText)
		block("g", "1", "", "")
		given["g"] = "2"
	}
	src.WriteString("variable \"secret\" {\n  type      = string\n  default   = \"q\"\n  sensitive = true\n}\n")
	g := generated{
		key: strings.Join([]string{message.name, local.name, place, other.name, otherMessage.name, position}, " / "),
		src: src.String(), given: given, scope: map[string]bool{"var.x": true}, excused: map[string]bool{},
	}
	for name := range given {
		g.scope["var."+name] = true
	}
	yGiven := given["y"] != ""
	readByX := local.text != "" && slices.Contains([]string{"condition", "condition after or", "condition in can", "message"}, place)
	readByY := local.text != "" && strings.HasSuffix(place, "of y")
	if readByX && strings.Contains(local.text, "var.y") {
		g.scope["var.y"] = true
	}
	g.scope["local.l"] = readByX || (readByY && g.scope["var.y"])
	g.excused["local.l"] = !local.offline && !readByX && !yGiven
	yUnsupported := yCondition != "" && (!other.offline && yCondition == other.text || !otherMessage.offline && yText == otherMessage.text)
	g.excused["var.y"] = yUnsupported && !yGiven
	return g
}

// singles varies one or two blocks at a time and leaves the rest plain.
func singles() []generated {
	var out []generated
	for i := range messageSnippets {
		out = append(out, choice{message: i}.build())
	}
	for i := 1; i < len(localSnippets); i++ {
		for j := range placeSnippets {
			out = append(out, choice{local: i, place: j}.build())
		}
	}
	readsY := slices.IndexFunc(localSnippets, func(s snippet) bool { return s.name == "reads y" })
	for i := 1; i < len(otherSnippets); i++ {
		for j := range positions {
			out = append(out, choice{other: i, position: j}.build())
		}
		// The same y at its default, now read by x: in its rule, or in its message.
		for _, place := range []string{"condition", "message"} {
			out = append(out, choice{other: i, local: readsY, place: slices.Index(placeSnippets, place)}.build())
		}
	}
	for i := 1; i < len(otherMessages); i++ {
		for j := range positions {
			out = append(out, choice{other: 1, otherMessage: i, position: j}.build(), choice{other: 2, otherMessage: i, position: j}.build())
		}
		// Its rule reads x, so a rejected x keeps an engine from it, but not from a
		// failure that needs no input.
		readsX := slices.IndexFunc(otherSnippets, func(s snippet) bool { return s.name == "reads x" })
		out = append(out, choice{other: readsX, otherMessage: i, position: slices.Index(positions, "given")}.build())
	}
	return out
}

func mixtures(seed uint64, n int) []generated {
	r := rand.New(rand.NewPCG(seed, 1))
	out := make([]generated, 0, n)
	for range n {
		out = append(out, choice{r.IntN(len(messageSnippets)), r.IntN(len(localSnippets)), r.IntN(len(placeSnippets)), r.IntN(len(otherSnippets)), r.IntN(len(otherMessages)), r.IntN(len(positions))}.build())
	}
	return out
}

// Each module is tried with a good and a bad x, each expected to be accepted and
// rejected: "good accept", "bad reject", "bad accept", "good reject".
var attempts = []struct {
	value  string
	accept bool
}{{"1", true}, {"0", false}, {"0", true}, {"1", false}}

// answer is what one engine makes of the attempts: P for a run that passes and E
// for one that does not. Causes names, for each attempt, the blocks its errors
// point at, such as var.y or output.o. "?" is an error that points at none.
type answer struct {
	Runs   string
	Causes []string `json:",omitempty"`
}

type engineError struct {
	Severity string
	Snippet  struct{ Context, Code string }
}

var (
	labelled  = regexp.MustCompile(`^(variable|output|resource) "(\w+)"`)
	localLine = regexp.MustCompile(`^\s*(\w+)\s*=`)
)

func (e engineError) cause() string {
	block := e.Snippet.Context
	if block == "" { // a rejected default points at the first line of its block
		block = e.Snippet.Code
	}
	if label := labelled.FindStringSubmatch(block); label != nil {
		return strings.Replace(label[1], "variable", varRoot, 1) + "." + label[2]
	}
	if line := localLine.FindStringSubmatch(e.Snippet.Code); line != nil && e.Snippet.Context == "locals" {
		return localNode(line[1])
	}
	return "?"
}

// askEngine runs every attempt as a native test, the way a suite is generated.
func askEngine(t *testing.T, engine string, modules []generated) []answer {
	t.Helper()
	dir := t.TempDir()
	write := func(path, text string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, path)), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, path), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("main.tf", "")
	for i, g := range modules {
		write(fmt.Sprintf("m%d/main.tf", i), g.src)
		for j, a := range attempts {
			var vars strings.Builder
			for _, name := range slices.Sorted(maps.Keys(g.given)) {
				fmt.Fprintf(&vars, "    %s = %s\n", name, g.given[name])
			}
			expect := ""
			if !a.accept {
				expect = "  expect_failures = [var.x]\n"
			}
			write(fmt.Sprintf("tests/c%d_%d.tftest.hcl", i, j), fmt.Sprintf("run \"c\" {\n  command = plan\n  module {\n    source = \"./m%d\"\n  }\n  variables {\n    x = %s\n%s  }\n%s}\n", i, a.value, vars.String(), expect))
		}
	}
	run := func(args ...string) []byte {
		cmd := engineCommand(t, engine, args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "CHECKPOINT_DISABLE=1", "TF_IN_AUTOMATION=1")
		out, err := cmd.Output()
		if args[0] == "init" && err != nil {
			t.Fatalf("init: %v\n%s", err, out)
		}
		return out
	}
	run("init", "-input=false")
	answers, causes := make([][]byte, len(modules)), make([][]map[string]bool, len(modules))
	for i := range answers {
		answers[i] = []byte("????")
		for range attempts {
			causes[i] = append(causes[i], map[string]bool{})
		}
	}
	for line := range bytes.Lines(run("test", "-json")) {
		var event struct {
			Type       string                        `json:"type"`
			File       string                        `json:"@testfile"`
			Run        struct{ Path, Status string } `json:"test_run"`
			Diagnostic engineError                   `json:"diagnostic"`
		}
		if json.Unmarshal(line, &event) != nil {
			continue
		}
		failure := event.Type == "diagnostic" && event.Diagnostic.Severity == "error"
		if !failure && (event.Type != "test_run" || event.Run.Status == "" || event.Run.Status == "pending") {
			continue
		}
		var i, j int
		if _, err := fmt.Sscanf(filepath.Base(event.File), "c%d_%d.", &i, &j); err != nil {
			t.Fatalf("not about a test file: %s", line)
		}
		switch {
		case failure:
			causes[i][j][event.Diagnostic.cause()] = true
		case event.Run.Status == "pass":
			answers[i][j] = 'P'
		default:
			answers[i][j] = 'E'
		}
	}
	out := make([]answer, len(answers))
	for i, a := range answers {
		if bytes.ContainsRune(a, '?') {
			t.Fatalf("%s gave no answer for %s: %s", engine, modules[i].key, a)
		}
		out[i].Runs = string(a)
		if bytes.ContainsRune(a, 'E') {
			for _, found := range causes[i] {
				out[i].Causes = append(out[i].Causes, strings.Join(slices.Sorted(maps.Keys(found)), " "))
			}
		}
	}
	return out
}

// verdicts evaluates the attempts from HCL and YAML text.
func verdicts(t *testing.T, g generated, older bool) []diagnostic.Result {
	t.Helper()
	m := parsed(t, g.src)
	m.OlderEngines = older
	var yaml strings.Builder
	yaml.WriteString("cases:\n")
	for _, a := range attempts {
		expect := map[bool]string{true: "accept", false: "reject"}[a.accept]
		fmt.Fprintf(&yaml, "  - {variable: x, value: %s, expect: %s, given: {", a.value, expect)
		for i, name := range slices.Sorted(maps.Keys(g.given)) {
			if i > 0 {
				yaml.WriteString(", ")
			}
			fmt.Fprintf(&yaml, "%s: %s", name, g.given[name])
		}
		yaml.WriteString("}}\n")
	}
	return TestInputs(m, suiteOf(t, yaml.String()))
}

// checkVerdicts holds every verdict to what an engine answered. UNKNOWN claims
// nothing. FAIL claims the opposite expectation is right, and ERROR that neither is.
// An engine may still refuse the run that TFTest calls right, but only because of
// blocks that the rules of x and of the given variables do not depend on.
func checkVerdicts(t *testing.T, g generated, answers answer, results []diagnostic.Result) (decided int) {
	t.Helper()
	opposite := []int{3, 2, 1, 0}
	passes := func(i int) bool { return answers.Runs[i] == 'P' }
	right := func(i int) bool {
		if passes(i) {
			return true
		}
		causes := strings.Fields(answers.Causes[i])
		if slices.ContainsFunc(causes, func(name string) bool { return g.scope[name] && g.excused[name] }) {
			return true // the engine skips x then, which is a second error if x is to be rejected
		}
		return len(causes) > 0 && !slices.ContainsFunc(causes, func(name string) bool { return name == "?" || g.scope[name] })
	}
	for i, r := range results {
		wrong := false
		switch r.Status {
		case diagnostic.Pass:
			wrong = !right(i)
		case diagnostic.Fail:
			wrong = !right(opposite[i])
		case diagnostic.Error:
			wrong = passes(i) || passes(opposite[i])
		default:
			continue
		}
		decided++
		if wrong {
			t.Errorf("%s, attempt %d: %s %s, but the engine answers %v\n%s", g.key, i, r.Status, r.Message, answers, g.src)
		}
	}
	return decided
}

type recordedAnswers struct{ Current, Older answer }

const recordedPath = "testdata/engine/answers.json"

// TestVerdictsMatchRecordedEngines needs no engine. The answers are those of
// terraform 1.14.6 and, for older engines, tofu 1.9.1.
func TestVerdictsMatchRecordedEngines(t *testing.T) {
	data, err := os.ReadFile(recordedPath)
	if err != nil {
		t.Fatal(err)
	}
	var recorded map[string]recordedAnswers
	if err := json.Unmarshal(data, &recorded); err != nil {
		t.Fatal(err)
	}
	modules, decided := singles(), 0
	for _, g := range modules {
		answers, exists := recorded[g.key]
		if !exists {
			t.Errorf("%s has no recorded answer", g.key)
			continue
		}
		decided += checkVerdicts(t, g, answers.Current, verdicts(t, g, false))
		both := verdicts(t, g, true)
		checkVerdicts(t, g, answers.Current, both)
		checkVerdicts(t, g, answers.Older, both)
	}
	if len(recorded) != len(modules) {
		t.Errorf("%d answers for %d modules", len(recorded), len(modules))
	}
	// Answering UNKNOWN to everything would satisfy the checks above.
	if share := decided * 100 / (4 * len(modules)); share < 75 {
		t.Errorf("only %d%% of the cases are decided", share)
	}
}

// TestVerdictsMatchEngines asks the installed engines, also about mixtures that
// nothing records. Set TFTEST_RECORD to a directory to write new answers there.
func TestVerdictsMatchEngines(t *testing.T) {
	t.Parallel()
	seed := uint64(len(messageSnippets))
	if os.Getenv("TFTEST_SEED") != "" {
		if _, err := fmt.Sscan(os.Getenv("TFTEST_SEED"), &seed); err != nil {
			t.Fatal(err)
		}
	}
	recorded := map[string]recordedAnswers{}
	for _, engine := range engines(t) {
		t.Run(engine.name, func(t *testing.T) {
			modules := singles()
			recording := os.Getenv("TFTEST_RECORD") != ""
			if !recording {
				modules = append(modules, mixtures(seed, 80)...)
			}
			for i, answer := range askEngine(t, engine.name, modules) {
				g := modules[i]
				r := recorded[g.key]
				if engine.current {
					r.Current = answer
					checkVerdicts(t, g, answer, verdicts(t, g, false))
				} else {
					r.Older = answer
				}
				recorded[g.key] = r
				checkVerdicts(t, g, answer, verdicts(t, g, true))
			}
		})
	}
	if dir := os.Getenv("TFTEST_RECORD"); dir != "" {
		data, err := json.MarshalIndent(recorded, "", " ")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "answers.json"), append(data, '\n'), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// Only what the tested and the given variables depend on can hold a case back.
// HeldBy is the name TFTest gives as the reason, and works says whether an engine
// can plan the module at all with these values.
func TestScopeOfAVerdict(t *testing.T) {
	t.Parallel()
	number := func(name, value string, conditions ...string) string {
		return declare(name, "number", value, conditions...)
	}
	message := func(src, text string) string { return strings.Replace(src, `"private text"`, text, 1) }
	locals := func(text string) string { return "locals {\n" + text + "}\n" }
	x, bad := number("x", "1", "var.x > 0"), number("bad", "0", "var.bad > 0")
	for _, tt := range []struct {
		name, src, given string
		heldBy           string
		works            bool
	}{
		{"a rejected default", x + bad, "", "", false},
		{"a default whose message fails", x + message(number("y", "1", "var.y > 0"), "[][0]"), "", "", false},
		{"a default whose rule fails", x + number("y", "1", "var.y > [][0]"), "", "", false},
		{"a local", x + locals("  l = [][0]\n"), "", "", false},
		{"an output", x + "output \"o\" {\n  value = [][0]\n}\n", "", "", false},
		{"a count", x + "resource \"terraform_data\" \"r\" {\n  count = -1\n}\n", "", "", false},
		{"a for_each", x + "resource \"terraform_data\" \"r\" {\n  for_each = [1]\n}\n", "", "", false},
		{"a default that the tested value breaks", x + number("y", "1", "var.y > var.x"), "", "", false},
		{"a default that the given value breaks", x + number("g", "0") + number("y", "1", "var.y > var.g"), "g", "", false},
		{"the rule reads a rejected default", number("x", "1", "var.x > var.bad") + bad, "", "bad", false},
		{"only its message does", message(x, `"v ${var.bad}"`) + bad, "", "bad", false},
		{"through a local", number("x", "1", "var.x > local.l") + locals("  l = var.bad\n") + bad, "", "bad", false},
		{"through the rule of another variable", number("x", "1", "var.x > 0 && var.y > 0") + number("y", "1", "var.y > var.bad") + bad, "", "bad", false},
		{"through a given variable", x + number("g", "1", "var.g > var.bad") + bad, "g", "bad", false},
		{"a given value replaces it", number("x", "1", "var.x > 0 && var.bad > 0") + bad, "bad", "", true},
		{"a local the rule reads", number("x", "1", "var.x > 0 && can(local.l)") + locals("  l = [][0]\n"), "", "local.l", false},
		{"a local a given variable reads", x + number("g", "1", "var.g > 0 && can(local.l)") + locals("  l = [][0]\n"), "g", "local.l", false},
		{"a cycle anywhere", x + locals("  a = local.b\n  b = local.a\n"), "", "local.a", false},
		{"an undeclared name anywhere", x + "output \"o\" {\n  value = var.gone\n}\n", "", "var.gone", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			m, c, vars := parsed(t, tt.src), Case{Variable: "x", Value: cty.NumberIntVal(1), Accept: true}, map[string]string{"x": "1"}
			want := diagnostic.Pass
			if tt.heldBy != "" {
				want = diagnostic.Error
			}
			if tt.given != "" {
				c.Given, vars[tt.given] = map[string]cty.Value{tt.given: cty.NumberIntVal(1)}, "1"
			}
			if r, _ := Evaluate(m, c); r.Status != want || !strings.Contains(r.Message, tt.heldBy) {
				t.Errorf("got %v, want %s because of %q", r, want, tt.heldBy)
			}
			if tt.given == "" { // lint judges the default of x in the same way
				subject := "x default"
				if strings.HasSuffix(tt.name, " anywhere") {
					subject = "module"
				}
				lint := Lint(m)
				at := slices.IndexFunc(lint, func(r diagnostic.Result) bool { return r.Subject == subject })
				if at < 0 || lint[at].Status != want {
					t.Errorf("lint: %v, want %s", lint, want)
				}
			}
			for _, engine := range enginesOrNone(t) {
				if works := planAccepts(t, engine, tt.src, vars); works != tt.works {
					t.Errorf("%s plans it: %t, recorded %t", engine, works, tt.works)
				}
			}
		})
	}
}

// Every engine tried, from terraform 1.10.3 to 1.16.5 and tofu 1.9.1, refuses the
// whole module for a cycle, also when it does not touch the tested variable.
func TestCyclesAreErrors(t *testing.T) {
	t.Parallel()
	number := func(name string, conditions ...string) string { return declare(name, "number", "1", conditions...) }
	for _, tt := range []struct {
		name, src, path string
	}{
		{"through a local", "locals {\n  sum = var.x + var.z\n}\n" + number("z") + number("x", "local.sum < 6 && var.x > -9"), "var.x, local.sum, var.x"},
		{"the same written out", number("z") + number("x", "var.x + var.z < 6 && var.x > -9"), ""},
		{"two variables", number("x", "var.x > 0 && var.y > 0") + number("y", "var.y > 0 && var.x > 0"), "var.x, var.y, var.x"},
		{"three variables", number("x", "var.x > 0 && var.y > 0") + number("y", "var.y > 0 && var.z > 0") + number("z", "var.z > 0 && var.x > 0"), "var.x, var.y, var.z, var.x"},
		{"elsewhere", number("x", "var.x > 0") + number("y", "var.y > 0 && var.z > 0") + number("z", "var.z > 0 && var.y > 0"), "var.y, var.z, var.y"},
		{"inside can", number("x", "var.x > 0 && can(local.l)") + "locals {\n  l = var.x\n}\n", "var.x, local.l, var.x"},
		{"through a message", strings.Replace(number("x", "var.x > 0"), `"private text"`, `"v ${local.l}"`, 1) + "locals {\n  l = var.x\n}\n", "var.x, local.l, var.x"},
		{"unused locals", number("x", "var.x > 0") + "locals {\n  a = local.b\n  b = local.a\n}\n", "local.a, local.b, local.a"},
		{"a variable without a rule", number("y") + number("x", "var.x > 0 && var.y > 0"), ""},
		{"an output", number("x", "var.x > 0") + "output \"o\" {\n  value = var.x\n}\n", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			m := parsed(t, tt.src)
			for _, c := range []Case{{Variable: "x", Value: cty.NumberIntVal(1), Accept: true}, {Variable: "x", Value: cty.NumberIntVal(-9)}, {Variable: "x", Value: cty.NumberIntVal(1), Accept: true, Given: map[string]cty.Value{"x2": cty.True}}} {
				if c.Given != nil {
					if m.Variables["y"] == nil {
						continue
					}
					c.Given = map[string]cty.Value{"y": cty.NumberIntVal(1)}
				}
				r, _ := Evaluate(m, c)
				if tt.path == "" && r.Status != diagnostic.Pass || tt.path != "" && (r.Status != diagnostic.Error || !strings.Contains(r.Message, tt.path)) {
					t.Errorf("%s %s, want a cycle through %q", r.Status, r.Message, tt.path)
				}
			}
			for _, engine := range enginesOrNone(t) {
				dir := t.TempDir()
				if err := os.WriteFile(filepath.Join(dir, "main.tf"), []byte(tt.src), 0o600); err != nil {
					t.Fatal(err)
				}
				cmd := engineCommand(t, engine, "plan", "-input=false", "-lock=false", "-no-color")
				cmd.Dir = dir
				out, err := cmd.CombinedOutput()
				if (tt.path != "") != (err != nil && bytes.Contains(out, []byte("Cycle"))) || tt.path == "" && err != nil {
					t.Errorf("%s: %v\n%s", engine, err, out)
				}
			}
		})
	}
}

func enginesOrNone(t *testing.T) []string {
	t.Helper()
	return slices.DeleteFunc([]string{"terraform", "tofu"}, func(name string) bool { return engineCommand(t, name, "version").Run() != nil })
}

// A Go caller may change a module between two calls, also inside an expression.
func TestChangedModuleGetsANewAnswer(t *testing.T) {
	src := declare("x", "number", "1", "var.x > local.least && var.z > 0 && var.y > 0") + declare("y", "number", "1", "var.y > 0") + declare("z", "number", "1") + "locals {\n  least = 0\n}\n"
	c := Case{Variable: "x", Value: cty.NumberIntVal(1), Accept: true}
	other := parsed(t, strings.ReplaceAll(src, "least = 0", "least = 5"))
	for name, change := range map[string]func(*Module){
		"default": func(m *Module) { m.Variables["y"].Default = cty.NumberIntVal(-1) },
		"rule":    func(m *Module) { m.Variables["x"].Rules = other.Variables["x"].Rules[:0:0] },
		"rule of another variable": func(m *Module) {
			m.Variables["y"].Rules[0] = parsed(t, declare("y", "number", "1", "var.y > 5")).Variables["y"].Rules[0]
		},
		"another variable the rule reads": func(m *Module) { delete(m.Variables, "z") },
		"output": func(m *Module) { // everything else stays as it was
			next := parsed(t, src+"output \"o\" {\n  value = var.gone\n}\n")
			next.Variables, next.Locals = m.Variables, m.Locals
			*m = *next
		},
		"local": func(m *Module) { m.Locals["least"] = other.Locals["least"] },
		"value inside a local": func(m *Module) {
			m.Locals["least"].(*hclsyntax.LiteralValueExpr).Val = cty.NumberIntVal(5)
		},
		"operator inside a rule": func(m *Module) {
			first := m.Variables["y"].Rules[0].Condition.(*hclsyntax.BinaryOpExpr)
			first.Op = hclsyntax.OpLessThan
		},
		"variable": func(m *Module) { delete(m.Variables, "x") },
		"type":     func(m *Module) { m.Variables["x"].Type = cty.Bool },
	} {
		m := parsed(t, src)
		if r, _ := Evaluate(m, c); r.Status != diagnostic.Pass {
			t.Fatalf("%s: %v", name, r)
		}
		change(m)
		if r, _ := Evaluate(m, c); r.Status == diagnostic.Pass {
			t.Errorf("%s: still %v", name, r)
		}
	}
	// A copy that shares the old rules must not disturb the original.
	m := parsed(t, src)
	copied := *m
	copied.Variables = maps.Clone(m.Variables)
	edited := *m.Variables["x"]
	edited.Rules = slices.Clone(edited.Rules)
	edited.Rules[0].Condition = evalExpr(t, "var.x > 7")
	copied.Variables["x"] = &edited
	for range 3 {
		if r, _ := Evaluate(m, c); r.Status != diagnostic.Pass {
			t.Fatalf("original: %v", r)
		}
		if r, _ := Evaluate(&copied, c); r.Status != diagnostic.Fail {
			t.Fatalf("copy: %v", r)
		}
	}
}
