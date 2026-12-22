package native

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Excoriate/tftest/pkg/contract"
	"github.com/Excoriate/tftest/pkg/diagnostic"
	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"
)

func TestGenerate(t *testing.T) {
	suite := contract.Suite{Cases: []contract.Case{{Variable: "name", Value: cty.StringVal("secret\nvalue"), Accept: true}, {Variable: "name", Value: cty.StringVal("bad"), Accept: false}}}
	b, err := Generate(suite)
	if err != nil {
		t.Fatal(err)
	}
	text := string(b)
	if !strings.Contains(text, `command = plan`) || !strings.Contains(text, `expect_failures = [var.name]`) || !strings.Contains(text, `run "case_2"`) {
		t.Fatalf("unexpected output: %s", text)
	}
	_, diags := hclsyntax.ParseConfig(b, "test.tftest.hcl", hcl.InitialPos)
	if diags.HasErrors() {
		t.Fatal(diags)
	}
	for _, c := range []contract.Case{{Variable: "bad.name", Value: cty.StringVal("x")}, {Variable: "name", Value: cty.StringVal("x"), Message: "exact"}, {Variable: "name", Value: cty.UnknownVal(cty.String)}, {Variable: "name", Value: cty.NilVal}} {
		if _, err := Generate(contract.Suite{Cases: []contract.Case{c}}); err == nil {
			t.Fatal("invalid case accepted")
		}
	}
	if _, err := Generate(contract.Suite{}); err == nil {
		t.Fatal("empty suite accepted")
	}
}

func eventRun(i int, status string) string {
	return fmt.Sprintf(`{"type":"test_run","test_run":{"path":"%s","run":"case_%d","progress":"complete","status":"%s"}}`+"\n", testFile, i, status)
}
func summary(status string, pass, fail, err, skip int) string {
	return fmt.Sprintf(`{"type":"test_summary","test_summary":{"status":"%s","passed":%d,"failed":%d,"errored":%d,"skipped":%d}}`+"\n", status, pass, fail, err, skip)
}
func TestParseResults(t *testing.T) {
	good := eventRun(1, "pass") + eventRun(2, "fail") + summary("fail", 1, 1, 0, 0)
	results, ok := parseResults([]byte(good), 2)
	if !ok || results[0].Status != diagnostic.Pass || results[1].Status != diagnostic.Fail {
		t.Fatalf("bad parse: %#v %v", results, ok)
	}
	for _, bad := range []string{"", eventRun(1, "pass") + summary("pass", 1, 0, 0, 0), eventRun(1, "pass") + eventRun(1, "pass") + summary("pass", 2, 0, 0, 0), eventRun(1, "pass") + eventRun(2, "skip") + summary("pass", 1, 0, 0, 1), eventRun(1, "pass") + eventRun(2, "pass") + summary("pass", 1, 0, 0, 0), good + summary("fail", 1, 1, 0, 0), good + "not json\n"} {
		if _, ok := parseResults([]byte(bad), 2); ok {
			t.Fatalf("accepted invalid protocol: %s", bad)
		}
	}
}

func TestCopyModuleRejectsUnsupported(t *testing.T) {
	for _, name := range []string{"main.tf.json", "override.tf", "part_override.tf"} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, name), []byte("{}"), 0600); err != nil {
			t.Fatal(err)
		}
		if copyModule(dir, t.TempDir()) == nil {
			t.Fatalf("accepted %s", name)
		}
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "main.tf"), []byte(""), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "terraform.tfvars"), []byte("secret"), 0600); err != nil {
		t.Fatal(err)
	}
	dst := t.TempDir()
	if err := copyModule(dir, dst); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dst, "terraform.tfvars")); !os.IsNotExist(err) {
		t.Fatal("copied tfvars")
	}
}

func TestPlanFakeTerraform(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "main.tf"), []byte("variable \"name\" { type = string }\n"), 0600); err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	script := fmt.Sprintf("#!/bin/sh\nif [ -n \"$TF_CLI_ARGS_test\" ] || [ -n \"$TF_VAR_name\" ]; then exit 9; fi\nif [ \"$1\" = init ]; then exit 0; fi\nif [ \"$1\" != test ] || [ \"$2\" != -json ] || [ \"$3\" != -filter=%s ]; then exit 8; fi\nprintf '%%s\\n' '%s' '%s'\n", testFile, strings.TrimSpace(eventRun(1, "pass")), strings.TrimSpace(summary("pass", 1, 0, 0, 0)))
	if err := os.WriteFile(filepath.Join(bin, "terraform"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	t.Setenv("TF_CLI_ARGS_test", "-bad")
	t.Setenv("TF_VAR_name", "secret")
	got := Plan(context.Background(), dir, contract.Suite{Cases: []contract.Case{{Variable: "name", Value: cty.StringVal("secret"), Accept: true}}})
	if len(got) != 1 || got[0].Status != diagnostic.Pass {
		t.Fatalf("unexpected result: %#v", got)
	}
}

func TestPlanRejectsBrokenPatternBeforeTerraform(t *testing.T) {
	dir := t.TempDir()
	source := `variable "name" {
 type = string
 validation {
  condition = can(regex("[", var.name))
  error_message = "invalid"
 }
}
`
	if err := os.WriteFile(filepath.Join(dir, "main.tf"), []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", t.TempDir())
	got := Plan(context.Background(), dir, contract.Suite{Cases: []contract.Case{{Variable: "name", Value: cty.StringVal("secret"), Accept: false}}})
	if len(got) != 1 || got[0].Code != "pattern" || got[0].Status != diagnostic.Error {
		t.Fatalf("pattern was not gated: %#v", got)
	}
}

func TestTerraformStopsAfterInvalidInput(t *testing.T) {
	// Terraform 1.14.6: an unexpected validation error skips subsequent runs.
	data := eventRun(1, "error") + eventRun(2, "skip") + summary("error", 0, 0, 1, 1)
	rs, ok := parseResults([]byte(data), 2)
	if !ok || len(rs) != 2 || rs[0].Status != diagnostic.Error || rs[1].Status != diagnostic.Unknown || diagnostic.ExitCode(rs) != 1 {
		t.Fatalf("lost the failing case: %#v", rs)
	}
	for _, bad := range []string{
		eventRun(1, "error") + eventRun(2, "skip") + summary("error", 0, 1, 1, 0),
		eventRun(1, "pass") + eventRun(2, "skip") + summary("pass", 1, 0, 0, 1),
	} {
		if _, ok := parseResults([]byte(bad), 2); ok {
			t.Fatal("accepted inconsistent summary")
		}
	}
}
