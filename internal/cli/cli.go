// Package cli translates command-line requests into TFTest library calls.
package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime/debug"
	"slices"
	"syscall"

	"github.com/Excoriate/tftest/internal/disk"
	"github.com/Excoriate/tftest/internal/terminal"
	"github.com/Excoriate/tftest/internal/ui"
	"github.com/Excoriate/tftest/pkg/contract"
	"github.com/Excoriate/tftest/pkg/diagnostic"
	"github.com/Excoriate/tftest/pkg/native"
	"github.com/Excoriate/tftest/pkg/report"
	"github.com/hashicorp/hcl/v2"
	"github.com/spf13/pflag"
)

// Version is set by the distributor at build time.
var Version string

func version() string {
	if Version != "" {
		return Version
	}
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" && info.Main.Version != "(devel)" {
		return info.Main.Version
	}
	return "dev"
}

type request struct {
	command                                  command
	path, format, color, suite, against, run string
	property                                 contract.Property
	baseline, writeBaseline                  string
	module, engine                           string
	thorough, cases, pathGiven, olderEngines bool
	stdin                                    bool // path was typed as -; a directory can have that name too
	skill                                    struct {
		agent           string
		global, preview bool
	}
}

// flagSet binds the flags of a command to q.
func (c command) flagSet(q *request) *pflag.FlagSet {
	flags := pflag.NewFlagSet("tftest", pflag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.Usage = func() {}
	for _, f := range c.flags {
		f.bind(flags, q, f.name)
	}
	return flags
}

func parse(c command, args []string) (request, error) {
	q := request{command: c}
	flags := c.flagSet(&q)
	if err := flags.Parse(args); errors.Is(err, pflag.ErrHelp) {
		return q, err
	} else if err != nil {
		return q, flagError(c, err)
	}
	if c.arg.name == "" && flags.NArg() > 0 {
		return q, usageError{fmt.Sprintf("%s takes no arguments, not %q", c.name, flags.Arg(0)), seeHelp(c.name)}
	}
	if flags.NArg() > 1 {
		return q, usageError{fmt.Sprintf("expected at most one %s, but %q follows %q", c.arg.name, flags.Arg(1), flags.Arg(0)), seeHelp(c.name)}
	}
	if flags.NArg() == 1 && flags.Arg(0) == "" { // an unset variable in a script, not a choice of this directory
		return q, usageError{"the " + c.arg.name + " is empty", "Leave it out for the default, or see tftest help " + c.name}
	}
	q.path = flags.Arg(0)
	q.pathGiven = q.path != ""
	q.stdin = c.arg.stdin && q.path == "-"
	if c.arg.required && !q.pathGiven {
		return q, usageError{c.name + " needs a " + c.arg.name, "Example: " + c.example}
	}
	if q.pathGiven && q.suite != "" && !c.versions {
		return q, usageError{"choose a module path or --suite, not both", seeHelp(c.name)}
	}
	var required []string
	missing := false
	for _, f := range c.flags {
		if f.required {
			required = append(required, f.label())
			missing = missing || !flags.Changed(f.name) || flags.Lookup(f.name).Value.String() == ""
		}
	}
	if missing {
		return q, usageError{c.name + " requires " + list(required, "and"), "Example: " + c.example}
	}
	for _, f := range c.flags {
		value := flags.Lookup(f.name).Value.String()
		if flags.Changed(f.name) && !validChoice(f, value) {
			return q, choiceError(c, f, value)
		}
		if flags.Changed(f.name) && f.nonempty && value == "" {
			return q, usageError{"--" + f.name + " needs a value", flagRow(c, f.name)}
		}
	}
	if q.cases && q.format != "" {
		return q, usageError{"--cases prints YAML and takes no --format", seeHelp(c.name)}
	}
	if c.screen && (q.suite == "-" || q.path == "-") {
		return q, usageError{c.name + " needs a suite on disk, not -: it reads keys from the terminal and saves to the file", seeHelp(c.name)}
	}
	return q, q.oneModule()
}

// oneModule rejects DIR/... where a command would take it for a directory name.
func (q request) oneModule() error {
	c := q.command
	if c.tree || (c.check == nil && c.write == nil && !c.screen) {
		return nil
	}
	for _, path := range []string{q.path, q.against, q.module} {
		if _, tree := treeRoot(path); tree {
			trees := namesWhere(func(c command) bool { return c.tree })
			return usageError{fmt.Sprintf("%s takes one module, not every module in %q", c.name, path), "DIR/... works with " + list(trees, "and")}
		}
	}
	return nil
}

// Run treats its streams as pipes. See RunTerminal.
func Run(ctx context.Context, args []string, in io.Reader, out, stderr io.Writer) int {
	return RunTerminal(ctx, args, in, out, stderr, Terminal{})
}

// RunTerminal returns the process exit code. Only test plan, verify and test go
// execute tools. The terminal changes how results look, never what they are, and
// lets tui open its view when in and out are the terminal's own files.
func RunTerminal(ctx context.Context, args []string, in io.Reader, out, stderr io.Writer, term Terminal) int {
	run := func() *ending {
		var e ending
		var err error
		if e.code, err = dispatch(ctx, args, in, out, &e, term); err != nil {
			complain(&e.stderr, err)
			e.code, e.save = 1, nil
		}
		return &e
	}
	// These stop their programs or restore the screen themselves, and must finish
	// doing so.
	if c, _, err := lookupAny(args); err == nil && (c.executes || c.screen) {
		return run().deliver(ctx, out, stderr)
	}
	e, ended := await(ctx, run)
	if !ended {
		return interrupted(ctx, stderr, 0)
	}
	return e.deliver(ctx, out, stderr)
}

func lookupAny(args []string) (command, []string, error) {
	if len(args) == 0 {
		return command{}, nil, nil
	}
	return lookup(args)
}

// dispatch writes to e. Only the interactive view gets the screen itself.
func dispatch(ctx context.Context, args []string, in io.Reader, screen io.Writer, e *ending, term Terminal) (int, error) {
	out, stderr := &e.out, &e.stderr
	emit := func(s string, err error) (int, error) {
		if err == nil {
			out.WriteString(s)
		}
		return 0, err
	}
	if len(args) == 0 {
		return emit(overview(), nil)
	}
	switch args[0] {
	case helpCmd, "-h", helpFlag:
		return emit(helpFor(args[1:]))
	case versionFlag:
		args = append([]string{versionCmd}, args[1:]...)
	case "skills":
		return 0, skillHint(args[1:], skillCommand(ctx, args[1:], out))
	}
	if len(args) > 1 && isHelpFlag(args[1]) {
		return emit(helpFor(args[:1]))
	}
	c, rest, err := lookup(args)
	if err != nil {
		return 1, err
	}
	q, err := parse(c, rest)
	if errors.Is(err, pflag.ErrHelp) {
		return emit(c.help(), nil)
	}
	if err != nil {
		return 1, err
	}
	switch c.name {
	case versionCmd:
		return emit("tftest "+version()+"\n", nil)
	case completionCmd:
		return emit(completion(q.path))
	case reportCmd:
		results, err := q.readReport(in, term.Input)
		if err != nil {
			return 1, err
		}
		return q.write(out, stderr, term, outcome{results: results}, localSource)
	}
	if q.path == "" {
		q.path = "."
	}
	if c.screen {
		return q.open(ctx, in, screen, term)
	}
	if c.write != nil && (c.check == nil || q.cases) {
		d, err := c.write(q, in)
		if err != nil {
			return 1, err
		}
		return d.write(out, stderr)
	}
	return q.runCheck(ctx, in, e, term)
}

func (q request) runCheck(ctx context.Context, in io.Reader, e *ending, term Terminal) (int, error) {
	known, err := q.openLedger()
	if err != nil {
		return 1, err
	}
	seen := q.tour(ctx, in)
	source := seen.source
	if q.command.executes {
		source = moduleSource // pkg/native reads its own copy of the module
	}
	if known == nil {
		o := collect(seen, nil)
		if q.command.caveat != "" {
			o.modules = append(o.modules, q.command.caveat)
		}
		return q.write(&e.out, &e.stderr, term, o, source)
	}
	if ctx.Err() != nil {
		return 1, errInterrupted // an incomplete run must not replace a baseline
	}
	o, save := known.apply(seen)
	e.save = save
	return q.write(&e.out, &e.stderr, term, o, source)
}

// write sends the report to stdout. Every format gets the same exit code.
func (q request) write(out, stderr io.Writer, term Terminal, o outcome, source sourceFunc) (int, error) {
	format, color := term.present(q.format, q.color)
	notes := slices.Concat(o.modules, o.baseline)
	if format == formatPretty {
		open, known := o.split()
		return o.exitCode(), ui.Render(out, q.command.name, open, ui.Options{
			Color: color, Width: term.Width, Height: term.Height, Source: source, Target: q.target(), Known: known, Notes: notes,
		})
	}
	if err := o.report(out, format); err != nil {
		return 1, err
	}
	if format != formatText {
		// The document has no place for these, and it must stay parseable.
		for _, note := range notes {
			fmt.Fprintln(stderr, "tftest:", terminal.Clean(note))
		}
		return o.exitCode(), nil
	}
	for _, note := range notes {
		if _, err := fmt.Fprintln(out, terminal.Clean(note)); err != nil {
			return 1, err
		}
	}
	return o.exitCode(), nil
}

// target is what the person typed to select the module, for suggested commands.
func (q request) target() []string {
	switch {
	case q.suite == "-" || q.stdin || (q.suite == "" && q.path == ""):
		return nil
	case q.suite != "":
		return []string{"--" + suiteFlag.name, q.suite}
	}
	return []string{q.path}
}

func generate(q request, in io.Reader) (document, error) {
	s, err := q.readSuite(in)
	if err != nil {
		return document{}, err
	}
	b, err := native.Generate(s)
	return document{text: string(b)}, err
}

func (q request) readReport(in io.Reader, keyboard bool) ([]diagnostic.Result, error) {
	if q.path == "" && keyboard {
		return nil, usageError{"report needs a FILE or piped JSON", "Example: " + q.command.example}
	}
	if q.path != "" && !q.stdin {
		f, err := os.Open(q.path)
		if err != nil {
			return nil, usageError{"cannot read report " + q.path, seeHelp(reportCmd)}
		}
		defer f.Close()
		in = f
	}
	results, err := report.Read(in)
	if err != nil {
		return nil, usageError{err.Error(), "Write one with tftest COMMAND --format json"}
	}
	return results, nil
}

type sourceFunc = func(filename string) ([]byte, error)

const maxSource = 4 << 20

var errNoSource = errors.New("no source to show")

// moduleSource returns only Terraform files. A suite holds case values.
func moduleSource(name string) ([]byte, error) {
	return readTerraform(name, func() (fs.File, error) { return os.Open(name) }, os.Stat)
}

// localSource serves names that came from a document rather than from a check, so
// it stays inside the working directory.
func localSource(name string) ([]byte, error) {
	root, err := os.OpenRoot(".")
	if err != nil {
		return nil, errNoSource
	}
	defer root.Close()
	return readTerraform(name, func() (fs.File, error) { return root.Open(name) }, root.Stat)
}

// Stat before opening: opening a named pipe would block.
func readTerraform(name string, open func() (fs.File, error), stat func(string) (fs.FileInfo, error)) ([]byte, error) {
	if filepath.Ext(name) != ".tf" {
		return nil, errNoSource
	}
	if info, err := stat(name); err != nil || !info.Mode().IsRegular() || info.Size() > maxSource {
		return nil, errNoSource
	}
	f, err := open()
	if err != nil {
		return nil, errNoSource
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, maxSource))
}

// skillHint adds the next step to an error from the skill installer, which owns
// its own parser and wording.
func skillHint(args []string, err error) error {
	if err == nil {
		return nil
	}
	near := ""
	var unknown *pflag.NotExistError
	if args[0] != subcommands("skills")[0] {
		if sub := closest(args[0], subcommands("skills")); sub != "" {
			near = didYouMean("skills " + sub)
		}
	} else if errors.As(err, &unknown) {
		if name := closest(unknown.GetSpecifiedName(), flagNames(commandNamed(skillsCmd))); name != "" {
			near = "Did you mean --" + name + "?"
		}
	}
	return usageError{err.Error(), near}
}

// noSuiteError tells a suite that is not there from one that cannot be read.
type noSuiteError struct{ path string }

func (e noSuiteError) Error() string { return "cannot read suite " + e.path }

// readSuite is the one place a suite is opened. The suite of a directory was
// found, so it must be a regular file. Only --suite can mean a pipe, as in
// --suite <(command).
func (q request) readSuite(in io.Reader) (contract.Suite, error) {
	path, read := q.suite, os.ReadFile
	switch path {
	case "":
		path, read = disk.Join(q.path, suiteFile), disk.Read
	case "-":
		// Its module is relative to the working directory, like any other path.
		path, read = "<stdin>", func(string) ([]byte, error) { return io.ReadAll(in) }
	}
	data, err := read(path)
	switch {
	case errors.Is(err, fs.ErrNotExist), errors.Is(err, syscall.ENOTDIR):
		return contract.Suite{}, noSuiteError{path}
	case errors.Is(err, disk.ErrNotRegular), errors.Is(err, disk.ErrDangling):
		return contract.Suite{}, fmt.Errorf("cannot read suite %s: %w", path, err)
	case err != nil:
		return contract.Suite{}, fmt.Errorf("cannot read suite %s", path)
	}
	s, err := contract.ParseSuite(data)
	if err != nil {
		return contract.Suite{}, fmt.Errorf("%s: %w", path, err)
	}
	s.Module = disk.Join(filepath.Dir(disk.Follow(path)), s.Module)
	return s, nil
}

func problem(code, msg string) []diagnostic.Result {
	return []diagnostic.Result{diagnostic.New(diagnostic.Error, code, "tftest", msg, hcl.Range{})}
}

// evidence is what a check read, each part once. Its results are about this and
// not about what the files hold by the time someone reads the report.
type evidence struct {
	suite  contract.Suite   // without a module when it could not be read
	module *contract.Module // nil when it was not read
	source map[string][]byte
}

// load is how a command reads a module it judges. The module carries the choice
// of engines, and a second module does not inherit it from the first.
func (q request) load(dir string) (evidence, []diagnostic.Result) {
	texts := disk.Sources(dir)
	m, issues := contract.Load(dir)
	return evidence{module: q.judge(m), source: disk.Unchanged(texts)}, issues
}

func (q request) judge(m *contract.Module) *contract.Module {
	if m != nil {
		m.OlderEngines = q.olderEngines
	}
	return m
}

func (q request) readSource(r io.Reader) (evidence, []diagnostic.Result) {
	if !q.stdin {
		return q.load(q.path)
	}
	b, err := io.ReadAll(r)
	if err != nil {
		return evidence{}, problem("stdin", "cannot read standard input")
	}
	const name = "<stdin>"
	m, issues := contract.Parse(name, b)
	return evidence{module: q.judge(m), source: map[string][]byte{name: b}}, issues
}

// readBoth reads the suite and then the module it names.
func (q request) readBoth(in io.Reader) (evidence, []diagnostic.Result, error) {
	s, err := q.readSuite(in)
	if err != nil {
		return evidence{}, nil, err
	}
	read, issues := q.load(s.Module)
	read.suite = s
	return read, issues, nil
}
