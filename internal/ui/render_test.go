package ui

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"unicode"

	"github.com/Excoriate/tftest/pkg/diagnostic"
	"github.com/hashicorp/hcl/v2"
	"github.com/stretchr/testify/require"
)

var update = flag.Bool("update", false, "rewrite the golden files")

const moduleFile = "names/variables.tf"

const module = `variable "name" {
  type = string
  validation {
    condition     = length(var.name) >= 3 && length(var.name) <= 8
    error_message = "Use 3 to 8 characters."
  }
  validation {
    condition     = can(regex(local.pattern, var.name))
    error_message = "Use lowercase letters."
  }
}
`

func readModule(name string) ([]byte, error) {
	if name != moduleFile {
		return nil, os.ErrNotExist
	}
	return []byte(module), nil
}

// at locates text in the module the way the HCL parser would.
func at(text string) hcl.Range {
	start := strings.Index(module, text)
	line := strings.Count(module[:start], "\n") + 1
	column := start - strings.LastIndex(module[:start], "\n")
	return hcl.Range{
		Filename: moduleFile,
		Start:    hcl.Pos{Line: line, Column: column, Byte: start},
		End:      hcl.Pos{Line: line, Column: column + len(text), Byte: start + len(text)},
	}
}

func passes(n int) []diagnostic.Result {
	out := make([]diagnostic.Result, n)
	for i := range out {
		out[i] = diagnostic.New(diagnostic.Pass, "match", fmt.Sprintf("name case %d accept", i+1), "as expected", at(`variable "name"`))
	}
	return out
}

type scenario struct {
	name, command string
	results       []diagnostic.Result
}

func scenarios() []scenario {
	limits := at("length(var.name) >= 3 && length(var.name) <= 8")
	survived := []diagnostic.Result{
		diagnostic.New(diagnostic.Pass, "mutation", "name rule 1 disabled", "killed by suite case 3", limits),
		diagnostic.New(diagnostic.Fail, "mutation", "name rule 1 edge 1", "survived; add a distinguishing case", limits),
		diagnostic.New(diagnostic.Fail, "mutation", "name rule 1 edge 2", "survived; add a distinguishing case", limits),
		diagnostic.New(diagnostic.Fail, "mutation", "name rule 2 disabled", "survived; add a distinguishing case", at("can(regex(local.pattern, var.name))")),
	}
	badPattern := diagnostic.New(diagnostic.Error, "pattern", "name", "Regex pattern must be a string", at("local.pattern"))
	undecided := diagnostic.New(diagnostic.Unknown, "expression", "name case 7 reject", "Validation could not be determined", at("validation {"))
	mismatch := diagnostic.New(diagnostic.Fail, "mismatch", "name case 101 accept", "rejected; expected acceptance", at(`variable "name"`))

	many := passes(200)
	many[100] = mismatch
	return []scenario{
		{"pass", "test inputs", passes(5)},
		{"fail", "mutate", survived},
		{"error", "lint", []diagnostic.Result{badPattern}},
		{"unknown", "test inputs", []diagnostic.Result{undecided}},
		{"empty", "lint", nil},
		{"mixed", "test inputs", append(passes(3), undecided, badPattern, mismatch)},
		{"many", "test inputs", many},
	}
}

func render(t *testing.T, command string, rs []diagnostic.Result, opt Options) string {
	t.Helper()
	var b bytes.Buffer
	require.NoError(t, Render(&b, command, rs, opt))
	return b.String()
}

func TestGolden(t *testing.T) {
	for _, s := range scenarios() {
		for _, width := range []int{40, 80} {
			for _, color := range []bool{false, true} {
				name := fmt.Sprintf("%s-%d", s.name, width)
				if color {
					name += "-color"
				}
				t.Run(name, func(t *testing.T) {
					got := render(t, s.command, s.results, Options{Color: color, Width: width, Source: readModule})
					file := filepath.Join("testdata", name+".golden")
					if *update {
						require.NoError(t, os.MkdirAll("testdata", 0o755))
						require.NoError(t, os.WriteFile(file, []byte(got), 0o644))
					}
					want, err := os.ReadFile(file)
					require.NoError(t, err)
					require.Equal(t, string(want), got)
				})
			}
		}
	}
}

var sgr = regexp.MustCompile("\x1b\\[[0-9;]*m")

func TestColorOnlyAddsEmphasis(t *testing.T) {
	for _, s := range scenarios() {
		for _, width := range []int{0, 40, 80, 200} {
			plain := render(t, s.command, s.results, Options{Width: width, Source: readModule})
			colored := render(t, s.command, s.results, Options{Color: true, Width: width, Source: readModule})
			require.NotContains(t, plain, "\x1b", s.name)
			require.Contains(t, colored, "\x1b[", s.name)
			require.Equal(t, plain, sgr.ReplaceAllString(colored, ""), s.name)
		}
	}
}

// A module, a suite path or a filtered JSON report can carry terminal escapes.
func TestHostileTextCannotReachTheTerminal(t *testing.T) {
	const hostile = "a\x1b]0;owned\a\x1b[2J\u009b31m\u202eb\x7f\r\xffc"
	r := hcl.Range{Filename: hostile, Start: hcl.Pos{Line: 1, Column: 1}, End: hcl.Pos{Line: 1, Column: 9}}
	source := func(string) ([]byte, error) { return []byte("x = \"" + hostile + "\" # more\n"), nil }
	for _, status := range []diagnostic.Status{diagnostic.Pass, diagnostic.Fail, diagnostic.Error, diagnostic.Unknown, hostile} {
		for _, command := range []string{"lint", inspect, hostile} {
			rs := []diagnostic.Result{diagnostic.New(status, hostile, hostile+" "+hostile, hostile, r)}
			got := render(t, command, rs, Options{Source: source})
			for _, c := range got {
				if c != '\n' && unicode.In(c, unicode.Cc, unicode.Cf) {
					t.Fatalf("status %q, command %q: control character %U in output:\n%q", status, command, c, got)
				}
			}
			require.Contains(t, got, "\uFFFD", "a removed control must leave a visible mark")

			colored := render(t, command, rs, Options{Color: true, Source: source})
			require.Equal(t, got, sgr.ReplaceAllString(colored, ""))
		}
	}
}

func TestUnknownNeverReadsAsSuccess(t *testing.T) {
	unknown := diagnostic.New(diagnostic.Unknown, "expression", "name case 1 reject", "Validation could not be determined", hcl.Range{})
	unrecognized := unknown
	unrecognized.Status = "pass" // only the exact PASS counts
	for name, rs := range map[string][]diagnostic.Result{
		"empty":        nil,
		"only unknown": {unknown},
		"unrecognized": {unrecognized},
		"among passes": append(passes(199), unknown),
	} {
		t.Run(name, func(t *testing.T) {
			got := render(t, "test inputs", rs, Options{})
			require.Contains(t, got, "UNKNOWN  test inputs: ")
			require.Contains(t, got, "not a pass")
			require.NotRegexp(t, `(?m)^PASS`, got)

			colored := render(t, "test inputs", rs, Options{Color: true})
			require.Regexp(t, "(?m)^\x1b\\[1;33mUNKNOWN +\x1b\\[0m\x1b\\[1mtest inputs: ", colored, "the verdict must not be green")
		})
	}
}

func TestVerdictNamesTheWorstOutcome(t *testing.T) {
	result := func(s diagnostic.Status) diagnostic.Result {
		return diagnostic.New(s, "x", "name", "message", hcl.Range{})
	}
	pass, fail, failure, unknown := result(diagnostic.Pass), result(diagnostic.Fail), result(diagnostic.Error), result(diagnostic.Unknown)
	for want, rs := range map[string][]diagnostic.Result{
		"PASS     lint: 1 passed":                                {pass},
		"UNKNOWN  lint: 1 unknown, 1 passed":                     {unknown, pass},
		"ERROR    lint: 1 error, 1 unknown, 1 passed":            {pass, failure, unknown},
		"FAIL     lint: 1 failed, 2 errors, 1 unknown, 1 passed": {failure, unknown, fail, pass, failure},
	} {
		got := render(t, "lint", rs, Options{})
		require.True(t, strings.HasSuffix(got, "\n"+want+"\n"), got)
	}
}

func TestVerdictIsAtBothEndsOnlyWhenTheScreenIsTooSmall(t *testing.T) {
	one := func(n int) []diagnostic.Result {
		out := make([]diagnostic.Result, n)
		for i := range out {
			out[i] = diagnostic.New(diagnostic.Fail, "coverage", fmt.Sprintf("name rule %d positive", i+1), "witness missing", hcl.Range{})
		}
		return out
	}
	for given, height := range map[int]int{0: defaultHeight, 12: 12, 36: 36} {
		seen := map[int]bool{}
		for n := 1; n < 40; n++ {
			got := render(t, coverage, one(n), Options{Height: given, Notes: []string{"A note."}})
			verdict := fmt.Sprintf("FAIL     coverage: %d failed\n", n)
			times := strings.Count(got, verdict)
			seen[times] = true
			require.True(t, strings.HasSuffix(got, "\n"+verdict), got)
			require.Equal(t, 1, strings.Count(got, "A note.\n"))
			require.NotContains(t, got, "\n\n\n")
			if times == 1 {
				require.Less(t, strings.Count(got, "\n"), height)
			} else {
				require.True(t, strings.HasPrefix(got, verdict), got)
				require.GreaterOrEqual(t, strings.Count(got, "\n"), height)
			}
		}
		require.Equal(t, map[int]bool{1: true, 2: true}, seen, "height %d", given)
	}
}

func TestPassesDoNotBuryAFailure(t *testing.T) {
	many := scenarios()[6]
	got := render(t, many.command, many.results, Options{Source: readModule})
	require.Less(t, strings.Index(got, "FAIL     name case 101 accept"), strings.Index(got, "Passed (199)"))
	require.LessOrEqual(t, strings.Count(got, "\n"), defaultHeight, "200 results must fit one screen")

	// Many inputs are bounded too, and what is hidden is counted.
	rs := []diagnostic.Result{many.results[100]}
	for i := range 200 {
		rs = append(rs, diagnostic.New(diagnostic.Pass, "match", fmt.Sprintf("input%d default", i), "as expected", hcl.Range{}))
	}
	for _, command := range []string{"lint", boundaries} {
		got = render(t, command, rs, Options{Source: readModule})
		require.Contains(t, got, "+190 more", command)
		require.Less(t, strings.Count(got, "\n"), 35, command)
	}
}

func TestLongOutputEndsWithTheVerdict(t *testing.T) {
	var rs []diagnostic.Result
	for i := range 50 {
		rs = append(rs, diagnostic.New(diagnostic.Fail, "mismatch", fmt.Sprintf("name case %d accept", i+1), "rejected; expected acceptance", at(`variable "name"`)))
	}
	got := render(t, "test inputs", rs, Options{Source: readModule})
	require.True(t, strings.HasSuffix(got, "\n\nFAIL     test inputs: 50 failed\n"), got)
	for _, r := range rs {
		require.Contains(t, got, "FAIL     "+r.Subject+"\n", "grouping must keep every subject")
	}
	require.Equal(t, 1, strings.Count(got, `1 | variable "name"`), "one shared location is shown once")
}

func TestObservationsKeepTheirMessages(t *testing.T) {
	rs := []diagnostic.Result{
		diagnostic.New(diagnostic.Pass, "variable", "name", "string; required; validations: 2", hcl.Range{}),
		diagnostic.New(diagnostic.Pass, "output", "name", "Output declared", hcl.Range{}),
	}
	got := render(t, inspect, rs, Options{})
	require.Contains(t, got, "  variable name  string; required; validations: 2\n")
	require.Contains(t, got, "  output   name  Output declared\n")
}

func TestLinesFitTheTerminal(t *testing.T) {
	all := scenarios()
	long := strings.Repeat("名前", 60)
	r := hcl.Range{Filename: moduleFile, Start: hcl.Pos{Line: 4, Column: 21}, End: hcl.Pos{Line: 4, Column: 30}}
	for _, command := range []string{inspect, "lint"} {
		for _, status := range []diagnostic.Status{diagnostic.Pass, diagnostic.Fail} {
			all = append(all, scenario{"wide", command, []diagnostic.Result{
				diagnostic.New(status, "match", long, long+" "+long, r),
				diagnostic.New(status, "match", "a "+long, long, r),
			}})
		}
	}
	for _, s := range all {
		for _, width := range []int{20, 40, 80, 200} {
			got := render(t, s.command, s.results, Options{Width: width, Source: readModule})
			for line := range strings.Lines(got) {
				line = strings.TrimSuffix(line, "\n")
				text := strings.TrimSpace(line)
				if strings.HasPrefix(text, "tftest ") || strings.HasPrefix(text, moduleFile) {
					continue // copied or clicked, so never broken
				}
				require.LessOrEqual(t, cells(line), width, "%s at %d: %q", s.name, width, line)
			}
		}
	}
}

func TestCaretPointsAtTheProblem(t *testing.T) {
	long := strings.Repeat("a", 100) + " BAD " + strings.Repeat("z", 100)
	tests := map[string]struct {
		source     string
		start, end hcl.Pos
		want       string
	}{
		"ascii": {"x = BAD\n", hcl.Pos{Line: 1, Column: 5, Byte: 4}, hcl.Pos{Line: 1, Column: 8, Byte: 7},
			"1 | x = BAD\n  |     ^~~\n"},
		"second line": {"one\n  BAD\n", hcl.Pos{Line: 2, Column: 3, Byte: 6}, hcl.Pos{Line: 2, Column: 6, Byte: 9},
			"2 | BAD\n  | ^~~\n"},
		"wide characters": {"x = \"名前\" BAD\n", hcl.Pos{Line: 1, Column: 10, Byte: 13}, hcl.Pos{Line: 1, Column: 13, Byte: 16},
			"1 | x = \"名前\" BAD\n  |            ^~~\n"},
		"wide target": {"x 名前\n", hcl.Pos{Line: 1, Column: 3, Byte: 2}, hcl.Pos{Line: 1, Column: 5, Byte: 8},
			"1 | x 名前\n  |   ^~~~\n"},
		"combining mark": {"e\u0301 BAD\n", hcl.Pos{Line: 1, Column: 3, Byte: 4}, hcl.Pos{Line: 1, Column: 6, Byte: 7},
			"1 | e\u0301 BAD\n  |   ^~~\n"},
		"tab": {"x\tBAD\n", hcl.Pos{Line: 1, Column: 3, Byte: 2}, hcl.Pos{Line: 1, Column: 6, Byte: 5},
			"1 | x   BAD\n  |     ^~~\n"},
		"no byte offsets": {"one\n名 BAD\n", hcl.Pos{Line: 2, Column: 3}, hcl.Pos{Line: 2, Column: 6},
			"2 | 名 BAD\n  |    ^~~\n"},
		"no byte offsets on line one": {"x = BAD\n", hcl.Pos{Line: 1, Column: 5}, hcl.Pos{Line: 1, Column: 8},
			"1 | x = BAD\n  |     ^~~\n"},
		"after the last character": {"x =\r\n", hcl.Pos{Line: 1, Column: 4, Byte: 3}, hcl.Pos{Line: 1, Column: 4, Byte: 3},
			"1 | x =\n  |    ^\n"},
		"several lines": {"x = [\n1]\n", hcl.Pos{Line: 1, Column: 5, Byte: 4}, hcl.Pos{Line: 2, Column: 3, Byte: 8},
			"1 | x = [\n  |     ^\n"},
		"long line": {long, hcl.Pos{Line: 1, Column: 102, Byte: 101}, hcl.Pos{Line: 1, Column: 105, Byte: 104},
			"1 | ...aaaaa BAD zzzzzzzzzzz...\n  |          ^~~\n"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			line, start, ok := sourceLine([]byte(tt.source), tt.start.Line)
			require.True(t, ok)
			from, to := lineOffset(line, start, tt.start), len(line)
			if tt.end.Line == tt.start.Line {
				to = lineOffset(line, start, tt.end)
			}
			code, marks := excerpt(line, from, to, 27)
			require.Equal(t, tt.want, fmt.Sprintf("%d | %s\n  | %s\n", tt.start.Line, code, marks))
		})
	}
}

func TestSourceIsOptional(t *testing.T) {
	r := scenarios()[3].results[0]
	stale := r
	stale.Range.Start.Line, stale.Range.End.Line = 900, 900
	reads := 0
	count := func(name string) ([]byte, error) { reads++; return readModule(name) }
	for name, tt := range map[string]struct {
		result diagnostic.Result
		source func(string) ([]byte, error)
	}{
		"nil":        {r, nil},
		"unreadable": {r, func(string) ([]byte, error) { return nil, os.ErrPermission }},
		"stale line": {stale, readModule},
		"cut file":   {stale, func(string) ([]byte, error) { return []byte("a\nb"), nil }},
	} {
		got := render(t, "lint", []diagnostic.Result{tt.result}, Options{Source: tt.source})
		require.Contains(t, got, moduleFile+":", name)
		require.NotContains(t, got, " | ", name)
	}
	other := r
	other.Message = "another cause"
	render(t, "lint", []diagnostic.Result{r, other}, Options{Source: count})
	require.Equal(t, 1, reads)
}

func TestHintsNeverRunTerraformOrGo(t *testing.T) {
	offline := regexp.MustCompile(`^tftest (inspect|lint|boundaries|coverage|test inputs|generate|suggest|init) (PATH|names)( --older-engines)?$|^tftest help( .+)?$|^tftest release OLD_DIR --against names( --cases)?$`)
	commands := []string{"", "lint", inspect, boundaries, "property", inputs, coverage, mutate, compare, computed, release, plan, verify, "test go", "report"}
	codes := map[string]bool{"something new": true, "go": true, "timeout": true}
	for k := range hints {
		codes[k.code] = true
	}
	for _, command := range commands {
		for code := range codes {
			for _, status := range []diagnostic.Status{diagnostic.Fail, diagnostic.Error, diagnostic.Unknown} {
				r := diagnostic.New(status, code, "name", "message", at("validation {"))
				got := render(t, command, []diagnostic.Result{r}, Options{Width: 200})
				_, after, found := strings.Cut(got, "\nNext\n")
				require.True(t, found, "%s %s %s has no next step", command, status, code)
				step, _, _ := strings.Cut(after, "\n\n")
				lines := strings.Split(step, "\n")
				require.LessOrEqual(t, len(lines), 3, "%s %s %s: one step:\n%s", command, status, code, step)
				command, named := strings.CutPrefix(lines[len(lines)-1], "    ")
				if named {
					require.Regexp(t, offline, command)
				} else {
					require.NotContains(t, step, "tftest ", "a step without a command must not look like one")
				}
				require.Equal(t, named, strings.HasSuffix(lines[0], ":"), "a colon promises a command: %q", step)
			}
		}
	}
}

func TestHintsFitTheProblem(t *testing.T) {
	survivors := scenarios()[1]
	got := render(t, survivors.command, survivors.results, Options{Target: []string{"names"}})
	require.Equal(t, 1, strings.Count(got, "    tftest "), "one step for all of them")
	require.Contains(t, got, "tftest suggest names\n")
	require.NotContains(t, render(t, inputs, passes(3), Options{}), "Next")

	const pattern = "variable \"a\" {\n  validation {\n    condition = can(regex(\"^x\", var.a))\n    error_message = \"m\"\n  }\n}\nvariable \"b\" {\n  validation {\n    condition = var.b < 3\n    error_message = \"m\"\n  }\n}\n"
	source := func(string) ([]byte, error) { return []byte(pattern), nil }
	at := func(line int) hcl.Range {
		return hcl.Range{Filename: "new/a.tf", Start: hcl.Pos{Line: line, Column: 1}, End: hcl.Pos{Line: line, Column: 4}}
	}
	for _, tt := range []struct {
		command       string
		status        diagnostic.Status
		code, message string
		line          int
		want, not     string
	}{
		{inputs, diagnostic.Fail, mismatch, "m", 1, "Decide whether", "tftest boundaries"},
		{inputs, diagnostic.Fail, mismatch, "m", 7, "tftest boundaries new\n", ""},
		{mutate, diagnostic.Fail, mismatch, "m", 7, "tftest test inputs old\n", "boundaries"},
		{lint, diagnostic.Fail, mismatch, "m", 7, "tftest lint new\n", "boundaries"},
		{inputs, diagnostic.Error, "suite", "cannot read suite old/tftest.yaml", 0, "tftest init old\n", ""},
		{inputs, diagnostic.Error, "suite", "old/tftest.yaml: invalid contract suite: line 3: x", 0, "Correct the suite", "tftest init"},
		{plan, diagnostic.Error, "native_error", "Terraform needs a value. Add under given: l.", 0, "under given in the suite", "    tftest "},
		{plan, diagnostic.Error, "native_error", "Native plan could not be evaluated.", 0, "tftest test inputs old\n", ""},
		{verify, diagnostic.Unknown, "engine", "not run: Terraform needs a value. Add under given: l.", 1, "under given in the suite", "    tftest "},
		{verify, diagnostic.Unknown, "engine", "Possible cause: x. run tftest test inputs with --older-engines", 1, "tftest test inputs old --older-engines\n", ""},
		{verify, diagnostic.Error, "disagree", "m", 1, "tftest help verify\n", ""},
		{release, diagnostic.Fail, "break-rule", "m", 1, "tftest release old --against new --cases\n", ""},
		{release, diagnostic.Fail, "break-removed", "m", 1, "tell your callers", "--cases"},
		{release, diagnostic.Unknown, "unchecked", "m", 1, "Read these changes", "boundaries"},
		{release, diagnostic.Unknown, "unchecked", "m", 7, "tftest boundaries new\n", ""},
		{compare, diagnostic.Fail, "changed", "m", 1, "tftest release old --against new\n", "--cases"},
		{computed, diagnostic.Unknown, "no_case", "m", 1, "tftest init new\n", ""},
		{computed, diagnostic.Unknown, "undecided", "m", 1, "tftest help computed\n", ""},
		{coverage, diagnostic.Fail, "coverage", "m", 1, "tftest init new\n", ""},
		{lint, diagnostic.Error, "given", "Default of a is rejected by its own validation", 1, "Change that default", "under given"},
		{inputs, diagnostic.Error, "given", "Given value for a is rejected by its own validation", 1, "under given", "Change that default"},
	} {
		r := diagnostic.New(tt.status, tt.code, "s", tt.message, hcl.Range{})
		if tt.line > 0 {
			r.Range = at(tt.line)
		}
		got := render(t, tt.command, []diagnostic.Result{r}, Options{Target: []string{"old"}, Source: source})
		_, step, _ := strings.Cut(got, "Next\n")
		require.Contains(t, step, tt.want, "%s %s line %d", tt.command, tt.code, tt.line)
		if tt.not != "" {
			require.NotContains(t, step, tt.not, "%s %s line %d", tt.command, tt.code, tt.line)
		}
	}

	// The same kind of problem in two modules still gets one hint.
	first, second := scenarios()[2].results[0], scenarios()[2].results[0]
	second.Range.Filename = "other/variables.tf"
	got = render(t, "lint", []diagnostic.Result{first, second}, Options{})
	require.Contains(t, got, "tftest lint names\n")
	require.NotContains(t, got, "tftest lint other")

	// A directory is only offered when pasting it into a shell is harmless.
	for file, want := range map[string]string{
		"a/b.tf":         "tftest lint a\n",
		"b.tf":           "tftest lint .\n",
		"$(reboot)/b.tf": "tftest lint PATH\n",
		"a b/c.tf":       "tftest lint PATH\n",
		"-rf/c.tf":       "tftest lint PATH\n",
		"<stdin>":        "tftest lint PATH\n",
	} {
		r := diagnostic.New(diagnostic.Error, "pattern", "name", "message", hcl.Range{Filename: file, Start: hcl.Pos{Line: 1, Column: 1}})
		require.Contains(t, render(t, "lint", []diagnostic.Result{r}, Options{}), want, file)
	}
}

func TestSuggestedCommandsRepeatTheTarget(t *testing.T) {
	survived := diagnostic.New(diagnostic.Fail, mutation, "name rule 1 disabled", "survived", at("validation {")) // suggest
	undecided := diagnostic.New(diagnostic.Unknown, "expression", "name", "message", at("validation {"))          // generate
	nothing := diagnostic.New(diagnostic.Unknown, "empty", "lint", "message", hcl.Range{})                        // inspect
	for _, tt := range []struct {
		command string
		result  diagnostic.Result
		target  []string
		want    string
	}{
		{"mutate", survived, nil, "suggest PATH"},
		{"mutate", survived, []string{"names"}, "suggest names"},
		{"mutate", survived, []string{"."}, "suggest ."},
		{"mutate", survived, []string{"--suite", "a/weak.yaml"}, "suggest --suite a/weak.yaml"},
		{"mutate", survived, []string{"--suite", "my suite.yaml"}, "suggest --suite 'my suite.yaml'"},
		{"mutate", survived, []string{"$(reboot);`x`"}, "suggest '$(reboot);`x`'"},
		{"mutate", survived, []string{"~/m"}, "suggest '~/m'"}, // the shell expanded any real tilde already
		{"mutate", survived, []string{"it's"}, "suggest PATH"},
		{"mutate", survived, []string{`a\b c`}, "suggest PATH"},
		{"mutate", survived, []string{"-rf"}, "suggest PATH"},
		{"mutate", survived, []string{"a\nreboot"}, "suggest PATH"},
		{"mutate", survived, []string{"a\x1b[2J"}, "suggest PATH"},
		{"mutate", survived, []string{"a\xff"}, "suggest PATH"},
		{"mutate", survived, []string{"mods/..."}, "suggest names"}, // takes one module: the one with the problem
		{"mutate", diagnostic.New(diagnostic.Unknown, mutation, "name", "m", at("validation {")), []string{"mods/..."}, "coverage mods/..."},
		{inputs, undecided, []string{"names"}, "generate names"},
		{inputs, undecided, []string{"mods/..."}, "generate names"},
		{"lint", undecided, []string{"names/main.tf"}, "generate PATH"},
		{"lint", nothing, []string{"names/main.tf"}, "inspect names/main.tf"},
		{"lint", nothing, []string{"..."}, "inspect PATH"},
		{coverage, nothing, []string{"--suite", "s.yaml"}, "inspect PATH"},
	} {
		got := render(t, tt.command, []diagnostic.Result{tt.result}, Options{Target: tt.target})
		require.Contains(t, got, "    tftest "+tt.want+"\n", "%s %q", tt.command, tt.target)
	}
}

func TestSecretLinesAreNotQuoted(t *testing.T) {
	const plain = "variable \"a\" {\n  default = \"hunter2\"\n}\n"
	secret := func(mark string) string { return strings.Replace(plain, "{\n", "{\n  sensitive = "+mark+"\n", 1) }
	for name, tt := range map[string]struct {
		source, code string
		line         int
		shown        bool
	}{
		"header":                   {plain, "mismatch", 1, true},
		"any default":              {plain, "mismatch", 2, false},
		"default result":           {plain, "default", 1, false},
		"sensitive header":         {secret("true"), "mismatch", 1, false},
		"not sensitive":            {secret("false"), "mismatch", 1, true},
		"undecided mark":           {secret("local.x"), "mismatch", 1, false},
		"ephemeral":                {strings.Replace(secret("true"), "sensitive", "ephemeral", 1), "mismatch", 1, false},
		"mark after the value":     {"variable \"a\" {\n  default = \"hunter2\"\n  sensitive = true\n}\n", "mismatch", 1, false},
		"beside a sensitive one":   {secret("true") + plain, "mismatch", 5, true},
		"local":                    {"locals {\n  a = [\n    \"hunter2\",\n  ]\n}\n", "duplicate", 3, false},
		"unparseable, sensitive":   {"variable \"a\" {\n  type = x\n  hunter2 =\n  sensitive = true\n}\n", "parse", 3, false},
		"unparseable, before":      {"variable \"a\" {\n  type = \n}\n" + plain, "parse", 2, true},
		"unparseable, after":       {plain + "variable {\n  a = \"hunter2\n", "parse", 5, false},
		"cut inside the variable":  {"variable \"a\" {\n  sensitive = true\n  default = \"hunter2", "parse", 3, false},
		"an output is not a value": {"output \"a\" {\n  sensitive = true\n  value = hunter2\n}\n", "duplicate", 3, true},
	} {
		r := diagnostic.New(diagnostic.Error, tt.code, "a", "message", hcl.Range{Filename: "a.tf", Start: hcl.Pos{Line: tt.line, Column: 1}, End: hcl.Pos{Line: tt.line, Column: 2}})
		got := render(t, "lint", []diagnostic.Result{r}, Options{Source: func(string) ([]byte, error) { return []byte(tt.source), nil }})
		require.Equal(t, tt.shown, strings.Contains(got, " | "), "%s:\n%s", name, got)
		require.Contains(t, got, fmt.Sprintf("a.tf:%d:1", tt.line), "the place is still named")
		if !tt.shown {
			require.NotContains(t, got, "hunter2", name)
		}
	}
}

func TestKnownFailuresAreNeitherPassedNorHidden(t *testing.T) {
	failure := diagnostic.New(diagnostic.Fail, "mismatch", "name case 9 accept", "rejected; expected acceptance", at(`variable "name"`))
	set := make([]diagnostic.Result, 12)
	for i := range set {
		set[i] = failure
	}
	for _, tt := range []struct {
		results []diagnostic.Result
		verdict string
	}{
		{nil, "KNOWN    test inputs: 12 known failures\n"},
		{passes(2), "KNOWN    test inputs: 12 known failures, 2 passed\n"},
		{append(passes(2), failure), "FAIL     test inputs: 1 failed, 12 known failures, 2 passed\n"},
		{scenarios()[3].results, "UNKNOWN  test inputs: 1 unknown, 12 known failures\n"},
	} {
		got := render(t, inputs, tt.results, Options{Known: set, Notes: []string{"Baseline: \x1b[2J"}})
		require.True(t, strings.HasSuffix(got, "\n"+tt.verdict), got)
		require.Contains(t, got, "Known (12)\n")
		require.Contains(t, got, "+2 more")
		require.Contains(t, got, "Baseline: \uFFFD[2J\n")
		require.NotContains(t, got, "Nothing was checked")
	}
}

type brokenWriter struct {
	n   int
	err error
}

func (w brokenWriter) Write([]byte) (int, error) { return w.n, w.err }

func TestWriteProblemsAreReported(t *testing.T) {
	closed := errors.New("closed")
	require.ErrorIs(t, Render(brokenWriter{err: closed}, "lint", passes(1), Options{}), closed)
	require.ErrorIs(t, Render(brokenWriter{n: 3}, "lint", passes(1), Options{}), io.ErrShortWrite)
}
