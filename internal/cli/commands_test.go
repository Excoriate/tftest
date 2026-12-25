package cli

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Excoriate/tftest/internal/terminal"
	"github.com/spf13/pflag"
)

func run(t *testing.T, stdin string, args ...string) (code int, out, stderr string) {
	t.Helper()
	var o, e bytes.Buffer
	code = Run(t.Context(), args, strings.NewReader(stdin), &o, &e)
	return code, o.String(), e.String()
}

func TestTableIsComplete(t *testing.T) {
	seen := map[string]bool{}
	for _, c := range commands {
		if seen[c.name] || c.purpose == "" || !slices.Contains(groups, c.group) {
			t.Errorf("%q is duplicated, unexplained or in no group", c.name)
		}
		seen[c.name] = true
		if c.executes != (c.group == groupExecute) {
			t.Errorf("%s: the group must say whether it runs code", c.name)
		}
		for _, f := range c.flags {
			if f.usage == "" || f.bind == nil {
				t.Errorf("%s --%s: missing usage or binding", c.name, f.name)
			}
		}
		// The example must parse as this command.
		_, typed, _ := strings.Cut(c.example, "tftest ")
		if c.name == reportCmd {
			_, typed, _ = strings.Cut(c.example, "| tftest ")
		}
		got, rest, err := lookup(strings.Fields(typed))
		if err != nil || got.name != c.name {
			t.Errorf("%s: example %q finds %q, %v", c.name, c.example, got.name, err)
			continue
		}
		if c.name != skillsCmd && c.name != helpCmd {
			if _, err := parse(got, rest); err != nil {
				t.Errorf("%s: example %q: %v", c.name, c.example, err)
			}
		}
	}
}

func TestOfflineExamplesRun(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	t.Chdir("../..")
	for _, c := range commands {
		if c.executes || c.screen || c.name == reportCmd {
			continue
		}
		want := 0
		args := strings.Fields(c.example)[1:]
		switch c.name {
		case "compare", "release":
			want = 1 // the example shows a contract that changed
		case "import":
			_, tests, _ := run(t, "", "generate", "examples/names")
			args[1] = filepath.Join(t.TempDir(), "names.tftest.hcl")
			if err := os.WriteFile(args[1], []byte(tests), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		// Only a command that prints YAML also talks to the person.
		if code, out, stderr := run(t, "", args...); code != want || out == "" || (stderr != "" && c.write == nil) {
			t.Errorf("%s: exit %d, stderr %q", c.example, code, stderr)
		}
	}
}

func TestSkillFlagsMatchTheTable(t *testing.T) {
	t.Chdir(t.TempDir())
	c := commandNamed(skillsCmd)
	for _, f := range c.flags {
		if !strings.Contains(skillsHelp, "--"+f.name) {
			t.Errorf("--%s is not in skills help", f.name)
		}
		values := f.choices
		if f.value == "" {
			values = []string{"true"}
		}
		for _, v := range values {
			if code, _, stderr := run(t, "", "skills", "install", "--"+f.name+"="+v, "--dry-run"); code != 0 {
				t.Errorf("--%s=%s: %s", f.name, v, stderr)
			}
		}
	}
	for word := range strings.FieldsSeq(skillsHelp) {
		if name, ok := strings.CutPrefix(strings.Trim(word, "[]()."), "--"); ok {
			if _, known := c.flag(name); !known {
				t.Errorf("skills help names --%s, which the table lacks", name)
			}
		}
	}
}

func TestHelpEveryWay(t *testing.T) {
	for _, c := range commands {
		if c.name == skillsCmd {
			continue // covered by skills_test.go
		}
		words := strings.Fields(c.name)
		_, viaHelp, _ := run(t, "", append([]string{"help"}, words...)...)
		for _, args := range [][]string{append(slices.Clone(words), "--help"), append(slices.Clone(words), "-h")} {
			code, out, stderr := run(t, "", args...)
			if c.name == helpCmd {
				if code != 0 || !strings.Contains(out, "Usage:") {
					t.Errorf("%v: exit %d %q", args, code, out)
				}
				continue
			}
			if code != 0 || out != viaHelp || stderr != "" || !strings.Contains(out, c.usageLine()) || !strings.Contains(out, c.example) {
				t.Errorf("%v: exit %d, stdout %q, stderr %q", args, code, out, stderr)
			}
		}
		for _, f := range c.flags {
			if !strings.Contains(viaHelp, "--"+f.name) {
				t.Errorf("help %s omits --%s", c.name, f.name)
			}
		}
	}
	if code, out, _ := run(t, "", "lint", "missing", "--help"); code != 0 || !strings.Contains(out, "Usage: tftest lint") {
		t.Errorf("--help after a path: exit %d %q", code, out)
	}
	for _, args := range [][]string{{"help", "test"}, {"test", "--help"}} {
		if code, out, _ := run(t, "", args...); code != 0 || !strings.Contains(out, "test plan") || strings.Contains(out, "mutate") {
			t.Errorf("%v: exit %d %q", args, code, out)
		}
	}
	if _, out, _ := run(t, "", "help", "skills"); out != skillsHelp {
		t.Error("help skills must show the installer's own help")
	}
}

func TestHelpAlignsItsDescriptions(t *testing.T) {
	for _, c := range commands {
		column := -1
		for line := range strings.Lines(c.help()) {
			for _, f := range c.flags {
				if !strings.HasPrefix(line, "  "+f.label()+" ") {
					continue
				}
				at := strings.Index(line, f.usage)
				if column < 0 {
					column = at
				}
				if at < 0 || at != column {
					t.Errorf("%s: %q starts its description at %d, not %d", c.name, f.label(), at, column)
				}
			}
		}
	}
}

func TestOverviewAndFullHelpNameEveryCommand(t *testing.T) {
	_, short, _ := run(t, "")
	_, full, _ := run(t, "", "--help")
	for _, text := range []string{short, full} {
		for _, c := range commands {
			if !strings.Contains(text, "\n  "+c.name+" ") {
				t.Errorf("%s is missing from %.60q", c.name, text)
			}
		}
		if i, j := strings.Index(text, groupExecute), strings.Index(text, "test plan  "); i < 0 || j < i {
			t.Error("commands that run code must sit under their warning")
		}
	}
	if len(short) >= len(full) {
		t.Error("the overview should be shorter than the full help")
	}
}

// A guess is only ever printed. The suite in the working directory would pass,
// so running any guess would exit 0 or write a report.
func TestTyposNameTheClosestCommandAndRunNothing(t *testing.T) {
	t.Chdir("../../examples/names")
	for _, tt := range []struct {
		cmd, problem, hint string
	}{
		{"lnit", `unknown command "lnit"`, "tftest lint?"},
		{"LINT", `unknown command "LINT"`, "tftest lint?"},
		{"covrage", "unknown command", "tftest coverage?"},
		{"test inptus", `unknown command "test inptus"`, "tftest test inputs?"},
		{"test pln", "unknown command", "tftest test plan?"},
		{"inputs", "unknown command", "tftest test inputs?"},
		{"plan", "unknown command", "tftest test plan?"},
		{"tset inputs", "unknown command", "tftest test?"},
		{"--hlep", "unknown command", "tftest --help?"},
		{"help lnit", "unknown command", "tftest lint?"},
		{"deploy", "unknown command", "tftest --help to see every command"},
		{"test", "needs a subcommand: inputs, plan or go", "help test"},
		{"test deploy", "unknown command", "help test"},
		{"lint --fromat json", "unknown flag: --fromat", "--format?"},
		{"lint -format json", "unknown shorthand flag", "--format?"},
		{"lint --colour never", "unknown flag", "--color?"},
		{"lint --run TestX", "unknown flag", "--run works with test go"},
		{"lint --frobnicate", "unknown flag", "help lint"},
		{"lint --format jsno", `does not accept "jsno"`, "--format json?"},
		{"lint --format=", "--format", "help lint"},
		{"lint --format", "--format needs a value", "json"},
		{"lint --color sometimes", "use auto, always or never", "help lint"},
		{"property --min x", `--min does not accept "x"`, "--min N"},
		{"property --seed -1", "--seed does not accept", "0 or more"},
		{"property --var name --min 1", "requires --var NAME, --min N and --max N", "Example:"},
		{"lint a b", "at most one PATH", "help lint"},
		{"--format json lint", "unknown command", "command first"},
		{"variables.tf", "unknown command", "command before the path"},
		{"version --foo", "unknown flag", "help version"},
		{"completion", "bash, zsh or fish", "help completion"},
		{"completion bsh", "does not support", "completion bash?"},
		{"skills instal", "expected skills install", "skills install?"},
		{"skills install --agnet x", "unknown flag", "--agent?"},
		{"report --formt json", "unknown flag", "--format?"},
	} {
		t.Run(tt.cmd, func(t *testing.T) {
			code, out, stderr := run(t, "", strings.Fields(tt.cmd)...)
			if code != 1 || out != "" || !strings.HasPrefix(stderr, "tftest: ") || !strings.Contains(stderr, tt.problem) || !strings.Contains(stderr, tt.hint) {
				t.Fatalf("exit %d, stdout %q, stderr %q", code, out, stderr)
			}
		})
	}
}

func TestClosestStaysQuietWhenNothingIsNear(t *testing.T) {
	names := []string{"lint", "inspect", "mutate"}
	for typed, want := range map[string]string{"lint": "lint", "lnt": "lint", "inpsect": "inspect", "l": "", "": "", "apply": "", "line up": "", strings.Repeat("lint", 5000): ""} {
		if got := closest(typed, names); got != want {
			t.Errorf("closest(%.20q) = %q, want %q", typed, got, want)
		}
	}
}

func TestErrorsNeverCarryControlCharacters(t *testing.T) {
	for _, hostile := range []string{"\x1b[2J", "a\u202egnp", "a\u2066b", "a\u200bb"} {
		for _, args := range [][]string{{hostile}, {"lint", "--" + hostile}, {"lint", "--format", hostile}, {"generate", hostile}, {"report", hostile}} {
			if code, _, stderr := run(t, "", args...); code != 1 || strings.ContainsFunc(strings.ReplaceAll(stderr, "\n", ""), terminal.Unsafe) {
				t.Errorf("%q: exit %d, %q", args, code, stderr)
			}
		}
	}
}

// report must read every JSON report that TFTest writes, and then say the same as
// the command itself.
func TestReportReadsBackAHostileName(t *testing.T) {
	const hostile = "mod\u202egnp"
	t.Chdir(t.TempDir())
	put(t, "tree/"+hostile+"/main.tf", "variable \"a\" {\n  default = 1\n  validation {\n    condition     = var.a > 1\n    error_message = \"m\"\n  }\n}\n")
	for _, path := range []string{"tree/" + hostile, "tree/..."} {
		_, doc, _ := run(t, "", "lint", path, "--format", "json")
		if !strings.Contains(doc, "\u202e") {
			t.Fatalf("%q: the document does not hold the name: %s", path, doc)
		}
		for _, format := range []string{"text", "pretty", "json", "junit", "sarif"} {
			_, direct, _ := run(t, "", "lint", path, "--format", format)
			code, out, stderr := run(t, doc, "report", "--format", format)
			if code != 1 || stderr != "" {
				t.Errorf("%q as %s: exit %d, %q", path, format, code, stderr)
			}
			switch format {
			case formatPretty: // names the command, so it cannot be the same
				if strings.ContainsFunc(strings.ReplaceAll(out, "\n", ""), terminal.Unsafe) || !strings.Contains(out, "mod\uFFFDgnp/main.tf") {
					t.Errorf("%q as pretty: %q", path, out)
				}
			case formatText: // a tree adds its notes below the report
				if !strings.HasPrefix(direct, out) || strings.Contains(out, "\u202e") || !strings.Contains(out, "mod\uFFFDgnp/main.tf") {
					t.Errorf("%q as text: got %q, want %q", path, out, direct)
				}
			default:
				if out != direct {
					t.Errorf("%q as %s: got %q, want %q", path, format, out, direct)
				}
			}
		}
	}
}

// A directory can be named so that it reads as another. Everything a person reads
// shows a mark instead; the formats for programs keep the name.
func TestHostileNamesInEveryFormat(t *testing.T) {
	const hostile = "mod\u202egnp"
	t.Chdir(t.TempDir())
	put(t, "tree/"+hostile+"/main.tf", "variable \"a\" {\n  default = 1\n  validation {\n    condition     = var.a > 1\n    error_message = \"m\"\n  }\n}\n",
		"tree/bare"+hostile+"/main.tf", "output \"a\" {\n  value = 1\n}\n")
	for _, tt := range []struct {
		command, path string
		holdsName     []string // formats for programs whose document names the directory
	}{
		{"lint", "tree/...", []string{"json", "junit", "sarif"}},
		{"lint", "tree/" + hostile, []string{"json", "sarif"}},
		{"lint", "tree/" + hostile + "/gone/...", []string{"json", "junit", "sarif"}},
		{"coverage", "tree/...", nil}, // only its notes name directories
	} {
		args := []string{tt.command, tt.path}
		for _, format := range []string{"text", "pretty"} {
			_, out, stderr := run(t, "", append(args, "--format", format)...)
			if all := strings.ReplaceAll(out+stderr, "\n", ""); strings.ContainsFunc(all, terminal.Unsafe) || !strings.Contains(all, "\uFFFD") {
				t.Errorf("%q as %s: %q", args, format, all)
			}
		}
		for _, format := range []string{"json", "junit", "sarif"} {
			_, out, stderr := run(t, "", append(args, "--format", format)...)
			kept := strings.Contains(out, "\u202e") || strings.Contains(out, "%E2%80%AE")
			if kept != slices.Contains(tt.holdsName, format) || strings.Contains(out, "\uFFFD") {
				t.Errorf("%q as %s lost the name: %q", args, format, out)
			}
			if strings.ContainsFunc(strings.ReplaceAll(stderr, "\n", ""), terminal.Unsafe) {
				t.Errorf("%q as %s: stderr %q", args, format, stderr)
			}
		}
	}
	// Known failures take another path through the report.
	if code, _, stderr := run(t, "", "lint", "tree/...", "--write-baseline", "b.json"); code != 1 {
		t.Fatal(stderr)
	}
	if code, out, _ := run(t, "", "lint", "tree/...", "--baseline", "b.json", "--format", "text"); code != 0 || strings.Contains(out, "\u202e") {
		t.Errorf("exit %d: %q", code, out)
	}
}

func TestSuiteFromStdin(t *testing.T) {
	t.Chdir("../../examples")
	suite, err := os.ReadFile("wrong.yaml")
	if err != nil {
		t.Fatal(err)
	}
	for _, cmd := range []string{"test inputs", "coverage", "mutate", "compare --against tighter", "generate"} {
		args := strings.Fields(cmd)
		wantCode, wantOut, wantErr := run(t, "", append(args, "--suite", "wrong.yaml")...)
		code, out, stderr := run(t, string(suite), append(args, "--suite", "-")...)
		if code != wantCode || out != wantOut || stderr != wantErr {
			t.Errorf("%s: exit %d, want %d\n%s%s", cmd, code, wantCode, out, stderr)
		}
	}
	// The module is relative to the working directory, so moving breaks it.
	t.Chdir(t.TempDir())
	if code, out, _ := run(t, string(suite), "test", "inputs", "--suite", "-"); code != 1 || !strings.Contains(out, "Cannot read module") {
		t.Errorf("exit %d: %s", code, out)
	}
	if code, out, _ := run(t, "secret: [", "test", "inputs", "--suite", "-"); code != 1 || !strings.Contains(out, "<stdin>") || strings.Contains(out, "secret") {
		t.Errorf("exit %d: %s", code, out)
	}
}

func TestReportKeepsBytesAndExitCode(t *testing.T) {
	t.Chdir("../../examples")
	for _, cmd := range []string{"lint names", "lint broken", "lint unknown", "coverage --suite incomplete.yaml", "lint -"} {
		_, doc, _ := run(t, "", append(strings.Fields(cmd), "--format", "json")...)
		file := filepath.Join(t.TempDir(), "report.json")
		if err := os.WriteFile(file, []byte(doc), 0o600); err != nil {
			t.Fatal(err)
		}
		for _, format := range []string{"text", "json", "junit", "sarif"} {
			wantCode, want, _ := run(t, "", append(strings.Fields(cmd), "--format", format)...)
			for _, args := range [][]string{{"report"}, {"report", "-"}, {"report", file}} {
				code, out, stderr := run(t, doc, append(args, "--format", format)...)
				if code != wantCode || out != want || stderr != "" {
					t.Errorf("%s | %v --format %s: exit %d, want %d; %s", cmd, args, format, code, wantCode, stderr)
				}
			}
		}
	}
}

func TestReportNeverPassesOnDoubt(t *testing.T) {
	_, good, _ := run(t, "", "lint", "../../examples/names", "--format", "json")
	if code, _, stderr := run(t, good, "report"); code != 0 {
		t.Fatalf("control: exit %d, %s", code, stderr)
	}
	for name, doc := range map[string]string{
		"empty": "", "object": "{}", "status": strings.Replace(good, "PASS", "SKIPPED", 1), "trailing": good + good,
	} {
		if code, out, stderr := run(t, doc, "report"); code != 1 || out != "" || !strings.Contains(stderr, "invalid report") {
			t.Errorf("%s: exit %d, stdout %q, stderr %q", name, code, out, stderr)
		}
	}
	if code, out, _ := run(t, `{"results":[]}`, "report"); code != 2 || !strings.Contains(out, "outcome unknown") {
		t.Errorf("no evidence: exit %d, %q", code, out)
	}
	if code, out, _ := run(t, "", "report", "missing.json"); code != 1 || out != "" {
		t.Errorf("missing file: exit %d, %q", code, out)
	}
}

type brokenWriter struct{}

func (brokenWriter) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func TestFailedOutputIsNotSuccess(t *testing.T) {
	t.Chdir("../../examples")
	for _, cmd := range []string{"", "--help", "version", "completion bash", "lint names", "lint names --format pretty", "generate names", "skills --help"} {
		var stderr bytes.Buffer
		if code := Run(t.Context(), strings.Fields(cmd), strings.NewReader(""), brokenWriter{}, &stderr); code != 1 || stderr.Len() == 0 {
			t.Errorf("%q: exit %d, stderr %q", cmd, code, &stderr)
		}
	}
}

func TestEveryTableFlagIsParsed(t *testing.T) {
	for _, c := range commands {
		var q request
		fs := pflag.NewFlagSet(c.name, pflag.ContinueOnError)
		for _, f := range c.flags {
			f.bind(fs, &q, f.name)
			if fs.Lookup(f.name) == nil {
				t.Errorf("%s: --%s binds another name", c.name, f.name)
			}
		}
	}
}
