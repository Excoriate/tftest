package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestNoExternalProgramsNeeded(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	t.Chdir("../../examples")
	for _, tt := range []struct {
		cmd    string
		code   int
		needle string
	}{
		{"inspect catalog", 0, "local stages"},
		{"lint broken", 1, "Invalid regex pattern"},
		{"lint unknown", 2, "not a constant"},
		{"lint missing", 1, "Cannot read module"},
		{"lint -", 2, "No applicable checks"},
		{"lint names", 0, "name default"},
		{"test inputs names", 0, "5 passed"},
		{"test inputs catalog", 0, "13 passed"},
		{"test inputs --suite messages.yaml", 0, "2 passed"},
		{"test inputs missing", 1, "cannot read suite"},
		{"test inputs unknown", 2, "not a constant"},
		{"lint bad-default", 1, "rejected; expected acceptance"},
		{"coverage --suite incomplete.yaml", 1, "2 failed"},
		{"test inputs --suite wrong.yaml", 1, "rejected; expected acceptance"},
		{"test inputs names --suite messages.yaml", 1, "not both"},
		{"mutate names", 0, "4 passed"},
		{"mutate --suite weak.yaml", 1, "survived"},
		{"coverage names", 0, "4 passed"},
		{"boundaries names", 0, "length=2: rejected"},
		{"compare names --against tighter", 1, "changed"},
		{"compare names", 1, "requires"},
		{"property names --var name --min 3 --max 8 --count 10", 0, "10 samples"},
		{"property names --var name --min 2 --max 8", 1, "sample=1"},
		{"property names", 1, "requires"},
		{"generate names", 0, "expect_failures = [var.name]"},
		{"generate --suite messages.yaml", 1, "exact message"},
		{"test plan names", 1, "initialization failed"},
		{"test go . --run TestAnything", 1, "Go command failed"},
		{"test inputs names --format junit", 0, "<testsuite"},
		{"lint broken --format sarif", 1, "startLine"},
		{"test plan names --format bad", 1, "--format"},
		{"lint names --fake", 1, "unknown flag"},
		{"bad", 1, "unknown command"},
		{"version", 0, "tftest"},
		{"--help", 0, "test inputs, coverage, mutate, suggest, computed, compare, generate, test plan and verify read PATH/tftest.yaml"},
		{"lint --suite wrong.yaml", 1, "unknown flag"},
		{"", 0, "Start with tftest lint"},
		{"help lint", 0, "Usage: tftest lint [PATH]"},
		{"lnit names", 1, "Did you mean tftest lint?"},
		{"lint names --color never", 0, "Summary: 2 total, 2 passed"},
		{"lint broken --format pretty", 1, "Invalid regex pattern"},
		{"completion bash", 0, "complete -o bashdefault"},
		{"test inputs --suite -", 1, "invalid contract suite"},
		{"report", 1, "invalid report"},
		{"report missing.json", 1, "cannot read report"},
		{"lint ./...", 1, "FAIL mismatch bad-default replicas default"},
		{"test inputs ./...", 2, " passed, 1 unknown; 3 more without a suite"},
		{"test inputs ./...", 2, "Validations without a suite: bad-default, broken, tighter"},
		{"coverage names/...", 0, "Modules: 1 total, 1 passed"},
		{"mutate names/...", 0, "4 passed"},
		{"test inputs broken/...", 2, "No directory with tftest.yaml"},
		{"lint missing/...", 1, "Cannot read directory"},
		{"inspect ./...", 1, "inspect takes one module"},
		{"generate names/...", 1, "generate takes one module"},
		{"test plan ./...", 1, "test plan takes one module"},
		{"test go ./... --run TestX", 1, "test go takes one module"},
		{"compare names --against ./...", 1, "compare takes one module"},
		{"lint names --baseline missing.json", 1, "Create it with --write-baseline missing.json"},
		{"lint names --baseline names/variables.tf", 1, "not a TFTest baseline"},
		{"mutate names --thorough", 1, "name rule 2 anchor 1"},
		{"suggest names", 0, "expect: reject"},
		{"suggest broken", 1, "Draft one with tftest init broken"},
		{"init names", 0, "Drafted by tftest init"},
		{"init unknown", 2, "write them yourself: name"},
		{"computed names", 0, "can wait until apply"},
		{"release names --against tighter", 1, "FAIL break-rule name rule 1"},
		{"release names --against names", 0, "Not checked: resources"},
		{"release names --against tighter --cases", 2, "expect: accept"},
		{"release names --against tighter --cases --format json", 1, "takes no --format"},
		{"release names", 1, "requires --against"},
		{"import", 1, "needs a FILE"},
		{"import missing.hcl", 1, "cannot read missing.hcl"},
		{"verify names", 1, "initialization failed"},
		{"verify names --engine tf", 1, "use terraform or tofu"},
		{"test plan names --engine tofu", 1, "initialization failed"},
		{"suggest ./...", 1, "suggest takes one module"},
		{"init ./...", 1, "init takes one module"},
		{"computed ./...", 1, "computed takes one module"},
		{"release names --against ./...", 1, "release takes one module"},
		{"verify ./...", 1, "verify takes one module"},
		{"suggest names --format json", 1, "unknown flag"},
		{"tui names", 1, "needs a terminal"},
		{"tui --suite -", 1, "needs a suite on disk"},
		{"tui -", 1, "needs a suite on disk"},
		{"tui ./...", 1, "tui takes one module"},
		{"tui names --format json", 1, "unknown flag"},
		{"tui names --suite=", 1, "needs a value"},
		{"tiu names", 1, "Did you mean tftest tui?"},
		{"help tui", 0, "only after you accept a case"},
		{"lint - --baseline x.json", 1, "on disk"},
		{"lint names --baseline=", 1, "needs a value"},
		{"lint names --baseline a --write-baseline b", 1, "not both"},
	} {
		t.Run(tt.cmd, func(t *testing.T) {
			var out, stderr bytes.Buffer
			got := Run(context.Background(), strings.Fields(tt.cmd), strings.NewReader(""), &out, &stderr)
			if got != tt.code || !strings.Contains(out.String()+stderr.String(), tt.needle) {
				t.Fatalf("exit %d, stdout %q stderr %q", got, out.String(), stderr.String())
			}
		})
	}
}

func TestStdinLocationAndExitPrecedence(t *testing.T) {
	var out, stderr bytes.Buffer
	src := `variable "name" {
 validation {
 condition = can(regex(local.pattern, var.name)) && can(regex("[", var.name))
 error_message = "secret error"
 }
}`
	got := Run(context.Background(), []string{"lint", "-", "--format", "json"}, strings.NewReader(src), &out, &stderr)
	var doc struct {
		Counts  struct{ Unknown, Error int }
		Results []struct {
			Range struct {
				Filename string
				Start    struct{ Line int }
			}
		}
	}
	if got != 1 || json.Unmarshal(out.Bytes(), &doc) != nil || doc.Counts.Error != 1 || doc.Counts.Unknown != 1 || len(doc.Results) != 2 || doc.Results[1].Range.Start.Line != 3 || doc.Results[1].Range.Filename != "<stdin>" || strings.Contains(out.String(), "secret") || stderr.Len() != 0 {
		t.Fatalf("%d: %s %s", got, &out, &stderr)
	}
}

func TestDistributionVersionTakesPrecedence(t *testing.T) {
	previous := Version
	t.Cleanup(func() { Version = previous })
	Version = "v0.1.0"
	var out bytes.Buffer
	if code := Run(context.Background(), []string{"version"}, nil, &out, &out); code != 0 || out.String() != "tftest v0.1.0\n" {
		t.Fatalf("version exit %d: %s", code, &out)
	}
}
