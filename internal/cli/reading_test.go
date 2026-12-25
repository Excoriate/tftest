//go:build unix

package cli

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// within runs a command that must not wait for anything, least of all for stdin.
func within(t *testing.T, line string) (int, string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	in, hold := io.Pipe() // reading it blocks
	defer hold.Close()
	var out, stderr strings.Builder
	code := Run(ctx, strings.Fields(line), in, &out, &stderr)
	if ctx.Err() != nil {
		t.Errorf("%s: still waiting", line)
	}
	return code, out.String() + stderr.String()
}

// fifo is pipe without a program, for tests that empty PATH.
func fifo(t *testing.T, name string) {
	t.Helper()
	if err := syscall.Mkfifo(name, 0o600); err != nil {
		t.Fatal(err)
	}
}

// What can be found in the place of a suite, for every command that looks there.
func TestEveryStateOfASuiteInEveryCommand(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can read every file")
	}
	const file = "m/tftest.yaml"
	link := func(target string) func() error { return func() error { return os.Symlink(target, file) } }
	states := map[string]struct {
		make func() error
		want string // "" when there is no suite
	}{
		"absent":                  {func() error { return nil }, ""},
		"unreadable":              {func() error { return os.WriteFile(file, []byte(goodSuite), 0) }, "cannot read suite"},
		"empty":                   {func() error { return os.WriteFile(file, nil, 0o600) }, "the file is empty"},
		"dangling link":           {link("nowhere"), "a link to a file that does not exist"},
		"link below a file":       {link("main.tf/x"), "a link to a file that does not exist"},
		"link to itself":          {link("tftest.yaml"), "cannot read suite"},
		"pipe":                    {func() error { return syscall.Mkfifo(file, 0o600) }, "not a regular file"},
		"link to a pipe":          {func() error { return errors.Join(syscall.Mkfifo("m/p", 0o600), link("p")()) }, "not a regular file"},
		"directory":               {func() error { return os.Mkdir(file, 0o700) }, "not a regular file"},
		"link to a directory":     {link("."), "not a regular file"},
		"device":                  {link(os.DevNull), "not a regular file"},
		"a good suite, by a link": {func() error { put(t, "s.yaml", goodSuite); return link("../s.yaml")() }, "good"},
	}
	single := []string{"test inputs m", "coverage m", "mutate m", "computed m", "generate m", "suggest m", "compare m --against old", "test plan m", "verify m"}
	trees := []string{"test inputs ./...", "coverage ./...", "mutate ./..."}
	optional := []string{"release m --against old", "release m --against old --cases"}
	for name, state := range states {
		t.Run(name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			t.Setenv("PATH", t.TempDir()) // no engine: the suite is read first
			module(t, "old", goodSuite)
			put(t, "m/main.tf", variable(rule("length(var.name) >= 3")))
			if err := state.make(); err != nil {
				t.Fatal(err)
			}
			if state.want == "good" {
				// The module is beside the link, not beside the file it leads to.
				for _, line := range append([]string{"test inputs m", "coverage m", "release m --against old"}, trees[:2]...) {
					if code, all := within(t, line); code != 0 {
						t.Errorf("%s: exit %d\n%s", line, code, all)
					}
				}
				return
			}
			for _, line := range append(single, optional...) {
				code, all := within(t, line)
				missing := strings.Contains(all, "cannot read suite m/tftest.yaml")
				if state.want == "" {
					isOptional := strings.HasPrefix(line, "release")
					if isOptional && (code == 1 || missing) || !isOptional && (code != 1 || !missing) {
						t.Errorf("%s: exit %d\n%s", line, code, all)
					}
				} else if code != 1 || !strings.Contains(all, state.want) {
					t.Errorf("%s: exit %d\n%s", line, code, all)
				}
			}
			_, pretty := within(t, "test inputs m --format pretty")
			if inPlace := strings.Contains(state.want, " it is ") || strings.HasPrefix(state.want, "not a") || strings.HasPrefix(state.want, "a link"); inPlace && strings.Contains(pretty, "tftest init") {
				t.Errorf("a new suite cannot be saved there:\n%s", pretty)
			} else if state.want == "" && !strings.Contains(pretty, "tftest init") {
				t.Errorf("no advice to draft a suite:\n%s", pretty)
			}
			for _, line := range trees {
				code, all := within(t, line)
				bare := strings.Contains(all, "Validations without a suite: m\n")
				if state.want == "" && (code != 0 || !bare) || state.want != "" && (code != 1 || bare || !strings.Contains(all, state.want)) {
					t.Errorf("%s: exit %d\n%s", line, code, all)
				}
			}
		})
	}
}

// A suite may test another module. Its own directory then needs one of its own.
func TestASuiteElsewhereLeavesItsDirectoryUnchecked(t *testing.T) {
	good := variable(rule("length(var.name) >= 3"))
	for name, tt := range map[string]struct {
		files []string
		code  int
		bare  string // directories the note names
	}{
		"no module beside it":      {[]string{"a/tftest.yaml", "module: ../b\n" + goodSuite}, 0, ""},
		"broken":                   {[]string{"a/tftest.yaml", "module: ../b\n" + goodSuite, "a/m.tf", "variable {"}, 1, ""},
		"rules":                    {[]string{"a/tftest.yaml", "module: ../b\n" + goodSuite, "a/m.tf", good}, 0, "a"},
		"no rules":                 {[]string{"a/tftest.yaml", "module: ../b\n" + goodSuite, "a/m.tf", variable()}, 0, ""},
		"itself by another name":   {[]string{"a/tftest.yaml", "module: ../a/../a\n" + goodSuite, "a/m.tf", good, "b/tftest.yaml", goodSuite}, 0, ""},
		"tested from elsewhere":    {[]string{"a/tftest.yaml", "module: ../b\n" + goodSuite, "a/m.tf", good, "c/tftest.yaml", "module: ../a\n" + goodSuite}, 0, ""},
		"unreadable suite":         {[]string{"a/tftest.yaml", "nope: [", "a/m.tf", good}, 1, "b"},
		"one file of it":           {[]string{"a/tftest.yaml", "module: m.tf\n" + goodSuite, "a/m.tf", good, "a/n.tf", "output \"o\" {\n  value = 1\n}\n"}, 0, "b"},
		"one file, another broken": {[]string{"a/tftest.yaml", "module: m.tf\n" + goodSuite, "a/m.tf", good, "a/n.tf", "variable {"}, 1, "b"},
		"a module that is gone":    {[]string{"a/tftest.yaml", "module: ../gone\n" + goodSuite, "a/m.tf", good}, 1, "a, b"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			put(t, "b/main.tf", good)
			put(t, tt.files...)
			for _, command := range []string{"test inputs", "coverage", "mutate"} {
				code, all := within(t, command+" ./...")
				_, bare, _ := strings.Cut(all, "Validations without a suite: ")
				if code != tt.code || strings.TrimSpace(bare) != tt.bare {
					t.Errorf("%s: exit %d, want %d; without a suite %q, want %q\n%s", command, code, tt.code, bare, tt.bare, all)
				}
			}
		})
	}
}

// A name found on disk is a name, whatever it means when typed.
func TestFoundNamesHaveNoOtherMeaning(t *testing.T) {
	for _, dir := range []string{"-", "...", "--help", "a/-", "-/-", "-/..."} {
		t.Run(dir, func(t *testing.T) {
			t.Chdir(t.TempDir())
			module(t, dir, goodSuite)
			put(t, "z/main.tf", defaulted, "z/tftest.yaml", "variables:\n  size:\n    accept: [3]\n")
			for _, line := range []string{"lint ...", "test inputs ...", "coverage ./...", "mutate ..."} {
				if code, all := within(t, line); code == 1 && line != "coverage ./..." && line != "mutate ..." || !strings.Contains(all, dir) {
					t.Errorf("%s, good: exit %d\n%s", line, code, all)
				}
			}
			put(t, dir+"/main.tf", "variable {")
			for _, line := range []string{"lint ...", "test inputs ...", "coverage ./...", "mutate ..."} {
				if code, all := within(t, line); code != 1 || !strings.Contains(all, "ERROR parse "+dir+" module") {
					t.Errorf("%s, broken: exit %d\n%s", line, code, all)
				}
			}
		})
	}
	t.Chdir(t.TempDir())
	module(t, "-", goodSuite)
	for line, want := range map[string]int{"lint ./-": 2, "test inputs ./-": 0, "test inputs -": 0, "test inputs - --write-baseline k": 0, "inspect ./-": 0} {
		if code, all := within(t, line); code != want {
			t.Errorf("%s: exit %d, want %d\n%s", line, code, want, all)
		}
	}
	// Typed, it still is standard input.
	if code, out, _ := run(t, "variable {", "lint", "-"); code != 1 || !strings.Contains(out, "<stdin>") {
		t.Errorf("exit %d\n%s", code, out)
	}
}

// A pipe gives its text once. A second read would wait, or see another suite.
func TestEveryCommandReadsItsSuiteOnce(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("PATH", t.TempDir())
	module(t, "m", goodSuite)
	fifo(t, "s")
	for _, c := range commands {
		if _, takes := c.flag(suiteFlag.name); !takes || c.screen {
			continue
		}
		lines := []string{c.name + " --suite s"}
		if _, needs := c.flag(againstFlag.name); needs {
			lines[0] += " --against m"
		}
		if c.tree {
			lines = append(lines, lines[0]+" --write-baseline known.json", lines[0]+" --baseline known.json")
		}
		for _, line := range lines {
			served := make(chan error, 1)
			go func() { served <- os.WriteFile("s", []byte("module: m\n"+weakSuite), 0o600) }()
			if _, all := within(t, line); strings.Contains(all, "cannot read") {
				t.Errorf("%s:\n%s", line, all)
			}
			if err := <-served; err != nil {
				t.Error(err)
			}
		}
	}
}

func TestAFailureIsKnownByTheCaseThatWasTested(t *testing.T) {
	t.Chdir(t.TempDir())
	module(t, "m", goodSuite)
	fifo(t, "s")
	suite := func(value string) []byte { return []byte("module: m\nvariables: {name: {accept: [" + value + "]}}\n") }
	try := func(first, second, flag string) (int, string) {
		stop := make(chan struct{})
		go func() {
			_ = os.WriteFile("s", suite(first), 0o600)
			select {
			case <-stop:
			case <-time.After(100 * time.Millisecond): // for a command that reads again
				if f, err := os.OpenFile("s", os.O_WRONLY|syscall.O_NONBLOCK, 0); err == nil {
					_, _ = f.Write(suite(second))
					_ = f.Close()
				}
			}
		}()
		defer close(stop)
		return within(t, "test inputs --suite s "+flag+" known.json")
	}
	if code, all := try("a", "a", "--write-baseline"); code != 1 || !strings.Contains(all, "1 to record") {
		t.Fatalf("exit %d\n%s", code, all)
	}
	if code, all := try("a", "b", "--baseline"); code != 0 {
		t.Errorf("the recorded case: exit %d\n%s", code, all)
	}
	if code, all := try("b", "a", "--baseline"); code != 1 || !strings.Contains(all, "0 known, 1 new") {
		t.Errorf("another case: exit %d\n%s", code, all)
	}
}

// changing runs change when the command asks whether it was interrupted, which
// it does after the check and before it looks at the baseline.
type changing struct {
	context.Context //nolint:containedctx // it is a context
	change          func()
}

func (c changing) Err() error { c.change(); return nil }

// The baseline knows a failure of the old module. The check saw a new one, and
// the old text is back before the failure is identified.
func TestAFailureIsKnownByTheModuleThatWasTested(t *testing.T) {
	const edge = "variables:\n  name:\n    accept: [abcd]\n    reject: [ab]\n"
	// The edit is in the list, on a line that both modules have.
	allowed := func(condition string) string {
		return "locals {\n  allowed = [\"abc\", \"abd\"]\n}\n" + variable(rule(condition))
	}
	for name, tt := range map[string]struct{ command, suite, old, now string }{
		"source of a rule": {"coverage m", "variables:\n  name:\n    accept: [abc]\n", variable(rule("length(var.name) >= 3")), variable(rule(`var.name != "admin"`))},
		"rule of an edit":  {"mutate m", edge, variable(rule("length(var.name) >= 3")), variable(rule("(\n      length(var.name) > 3)"))},
		"rule of a local":  {"mutate m --thorough", goodSuite, allowed("contains(local.allowed, var.name)"), allowed(`contains(local.allowed, var.name) || var.name == "other"`)},
		"default":          {"lint m", goodSuite, strings.Replace(defaulted, "= 3", "= 0", 1), strings.Replace(defaulted, "= 3", "= 1", 1)},
	} {
		t.Run(name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			module(t, "m", tt.suite)
			put(t, "m/main.tf", tt.old)
			args := strings.Fields(tt.command)
			record(t, 1, args...)
			check(t, 0, "0 new", args...)
			put(t, "m/main.tf", tt.now)
			check(t, 1, "0 known", args...)
			ctx := changing{t.Context(), func() { put(t, "m/main.tf", tt.old) }}
			var out strings.Builder
			if code := Run(ctx, append(args, "--baseline", "known.json"), nil, &out, &out); code != 1 || !strings.Contains(out.String(), "0 known") {
				t.Errorf("exit %d\n%s", code, &out)
			}
		})
	}
}

func modeOf(t *testing.T, path string) string {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return strconv.FormatInt(int64(info.Mode().Perm()), 8)
}

func TestBaselineKeepsItsModeAndTheUmask(t *testing.T) {
	t.Chdir(t.TempDir())
	module(t, "m", weakSuite)
	previous := syscall.Umask(0)
	defer syscall.Umask(previous)
	for umask, want := range map[int]string{0o077: "600", 0o022: "644", 0o027: "640"} {
		syscall.Umask(umask)
		_ = os.Remove("known.json")
		record(t, 1, "test", "inputs", "m")
		if got := modeOf(t, "known.json"); got != want {
			t.Errorf("umask %o: a new file has mode %s, want %s", umask, got, want)
		}
		for _, mode := range []os.FileMode{0o600, 0o664, 0o640} {
			if err := os.Chmod("known.json", mode); err != nil {
				t.Fatal(err)
			}
			record(t, 1, "test", "inputs", "m")
			if got := modeOf(t, "known.json"); got != strconv.FormatInt(int64(mode), 8) {
				t.Errorf("umask %o: mode %o became %s", umask, mode, got)
			}
		}
	}
	if err := os.Rename("known.json", "real.json"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("real.json", "known.json"); err != nil {
		t.Fatal(err)
	}
	record(t, 1, "coverage", "m")
	if info, _ := os.Lstat("known.json"); info.Mode()&os.ModeSymlink == 0 {
		t.Error("the link became a file")
	}
	check(t, 0, "1 known", "test", "inputs", "m")
}

// writer calls a function for each write, which decides whether it arrives.
type writer func([]byte) (int, error)

func (w writer) Write(b []byte) (int, error) { return w(b) }

func TestABaselineChangesOnlyAfterTheReport(t *testing.T) {
	const empty = `{"version":1,"failures":[]}`
	closed := errors.New("closed")
	for _, format := range []string{"text", "pretty", "json"} {
		for _, exists := range []bool{true, false} {
			t.Run(format+" "+strconv.FormatBool(exists), func(t *testing.T) {
				t.Chdir(t.TempDir())
				module(t, "m", weakSuite)
				before := func() string { b, _ := os.ReadFile("known.json"); return string(b) }
				start := func() {
					_ = os.Remove("known.json")
					if exists {
						put(t, "known.json", empty)
					}
				}
				args := []string{"test", "inputs", "m", "--format", format, "--write-baseline", "known.json"}

				// Nobody reads, or the reader is gone.
				start()
				untouched := before()
				var seen string
				var stderr strings.Builder
				code := Run(t.Context(), args, nil, writer(func([]byte) (int, error) { seen = before(); return 0, closed }), &stderr)
				if code != 1 || before() != untouched || seen != untouched || !strings.Contains(stderr.String(), "closed") {
					t.Errorf("a failed write: exit %d, baseline %q, %s", code, before(), &stderr)
				}
				for _, full := range []string{"stdout", "stderr", "both"} {
					hold := fullPipe{make(chan struct{})}
					out, stderr := io.Writer(hold), io.Writer(hold)
					if full == "stdout" {
						stderr = io.Discard
					}
					if full == "stderr" {
						if format != "json" {
							continue // nothing goes there
						}
						out = io.Discard
					}
					ctx, cancel := context.WithCancel(t.Context())
					time.AfterFunc(100*time.Millisecond, cancel)
					if code := Run(ctx, args, nil, out, stderr); code != 1 || before() != untouched {
						t.Errorf("interrupted with %s full: exit %d, baseline %q", full, code, before())
					}
					close(hold.release)
				}

				// Another run was faster.
				const other = `{"version":1,"failures":[] }`
				stderr.Reset()
				var out strings.Builder
				code = Run(t.Context(), args, nil, writer(func(b []byte) (int, error) { put(t, "known.json", other); return out.Write(b) }), &stderr)
				if code != 1 || before() != other || out.Len() == 0 || !strings.Contains(stderr.String(), "cannot write baseline known.json: the file ") {
					t.Errorf("a file that changed: exit %d, baseline %q, %s", code, before(), &stderr)
				}

				start()
				if code := Run(t.Context(), args, nil, io.Discard, io.Discard); code != 1 || !strings.Contains(before(), "mismatch") {
					t.Errorf("control: exit %d, baseline %q", code, before())
				}
				if left, _ := filepath.Glob(".known*"); len(left) > 0 {
					t.Error(left)
				}
			})
		}
	}
}

// A file that could not be replaced later is refused before the check.
func TestBaselineThatCannotBeWrittenStopsBeforeTheCheck(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can write anything")
	}
	t.Chdir(t.TempDir())
	module(t, "m", weakSuite)
	const empty = `{"version":1,"failures":[]}`
	put(t, "read-only.json", empty, "closed/known.json", empty)
	for path, mode := range map[string]os.FileMode{"read-only.json": 0o400, "closed": 0o500} {
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { _ = os.Chmod("closed", 0o700) }) //nolint:gosec // lets TempDir remove it
	fifo(t, "pipe.json")
	if err := os.Symlink("nowhere", "dangling.json"); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{"read-only.json", "closed/known.json", "closed/new.json", "pipe.json", "dangling.json"} {
		code, all := within(t, "test inputs m --write-baseline "+file)
		if code != 1 || !strings.Contains(all, "cannot write baseline "+file+": ") || strings.Contains(all, "FAIL") {
			t.Errorf("%s: exit %d\n%s", file, code, all)
		}
	}
	if err := os.Chmod("closed", 0o700); err != nil { //nolint:gosec // restored
		t.Fatal(err)
	}
	if left, _ := filepath.Glob("closed/.*"); len(left) > 0 {
		t.Error(left)
	}
}

// The engine is stopped, and its directory removed, before the command ends.
func TestInterruptStopsTheEngineFirst(t *testing.T) {
	bin, temp := t.TempDir(), t.TempDir()
	put(t, bin+"/terraform", "#!/bin/sh\necho $$ > '"+bin+"/pid.new'\n/bin/mv '"+bin+"/pid.new' '"+bin+"/pid'\nexec /bin/sleep 30\n")
	if err := os.Chmod(bin+"/terraform", 0o700); err != nil { //nolint:gosec // it is a program
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	t.Setenv("TMPDIR", temp)
	t.Chdir("../../examples")
	for _, line := range []string{"test plan names", "verify names"} {
		hold := fullPipe{make(chan struct{})}
		ctx, cancel := context.WithCancel(t.Context())
		ended := make(chan int, 1)
		go func() { ended <- Run(ctx, strings.Fields(line), nil, hold, hold) }()
		var pid int
		for deadline := time.Now().Add(5 * time.Second); pid == 0 && time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
			if text, err := os.ReadFile(bin + "/pid"); err == nil {
				pid, _ = strconv.Atoi(strings.TrimSpace(string(text)))
			}
		}
		if pid == 0 {
			t.Fatal("control: the engine never started")
		}
		if left, _ := os.ReadDir(temp); len(left) == 0 {
			t.Error("control: no directory for the engine")
		}
		cancel()
		select {
		case code := <-ended:
			if code != 1 {
				t.Errorf("%s: exit %d", line, code)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%s: still running", line)
		}
		if err := syscall.Kill(pid, 0); err == nil {
			t.Errorf("%s: the engine still runs", line)
		}
		if left, _ := os.ReadDir(temp); len(left) > 0 {
			t.Errorf("%s: left %v", line, left)
		}
		close(hold.release)
		if err := os.Remove(bin + "/pid"); err != nil {
			t.Fatal(err)
		}
	}
}
