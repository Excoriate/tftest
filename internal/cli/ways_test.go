//go:build unix

package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Excoriate/tftest/internal/baseline"
	"github.com/Excoriate/tftest/internal/tui"
)

// way is one spelling of a run. Opens is written down from the layout and not
// computed: the places the run opens, each of which holds one failure.
type way struct {
	name, dir, line, file string
	opens                 []string
}

func ignoresCase(t *testing.T) bool {
	t.Helper()
	put(t, "case", "")
	_, err := os.Stat("CASE")
	return err == nil
}

// waysToRun lays out three modules that fail. Two of them share a suite.
func waysToRun(t *testing.T) (ways []way, fix func()) {
	t.Helper()
	t.Chdir(t.TempDir())
	for _, m := range []string{"m", "n", "o"} {
		put(t, "real/"+m+"/main.tf", variable(rule(atLeast3))+strings.Replace(defaulted, "= 3", "= 0", 1))
	}
	put(t, "real/m/tftest.yaml", badSuite, "real/m/other.yaml", badSuite, "real/shared.yaml", badSuite, "base/none", "")
	symlink(t, "other.yaml", "real/m/link.yaml")
	symlink(t, "../shared.yaml", "real/n/tftest.yaml")
	symlink(t, "../shared.yaml", "real/o/tftest.yaml")
	symlink(t, "real", "root")
	symlink(t, "real/m", "ml")
	symlink(t, "../../base/k", "real/n/k")
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	const m, n, o = "test inputs ../real/m/tftest.yaml", "test inputs ../real/n/tftest.yaml", "test inputs ../real/o/tftest.yaml"
	const lm, ln, lo = "lint ../real/m", "lint ../real/n", "lint ../real/o"
	ways = []way{
		{"real path", ".", "test inputs real/m", "base/k", []string{m}},
		{"linked baseline", ".", "test inputs real/m", "real/n/k", []string{m}},
		{"linked root", ".", "test inputs root/m", "base/k", []string{m}},
		{"linked module", ".", "test inputs ml", "./base/k", []string{m}},
		{"suite by name", ".", "test inputs --suite ml/tftest.yaml", "root/../base/k", []string{m}},
		{"another suite", ".", "test inputs --suite real/m/other.yaml", "base/k", []string{"test inputs ../real/m/other.yaml"}},
		{"linked suite", ".", "test inputs --suite real/m/link.yaml", "base/k", []string{"test inputs ../real/m/link.yaml"}},
		{"shared suite", ".", "test inputs real/n", "base/k", []string{n}},
		{"shared suite, linked baseline", "real/n", "test inputs", "k", []string{n}},
		{"shared suite, other module", ".", "test inputs root/o", "root/n/k", []string{o}},
		{"tree", ".", "test inputs real/...", "base/k", []string{m, n, o}},
		{"linked tree", ".", "test inputs root/...", "root/n/k", []string{m, n, o}},
		{"tree of one", ".", "test inputs ml/...", "base/k", []string{m}},
		{"dot", ".", "test inputs ./real/./m/", "base/../base/k", []string{m}},
		{"dot dot", ".", "test inputs real/n/../m", "base/k", []string{m}},
		{"parent of a link", ".", "test inputs ml/../m", "base/k", []string{m}},
		{"absolute", ".", "test inputs " + wd + "/ml", wd + "/real/n/k", []string{m}},
		{"in the module", "real/m", "test inputs", "../../base/k", []string{m}},
		{"in the linked module", "ml", "test inputs .", "../n/k", []string{m}},
		{"in another module", "real/n", "test inputs ../m", "k", []string{m}},
		{"another command", ".", "lint ml", "base/k", []string{lm}},
		{"another command, tree", ".", "lint root/...", "real/n/k", []string{lm, ln, lo}},
		{"one file", ".", "lint ml/../m/main.tf", "base/k", []string{"lint ../real/m/main.tf"}},
	}
	if ignoresCase(t) {
		ways = append(ways,
			way{"other case", ".", "test inputs REAL/M", "BASE/K", []string{m}},
			way{"other case, tree", ".", "test inputs Root/...", "REAL/N/K", []string{m, n, o}},
			way{"other case, suite", ".", "test inputs --suite ML/TFTEST.yaml", "base/k", []string{m}},
			way{"other case, inside", "REAL/M", "lint ../m", "../../Base/k", []string{lm}},
		)
	}
	return ways, func() {
		for _, dir := range []string{"m", "n", "o"} {
			put(t, wd+"/real/"+dir+"/main.tf", variable(rule(atLeast2))+defaulted)
		}
	}
}

func (w way) run(t *testing.T, root, flag string) (code int, out string) {
	t.Helper()
	t.Chdir(filepath.Join(root, w.dir))
	code, out, stderr := run(t, "", append(strings.Fields(w.line), flag, w.file)...)
	return code, out + stderr
}

func placesIn(t *testing.T, file string) []string {
	t.Helper()
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct{ Failures []baseline.Entry }
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	places := []string{}
	for _, e := range doc.Failures {
		places = append(places, e.Command+" "+e.Path)
	}
	slices.Sort(places)
	return places
}

// Every way to write a baseline against every way to read and to refresh it. A
// failure is known when the writer opened its place, new when it did not, and an
// entry of a place that the reader did not open is untouched and never stale.
// Writers that opened the same places must write the same bytes, so each file is
// read once for all of them.
func TestEveryWayToWriteAgainstEveryWayToRead(t *testing.T) {
	ways, fix := waysToRun(t)
	root, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	k := filepath.Join(root, "base/k")
	type file struct {
		data  []byte
		opens []string
		names string
	}
	var files []file
	reset := func(data []byte) {
		if err := os.WriteFile(k, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, w := range ways {
		reset(nil) // an empty file may be filled, also through a link
		if code, all := w.run(t, root, "--write-baseline"); code != 1 {
			t.Fatalf("%s: exit %d\n%s", w.name, code, all)
		}
		if got := placesIn(t, k); !slices.Equal(got, w.opens) {
			t.Fatalf("%s: recorded %q, want %q", w.name, got, w.opens)
		}
		data, _ := os.ReadFile(k)
		same := slices.IndexFunc(files, func(f file) bool { return slices.Equal(f.opens, w.opens) })
		if same < 0 {
			files = append(files, file{data, w.opens, w.name})
			continue
		}
		if string(data) != string(files[same].data) {
			t.Fatalf("%s and %s write different files", w.name, files[same].names)
		}
		files[same].names += ", " + w.name
	}
	each := func(try func(pair string, w file, r way, only []string)) {
		for _, w := range files {
			for _, r := range ways {
				reset(w.data)
				only := slices.DeleteFunc(slices.Clone(w.opens), func(p string) bool { return slices.Contains(r.opens, p) })
				try("("+w.names+") -> "+r.name, w, r, only)
			}
		}
	}
	each(func(pair string, w file, r way, only []string) {
		known := len(w.opens) - len(only)
		want := fmt.Sprintf("Baseline: %d known, %d new, 0 no longer found", known, len(r.opens)-known)
		exit := 0
		if known < len(r.opens) {
			exit = 1
		}
		if code, all := r.run(t, root, "--baseline"); code != exit || !strings.Contains(all, want) {
			t.Errorf("%s: exit %d, want %d and %s\n%s", pair, code, exit, want, all)
		}
		r.run(t, root, "--write-baseline")
		all := slices.Sorted(slices.Values(slices.Concat(only, r.opens)))
		if got := placesIn(t, k); !slices.Equal(got, all) {
			t.Errorf("%s: a refresh left %q, want %q", pair, got, all)
		}
	})
	fix()
	each(func(pair string, w file, r way, only []string) {
		want := fmt.Sprintf("Baseline: 0 known, 0 new, %d no longer found", len(w.opens)-len(only))
		if code, all := r.run(t, root, "--baseline"); code != 0 || !strings.Contains(all, want) {
			t.Errorf("%s, fixed: exit %d, want %s\n%s", pair, code, want, all)
		}
		r.run(t, root, "--write-baseline")
		if got := placesIn(t, k); !slices.Equal(got, only) {
			t.Errorf("%s, fixed: a refresh left %q, want %q", pair, got, only)
		}
	})
	t.Logf("%d ways to write, %d different files", len(ways), len(files))
}

// A tree finds only suites named tftest.yaml, so it knows nothing about another.
func TestATreeLeavesASuiteItNeverOpened(t *testing.T) {
	t.Chdir(t.TempDir())
	module(t, "m", goodSuite)
	put(t, "m/other.yaml", badSuite, "m/sub/main.tf", strings.Replace(defaulted, "= 3", "= 0", 1))
	record(t, 1, "test", "inputs", "--suite", "m/other.yaml")
	record(t, 1, "lint", "m/sub/main.tf")
	for _, command := range []string{"test inputs", "lint"} {
		tree := append(strings.Fields(command), "m/...")
		check(t, map[string]int{"test inputs": 0, "lint": 1}[command], "0 no longer found", tree...)
		record(t, map[string]int{"test inputs": 0, "lint": 1}[command], tree...)
	}
	check(t, 0, "1 known, 0 new", "test", "inputs", "--suite", "m/other.yaml")
	check(t, 0, "1 known, 0 new", "lint", "m/sub/main.tf")

	// What is gone cannot fail again. Only a run that looked there may say so.
	if err := os.Remove("m/other.yaml"); err != nil {
		t.Fatal(err)
	}
	module(t, "n", goodSuite)
	check(t, 0, "0 no longer found", "test", "inputs", "n/...")
	check(t, 0, "0 no longer found", "test", "inputs", "m")
	check(t, 0, "1 no longer found", "test", "inputs", "m/...")
	before := recorded(t)
	record(t, 0, "test", "inputs", "m/...")
	if n := recorded(t); n != before-1 {
		t.Errorf("%d entries, want %d", n, before-1)
	}
	// Git leaves a directory behind when it removes a module with ignored files.
	record(t, 1, "lint", "m/sub")
	if err := os.Rename("m/sub/main.tf", "m/sub/main.txt"); err != nil {
		t.Fatal(err)
	}
	check(t, 2, "2 no longer found", "lint", "m/...") // the module and its one file; nothing is left to check
}

// Nothing was seen there, so the entries say no less than before.
func TestARunKeepsTheEntriesOfASuiteItCannotRead(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can read everything")
	}
	for name, spoil := range map[string]func() error{
		"suite":     func() error { return os.Chmod("m/a/tftest.yaml", 0) },
		"directory": func() error { return os.Chmod("m/a", 0) },
		"broken":    func() error { return os.WriteFile("m/a/tftest.yaml", []byte("nope: ["), 0o600) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			module(t, "m/a", badSuite)
			module(t, "m/b", badSuite)
			record(t, 1, "test", "inputs", "m/...")
			if err := spoil(); err != nil {
				t.Fatal(err)
			}
			check(t, 1, "1 known, 0 new, 0 no longer found", "test", "inputs", "m/...")
			record(t, 1, "test", "inputs", "m/...")
			_ = os.Chmod("m/a", 0o700) //nolint:gosec // lets TempDir remove it
			if n := recorded(t); n != 2 {
				t.Errorf("%d entries, want 2", n)
			}
		})
	}
}

// A module that could not be loaded was not judged, so its entries stay. One that
// was judged and is undecided loses them on a refresh: UNKNOWN is never known.
func TestARunKeepsTheEntriesOfAModuleItCannotLoad(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can read everything")
	}
	file := func(name, text string) func() error {
		return func() error { return os.WriteFile(name, []byte(text), 0o600) }
	}
	bad := strings.Replace(defaulted, "= 3", "= 0", 1)
	for name, tt := range map[string]struct {
		spoil func() error
		code  int
		left  int
	}{
		"syntax":            {file("m/a/more.tf", "variable {"), 1, 2},
		"declared twice":    {file("m/a/more.tf", variable()), 1, 2},
		"unreadable":        {func() error { return os.Chmod("m/a/main.tf", 0) }, 1, 2},
		"an override":       {file("m/a/override.tf", ""), 1, 2},
		"undecided":         {file("m/a/main.tf", variable(rule("timestamp() != var.name"))+bad), 1, 1},
		"fixed":             {file("m/a/main.tf", variable(rule(atLeast2))+defaulted), 1, 1},
		"nothing was wrong": {func() error { return nil }, 1, 2},
	} {
		for _, command := range []string{"test inputs", "lint"} {
			if name == "undecided" && command == "lint" {
				continue // lint does not evaluate that rule
			}
			for _, path := range []string{"m/...", "m/a"} {
				t.Run(name+", "+command+" "+path, func(t *testing.T) {
					t.Chdir(t.TempDir())
					for _, dir := range []string{"m/a", "m/b"} {
						put(t, dir+"/main.tf", variable(rule(atLeast3))+bad, dir+"/tftest.yaml", badSuite)
					}
					record(t, 1, append(strings.Fields(command), "m/...")...)
					if err := tt.spoil(); err != nil {
						t.Fatal(err)
					}
					args := append(strings.Fields(command), path)
					stale := name == "fixed"
					_, out, _ := run(t, "", append(args, "--baseline", "known.json")...)
					if strings.Contains(out, " 1 no longer found") != stale || !strings.Contains(out, " 0 new") {
						t.Error(out)
					}
					_, out, _ = run(t, "", append(args, "--write-baseline", "known.json")...)
					if n := recorded(t); n != tt.left {
						t.Errorf("%d entries, want %d\n%s", n, tt.left, out)
					}
				})
			}
		}
	}
}

// A directory in the place of a suite is there and cannot be read. Without it the
// suite is gone.
func TestADirectoryInThePlaceOfASuiteKeepsItsEntries(t *testing.T) {
	t.Chdir(t.TempDir())
	module(t, "m/a", badSuite)
	module(t, "m/b", badSuite)
	tree := []string{"test", "inputs", "m/..."}
	record(t, 1, tree...)
	if err := errors.Join(os.Remove("m/a/tftest.yaml"), os.Mkdir("m/a/tftest.yaml", 0o700)); err != nil {
		t.Fatal(err)
	}
	check(t, 1, "1 known, 0 new, 0 no longer found", tree...)
	record(t, 1, tree...)
	if n := recorded(t); n != 2 {
		t.Errorf("%d entries, want 2", n)
	}
	if err := os.Remove("m/a/tftest.yaml"); err != nil {
		t.Fatal(err)
	}
	check(t, 0, "1 known, 0 new, 1 no longer found", tree...)
}

// A pipe has no place of its own, so its paths count from the working directory.
func TestABaselineFromAPipe(t *testing.T) {
	t.Chdir(t.TempDir())
	module(t, "m", badSuite)
	module(t, "n", badSuite)
	record(t, 1, "test", "inputs", "m")
	data, err := os.ReadFile("known.json")
	if err != nil {
		t.Fatal(err)
	}
	put(t, "sub/known.json", string(data))
	fifo(t, "sub/p")
	for _, tt := range []struct {
		dir, file string
		code      int
		want      string
	}{
		{"m", "sub/p", 0, "1 known, 0 new"},
		{"n", "sub/p", 1, "0 known, 1 new"},
		{"m", "sub/known.json", 1, "0 known, 1 new"}, // a file counts from its own place
	} {
		if tt.file == "sub/p" {
			go func() { _ = os.WriteFile("sub/p", data, 0o600) }()
		}
		if code, out, stderr := run(t, "", "test", "inputs", tt.dir, "--baseline", tt.file); code != tt.code || !strings.Contains(out, tt.want) {
			t.Errorf("%s with %s: exit %d, want %s\n%s%s", tt.dir, tt.file, code, tt.want, out, stderr)
		}
	}
}

// Two names of one file are two places, and a third spelling is neither.
func TestASpellingWithTwoMeaningsKnowsNothing(t *testing.T) {
	t.Chdir(t.TempDir())
	if !ignoresCase(t) {
		t.Skip("each spelling is its own file here")
	}
	module(t, "m", badSuite)
	if err := os.Link("m/tftest.yaml", "m/other.yaml"); err != nil {
		t.Skip(err)
	}
	record(t, 1, "test", "inputs", "--suite", "m/other.yaml")
	check(t, 1, "0 known, 1 new", "test", "inputs", "m")
	check(t, 1, "0 known, 1 new", "test", "inputs", "--suite", "m/TFTEST.yaml")
}

// creating ends once the new baseline is there, before the command has returned.
type creating struct{ replacing }

func (c *creating) Err() error {
	if _, err := os.Stat("known.json"); err == nil {
		c.ended = true
	}
	return c.replacing.Err()
}

func TestInterruptedCreationLeavesNoBaseline(t *testing.T) {
	t.Chdir(t.TempDir())
	module(t, "m", badSuite)
	args := []string{"test", "inputs", "m", "--write-baseline", "known.json"}
	var out, stderr strings.Builder
	code := Run(&creating{replacing{Context: t.Context()}}, args, nil, &out, &stderr)
	if _, err := os.Stat("known.json"); code != 1 || err == nil || !strings.Contains(stderr.String(), "interrupted") {
		t.Errorf("exit %d, %v\n%s%s", code, err, &out, &stderr)
	}
}

// The report is out before the file changes, so it cannot say that it did.
func TestAReportNeverClaimsAFailedSave(t *testing.T) {
	t.Chdir(t.TempDir())
	module(t, "m", badSuite)
	put(t, "known.json", `{"version":1,"failures":[]}`)
	var stderr strings.Builder
	report := ""
	edit := writer(func(b []byte) (int, error) {
		report += string(b)
		put(t, "known.json", "mine")
		return len(b), nil
	})
	code := Run(t.Context(), []string{"test", "inputs", "m", "--write-baseline", "known.json"}, nil, edit, &stderr)
	if data, _ := os.ReadFile("known.json"); code != 1 || string(data) != "mine" || !strings.Contains(stderr.String(), "nothing was recorded") {
		t.Errorf("exit %d, %s, %s", code, data, &stderr)
	}
	if strings.Contains(report, "recorded") || !strings.Contains(report, "Baseline: 1 to record in known.json") {
		t.Error(report)
	}
}

// Only - as it was typed is stdin. A path that leads to a file named - is a file.
func TestOnlyATypedDashIsStdin(t *testing.T) {
	links(t)
	put(t, "-", "variables: {name: {accept: [a]}}\n", "real/-/main.tf", "variable {")
	for line, want := range map[string]int{
		"test inputs --suite tests/../../-": 1, "test inputs --suite ./-": 1, "test inputs --suite -": 0,
		"lint tests/../-": 1, "coverage --suite tests/../../-": 1, "generate --suite tests/../../-": 0,
	} {
		code, out, stderr := run(t, okSuite, strings.Fields(line)...)
		if code != want {
			t.Errorf("%s: exit %d, want %d\n%s%s", line, code, want, out, stderr)
		}
	}
}

// What v0.1.1 did with a step that is not there.
func TestAMissingStepIsTakenBack(t *testing.T) {
	links(t)
	for module, want := range map[string]string{
		"tmp/..": "(main.tf:1:1)", "tmp/a/../..": "(main.tf:1:1)", "main.tf/..": "(main.tf:1:1)",
		"tests/tmp/../..": "(real/main.tf:1:1)", // v0.1.1 opened the wrong module
	} {
		put(t, "s.yaml", "module: "+module+"\n"+okSuite)
		if code, all := within(t, "test inputs --suite s.yaml"); code != 0 || !strings.Contains(all, want) {
			t.Errorf("%s: exit %d, want %s\n%s", module, code, want, all)
		}
	}
}

// Each command takes the path apart in its own way.
func TestWhatLiesBesideAPathIsFoundWhereItLeads(t *testing.T) {
	links(t)
	put(t, "real/tftest.yaml", goodSuite, "real/sub/main.tf", "variable {",
		"real/a.tftest.hcl", "run \"a\" {\n  command = plan\n  variables {\n    name = \"abc\"\n  }\n}\n")
	for line, want := range map[string]string{
		"lint tests/../...":                              "(real/sub/main.tf:",
		"import tests/../a.tftest.hcl":                   "save as real/tftest.yaml",
		"import --module tests/.. real/a.tftest.hcl":     "save as real/tftest.yaml",
		"suggest --suite tests/../weak.yaml":             "\ncases:",
		"test inputs --suite tests/../../real/weak.yaml": "(real/main.tf:",
	} {
		put(t, "real/weak.yaml", okSuite)
		if _, all := within(t, line); !strings.Contains(all, want) || strings.Contains(all, "\nmodule: \"real\"") {
			t.Errorf("%s: want %q\n%s", line, want, all)
		}
	}
	old := showView
	t.Cleanup(func() { showView = old })
	var seen tui.Options
	showView = func(_ context.Context, opt tui.Options) error { seen = opt; return nil }
	if code, all := within(t, "tui --suite tests/../tftest.yaml"); code != 0 || seen.Suite != "real/tftest.yaml" {
		t.Errorf("the view: exit %d, %+v\n%s", code, seen, all)
	}
}

// A case that cannot be decided now may still fail, so its entry is not stale.
func TestAnUndecidedPlaceHasNoStaleEntries(t *testing.T) {
	t.Chdir(t.TempDir())
	module(t, "m", badSuite)
	record(t, 1, "test", "inputs", "m")
	put(t, "m/main.tf", variable(rule("timestamp() != var.name")))
	check(t, 2, "0 known, 0 new, 0 no longer found", "test", "inputs", "m")
	check(t, 2, "0 known, 0 new, 0 no longer found", "test", "inputs", "m/...")
}
