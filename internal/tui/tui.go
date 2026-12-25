// Package tui is the interactive view of TFTest: it shows which rules no case
// protects, proposes one case at a time and saves the ones a person accepts.
package tui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/Excoriate/tftest/internal/disk"
	"github.com/Excoriate/tftest/internal/terminal"
	"github.com/Excoriate/tftest/pkg/contract"
	"github.com/charmbracelet/colorprofile"
	"golang.org/x/term"
)

// Options are decided by the caller.
type Options struct {
	Path  string // directory that holds tftest.yaml; "" is the current one
	Suite string // suite file to use instead of Path/tftest.yaml
	In    *os.File
	Out   *os.File
	Color bool

	// OlderEngines also holds every rule to the engines before Terraform 1.12
	// and OpenTofu 1.10, as contract.Module.OlderEngines does.
	OlderEngines bool
}

var (
	// ErrInterrupted means a signal or the context ended the view.
	ErrInterrupted = errors.New("interrupted")
	// ErrNoTerminal means there is no screen or no keyboard.
	ErrNoTerminal = errors.New("the interactive view needs a terminal")
)

const (
	beat = 100 * time.Millisecond
	// patience is how long an interrupted view may take to restore the screen. A
	// terminal that takes no more output would hold it for ever.
	patience = 2 * time.Second
)

// Run shows the view until the person quits. It restores the terminal on every
// way out, including a signal and a panic. What it prints and returns
// afterwards never holds a case value.
func Run(ctx context.Context, opt Options) error {
	return run(ctx, opt, &worker{load: load, hunt: hunt, write: write})
}

func run(ctx context.Context, opt Options, w *worker) error {
	path := opt.Suite
	if path == "" {
		path = disk.Join(opt.Path, suiteName)
	}
	if !isTerminal(opt.In) || !isTerminal(opt.Out) || os.Getenv("TERM") == "dumb" {
		return fmt.Errorf("%w; for the same as text, run %s", ErrNoTerminal, commands(path, opt.OlderEngines))
	}
	// Bubble Tea handles two signals; a closed window or a kill -QUIT would
	// leave the terminal raw.
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGQUIT)
	defer stop()

	w.path, w.ctx, w.cancel, w.older = path, ctx, stop, opt.OlderEngines
	profile := colorprofile.ASCII
	if opt.Color {
		profile = colorprofile.ANSI
	}
	first, effect := start(path)
	first.older = opt.OlderEngines
	p := tea.NewProgram(program{state: first, first: effect, worker: w},
		tea.WithContext(ctx), tea.WithInput(opt.In), tea.WithOutput(opt.Out),
		tea.WithColorProfile(profile), tea.WithoutSignalHandler())
	stuck, err := play(ctx, p, opt.In)

	w.saving.Lock() // let a save that has begun finish
	defer w.saving.Unlock()
	if w.saved > 0 && !stuck {
		_, _ = fmt.Fprintf(opt.Out, "Added %s to %s\n", count(w.saved, "case"), terminal.Clean(path))
	}
	switch {
	case w.crash.Load() != nil:
		return w.crash.Load()
	case ctx.Err() != nil:
		return ErrInterrupted
	}
	return err
}

// play runs the program. An interruption ends it even when the terminal is stuck:
// then the keyboard is restored and the program is left behind.
func play(ctx context.Context, p *tea.Program, keyboard *os.File) (stuck bool, err error) {
	fd := int(keyboard.Fd()) //nolint:gosec // descriptors fit in int
	before, stateErr := term.GetState(fd)
	ended := make(chan error, 1)
	go func() { _, err := p.Run(); ended <- err }()
	select {
	case err = <-ended:
		return false, err
	case <-ctx.Done():
	}
	select {
	case err = <-ended:
		return false, err
	case <-time.After(patience):
	}
	if stateErr == nil {
		_ = term.Restore(fd, before)
	}
	return true, ctx.Err()
}

// commands are the ones that print what the view shows.
func commands(path string, older bool) string {
	target := "--suite " + terminal.Clean(path)
	if filepath.Base(path) == suiteName {
		target = terminal.Clean(filepath.Dir(path))
	}
	if older {
		target = "--older-engines " + target
	}
	return "tftest coverage " + target + " and tftest suggest " + target
}

func isTerminal(f *os.File) bool {
	return f != nil && term.IsTerminal(int(f.Fd())) //nolint:gosec // descriptors fit in int
}

// program connects the state to Bubble Tea.
type program struct {
	state  state
	first  effect
	worker *worker
}

func (p program) Init() tea.Cmd { return p.worker.do(p.first) }

func (p program) Update(msg tea.Msg) (next tea.Model, cmd tea.Cmd) {
	defer p.worker.contain(func() { next, cmd = p, tea.Quit })
	var e event
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		e = resized{msg.Width, msg.Height}
	case tea.KeyPressMsg:
		e = pressed{msg.String()}
	case event:
		e = msg
	default:
		return p, nil
	}
	var todo effect
	p.state, todo = update(p.state, e)
	return p, p.worker.do(todo)
}

func (p program) View() (v tea.View) {
	v.AltScreen = true
	defer p.worker.contain(func() { v.SetContent("") })
	v.SetContent(p.state.view())
	return v
}

// worker carries out effects away from the interface loop.
type worker struct {
	path  string
	older bool
	load  func(path string, older bool) (files, []variable, *notice)
	hunt  func(context.Context, files) []item
	write func(files, contract.Case) (int, error)

	ctx     context.Context
	cancel  context.CancelFunc // ends the view as a signal does
	stop    context.CancelFunc // ends the search in progress
	hunting sync.Mutex         // a stopped search needs a moment to end
	saving  sync.Mutex
	saved   int // guarded by saving
	crash   atomic.Pointer[crashError]
}

func (w *worker) do(e effect) tea.Cmd {
	switch e := e.(type) {
	case readModule:
		return tea.Batch(w.beat(e.run), w.guard(func() tea.Msg {
			f, vars, blocked := w.load(w.path, w.older)
			return readDone{e.run, f, vars, blocked}
		}))
	case search:
		ctx, stop := context.WithCancel(w.ctx)
		w.stop = stop
		return w.guard(func() tea.Msg {
			w.hunting.Lock()
			defer w.hunting.Unlock()
			items := w.hunt(ctx, e.files)
			if ctx.Err() != nil {
				return nil // what it found so far proves nothing
			}
			return searched{e.run, items}
		})
	case stopSearch:
		if w.stop != nil {
			w.stop()
		}
	case tick:
		return w.beat(e.run)
	case writeSuite:
		return tea.Batch(w.beat(e.run), w.guard(func() tea.Msg {
			w.saving.Lock()
			defer w.saving.Unlock()
			if w.ctx.Err() != nil {
				return nil // nobody waits for a save that has not begun
			}
			line, err := w.write(e.files, e.proposal)
			if err == nil {
				w.saved++
			}
			return saved{e.run, line, err}
		}))
	case copyText:
		return tea.SetClipboard(e.text)
	case quit:
		return tea.Quit
	case interrupt:
		w.cancel()
	}
	return nil
}

func (w *worker) beat(run int) tea.Cmd {
	return tea.Tick(beat, func(time.Time) tea.Msg { return ticked{run} })
}

func (w *worker) guard(work func() tea.Msg) tea.Cmd {
	return func() (msg tea.Msg) {
		defer w.contain(func() { msg = tea.QuitMsg{} })
		return work()
	}
}

// contain turns a panic into a normal exit. Bubble Tea would print the panic
// value, which can hold a case value.
func (w *worker) contain(then func()) {
	if r := recover(); r != nil {
		w.crash.CompareAndSwap(nil, &crashError{site: panicSite()})
		then()
	}
}

// crashError reports a bug by its place only.
type crashError struct{ site string }

func (e *crashError) Error() string {
	return "the interactive view stopped because of a bug at " + e.site + "; please report it"
}

// panicSite finds the function that panicked.
func panicSite() string {
	pc := make([]uintptr, 32)
	frames := runtime.CallersFrames(pc[:runtime.Callers(1, pc)])
	panicked := false
	for {
		f, more := frames.Next()
		if panicked && !strings.HasPrefix(f.Function, "runtime.") {
			return fmt.Sprintf("%s:%d", filepath.Base(f.File), f.Line)
		}
		panicked = panicked || f.Function == "runtime.gopanic"
		if !more {
			return "an unknown place"
		}
	}
}
