//go:build darwin || linux

package tui

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/Excoriate/tftest/pkg/contract"
	"github.com/Excoriate/tftest/pkg/diagnostic"
	"github.com/Excoriate/tftest/pkg/native"
	"github.com/zclconf/go-cty/cty"
	"golang.org/x/sys/unix"
)

// console is a person at a real terminal.
type console struct {
	t           *testing.T
	screen, tty *os.File
	before      unix.Termios
	done        chan error

	mu   sync.Mutex
	seen strings.Builder
}

func newConsole(t *testing.T) *console {
	t.Helper()
	t.Setenv("TERM", "xterm-256color")
	screen, tty, err := openPTY()
	if err != nil {
		t.Skip("no pseudo-terminal here: ", err)
	}
	t.Cleanup(func() { _, _ = screen.Close(), tty.Close() })
	if err := unix.IoctlSetWinsize(int(tty.Fd()), unix.TIOCSWINSZ, &unix.Winsize{Row: 24, Col: 80}); err != nil {
		t.Fatal(err)
	}
	c := &console{t: t, screen: screen, tty: tty, before: settings(t, tty), done: make(chan error, 1)}
	go func() {
		b := make([]byte, 4096)
		for {
			n, err := screen.Read(b)
			if err != nil {
				return
			}
			if strings.Contains(string(b[:n]), "\x1b[c") { // asks what the terminal is, and waits
				_, _ = screen.WriteString("\x1b[?62c")
			}
			c.mu.Lock()
			c.seen.Write(b[:n])
			c.mu.Unlock()
		}
	}()
	return c
}

func settings(t *testing.T, f *os.File) unix.Termios {
	t.Helper()
	s, err := unix.IoctlGetTermios(int(f.Fd()), getTermios)
	if err != nil {
		t.Fatal(err)
	}
	s.Lflag &^= unix.PENDIN // kernel state on macOS, set by any return from raw mode
	return *s
}

func (c *console) start(opt Options, w *worker) {
	opt.In, opt.Out = c.tty, c.tty
	go func() { c.done <- run(context.Background(), opt, w) }()
}

func (c *console) text() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.seen.String()
}

func (c *console) press(keys string) {
	c.t.Helper()
	if _, err := c.screen.WriteString(keys); err != nil {
		c.t.Fatal(err)
	}
}

// waitFor returns when the terminal has been sent want since the last call.
func (c *console) waitFor(want string) {
	c.t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		c.mu.Lock()
		found := strings.Contains(c.seen.String(), want)
		if found {
			c.seen.Reset()
		}
		c.mu.Unlock()
		if found {
			return
		}
	}
	c.t.Fatalf("never saw %q in %q", want, c.text())
}

const (
	enterScreen = "\x1b[?1049h"
	leaveScreen = "\x1b[?1049l"
	showCursor  = "\x1b[?25h"
)

// finish waits for the end and checks that the terminal is as it was. It returns
// what was printed on the normal screen.
func (c *console) finish() (string, error) {
	c.t.Helper()
	var err error
	select {
	case err = <-c.done:
	case <-time.After(5 * time.Second):
		c.t.Fatal("did not end")
	}
	if settings(c.t, c.tty) != c.before {
		c.t.Error("the terminal settings were not restored")
	}
	for deadline := time.Now().Add(2 * time.Second); !strings.Contains(c.text(), leaveScreen) && time.Now().Before(deadline); {
		time.Sleep(5 * time.Millisecond)
	}
	time.Sleep(20 * time.Millisecond) // the last bytes
	_, after, left := strings.Cut(c.text(), leaveScreen)
	if !left || !strings.Contains(c.text(), showCursor) {
		c.t.Errorf("still on the view's own screen, or without a cursor: %q", c.text())
	}
	return after, err
}

func real() *worker { return &worker{load: load, hunt: hunt, write: write} }

func moduleDir(t *testing.T, suite string) string {
	t.Helper()
	src, err := os.ReadFile(exampleModule)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	put(t, filepath.Join(dir, "variables.tf"), string(src))
	if suite != "" {
		put(t, filepath.Join(dir, suiteName), suite)
	}
	return dir
}

func TestAcceptOneCaseAndQuit(t *testing.T) {
	dir := moduleDir(t, exampleSuite)
	c := newConsole(t)
	c.start(Options{Path: dir, Color: true}, real())
	c.waitFor("Is that right?")
	if settings(t, c.tty) == c.before {
		t.Error("the test cannot tell a restored terminal from an untouched one")
	}
	c.press("a")
	c.waitFor("Added one")
	c.press("q")
	after, err := c.finish()
	if err != nil {
		t.Fatal(err)
	}
	holds(t, filepath.Join(dir, suiteName), strings.Replace(exampleSuite, "ABC]", "ABC, '!abc']", 1))
	if !strings.Contains(after, "Added 1 case to") || strings.Contains(after, "!abc") {
		t.Errorf("printed after closing: %q", after)
	}
	onlyFiles(t, dir, 2)
}

// Only carriage returns end the lines of this suite.
func TestCarriageReturnSuiteSaves(t *testing.T) {
	dir := module(t, "variable \"x\" {\n  type = number\n  validation {\n    condition = var.x > 0\n    error_message = \"Bad.\"\n  }\n}\n",
		"variables:\r  x:\r    accept: [1]\r    reject: [-1]\r")
	c := newConsole(t)
	c.start(Options{Path: dir}, real())
	c.waitFor("Is that right?")
	c.press("a")
	c.waitFor("Added one")
	c.press("q")
	if _, err := c.finish(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, suiteName)
	holds(t, path, "variables:\r  x:\r    accept: [1]\r    reject: [-1, 0]\r")
	data, _ := os.ReadFile(path)
	s, err := contract.ParseSuite(data)
	if err != nil {
		t.Fatal(err)
	}
	for _, engine := range []native.Engine{native.Terraform, native.Tofu} {
		if _, err := exec.LookPath(string(engine)); err != nil {
			t.Log("not installed: ", engine)
			continue
		}
		for _, r := range native.PlanWith(t.Context(), dir, s, engine) {
			if r.Status != diagnostic.Pass {
				t.Errorf("%s: %s %s: %s", engine, r.Status, r.Subject, r.Message)
			}
		}
		s := contract.Suite{Cases: []contract.Case{{Variable: "x", Value: s.Cases[len(s.Cases)-1].Value, Accept: true}}}
		if r := native.PlanWith(t.Context(), dir, s, engine); diagnostic.ExitCode(r) == 0 {
			t.Errorf("%s accepts the saved rejection, so this comparison proves nothing", engine)
		}
	}
}

func TestDeclineAndQuitChangeNothing(t *testing.T) {
	dir := moduleDir(t, exampleSuite)
	c := newConsole(t)
	c.start(Options{Path: dir}, real())
	c.waitFor("Is that right?")
	c.press("d")
	c.waitFor("Skipped")
	c.press("d")
	c.waitFor("Nothing left to decide")
	c.press("\x03")
	if after, err := c.finish(); !errors.Is(err, ErrInterrupted) || strings.Contains(after, "Added") {
		t.Errorf("%q, %v", after, err)
	}
	holds(t, filepath.Join(dir, suiteName), exampleSuite)
}

func TestOutsideEditSurvivesAccept(t *testing.T) {
	dir := moduleDir(t, exampleSuite)
	c := newConsole(t)
	c.start(Options{Path: dir}, real())
	c.waitFor("Is that right?")
	edited := exampleSuite + "# Written in another window.\n"
	put(t, filepath.Join(dir, suiteName), edited)
	c.press("a")
	c.waitFor("Not saved")
	holds(t, filepath.Join(dir, suiteName), edited)
	c.press("q")
	if _, err := c.finish(); err != nil {
		t.Error(err)
	}
}

func TestFixedRuleRefusesTheOldProposal(t *testing.T) {
	dir := moduleDir(t, exampleSuite)
	c := newConsole(t)
	c.start(Options{Path: dir}, real())
	c.waitFor("Is that right?")
	src, _ := os.ReadFile(exampleModule)
	put(t, filepath.Join(dir, "variables.tf"), strings.Replace(string(src), "^[a-z]+$", "^!?[a-z]+$", 1))
	c.press("a")
	c.waitFor("Not saved")
	holds(t, filepath.Join(dir, suiteName), exampleSuite)
	c.press("q")
	_, _ = c.finish()
}

func TestCreateSuiteOnlyAfterYes(t *testing.T) {
	dir := moduleDir(t, "")
	c := newConsole(t)
	c.start(Options{Path: dir}, real())
	c.waitFor("Is that right?")
	c.press("a")
	c.waitFor("Create a new file?")
	onlyFiles(t, dir, 1)
	c.press("y")
	c.waitFor("Created")
	c.press("q")
	if _, err := c.finish(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, suiteName))
	if err != nil {
		t.Fatal(err)
	}
	if s, err := contract.ParseSuite(data); err != nil || len(s.Cases) != 1 {
		t.Errorf("created %q, %v", data, err)
	}
}

func TestSignalsRestoreTheTerminal(t *testing.T) {
	for _, sig := range []syscall.Signal{syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP, syscall.SIGQUIT} {
		t.Run(sig.String(), func(t *testing.T) {
			c := newConsole(t)
			c.start(Options{Path: moduleDir(t, exampleSuite)}, real())
			c.waitFor("Is that right?")
			// So that a missing handler fails this test instead of ending the run.
			spare := make(chan os.Signal, 1)
			signal.Notify(spare, sig)
			defer signal.Stop(spare)
			if err := syscall.Kill(os.Getpid(), sig); err != nil {
				t.Fatal(err)
			}
			if _, err := c.finish(); !errors.Is(err, ErrInterrupted) {
				t.Errorf("got %v", err)
			}
		})
	}
}

func TestPanicRestoresTheTerminal(t *testing.T) {
	const secret = "a value from a case"
	dir := moduleDir(t, exampleSuite)
	search, save, view := real(), real(), real()
	search.hunt = func(context.Context, files) []item { panic(secret) }
	save.write = func(files, contract.Case) (int, error) { panic(secret) }
	view.hunt = func(context.Context, files) []item {
		c := text("name", secret, true)
		c.Value = c.Value.Mark("reading a marked value panics")
		return []item{{variable: "name", proposal: &c}}
	}
	for name, w := range map[string]*worker{"search": search, "save": save, "view": view} {
		t.Run(name, func(t *testing.T) {
			c := newConsole(t)
			c.start(Options{Path: dir}, w)
			if w == save {
				c.waitFor("Is that right?")
				c.press("a")
			}
			after, err := c.finish()
			if err == nil || !strings.Contains(err.Error(), "because of a bug at ") || strings.Contains(err.Error()+after, secret) {
				t.Errorf("printed %q, returned %v", after, err)
			}
		})
	}
}

// A search that is slow must not hold the keys, the clock or the way out.
func TestSlowSearchCanBeStopped(t *testing.T) {
	ended := make(chan struct{})
	w := real()
	w.hunt = func(ctx context.Context, _ files) []item { <-ctx.Done(); close(ended); return nil }
	c := newConsole(t)
	c.start(Options{Path: moduleDir(t, exampleSuite)}, w)
	c.waitFor("Looking for rule changes")
	c.press("\x1b")
	c.waitFor("The check was stopped")
	select {
	case <-ended:
	case <-time.After(5 * time.Second):
		t.Error("the search still runs")
	}
	c.press("q")
	if _, err := c.finish(); err != nil {
		t.Error(err)
	}
}

func TestSaveInProgressOutlivesASignal(t *testing.T) {
	dir := moduleDir(t, exampleSuite)
	begun, finish := make(chan struct{}), make(chan struct{})
	w := real()
	w.write = func(f files, c contract.Case) (int, error) {
		close(begun)
		<-finish
		return write(f, c)
	}
	c := newConsole(t)
	c.start(Options{Path: dir}, w)
	c.waitFor("Is that right?")
	c.press("a")
	<-begun
	if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	close(finish)
	if after, err := c.finish(); !errors.Is(err, ErrInterrupted) || !strings.Contains(after, "Added 1 case") {
		t.Errorf("%q, %v", after, err)
	}
	holds(t, filepath.Join(dir, suiteName), strings.Replace(exampleSuite, "ABC]", "ABC, '!abc']", 1))
}

// Older engines evaluate both sides of ||, so there the null case cannot be decided.
func TestOlderEnginesReachEveryReading(t *testing.T) {
	const guard = "variable \"a\" {\n  type = string\n  validation {\n    condition = var.a == null || length(var.a) > 2\n    error_message = \"x\"\n  }\n}\n"
	dir := module(t, guard, "variables:\n  a:\n    accept: [null, abc]\n    reject: [ab]\n")
	for older, want := range map[bool]string{false: "Nothing left to do", true: "The suite does not pass yet"} {
		c := newConsole(t)
		c.start(Options{Path: dir, OlderEngines: older}, real())
		c.waitFor(want)
		c.press("q")
		if _, err := c.finish(); err != nil {
			t.Error(err)
		}
	}

	path := filepath.Join(module(t, guard, "variables:\n  a:\n    accept: [abc]\n"), suiteName)
	null := contract.Case{Variable: "a", Value: cty.NullVal(cty.String), Accept: true}
	for _, older := range []bool{true, false} {
		f, _, blocked := load(path, older)
		if blocked != nil {
			t.Fatal(blocked)
		}
		if _, err := write(f, null); errors.Is(err, errModule) != older {
			t.Errorf("saving with OlderEngines %v: %v", older, err)
		}
	}
}

func TestNoTerminal(t *testing.T) {
	f, err := os.Create(filepath.Join(t.TempDir(), "out"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	err = Run(context.Background(), Options{Path: "mod", In: f, Out: f})
	if !errors.Is(err, ErrNoTerminal) || !strings.Contains(err.Error(), "tftest coverage mod and tftest suggest mod") {
		t.Errorf("got %v", err)
	}
	err = Run(context.Background(), Options{Path: "mod", In: f, Out: f, OlderEngines: true})
	if !strings.Contains(err.Error(), "tftest suggest --older-engines mod") {
		t.Errorf("the commands drop the option: %v", err)
	}
	if info, _ := f.Stat(); info.Size() != 0 {
		t.Error("it wrote to a file")
	}
}

// The key does what the signal does: a save that has begun lands, and the end is
// still an interruption, whether the save works or not.
func TestCtrlCWhileSaving(t *testing.T) {
	for name, fails := range map[string]bool{"a good save": false, "a failed save": true} {
		t.Run(name, func(t *testing.T) {
			dir := moduleDir(t, exampleSuite)
			begun, finish := make(chan struct{}), make(chan struct{})
			w := real()
			w.write = func(f files, c contract.Case) (int, error) {
				close(begun)
				<-finish
				if fails {
					return 0, errors.New("disk full")
				}
				return write(f, c)
			}
			c := newConsole(t)
			c.start(Options{Path: dir}, w)
			c.waitFor("Is that right?")
			c.press("a")
			<-begun
			c.press("\x03")
			time.Sleep(50 * time.Millisecond)
			close(finish)
			if after, err := c.finish(); !errors.Is(err, ErrInterrupted) || strings.Contains(after, "Added 1 case") == fails {
				t.Errorf("%q, %v", after, err)
			}
			want := exampleSuite
			if !fails {
				want = strings.Replace(exampleSuite, "ABC]", "ABC, '!abc']", 1)
			}
			holds(t, filepath.Join(dir, suiteName), want)
		})
	}
}

// Nobody takes what the view draws, so it cannot leave its screen in order.
func TestInterruptEndsAStuckTerminal(t *testing.T) {
	t.Setenv("TERM", "xterm-256color")
	screen, tty, err := openPTY()
	if err != nil {
		t.Skip("no pseudo-terminal here: ", err)
	}
	if err := unix.IoctlSetWinsize(int(tty.Fd()), unix.TIOCSWINSZ, &unix.Winsize{Row: 50, Col: 200}); err != nil {
		t.Fatal(err)
	}
	before := settings(t, tty)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	ended := make(chan error, 1)
	go func() {
		ended <- run(ctx, Options{Path: moduleDir(t, exampleSuite), Color: true, In: tty, Out: tty}, real())
	}()
	time.Sleep(500 * time.Millisecond)
	if settings(t, tty) == before {
		t.Fatal("control: the view never started")
	}
	cancel()
	select {
	case err := <-ended:
		if !errors.Is(err, ErrInterrupted) {
			t.Errorf("got %v", err)
		}
	case <-time.After(6 * time.Second):
		t.Error("still running")
	}
	if settings(t, tty) != before {
		t.Error("the terminal settings were not restored")
	}
	_ = screen.Close()
}
