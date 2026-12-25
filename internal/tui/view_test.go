package tui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"charm.land/lipgloss/v2"
	"github.com/Excoriate/tftest/pkg/contract"
	"github.com/charmbracelet/x/ansi"
	"github.com/hashicorp/hcl/v2"
	"github.com/zclconf/go-cty/cty"
)

const exampleModule = "../../examples/names/variables.tf"

const exampleSuite = `# Names people may choose.
variables:
  name:
    accept: [abc, abcdefgh] # both limits
    reject: [ab, abcdefghi, ABC]
# The end.
`

// settledOn reads a directory the way the program does, without a terminal.
func settledOn(t *testing.T, dir string, width, height int) state {
	t.Helper()
	s, _ := start(filepath.Join(dir, suiteName))
	s, _ = update(s, resized{width, height})
	f, vars, blocked := load(s.target, false)
	s, e := update(s, readDone{s.run, f, vars, blocked})
	if e != nil {
		s, _ = update(s, searched{s.run, hunt(context.Background(), f)})
	}
	return s
}

func module(t *testing.T, tf, suite string) string {
	t.Helper()
	dir := t.TempDir()
	put(t, filepath.Join(dir, "variables.tf"), tf)
	if suite != "" {
		put(t, filepath.Join(dir, suiteName), suite)
	}
	return dir
}

func plain(s state) string { return ansi.Strip(s.view()) }

func checkFits(t *testing.T, s state) {
	t.Helper()
	rows := strings.Split(s.view(), "\n")
	if len(rows) > s.height {
		t.Errorf("%d rows in a window of %d", len(rows), s.height)
	}
	for i, r := range rows {
		if w := lipgloss.Width(r); w > s.width {
			t.Errorf("row %d has %d columns in a window of %d: %q", i, w, s.width, ansi.Strip(r))
		}
	}
}

// Every screen says what is wrong and what to press, at the smallest size.
func TestScreensNameTheNextStep(t *testing.T) {
	src, err := os.ReadFile(exampleModule)
	if err != nil {
		t.Fatal(err)
	}
	names := string(src)
	covered := "variables: {name: {accept: [abc, abcdefgh], reject: [ab, abcdefghi, ABC, '!abc', 'abc!']}}\n"
	for name, tc := range map[string]struct {
		dir  string
		want []string
	}{
		"a decision":     {module(t, names, exampleSuite), []string{"2 to decide", "Is that right?", "a yes, save it", "d no, skip", "may be the bug", "q quit"}},
		"no suite":       {module(t, names, ""), []string{"not created yet", "Is that right?", "q quit"}},
		"no rules":       {module(t, `variable "a" {}`, ""), []string{"No rules to protect", "Add a validation block", "r read again", "q quit"}},
		"no variables":   {module(t, `locals {}`, ""), []string{"No rules to protect", "0 variables", "q quit"}},
		"broken module":  {module(t, `variable "a" {`, ""), []string{"The module cannot be read", "Malformed", "variables.tf:1", "press r", "q quit"}},
		"no module":      {filepath.Join(t.TempDir(), "gone"), []string{"The module cannot be read", "Cannot read module", "q quit"}},
		"broken suite":   {module(t, names, "variables: ["), []string{"The suite cannot be read", "line 1", "press r", "q quit"}},
		"failing suite":  {module(t, names, "variables: {name: {accept: [no_secret]}}\n"), []string{"does not pass yet", "FAIL  name case 1 accept", "press r", "q quit"}},
		"nothing to do":  {module(t, names, covered), []string{"no gaps", "Nothing left to do", "q quit"}},
		"cannot be read": {module(t, "variable \"a\" {\n  validation {\n    condition = timestamp() != var.a\n    error_message = \"x\"\n  }\n}\n", "variables: {a: {accept: [x]}}\n"), []string{"does not pass yet", "UNKNOWN", "q quit"}},
	} {
		t.Run(name, func(t *testing.T) {
			s := settledOn(t, tc.dir, minWidth, minHeight)
			checkFits(t, s)
			got := plain(s)
			for _, w := range tc.want {
				if !strings.Contains(got, w) {
					t.Errorf("no %q in\n%s", w, got)
				}
			}
			if strings.Contains(got, "no_secret") {
				t.Error("a failing case shows its value")
			}
		})
	}
}

func TestSmallWindow(t *testing.T) {
	dir := module(t, nameModule, "")
	for _, size := range [][2]int{{60, 20}, {79, 24}, {80, 23}, {20, 5}, {1, 1}} {
		s := settledOn(t, dir, size[0], size[1])
		checkFits(t, s)
		if size[0] >= 60 && (!strings.Contains(plain(s), "80x24") || !strings.Contains(plain(s), "q quit")) {
			t.Errorf("%v:\n%s", size, plain(s))
		}
	}
}

// crowded is the view of a module with 60 variables, each with a long name, a
// rule with a wide condition, and two proposals.
func crowded() state {
	at := hcl.Range{Filename: "mod/variables.tf", Start: hcl.Pos{Line: 3, Column: 3}, End: hcl.Pos{Line: 3, Column: 13}}
	vars := make([]variable, 60)
	var items []item
	for i := range vars {
		name := fmt.Sprintf("%s_%02d", strings.Repeat("long_name", 6), i)
		before := fmt.Sprintf("    condition     = var.%s != \"%s\" && length(var.%[1]s) ", name, strings.Repeat("界", 80))
		vars[i] = variable{name: name, rules: []rule{{at: at, rejects: 1, cases: []string{`reject  "` + strings.Repeat("界", 90) + `"`, `accept  "a"`, `accept  "b"`}, source: []sourceLine{
			{3, "  validation {"}, {4, before + "<= 20"}, {5, `    error_message = "世界"`}, {6, "  }"},
		}}}}
		mark := at
		mark.Start = hcl.Pos{Line: 4, Column: len([]rune(before)) + 1}
		mark.End = hcl.Pos{Line: 4, Column: len([]rune(before)) + 3}
		long, short := text(name, strings.Repeat("界", 80), false), text(name, "a", true)
		items = append(items, item{variable: name, what: "If the marked <= became <, no case would notice.", mark: mark, proposal: &long}, item{variable: name, what: noAccepted, proposal: &short})
	}
	s, _ := start("mod/" + suiteName)
	s, _ = update(s, resized{80, 24})
	s, _ = update(s, readDone{run: s.run, files: files{path: s.target, module: &contract.Module{}}, vars: vars})
	s, _ = update(s, searched{s.run, items})
	return s
}

// Long, wide and many must still fit, with the question on screen.
func TestCrowdedModuleFits(t *testing.T) {
	first := crowded()
	for _, size := range [][2]int{{80, 24}, {81, 25}, {120, 40}, {300, 100}} {
		s, _ := update(first, resized{size[0], size[1]})
		for range 13 {
			checkFits(t, s)
			if got := plain(s); !strings.Contains(got, "> long_name") || !strings.Contains(got, "q quit") {
				t.Fatalf("%v:\n%s", size, got)
			}
			s, _ = press(t, s, "down", "down", "down", "down", "down")
		}
	}
	s := first
	c := text(s.vars[0].name, strings.Repeat("x", 3000), true)
	c.Given = map[string]cty.Value{"other": cty.StringVal(strings.Repeat("y", 3000))}
	s.items = []item{{variable: s.vars[0].name, what: strings.Repeat("words ", 12), proposal: &c}}
	s = s.moveTo(position{})
	checkFits(t, s)
	for _, w := range []string{"Is that right?", "a yes", "d no", "characters, c copies all", "may be the bug"} {
		if !strings.Contains(plain(s), w) {
			t.Errorf("no %q in\n%s", w, plain(s))
		}
	}
}

func TestFileTextCannotDriveTheTerminal(t *testing.T) {
	dir := module(t, "variable \"a\" {\n  validation {\n    condition = var.a != \"\x1b[2J\u202e\"\n    error_message = \"\x1b]0;t\x07\"\n  }\n}\n",
		"variables:\n  a:\n    accept: [\"\\e[2J\\u202e\"]\n")
	s := settledOn(t, dir, 80, 24)
	if v := s.view(); strings.Contains(v, "\x1b[2J") || strings.Contains(v, "\x1b]") || strings.Contains(v, "\u202e") || strings.Contains(v, "\a") {
		t.Errorf("control text from a file reached the screen: %q", v)
	}
}

func TestSensitiveCasesStayHidden(t *testing.T) {
	dir := module(t, "variable \"a\" {\n  type = string\n  sensitive = true\n  validation {\n    condition = length(var.a) > 3\n    error_message = \"x\"\n  }\n}\n",
		"variables:\n  a:\n    accept: [hunter22]\n    reject: [pw1]\n")
	got := plain(settledOn(t, dir, 80, 24))
	if strings.Contains(got, "hunter22") || strings.Contains(got, "pw1") || !strings.Contains(got, "sensitive, not shown") {
		t.Error(got)
	}
}

// The caret must sit under the part of the rule that the text talks about.
func TestMarkPointsAtTheEdit(t *testing.T) {
	for name, condition := range map[string]string{
		"short": `length(var.a) >= 3`,
		"long":  `var.a != "` + strings.Repeat("z", 200) + `" && var.a != "世界" && length(var.a) >= 3`,
		"tabs":  "\t\tlength(var.a)\t>= 3",
	} {
		t.Run(name, func(t *testing.T) {
			dir := module(t, "variable \"a\" {\n  type = string\n  validation {\n    condition = "+condition+"\n    error_message = \"x\"\n  }\n}\n",
				"variables: {a: {accept: [abcd], reject: [ab]}}\n")
			s := settledOn(t, dir, 80, 24)
			for range len(s.items) {
				if strings.Contains(s.current().what, ">= became >") {
					break
				}
				s, _ = press(t, s, "n")
			}
			rows := strings.Split(plain(s), "\n")
			for i, r := range rows {
				before, _, marked := strings.Cut(r, "^^")
				if !marked || strings.TrimSpace(before) != "" {
					continue
				}
				if under := ansi.Cut(rows[i-1], len(before), len(before)+2); under != ">=" {
					t.Errorf("the mark is under %q in\n%s", under, plain(s))
				}
				return
			}
			t.Errorf("no mark in\n%s", plain(s))
		})
	}
}

// Nothing of a condition may be missing while the window has rows for it.
func TestLongConditionIsWhole(t *testing.T) {
	for name, condition := range map[string]string{
		"spaces": `contains(["development", "acceptance", "production", "sandbox"], var.a)`,
		"wide":   `var.a != "` + strings.Repeat("世界", 30) + `"`,
		"solid":  `var.a != "` + strings.Repeat("z", 90) + `"`,
	} {
		t.Run(name, func(t *testing.T) {
			dir := module(t, "variable \"a\" {\n  type = string\n  validation {\n    condition     = "+condition+"\n    error_message = \"x\"\n  }\n}\n", "")
			s := settledOn(t, dir, 80, 24)
			checkFits(t, s)
			var code strings.Builder
			for _, r := range strings.Split(plain(s), "\n") {
				if lipgloss.Width(r) > 27 && !strings.Contains(r, "^") {
					code.WriteString(strings.TrimLeft(strings.TrimPrefix(strings.TrimSpace(ansi.Cut(r, 27, 80)), "4 "), " "))
				}
			}
			squash := func(s string) string { return strings.ReplaceAll(s, " ", "") }
			if !strings.Contains(squash(code.String()), squash(condition)) {
				t.Errorf("not whole:\n%s", plain(s))
			}
		})
	}
}

// Without the text of a declaration nobody knows whether its values are secret.
func TestValuesStayHiddenWithoutTheDeclaration(t *testing.T) {
	dir := module(t, "variable \"a\" {\n  type = string\n  validation {\n    condition = length(var.a) > 3\n    error_message = \"x\"\n  }\n}\n",
		"variables:\n  a:\n    accept: [hunter22]\n    reject: [pw1]\n")
	f, _, blocked := load(filepath.Join(dir, suiteName), false)
	if blocked != nil {
		t.Fatal(blocked)
	}
	if sensitive(f)["a"] {
		t.Error("control: the declaration says it is not sensitive")
	}
	f.source = nil // the file changed while it was read
	if !sensitive(f)["a"] {
		t.Error("its values would be shown")
	}
	describe(f)
}
