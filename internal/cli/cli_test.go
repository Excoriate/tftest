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
		{"--help", 0, "test inputs, coverage, mutate, compare, generate and test plan read PATH/tftest.yaml"},
		{"lint --suite wrong.yaml", 1, "unknown flag"},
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
