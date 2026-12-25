package cli

import (
	"context"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/Excoriate/tftest/internal/disk"
	"github.com/Excoriate/tftest/pkg/contract"
	"github.com/Excoriate/tftest/pkg/diagnostic"
	"github.com/Excoriate/tftest/pkg/native"
	"github.com/spf13/pflag"
)

const (
	generateCmd   = "generate"
	reportCmd     = "report"
	completionCmd = "completion"
	versionCmd    = "version"
	mutateCmd     = "mutate"
	formatJUnit   = "junit"
	helpCmd       = "help"
	tuiCmd        = "tui"
	skillsCmd     = "skills install"

	helpFlag    = "--help"
	versionFlag = "--version"
)

// What a value is, so completion can offer the right thing.
type valueKind int

const (
	otherValue valueKind = iota
	filePath
	dirPath
)

type flagSpec struct {
	name, value, usage string // an empty value is a switch
	kind               valueKind
	choices            []string
	required           bool // checked by parse
	inUsage            bool // needed, but the check itself reports its absence
	nonempty           bool // an empty value is a mistake, not the default
	bind               func(fs *pflag.FlagSet, q *request, name string)
}

type argSpec struct {
	name, usage string // an empty name means the command takes no argument
	kind        valueKind
	choices     []string
	source      bool // a .tf file also works
	stdin       bool // - means standard input
	required    bool
}

type checkFunc func(context.Context, request, io.Reader) ([]diagnostic.Result, evidence)

// command is everything the parser, help, completion and suggestions know.
type command struct {
	name, group, purpose, example string

	arg      argSpec
	flags    []flagSpec
	notes    string // extra help paragraphs
	executes bool   // runs Terraform or Go
	tree     bool   // PATH may be DIR/...
	versions bool   // PATH and --suite are independent
	screen   bool   // opens the interactive view
	caveat   string // printed with every report

	check checkFunc
	write func(request, io.Reader) (document, error) // instead of a report
}

const (
	groupOffline = "Offline"
	groupPipes   = "Pipes and shell"
	groupSkills  = "Agent setup · local files only"
	groupExecute = "Explicit execution · trusted code only"
)

var groups = []string{groupOffline, groupPipes, groupSkills, groupExecute}

var (
	formatFlag = flagSpec{
		name: "format", value: "FORMAT", choices: []string{formatPretty, formatText, "json", formatJUnit, "sarif"},
		usage: "pretty at a terminal, text in a pipe, json, junit or sarif",
		bind:  func(fs *pflag.FlagSet, q *request, name string) { fs.StringVar(&q.format, name, "", "") },
	}
	colorFlag = flagSpec{
		name: "color", value: "WHEN", choices: []string{colorAuto, colorAlways, colorNever},
		usage: "auto, always or never; only pretty uses color (auto)",
		bind:  func(fs *pflag.FlagSet, q *request, name string) { fs.StringVar(&q.color, name, colorAuto, "") },
	}
	suiteFlag = flagSpec{
		name: "suite", value: "FILE", kind: filePath, nonempty: true,
		usage: "Suite file, or - for stdin, instead of PATH/tftest.yaml",
		bind:  func(fs *pflag.FlagSet, q *request, name string) { fs.StringVar(&q.suite, name, "", "") },
	}
	viewSuiteFlag = flagSpec{
		name: "suite", value: "FILE", kind: filePath, nonempty: true,
		usage: "Suite file instead of PATH/tftest.yaml",
		bind:  suiteFlag.bind,
	}
	againstFlag = flagSpec{
		name: "against", value: "NEW_DIR", kind: dirPath, required: true,
		usage: "Candidate module to compare with",
		bind:  func(fs *pflag.FlagSet, q *request, name string) { fs.StringVar(&q.against, name, "", "") },
	}
	baselineFlag = flagSpec{
		name: "baseline", value: "FILE", kind: filePath, nonempty: true,
		usage: "Do not fail on the failures recorded in FILE",
		bind:  func(fs *pflag.FlagSet, q *request, name string) { fs.StringVar(&q.baseline, name, "", "") },
	}
	writeBaselineFlag = flagSpec{
		name: "write-baseline", value: "FILE", kind: filePath, nonempty: true,
		usage: "Record the current failures in FILE",
		bind:  func(fs *pflag.FlagSet, q *request, name string) { fs.StringVar(&q.writeBaseline, name, "", "") },
	}

	thoroughFlag = flagSpec{
		name: "thorough", usage: "Also try swapped && and ||, dropped ^ and $, and changed allowed values",
		bind: func(fs *pflag.FlagSet, q *request, name string) { fs.BoolVar(&q.thorough, name, false, "") },
	}
	olderFlag = flagSpec{
		name: "older-engines", usage: "Also hold rules to Terraform before 1.12 and OpenTofu before 1.10",
		bind: func(fs *pflag.FlagSet, q *request, name string) { fs.BoolVar(&q.olderEngines, name, false, "") },
	}
	casesFlag = flagSpec{
		name: "cases", usage: "Print the calls that differ as suite YAML instead of a report",
		bind: func(fs *pflag.FlagSet, q *request, name string) { fs.BoolVar(&q.cases, name, false, "") },
	}
	moduleFlag = flagSpec{
		name: "module", value: "DIR", kind: dirPath, nonempty: true,
		usage: "Module the file tests (its directory, or the parent of tests)",
		bind:  func(fs *pflag.FlagSet, q *request, name string) { fs.StringVar(&q.module, name, "", "") },
	}
	engineFlag = flagSpec{
		name: "engine", value: "NAME", choices: []string{string(native.Terraform), string(native.Tofu)},
		usage: "Program to run, terraform or tofu (terraform)",
		bind: func(fs *pflag.FlagSet, q *request, name string) {
			fs.StringVar(&q.engine, name, string(native.Terraform), "")
		},
	}

	sourceArg = argSpec{name: "PATH", kind: filePath, source: true, stdin: true, usage: "Module directory, a .tf file, or - for stdin (default .)"}
	suiteArg  = argSpec{name: "PATH", kind: dirPath, usage: "Directory that holds tftest.yaml (default .)"}
)

const suiteNote = `With --suite, the file's module is relative to that file. With --suite - it is
relative to the working directory.`

const olderNote = `By default rules are judged as Terraform 1.12 and later and OpenTofu 1.10 and later
do. Earlier versions refuse && or || beside a null or failed operand. With
--older-engines, a rule that relies on that is unknown.`

const valuesNote = "It prints input values. Review them before you share the output."

const treeNote = `PATH can end in /... to check every module below a directory, as in modules/...
It skips .terraform, .terragrunt-cache, .git and links. A module it cannot read
fails the run. One with nothing to check is named and does not decide the exit code,
unless no module had anything to check.

A baseline sets known failures aside so that only new ones fail. They stay in the
report. An error or an unknown is never known. One file can serve all commands.
--write-baseline replaces what it holds for this command and PATH, and keeps the
exit code of the run. Keep FILE beside the suite: it holds a digest of each failing
case, and a short value can be guessed from its digest.`

// commands is the one place a command is described.
var commands = []command{
	{
		name: "inspect", group: groupOffline, purpose: "List inputs, outputs and locals",
		arg: sourceArg, flags: []flagSpec{formatFlag, colorFlag},
		example: "tftest inspect examples/catalog",
		check:   onSource(func(m *contract.Module, _ request) []diagnostic.Result { return contract.Inspect(m) }),
	},
	{
		name: "lint", group: groupOffline, purpose: "Check validation patterns and defaults",
		arg: sourceArg, flags: []flagSpec{baselineFlag, writeBaselineFlag, olderFlag, formatFlag, colorFlag}, tree: true,
		example: "tftest lint examples/names",
		check:   onSource(func(m *contract.Module, _ request) []diagnostic.Result { return contract.Lint(m) }),
	},
	{
		name: "test inputs", group: groupOffline, purpose: "Compare accept/reject cases with the module",
		arg: suiteArg, flags: []flagSpec{suiteFlag, baselineFlag, writeBaselineFlag, olderFlag, formatFlag, colorFlag}, notes: suiteNote, tree: true,
		example: "tftest test inputs examples/names",
		check: onSuite(func(m *contract.Module, s contract.Suite, _ request) []diagnostic.Result {
			return contract.TestInputs(m, s)
		}),
	},
	{
		name: "coverage", group: groupOffline, purpose: "Find rules missing positive or isolated negative cases",
		arg: suiteArg, flags: []flagSpec{suiteFlag, baselineFlag, writeBaselineFlag, olderFlag, formatFlag, colorFlag}, notes: suiteNote, tree: true,
		example: "tftest coverage examples/names",
		check: onSuite(func(m *contract.Module, s contract.Suite, _ request) []diagnostic.Result {
			return contract.Coverage(m, s)
		}),
	},
	{
		name: mutateCmd, group: groupOffline, purpose: "Disable rules and flip comparison edges in memory",
		arg: suiteArg, flags: []flagSpec{thoroughFlag, suiteFlag, baselineFlag, writeBaselineFlag, olderFlag, formatFlag, colorFlag}, tree: true,
		notes:   "A surviving edit is a gap in the suite. tftest suggest looks for the missing case.\n" + suiteNote,
		example: "tftest mutate examples/names",
		check: onSuite(func(m *contract.Module, s contract.Suite, q request) []diagnostic.Result {
			if q.thorough {
				results, _, _ := contract.Challenge(context.Background(), m, s) // nothing stops it
				return results
			}
			return contract.Mutate(m, s)
		}),
	},
	{
		name: "suggest", group: groupOffline, purpose: "Print cases for the edits your suite misses",
		arg: suiteArg, flags: []flagSpec{suiteFlag, olderFlag}, write: suggest,
		notes: `Prints suite YAML. Each case is one the edited module gets wrong. Its expect is
what your module does today, which may be the bug: decide for each one.
An edit without a suggestion can still matter. It is listed on stderr, and the
exit code is then 2.
` + valuesNote + "\n" + suiteNote,
		example: "tftest suggest --suite examples/weak.yaml",
	},
	{
		name: "boundaries", group: groupOffline, purpose: "Probe values next to numeric and string-length limits",
		arg: sourceArg, flags: []flagSpec{olderFlag, formatFlag, colorFlag},
		example: "tftest boundaries examples/names",
		check:   onSource(func(m *contract.Module, _ request) []diagnostic.Result { return contract.Boundaries(m) }),
	},
	{
		name: "property", group: groupOffline, purpose: "Sample one variable across a range it must accept",
		arg: sourceArg,
		flags: []flagSpec{
			{
				name: "var", value: "NAME", usage: "Variable to sample", required: true,
				bind: func(fs *pflag.FlagSet, q *request, name string) { fs.StringVar(&q.property.Variable, name, "", "") },
			},
			{
				name: "min", value: "N", usage: "Lowest number or string length, inclusive", required: true,
				bind: func(fs *pflag.FlagSet, q *request, name string) { fs.IntVar(&q.property.Min, name, 0, "") },
			},
			{
				name: "max", value: "N", usage: "Highest number or string length, inclusive", required: true,
				bind: func(fs *pflag.FlagSet, q *request, name string) { fs.IntVar(&q.property.Max, name, 0, "") },
			},
			{
				name: "count", value: "N", usage: "Number of samples (1000)",
				bind: func(fs *pflag.FlagSet, q *request, name string) { fs.IntVar(&q.property.Count, name, 1000, "") },
			},
			{
				name: "seed", value: "N", usage: "Reproduction seed, 0 or more (1)",
				bind: func(fs *pflag.FlagSet, q *request, name string) { fs.Uint64Var(&q.property.Seed, name, 1, "") },
			},
			olderFlag, formatFlag, colorFlag,
		},
		example: "tftest property examples/names --var name --min 3 --max 8",
		check: onSource(func(m *contract.Module, q request) []diagnostic.Result {
			return contract.CheckProperty(m, q.property)
		}),
	},
	{
		name: "init", group: groupOffline, purpose: "Draft a suite from what a module does today",
		arg: sourceArg, flags: []flagSpec{olderFlag}, write: draft,
		notes: `Prints suite YAML and writes no file. It records today's behavior, bugs included,
so review every case. Exit 2 means some rules need cases you write yourself.
` + valuesNote,
		example: "tftest init examples/names",
	},
	{
		name: "computed", group: groupOffline, purpose: "Show which inputs can be unknown until apply", caveat: computedCaveat,
		arg: suiteArg, flags: []flagSpec{suiteFlag, olderFlag, formatFlag, colorFlag}, check: onSuite(computed),
		notes: `Each answer holds for the accepted cases in the suite:
  plan              plan settles the rule, count or for_each
  can-wait          plan can pass and leave the rule until apply
  must-be-known     plan fails, because count or for_each needs the value
  engine-dependent  Terraform 1.12 and OpenTofu 1.10 changed the answer;
                    unknown with --older-engines
  undecided         TFTest makes no claim, or the caller's value decides
` + suiteNote,
		example: "tftest computed examples/names",
	},
	{
		name: "release", group: groupOffline, purpose: "Look for calls a new version would break",
		arg:      argSpec{name: "OLD_DIR", kind: dirPath, usage: "Module as callers use it today (default .)"},
		flags:    []flagSpec{againstFlag, suiteFlag, casesFlag, olderFlag, formatFlag, colorFlag},
		versions: true, caveat: releaseCaveat, write: releaseCases,
		notes: `It searches for calls itself, and also uses OLD_DIR/tftest.yaml or --suite when
there is one. Use compare to replay only your own cases.
With --cases it prints input values. Review them before you share the output.
` + releaseCaveat,
		example: "tftest release examples/names --against examples/tighter",
		check:   checkRelease,
	},
	{
		name: "import", group: groupOffline, purpose: "Turn a .tftest.hcl file into a suite",
		arg:   argSpec{name: "FILE", kind: filePath, stdin: true, required: true, usage: "Native test file, or - for stdin"},
		flags: []flagSpec{moduleFlag},
		write: func(q request, in io.Reader) (document, error) {
			q.path, q.module = disk.Follow(q.path), disk.Follow(q.module) // it names places beside them
			return importTests(q, in)
		},
		notes: `Prints suite YAML. A run that expects one variable to fail becomes a rejected
case; other runs become accepted cases. Anything left out is listed on stderr, and
the exit code is then 2. Values in .tfvars files are not read.
` + valuesNote,
		example: "tftest import tests/names.tftest.hcl",
	},
	{
		name: "compare", group: groupOffline, purpose: "Replay a passing suite against a changed module",
		arg: suiteArg, flags: []flagSpec{againstFlag, suiteFlag, olderFlag, formatFlag, colorFlag},
		notes:   "It checks only the cases in your suite. Use release to search for other calls that break.\n" + suiteNote,
		example: "tftest compare examples/names --against examples/tighter",
		check:   compare,
	},
	{
		name: tuiCmd, group: groupOffline, purpose: "Decide on suggested cases one at a time, on screen",
		arg: suiteArg, flags: []flagSpec{viewSuiteFlag, olderFlag}, screen: true,
		notes: `Opens a full-screen view that shows each rule, the cases that protect it and a
suggested case for what they miss. It shows input values from your suite.

It can change one file, the suite, and only after you accept a case. No other
command changes a suite. To see the same without a terminal, run tftest coverage
and tftest suggest.

Exit 0 when you close it, 1 for an error or an interruption.`,
		example: "tftest tui examples/names",
	},
	{
		name: versionCmd, group: groupOffline, purpose: "Show the installed build version",
		example: "tftest version",
	},
	{
		name: generateCmd, group: groupOffline, purpose: "Print plan-only .tftest.hcl (includes case values)",
		arg: suiteArg, flags: []flagSpec{suiteFlag}, write: generate,
		notes:   "Writes HCL, not a report. Review it before sharing: it contains your case values.\n" + suiteNote,
		example: "tftest generate examples/names",
	},
	{
		name: reportCmd, group: groupPipes, purpose: "Read TFTest JSON and write it in any format",
		arg:   argSpec{name: "FILE", kind: filePath, stdin: true, usage: "Report written with --format json, or - for stdin (default -)"},
		flags: []flagSpec{formatFlag, colorFlag},
		notes: `Other tools can filter or add results in between. The exit code comes from the
results that arrive, so filtering out a failure also removes it from the exit code.
Counts are recomputed. A field or status TFTest does not know is an error.`,
		example: "tftest lint examples/names --format json | tftest report --format junit",
	},
	{
		name: completionCmd, group: groupPipes, purpose: "Print a completion script for your shell",
		arg: argSpec{name: "SHELL", usage: "bash, zsh or fish", choices: []string{"bash", "zsh", "fish"}},
		notes: `The script is plain text and never runs tftest. To load it in each new shell:
  bash  add to ~/.bashrc:  source <(tftest completion bash)
        with the bash 3.2 that macOS ships:  eval "$(tftest completion bash)"
  zsh   add to ~/.zshrc after compinit:  source <(tftest completion zsh)
  fish  tftest completion fish > ~/.config/fish/completions/tftest.fish`,
		example: "tftest completion zsh",
	},
	{
		name: helpCmd, group: groupPipes, purpose: "Explain one command",
		arg:     argSpec{name: "COMMAND", usage: "Any command, such as lint or test inputs"},
		example: "tftest help test inputs",
	},
	{
		name: skillsCmd, group: groupSkills, purpose: "Add tftest to .agents/skills in this directory",
		flags: []flagSpec{
			{name: "agent", value: "NAME", usage: "codex, claude, copilot or cursor (codex)", choices: []string{"codex", "claude", "copilot", "cursor"},
				bind: func(fs *pflag.FlagSet, q *request, name string) { fs.StringVar(&q.skill.agent, name, "codex", "") }},
			{name: "global", usage: "Use your home directory",
				bind: func(fs *pflag.FlagSet, q *request, name string) { fs.BoolVar(&q.skill.global, name, false, "") }},
			{name: "dry-run", usage: "Show what would change without writing",
				bind: func(fs *pflag.FlagSet, q *request, name string) { fs.BoolVar(&q.skill.preview, name, false, "") }},
		},
		example: "tftest skills install --dry-run",
	},
	{
		name: "test plan", group: groupExecute, purpose: "Run generated tests with Terraform in a temporary directory",
		arg: suiteArg, flags: []flagSpec{suiteFlag, engineFlag, formatFlag, colorFlag}, notes: suiteNote,
		example: "tftest test plan examples/names", executes: true,
		check: executing(func(ctx context.Context, q request, in io.Reader) []diagnostic.Result {
			s, err := q.awaitSuite(ctx, in)
			if err != nil {
				return problem("suite", err.Error())
			}
			ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
			defer cancel()
			return native.PlanWith(ctx, s.Module, s, native.Engine(q.engine))
		}),
	},
	{
		name: "verify", group: groupExecute, purpose: "Ask Terraform or OpenTofu whether TFTest is right",
		arg: suiteArg, flags: []flagSpec{suiteFlag, engineFlag, formatFlag, colorFlag}, executes: true,
		notes: `It compares verdicts, not your expectations: PASS means TFTest and the engine agree
about a value, even when the suite expects something else. ERROR means they
disagree. Run test inputs for your expectations.
` + suiteNote,
		example: "tftest verify examples/names",
		check: executing(func(ctx context.Context, q request, in io.Reader) []diagnostic.Result {
			s, err := q.awaitSuite(ctx, in)
			if err != nil {
				return problem("suite", err.Error())
			}
			ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
			defer cancel()
			return native.Verify(ctx, s.Module, s, native.Engine(q.engine))
		}),
	},
	{
		name: "test go", group: groupExecute, purpose: "Run one Go test by exact name (may deploy)",
		arg: argSpec{name: "PATH", kind: dirPath, usage: "Go package directory (default .)"},
		flags: []flagSpec{
			{
				name: "run", value: "TestName", usage: "Exact name of one top-level test", inUsage: true,
				bind: func(fs *pflag.FlagSet, q *request, name string) { fs.StringVar(&q.run, name, "", "") },
			},
			formatFlag, colorFlag,
		},
		example: "tftest test go ./test --run TestPlan", executes: true,
		check: executing(func(ctx context.Context, q request, _ io.Reader) []diagnostic.Result {
			return native.GoTest(ctx, q.path, q.run)
		}),
	},
}

// executing marks a check whose module pkg/native reads itself.
func executing(check func(context.Context, request, io.Reader) []diagnostic.Result) checkFunc {
	return func(ctx context.Context, q request, in io.Reader) ([]diagnostic.Result, evidence) {
		return check(ctx, q, in), evidence{}
	}
}

func onSource(check func(*contract.Module, request) []diagnostic.Result) checkFunc {
	return func(_ context.Context, q request, in io.Reader) ([]diagnostic.Result, evidence) {
		read, issues := q.readSource(in)
		if len(issues) > 0 {
			return issues, read
		}
		return check(read.module, q), read
	}
}

func onSuite(check func(*contract.Module, contract.Suite, request) []diagnostic.Result) checkFunc {
	return func(_ context.Context, q request, in io.Reader) ([]diagnostic.Result, evidence) {
		read, issues, err := q.readBoth(in)
		if err != nil {
			return problem("suite", err.Error()), read
		}
		if len(issues) > 0 {
			return issues, read
		}
		return check(read.module, read.suite, q), read
	}
}

func compare(_ context.Context, q request, in io.Reader) ([]diagnostic.Result, evidence) {
	read, issues, err := q.readBoth(in)
	if err != nil {
		return problem("suite", err.Error()), read
	}
	if len(issues) > 0 {
		return issues, read
	}
	next, issues := q.load(q.against)
	maps.Copy(read.source, next.source)
	if len(issues) > 0 {
		return issues, read
	}
	return contract.Compare(read.module, next.module, read.suite), read
}

func (c command) flag(name string) (flagSpec, bool) {
	i := slices.IndexFunc(c.flags, func(f flagSpec) bool { return f.name == name })
	if i < 0 {
		return flagSpec{}, false
	}
	return c.flags[i], true
}

func (c command) readsSource() bool { return c.arg.source }

func (c command) readsSuite() bool {
	_, ok := c.flag(suiteFlag.name)
	return ok && !c.versions
}

// namesWhere lists command names in table order.
func namesWhere(keep func(command) bool) []string {
	var names []string
	for _, c := range commands {
		if keep(c) {
			names = append(names, c.name)
		}
	}
	return names
}

// subcommands returns the second words that follow a first word such as test.
func subcommands(first string) []string {
	var subs []string
	for _, c := range commands {
		if sub, ok := strings.CutPrefix(c.name, first+" "); ok {
			subs = append(subs, sub)
		}
	}
	return subs
}

// lookup finds the command that args start with and returns what follows it.
func lookup(args []string) (command, []string, error) {
	name, rest := args[0], args[1:]
	subs := subcommands(name)
	if len(subs) > 0 {
		if len(rest) == 0 {
			return command{}, nil, usageError{
				msg:  fmt.Sprintf("%s needs a subcommand: %s", name, list(subs, "or")),
				hint: seeHelp(name),
			}
		}
		name, rest = name+" "+rest[0], rest[1:]
	}
	for _, c := range commands {
		if c.name == name {
			return c, rest, nil
		}
	}
	return command{}, nil, unknownCommand(args, subs)
}

func list(items []string, last string) string {
	if len(items) < 2 {
		return strings.Join(items, "")
	}
	return strings.Join(items[:len(items)-1], ", ") + " " + last + " " + items[len(items)-1]
}

func (f flagSpec) label() string { return strings.TrimSpace("--" + f.name + " " + f.value) }

func (c command) usageLine() string {
	line := "tftest " + c.name
	if c.arg.name != "" {
		if c.name == completionCmd || c.arg.required {
			line += " " + c.arg.name
		} else {
			line += " [" + c.arg.name + "]"
		}
	}
	for _, f := range c.flags {
		if f.required || f.inUsage {
			line += " " + f.label()
		}
	}
	if len(c.flags) > 0 {
		line += " [flags]"
	}
	return line
}

func (c command) help() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s\n\nUsage: %s\n\n", c.purpose, c.usageLine())
	width := 17
	for _, f := range c.flags {
		width = max(width, len(f.label()))
	}
	row := func(label, usage string) { fmt.Fprintf(&b, "  %-*s %s\n", width, label, usage) }
	if c.arg.name != "" {
		row(c.arg.name, c.arg.usage)
		b.WriteByte('\n')
	}
	for _, f := range c.flags {
		usage := f.usage
		if f.required || f.inUsage {
			usage += " (required)"
		}
		row(f.label(), usage)
	}
	row("-h, --help", "Show this help")
	if c.notes != "" {
		fmt.Fprintf(&b, "\n%s\n", c.notes)
	}
	if c.tree {
		fmt.Fprintf(&b, "\n%s\n", treeNote)
	}
	if _, ok := c.flag(olderFlag.name); ok {
		fmt.Fprintf(&b, "\n%s\n", olderNote)
	}
	if c.executes {
		b.WriteString("\nThis command runs Terraform or Go with your access. Use it only with code you trust.\n")
	}
	if c.check != nil || c.name == reportCmd {
		b.WriteString("\n" + exitCodes + "\n")
	}
	if c.write != nil && c.name != generateCmd {
		b.WriteString("\n" + yamlCodes + "\n")
	}
	fmt.Fprintf(&b, "\nExample\n  %s\n", c.example)
	return b.String()
}

const (
	title     = "TFTest · Terraform testing in Go\n\nUsage: tftest COMMAND [PATH] [flags]\n"
	yamlCodes = "When it prints YAML: exit 0 complete, 1 error, 2 something is missing (see stderr)."
	exitCodes = "Exit 0 passed, 1 failed or error, 2 unknown or nothing to check."
)

func commandList(group string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "\n%s\n", group)
	for _, c := range commands {
		if c.group == group {
			fmt.Fprintf(&b, "  %-15s %s\n", c.name, c.purpose)
		}
	}
	return b.String()
}

// overview answers a bare tftest: what exists and what to type next.
func overview() string {
	var b strings.Builder
	b.WriteString(title)
	for _, g := range groups {
		b.WriteString(commandList(g))
	}
	b.WriteString("\nStart with tftest lint in a module directory. Nothing runs or connects.\n" +
		"Run tftest help COMMAND for its flags, or tftest --help for everything.\n")
	return b.String()
}

func fullHelp() string {
	var b strings.Builder
	b.WriteString(title)
	for _, g := range groups {
		b.WriteString(commandList(g))
	}
	sources := list(namesWhere(command.readsSource), "and")
	suites := list(namesWhere(func(c command) bool { return c.readsSuite() && !c.screen }), "and")
	trees := list(namesWhere(func(c command) bool { return c.tree }), "and")
	fmt.Fprintf(&b, `
PATH defaults to the current directory.
%s also accept a .tf file or - for stdin.
%s read PATH/tftest.yaml.
For those commands, use --suite FILE instead of PATH to select a different suite,
or --suite - to read it from stdin.
%s also accept DIR/... for every module below DIR,
and --baseline FILE to fail only on new failures.

Output
  --format        %s
  --color         %s
                  auto also respects NO_COLOR and TERM=dumb
%s
Errors in how a command was typed go to stderr and exit 1.

Examples
  tftest test inputs examples/names
  %s

Run tftest help COMMAND, or tftest COMMAND --help, for one command.
`, sources, suites, trees, formatFlag.usage, colorFlag.usage, exitCodes, commandNamed(reportCmd).example)
	return b.String()
}

// commandNamed is for names written in this package, so the name always exists.
func commandNamed(name string) command {
	return commands[slices.IndexFunc(commands, func(c command) bool { return c.name == name })]
}

// helpFor resolves the words after help, or the command before --help.
func helpFor(words []string) (string, error) {
	if len(words) == 0 || isHelpFlag(words[0]) {
		return fullHelp(), nil
	}
	if words[0] == "skills" && (len(words) == 1 || slices.Contains(subcommands("skills"), words[1])) {
		return skillsHelp, nil
	}
	if subs := subcommands(words[0]); len(subs) > 0 && (len(words) == 1 || isHelpFlag(words[1])) {
		return groupHelp(words[0], subs), nil
	}
	c, rest, err := lookup(words)
	if err != nil {
		return "", err
	}
	if len(rest) > 0 && !isHelpFlag(rest[0]) {
		return "", usageError{msg: fmt.Sprintf("help takes one command, not %q as well", rest[0]), hint: seeHelp(c.name)}
	}
	return c.help(), nil
}

func groupHelp(first string, subs []string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Usage: tftest %s %s\n\n", first, strings.Join(subs, "|"))
	for _, c := range commands {
		if strings.HasPrefix(c.name, first+" ") {
			fmt.Fprintf(&b, "  %-15s %s\n", c.name, c.purpose)
		}
	}
	fmt.Fprintf(&b, "\nRun tftest help %s %s for one of them.\n", first, subs[0])
	return b.String()
}

func isHelpFlag(s string) bool { return s == "-h" || s == helpFlag }
