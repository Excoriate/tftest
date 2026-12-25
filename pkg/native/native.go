// Package native generates and runs isolated Terraform plan tests.
package native

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Excoriate/tftest/internal/caseinfo"
	"github.com/Excoriate/tftest/internal/disk"
	"github.com/Excoriate/tftest/pkg/contract"
	"github.com/Excoriate/tftest/pkg/diagnostic"
	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/hashicorp/hcl/v2/hclwrite"
	"github.com/zclconf/go-cty/cty"
)

const runError = "error"
const testFile = "tftest_generated.tftest.hcl"
const protocolCode = "protocol"
const skipCode = "native_skip"
const nativeErrorCode = "native_error"

// Generate creates a native test with a plan-only run for each case. An engine reads
// each value as the case has it, type included. A value for which HCL has no literal,
// such as a list or a set, is an error: give a tuple or an object, as ParseSuite
// does. PlanWith and Verify know the declared types and accept more.
func Generate(s contract.Suite) ([]byte, error) {
	src, doubts, err := generate(s)
	if err == nil && len(doubts) > 0 {
		err = doubts[0].refusal()
	}
	if err != nil {
		return nil, err
	}
	return src, nil
}

// generate also returns the values whose type HCL cannot say.
func generate(s contract.Suite) (src []byte, doubts []doubt, err error) {
	if len(s.Cases) == 0 {
		return nil, nil, errors.New("suite has no cases")
	}
	f := hclwrite.NewEmptyFile()
	for i, c := range s.Cases {
		if !hclsyntax.ValidIdentifier(c.Variable) {
			return nil, nil, fmt.Errorf("case %d: invalid variable identifier", i+1)
		}
		if c.Message != "" {
			return nil, nil, fmt.Errorf("case %d: exact message assertions are unsupported", i+1)
		}
		write := func(body *hclwrite.Body, name string, v cty.Value) error {
			tokens, sent, err := valueTokens(v)
			switch {
			case errors.Is(err, errChanged):
				return fmt.Errorf("case %d: a test file cannot hold the exact value of %s; make its numbers from decimal text", i+1, name)
			case err != nil && name == c.Variable:
				return fmt.Errorf("case %d: unsupported input value", i+1)
			case err != nil:
				return fmt.Errorf("case %d: unsupported given value", i+1)
			}
			if !sent.RawEquals(v) {
				doubts = append(doubts, doubt{index: i + 1, name: name, value: v, sent: sent})
			}
			body.SetAttributeRaw(name, tokens)
			return nil
		}
		run := f.Body().AppendNewBlock("run", []string{fmt.Sprintf("case_%d", i+1)}).Body()
		run.SetAttributeRaw("command", hclwrite.TokensForIdentifier("plan"))
		variables := run.AppendNewBlock("variables", nil).Body()
		if err := write(variables, c.Variable, c.Value); err != nil {
			return nil, nil, err
		}
		for _, name := range slices.Sorted(maps.Keys(c.Given)) {
			// Setting the tested variable twice would replace the case value.
			if !hclsyntax.ValidIdentifier(name) || name == c.Variable {
				return nil, nil, fmt.Errorf("case %d: invalid given variable", i+1)
			}
			if err := write(variables, name, c.Given[name]); err != nil {
				return nil, nil, err
			}
		}
		if !c.Accept {
			input := hcl.Traversal{hcl.TraverseRoot{Name: "var"}, hcl.TraverseAttr{Name: c.Variable}}
			run.SetAttributeRaw("expect_failures", hclwrite.TokensForTuple([]hclwrite.Tokens{hclwrite.TokensForTraversal(input)}))
		}
		f.Body().AppendNewline()
	}
	return f.Bytes(), doubts, nil
}

// quoteForKeys quotes a first object key named for. HCL would read the bare name
// as the start of a for expression.
func quoteForKeys(tokens hclwrite.Tokens) hclwrite.Tokens {
	quoted := make(hclwrite.Tokens, 0, len(tokens))
	first := false // only newlines since an opening brace
	for _, token := range tokens {
		if first && token.Type == hclsyntax.TokenIdent && string(token.Bytes) == "for" {
			quoted = append(quoted, hclwrite.TokensForValue(cty.StringVal("for"))...)
		} else {
			quoted = append(quoted, token)
		}
		first = token.Type == hclsyntax.TokenOBrace || first && token.Type == hclsyntax.TokenNewline
	}
	return quoted
}

// Engine is the program that runs native tests. It is looked up on PATH.
type Engine string

const (
	Terraform Engine = "terraform"
	Tofu      Engine = "tofu"
)

// title is the engine's product name for messages.
func (e Engine) title() string {
	if e == Tofu {
		return "OpenTofu"
	}
	return "Terraform"
}

// Plan runs only the generated plan tests in a temporary root-module copy.
// Diagnostics never include Terraform output or case values.
func Plan(ctx context.Context, dir string, s contract.Suite) []diagnostic.Result {
	return PlanWith(ctx, dir, s, Terraform)
}

// PlanWith is Plan with a choice of engine.
func PlanWith(ctx context.Context, dir string, s contract.Suite, engine Engine) []diagnostic.Result {
	src, doubts, err := generate(s)
	if err != nil {
		return planError("generate", err.Error())
	}
	box, issues := isolate(dir, s, engine)
	if box == nil {
		return issues
	}
	defer box.remove()
	if err := settle(box.module, doubts); err != nil {
		return planError("generate", err.Error())
	}
	missing := make([][]string, len(s.Cases))
	for i, c := range s.Cases {
		missing[i] = caseinfo.MissingInputs(box.module, c)
	}
	if len(missing[0]) > 0 {
		return box.notStarted(missing)
	}
	if issues = box.init(ctx); len(issues) > 0 {
		return issues
	}
	results := box.test(ctx, src, len(s.Cases))
	if len(results) != len(s.Cases) {
		return results
	}
	for i, r := range results {
		if len(missing[i]) > 0 && (r.Code == nativeErrorCode || r.Code == skipCode) {
			results[i].Message = needs(engine, missing[i])
		}
	}
	return results
}

func needs(engine Engine, names []string) string {
	return engine.title() + " needs a value for each variable without a default. Add under given: " + strings.Join(names, ", ") + "."
}

// sandbox is an initialized-on-demand copy of a module, away from user settings.
type sandbox struct {
	dir      string
	env      []string
	engine   Engine
	module   *contract.Module
	launcher *launcher
}

// isolate copies and checks the module. It returns no sandbox if it reports issues.
func isolate(dir string, s contract.Suite, engine Engine) (*sandbox, []diagnostic.Result) {
	// The name becomes a program: accept nothing but the two known engines.
	if engine != Terraform && engine != Tofu {
		return nil, planError("engine", "Engine must be terraform or tofu.")
	}
	temp, err := os.MkdirTemp("", "tftest-native-")
	if err != nil {
		return nil, planError("isolation", "Cannot create isolated module.")
	}
	box := &sandbox{dir: temp, engine: engine}
	issues := box.fill(dir, s)
	if len(issues) > 0 {
		box.remove()
		return nil, issues
	}
	return box, nil
}

func (b *sandbox) remove() { _ = os.RemoveAll(b.dir) }

// notStarted reports what the engine would: an error for the first case, which
// cannot plan, and a skip for the rest.
func (b *sandbox) notStarted(missing [][]string) []diagnostic.Result {
	results := make([]diagnostic.Result, len(missing))
	for i, names := range missing {
		status, code, message := diagnostic.Unknown, skipCode, "Not run; resolve the earlier failure first."
		if i == 0 {
			status, code = diagnostic.Error, nativeErrorCode
		}
		if len(names) > 0 {
			message = needs(b.engine, names)
		}
		results[i] = diagnostic.New(status, code, fmt.Sprintf("case_%d", i+1), message, hcl.Range{})
	}
	return results
}

func (b *sandbox) fill(dir string, s contract.Suite) []diagnostic.Result {
	if b.engine == Tofu && hasTofuFiles(dir) {
		return planError("isolation", "Cannot safely copy root module: .tofu files are not supported.")
	}
	if copyModule(dir, b.dir) != nil {
		return planError("isolation", "Cannot safely copy root module.")
	}
	module, issues := checkInputs(b.dir, dir, s)
	if len(issues) > 0 {
		return issues
	}
	b.module = module
	// HOME and the engine's CLI config are isolated; all TF_* environment values,
	// including CLI_ARGS, workspace, data directory and variable overrides, are dropped.
	config := filepath.Join(b.dir, "cli.tfrc")
	if os.WriteFile(config, nil, 0o600) != nil {
		return planError("isolation", "Cannot create isolated CLI configuration.")
	}
	b.launcher = findLauncher(string(b.engine))
	b.env = append(b.launcher.env(), "PATH="+os.Getenv("PATH"), "HOME="+b.dir, "TF_CLI_CONFIG_FILE="+config, "TF_IN_AUTOMATION=1", "TF_INPUT=0", "CHECKPOINT_DISABLE=1")
	return nil
}

// hasTofuFiles finds files that OpenTofu reads and the offline checks do not.
func hasTofuFiles(dir string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false // copyModule reports it
	}
	return slices.ContainsFunc(entries, func(e os.DirEntry) bool {
		return strings.HasSuffix(e.Name(), ".tofu") || strings.HasSuffix(e.Name(), ".tofu.json")
	})
}

func (b *sandbox) run(ctx context.Context, args ...string) ([]byte, error) {
	program := "terraform"
	if b.engine == Tofu {
		program = "tofu"
	}
	cmd := exec.CommandContext(ctx, program, args...)
	cmd.Dir = b.dir
	cmd.Env = b.env
	// Whatever keeps the output open cannot hold back the end for longer.
	cmd.WaitDelay = 5 * time.Second
	stopTogether(cmd)
	return cmd.Output()
}

func (b *sandbox) init(ctx context.Context) []diagnostic.Result {
	name := b.engine.title()
	if b.launcher != nil {
		// Ask first: a launcher without a usable version fails here, not in the module.
		if _, err := b.run(ctx, "version"); err != nil && ctx.Err() == nil {
			return planError("init", name+" initialization failed: the "+b.launcher.name+" launcher found no usable installed version. Install and select one with "+b.launcher.name+"; TFTest never downloads it.")
		}
	}
	if _, err := b.run(ctx, "init", "-backend=false", "-input=false", "-no-color"); err != nil {
		binary := "a standalone " + name + " binary and "
		if b.launcher != nil {
			binary = "" // it already started an installed version
		}
		return planError("init", name+" initialization failed. Use "+binary+"a self-contained module; only root .tf files and the lock file are copied.")
	}
	return nil
}

// test runs one generated file that holds n cases and checks the whole report.
func (b *sandbox) test(ctx context.Context, src []byte, n int) []diagnostic.Result {
	name := b.engine.title()
	if os.WriteFile(filepath.Join(b.dir, testFile), src, 0o600) != nil {
		return planError("isolation", "Cannot create native test.")
	}
	out, runErr := b.run(ctx, "test", "-json", "-filter="+testFile, "-no-color")
	results, ok := parseResults(out, n)
	if !ok {
		return planError(protocolCode, name+" did not report a complete test result.")
	}
	// A non-zero exit is valid only when the protocol reports a failure.
	allPass := diagnostic.ExitCode(results) == 0
	if runErr != nil && allPass {
		return planError(protocolCode, name+" exited unsuccessfully despite a passing summary.")
	}
	if runErr == nil && !allPass {
		return planError(protocolCode, name+" exit status contradicts the test results.")
	}
	for i := range results {
		if results[i].Code == skipCode {
			results[i].Message = name + " skipped this case; resolve the earlier failure first."
		}
	}
	return results
}

func planError(code, msg string) []diagnostic.Result {
	return []diagnostic.Result{diagnostic.New(diagnostic.Error, code, "native", msg, hcl.Range{})}
}

// checkInputs uses the same isolated sources the engine will read.
func checkInputs(temp, dir string, s contract.Suite) (*contract.Module, []diagnostic.Result) {
	// Check every rule, not only the target rules: other defaulted variables can
	// fail during the same plan, and must not mask a broken pattern.
	m, issues := contract.Load(temp)
	for _, r := range issues {
		if r.Status != diagnostic.Pass {
			return nil, planError("syntax", "Module could not be inspected safely.")
		}
	}
	if m == nil {
		return nil, planError("syntax", "Module could not be inspected safely.")
	}
	for _, c := range s.Cases {
		if m.Variables[c.Variable] == nil {
			return nil, planError("variable", "Suite refers to an undeclared variable.")
		}
		for name := range c.Given {
			// The engine only warns, then plans with the default instead.
			if m.Variables[name] == nil {
				return nil, planError("given", "Suite gives a value to an undeclared variable.")
			}
		}
	}
	var unknown *diagnostic.Result
	for _, v := range m.Variables {
		for _, r := range contract.Patterns(v) {
			if r.Status == diagnostic.Unknown {
				unknown = &r
				continue
			}
			if r.Status != diagnostic.Pass {
				return nil, planError("pattern", "Module contains an invalid pattern.")
			}
		}
	}
	if unknown != nil {
		unknown.Range.Filename = disk.Join(dir, filepath.Base(unknown.Range.Filename))
		return nil, []diagnostic.Result{*unknown}
	}
	return m, nil
}

func copyModule(dir, dst string) error {
	target, err := os.OpenRoot(dst)
	if err != nil {
		return err
	}
	defer target.Close()
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	count := 0
	for _, e := range entries {
		name := e.Name()
		lower := strings.ToLower(name)
		if strings.HasSuffix(lower, ".tf.json") || lower == "override.tf" || strings.HasSuffix(lower, "_override.tf") {
			return errors.New("unsupported module file")
		}
		if !strings.HasSuffix(name, ".tf") && name != ".terraform.lock.hcl" {
			continue
		}
		info, err := e.Info()
		if err != nil || !info.Mode().IsRegular() {
			return errors.New("non-regular module file")
		}
		data, err := os.ReadFile(disk.Join(dir, name))
		if err != nil {
			return err
		}
		if err := target.WriteFile(name, data, 0o600); err != nil {
			return err
		}
		if strings.HasSuffix(name, ".tf") {
			count++
		}
	}
	if count == 0 {
		return errors.New("no module files")
	}
	return nil
}

type event struct {
	Type string `json:"type"`
	Run  struct {
		Path     string `json:"path"`
		Run      string `json:"run"`
		Progress string `json:"progress"`
		Status   string `json:"status"`
	} `json:"test_run"`
	Summary struct {
		Status  string `json:"status"`
		Passed  *int   `json:"passed"`
		Failed  *int   `json:"failed"`
		Errored *int   `json:"errored"`
		Skipped *int   `json:"skipped"`
	} `json:"test_summary"`
}

func parseResults(data []byte, n int) ([]diagnostic.Result, bool) {
	runs := make(map[int]string, n)
	summaries := 0
	var summary event
	scanner := bufio.NewScanner(bytes.NewReader(data))
	scanner.Buffer(make([]byte, 4096), 16*1024*1024)
	for scanner.Scan() {
		var e event
		if json.Unmarshal(scanner.Bytes(), &e) != nil {
			return nil, false
		}
		switch e.Type {
		case "test_run":
			if e.Run.Path != testFile {
				return nil, false
			}
			// OpenTofu sends no progress: its only event for a run carries the status.
			if e.Run.Progress != "complete" && (e.Run.Progress != "" || e.Run.Status == "") {
				continue
			}
			if !strings.HasPrefix(e.Run.Run, "case_") {
				return nil, false
			}
			index, err := strconv.Atoi(strings.TrimPrefix(e.Run.Run, "case_"))
			if err != nil || index < 1 || index > n || e.Run.Run != fmt.Sprintf("case_%d", index) {
				return nil, false
			}
			if _, exists := runs[index]; exists {
				return nil, false
			}
			runs[index] = e.Run.Status
		case "test_summary":
			summaries++
			summary = e
		}
	}
	if scanner.Err() != nil || summaries != 1 || len(runs) != n {
		return nil, false
	}
	return reconcile(runs, summary, n)
}
func reconcile(runs map[int]string, summary event, n int) ([]diagnostic.Result, bool) {
	passed, failed, errored, skipped := 0, 0, 0, 0
	result := make([]diagnostic.Result, 0, n)
	for i := 1; i <= n; i++ {
		status := runs[i]
		outcome := diagnostic.Pass
		code := "match"
		msg := "Native plan matched the expected outcome."
		switch status {
		case "pass":
			passed++
		case "fail":
			failed++
			outcome = diagnostic.Fail
			code = "mismatch"
			msg = "Native plan did not match the expected outcome."
		case "skip":
			skipped++
			outcome = diagnostic.Unknown
			code = skipCode
			msg = "Terraform skipped this case; resolve the earlier failure first."
		case runError:
			errored++
			outcome = diagnostic.Error
			code = nativeErrorCode
			msg = "Native plan could not be evaluated."
		default:
			return nil, false
		}
		result = append(result, diagnostic.New(outcome, code, fmt.Sprintf("case_%d", i), msg, hcl.Range{}))
	}
	s := summary.Summary
	if s.Passed == nil || s.Failed == nil || s.Errored == nil || s.Skipped == nil || *s.Passed != passed || *s.Failed != failed || *s.Errored != errored || *s.Skipped != skipped {
		return nil, false
	}
	if skipped > 0 && failed+errored == 0 {
		return nil, false
	}
	if (s.Status == "pass") != (failed == 0 && errored == 0 && skipped == 0) || (s.Status != "pass" && s.Status != "fail" && s.Status != runError) {
		return nil, false
	}
	return result, true
}

// launcher is a version manager whose program stands in for the engine and picks
// an installed version. It normally finds its versions through the user's HOME or
// environment, and the sandbox hides both.
type launcher struct {
	name        string // the manager's own program, installed beside the launcher
	store       string // environment variable that locates the installed versions
	defaultDir  string // store under the real home; empty if the launcher finds it itself
	autoInstall string // environment variable that lets it download a version
}

var launchers = []launcher{
	{name: "tenv", store: "TENV_ROOT", defaultDir: ".tenv", autoInstall: "TENV_AUTO_INSTALL"},
	{name: "tfenv", store: "TFENV_CONFIG_DIR", autoInstall: "TFENV_AUTO_INSTALL"},
	{name: "tofuenv", store: "TOFUENV_CONFIG_DIR", autoInstall: "TOFUENV_AUTO_INSTALL"},
}

// findLauncher recognizes a launcher by the manager installed in the same directory.
func findLauncher(program string) *launcher {
	path, err := exec.LookPath(program)
	if err != nil {
		return nil
	}
	if path, err = filepath.EvalSymlinks(path); err != nil {
		return nil
	}
	for i := range launchers {
		info, err := os.Stat(filepath.Join(filepath.Dir(path), launchers[i].name))
		if err == nil && info.Mode().IsRegular() {
			return &launchers[i]
		}
	}
	return nil
}

// env passes the store location and forbids downloads. It passes nothing else.
func (l *launcher) env() []string {
	if l == nil {
		return nil
	}
	env := []string{l.autoInstall + "=false"}
	store := os.Getenv(l.store)
	if store == "" && l.defaultDir != "" {
		// Name the default only if it exists: a launcher may create what it is given.
		if home, err := os.UserHomeDir(); err == nil && isDir(filepath.Join(home, l.defaultDir)) {
			store = filepath.Join(home, l.defaultDir)
		}
	}
	if store == "" {
		return env
	}
	// The engine runs in another directory, so a relative location would change.
	store, err := filepath.Abs(store)
	if err != nil {
		return env
	}
	return append(env, l.store+"="+store)
}

func isDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}
