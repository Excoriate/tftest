// Package native generates and runs isolated Terraform plan tests.
package native

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/Excoriate/tftest/pkg/contract"
	"github.com/Excoriate/tftest/pkg/diagnostic"
	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/hashicorp/hcl/v2/hclwrite"
	"github.com/zclconf/go-cty/cty"
)

const runError = "error"
const testFile = "tftest_generated.tftest.hcl"

// Generate creates a native test with a plan-only run for each case.
func Generate(s contract.Suite) ([]byte, error) {
	if len(s.Cases) == 0 {
		return nil, errors.New("suite has no cases")
	}
	f := hclwrite.NewEmptyFile()
	for i, c := range s.Cases {
		if !hclsyntax.ValidIdentifier(c.Variable) {
			return nil, fmt.Errorf("case %d: invalid variable identifier", i+1)
		}
		if c.Message != "" {
			return nil, fmt.Errorf("case %d: exact message assertions are unsupported", i+1)
		}
		tokens, err := valueTokens(c.Value)
		if err != nil {
			return nil, fmt.Errorf("case %d: unsupported input value", i+1)
		}
		run := f.Body().AppendNewBlock("run", []string{fmt.Sprintf("case_%d", i+1)}).Body()
		run.SetAttributeRaw("command", hclwrite.TokensForIdentifier("plan"))
		run.AppendNewBlock("variables", nil).Body().SetAttributeRaw(c.Variable, tokens)
		if !c.Accept {
			input := hcl.Traversal{hcl.TraverseRoot{Name: "var"}, hcl.TraverseAttr{Name: c.Variable}}
			run.SetAttributeRaw("expect_failures", hclwrite.TokensForTuple([]hclwrite.Tokens{hclwrite.TokensForTraversal(input)}))
		}
		f.Body().AppendNewline()
	}
	return f.Bytes(), nil
}

func valueTokens(v cty.Value) (tokens hclwrite.Tokens, err error) {
	defer func() {
		if recover() != nil {
			tokens = nil
			err = errors.New("unsupported value")
		}
	}()
	if v == cty.NilVal || !v.IsWhollyKnown() || v.ContainsMarked() {
		return nil, errors.New("unsupported value")
	}
	return hclwrite.TokensForValue(v), nil
}

// Plan runs only the generated plan tests in a temporary root-module copy.
// Diagnostics never include Terraform output or case values.
func Plan(ctx context.Context, dir string, s contract.Suite) []diagnostic.Result {
	src, err := Generate(s)
	if err != nil {
		return planError("generate", err.Error())
	}
	temp, err := os.MkdirTemp("", "tftest-native-")
	if err != nil {
		return planError("isolation", "Cannot create isolated module.")
	}
	defer func() { _ = os.RemoveAll(temp) }()
	if err = copyModule(dir, temp); err != nil {
		return planError("isolation", "Cannot safely copy root module.")
	}
	if issues := checkInputs(temp, dir, s); len(issues) > 0 {
		return issues
	}
	if err = os.WriteFile(filepath.Join(temp, testFile), src, 0o600); err != nil {
		return planError("isolation", "Cannot create native test.")
	}
	// HOME and Terraform's CLI config are isolated; all TF_* environment values,
	// including CLI_ARGS, workspace, data directory and variable overrides, are dropped.
	config := filepath.Join(temp, "cli.tfrc")
	if err = os.WriteFile(config, nil, 0o600); err != nil {
		return planError("isolation", "Cannot create isolated CLI configuration.")
	}
	env := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + temp, "TF_CLI_CONFIG_FILE=" + config, "TF_IN_AUTOMATION=1", "TF_INPUT=0", "CHECKPOINT_DISABLE=1"}
	run := func(args ...string) ([]byte, error) {
		cmd := exec.CommandContext(ctx, "terraform", args...)
		cmd.Dir = temp
		cmd.Env = env
		return cmd.Output()
	}
	if _, err = run("init", "-backend=false", "-input=false", "-no-color"); err != nil {
		return planError("init", "Terraform initialization failed. Use a standalone Terraform binary and a self-contained module; only root .tf files and the lock file are copied.")
	}
	out, runErr := run("test", "-json", "-filter="+testFile, "-no-color")
	results, ok := parseResults(out, len(s.Cases))
	if !ok {
		return planError("protocol", "Terraform did not report a complete test result.")
	}
	if runErr != nil { // A non-zero exit is valid only when the protocol reports a failure.
		anyFail := false
		for _, r := range results {
			if r.Status != diagnostic.Pass {
				anyFail = true
			}
		}
		if !anyFail {
			return planError("protocol", "Terraform exited unsuccessfully despite a passing summary.")
		}
	} else {
		for _, r := range results {
			if r.Status != diagnostic.Pass {
				return planError("protocol", "Terraform exit status contradicts the test results.")
			}
		}
	}
	return results
}

func planError(code, msg string) []diagnostic.Result {
	return []diagnostic.Result{diagnostic.New(diagnostic.Error, code, "native", msg, hcl.Range{})}
}

// checkInputs uses the same isolated sources Terraform will read.
func checkInputs(temp, dir string, s contract.Suite) []diagnostic.Result {
	// Check every rule, not only the target rules: other defaulted variables can
	// fail during the same plan, and must not mask a broken pattern.
	m, issues := contract.Load(temp)
	for _, r := range issues {
		if r.Status != diagnostic.Pass {
			return planError("syntax", "Module could not be inspected safely.")
		}
	}
	if m == nil {
		return planError("syntax", "Module could not be inspected safely.")
	}
	for _, c := range s.Cases {
		if m.Variables[c.Variable] == nil {
			return planError("variable", "Suite refers to an undeclared variable.")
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
				return planError("pattern", "Module contains an invalid pattern.")
			}
		}
	}
	if unknown != nil {
		unknown.Range.Filename = filepath.Join(dir, filepath.Base(unknown.Range.Filename))
		return []diagnostic.Result{*unknown}
	}

	return nil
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
		data, err := os.ReadFile(filepath.Join(dir, name))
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
			if e.Run.Progress != "complete" {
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
			code = "native_skip"
			msg = "Terraform skipped this case; resolve the earlier failure first."
		case runError:
			errored++
			outcome = diagnostic.Error
			code = "native_error"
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
