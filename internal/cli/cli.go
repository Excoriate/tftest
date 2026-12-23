// Package cli translates command-line requests into TFTest library calls.
package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime/debug"
	"time"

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

const help = `TFTest · Terraform testing in Go

Usage: tftest COMMAND [PATH] [flags]

Offline
  inspect         List inputs, outputs and locals
  lint            Check validation patterns and defaults
  test inputs     Compare accept/reject cases with the module
  coverage        Find rules missing positive or isolated negative cases
  mutate          Disable rules and flip comparison edges in memory
  boundaries      Probe values next to numeric and string-length limits
  property        Check --var NAME --min N --max N [--count 1000 --seed 1]
  compare         Replay a passing suite against --against NEW_DIR
  version         Show the installed build version
  generate        Print plan-only .tftest.hcl (includes case values)

Agent setup · local files only
  skills install  Add tftest to .agents/skills in this directory
                  See tftest skills --help for --agent, --global and --dry-run

Explicit execution · trusted code only
  test plan       Run generated tests with Terraform in a temporary directory
  test go         Run one Go test in PATH with --run TestName (may deploy)

PATH defaults to the current directory. Source checks (inspect, lint, boundaries
and property) also accept a .tf file or - for stdin.
test inputs, coverage, mutate, compare, generate and test plan read PATH/tftest.yaml.
For those commands, use --suite FILE instead of PATH to select a different suite.
Reports: --format text|json|junit|sarif. Exit 0 passed, 1 failed/error, 2 unknown/empty.
Example: tftest test inputs examples/names
`

const (
	inspectCmd    = "inspect"
	boundariesCmd = "boundaries"
	planCmd       = "test plan"
	goCmd         = "test go"
	inputsCmd     = "test inputs"
	compareCmd    = "compare"
	generateCmd   = "generate"
	propertyCmd   = "property"
)

type request struct {
	command, path, format, suite, against, run string
	property                                   contract.Property
}

func parse(args []string) (request, error) {
	var q request
	q.command, args = args[0], args[1:]
	if q.command == "test" && len(args) > 0 {
		q.command += " " + args[0]
		args = args[1:]
	}
	fs := pflag.NewFlagSet("tftest", pflag.ContinueOnError)
	fs.SetOutput(io.Discard)
	if q.command != generateCmd {
		fs.StringVar(&q.format, "format", "text", "output format")
	}
	switch q.command {
	case inputsCmd, "coverage", "mutate", planCmd, compareCmd, generateCmd:
		fs.StringVar(&q.suite, "suite", "", "suite path")
		if q.command == compareCmd {
			fs.StringVar(&q.against, "against", "", "candidate module")
		}
	case goCmd:
		fs.StringVar(&q.run, "run", "", "exact test name")
	case propertyCmd:
		fs.StringVar(&q.property.Variable, "var", "", "target variable")
		fs.IntVar(&q.property.Min, "min", 0, "inclusive lower bound")
		fs.IntVar(&q.property.Max, "max", 0, "inclusive upper bound")
		fs.IntVar(&q.property.Count, "count", 1000, "samples")
		fs.Uint64Var(&q.property.Seed, "seed", 1, "reproduction seed")
	case inspectCmd, "lint", boundariesCmd:
	default:
		return q, errors.New("unknown command; use tftest --help")
	}
	if err := fs.Parse(args); err != nil {
		return q, err
	}
	if fs.NArg() > 1 {
		return q, errors.New("expected at most one path")
	}
	q.path = fs.Arg(0)
	if q.path != "" && q.suite != "" {
		return q, errors.New("choose a module path or --suite, not both")
	}
	if q.command == propertyCmd && (!fs.Changed("min") || !fs.Changed("max") || q.property.Variable == "") {
		return q, errors.New("property requires --var, --min and --max")
	}
	if q.command == compareCmd && q.against == "" {
		return q, errors.New("compare requires --against NEW_DIR")
	}
	switch q.format {
	case "text", "json", "junit", "sarif", "":
	default:
		return q, errors.New("use --format text, json, junit or sarif")
	}
	if q.format == "" && q.command != generateCmd {
		return q, errors.New("empty format")
	}
	return q, nil
}

// Run returns the process exit code. Only test plan and test go execute tools.
func Run(ctx context.Context, args []string, in io.Reader, out, stderr io.Writer) int {
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		_, err := io.WriteString(out, help)
		return writeExit(err)
	}
	if args[0] == "version" || args[0] == "--version" {
		_, err := fmt.Fprintln(out, "tftest", version())
		return writeExit(err)
	}
	if args[0] == "skills" {
		if err := skillCommand(ctx, args[1:], out); err != nil {
			fmt.Fprintln(stderr, "tftest:", err)
			return 1
		}
		return 0
	}
	q, err := parse(args)
	if errors.Is(err, pflag.ErrHelp) {
		_, e := io.WriteString(out, help)
		return writeExit(e)
	}
	if err != nil {
		fmt.Fprintln(stderr, "tftest:", err)
		return 1
	}
	if q.command == generateCmd {
		s, err := q.readSuite()
		if err == nil {
			var b []byte
			b, err = native.Generate(s)
			if err == nil {
				_, err = out.Write(b)
			}
		}
		if err != nil {
			fmt.Fprintln(stderr, "tftest:", err)
		}
		return writeExit(err)
	}
	results := q.execute(ctx, in)
	if len(results) == 0 {
		results = []diagnostic.Result{diagnostic.New(diagnostic.Unknown, "empty", q.command, "No applicable checks found", hcl.Range{})}
	}
	if err := report.Write(out, q.format, results); err != nil {
		fmt.Fprintln(stderr, "tftest:", err)
		return 1
	}
	return diagnostic.ExitCode(results)
}

func writeExit(err error) int {
	if err != nil {
		return 1
	}
	return 0
}

func (q request) readSuite() (contract.Suite, error) {
	path := q.suite
	if path == "" {
		path = filepath.Join(q.path, "tftest.yaml")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return contract.Suite{}, fmt.Errorf("cannot read suite %s", path)
	}
	s, err := contract.ParseSuite(data)
	if err != nil {
		return s, fmt.Errorf("%s: %w; check variables, accept and reject lists", path, err)
	}
	if !filepath.IsAbs(s.Module) {
		s.Module = filepath.Join(filepath.Dir(path), s.Module)
	}
	return s, nil
}

func problem(code, msg string) []diagnostic.Result {
	return []diagnostic.Result{diagnostic.New(diagnostic.Error, code, "tftest", msg, hcl.Range{})}
}

func (q request) execute(ctx context.Context, in io.Reader) []diagnostic.Result {
	if q.path == "" {
		q.path = "."
	}
	switch q.command {
	case inspectCmd, "lint", boundariesCmd, propertyCmd:
		m, ds := readSource(q.path, in)
		if len(ds) > 0 {
			return ds
		}
		switch q.command {
		case inspectCmd:
			return contract.Inspect(m)
		case "lint":
			return contract.Lint(m)
		case boundariesCmd:
			return contract.Boundaries(m)
		default:
			return contract.CheckProperty(m, q.property)
		}
	case goCmd:
		return native.GoTest(ctx, q.path, q.run)
	}
	s, err := q.readSuite()
	if err != nil {
		return problem("suite", err.Error())
	}
	if q.command == planCmd {
		withTimeout, cancel := context.WithTimeout(ctx, 5*time.Minute)
		defer cancel()
		return native.Plan(withTimeout, s.Module, s)
	}
	m, issues := contract.Load(s.Module)
	if len(issues) > 0 {
		return issues
	}
	switch q.command {
	case inputsCmd:
		return contract.TestInputs(m, s)
	case "coverage":
		return contract.Coverage(m, s)
	case "mutate":
		return contract.Mutate(m, s)
	case compareCmd:
		next, ds := contract.Load(q.against)
		if len(ds) > 0 {
			return ds
		}
		return contract.Compare(m, next, s)
	default:
		return problem("command", "unsupported command")
	}
}

func readSource(path string, r io.Reader) (*contract.Module, []diagnostic.Result) {
	if path != "-" {
		return contract.Load(path)
	}
	b, err := io.ReadAll(r)
	if err != nil {
		return nil, problem("stdin", "cannot read standard input")
	}
	return contract.Parse("<stdin>", b)
}
