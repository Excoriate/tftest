package cli

import (
	"os"
	"strings"
	"testing"
)

// A value that needs a function is left out like any other, and the run is still
// imported in full.
func TestImportNamesWhatItLeavesOut(t *testing.T) {
	t.Chdir(t.TempDir())
	put(t, "m/main.tf", variable(rule("length(var.name) >= 3"))+"variable \"free\" {}\n")
	for _, value := range []string{"abs(-1)", "1", "run.other.out"} {
		put(t, "m/a.tftest.hcl", strings.ReplaceAll(nativeRuns, "    free = \"x\"\n", "    free = \"x\"\n    unused = "+value+"\n"))
		for _, note := range []string{"left out, as the module does not declare them: unused\n", "only given, not tested, as variables without rules: free\n"} {
			if s, out := printed(t, 0, note, "import", "m/a.tftest.hcl"); len(s.Cases) != 2 {
				t.Errorf("%s: %s", value, out)
			}
		}
	}
	// A run that is left out gives nothing to a case.
	setup := "run \"setup\" {\n  command = plan\n  variables {\n    free = \"x\"\n  }\n}\n"
	put(t, "m/setup.tftest.hcl", setup)
	if code, out, stderr := run(t, "", "import", "m/setup.tftest.hcl"); code != 2 || out != "" || strings.Contains(stderr, "only given") || !strings.Contains(stderr, `run "setup": it sets only variables without rules`) {
		t.Errorf("exit %d\n%s%s", code, out, stderr)
	}
	put(t, "m/more.tftest.hcl", setup+strings.ReplaceAll(nativeRuns, "    free = \"x\"\n", ""))
	if code, _, stderr := run(t, "", "import", "m/more.tftest.hcl"); code != 2 || strings.Contains(stderr, "only given") {
		t.Errorf("exit %d\n%s", code, stderr)
	}
	// Without a module nothing is known to be undeclared.
	put(t, "n/a.tftest.hcl", nativeRuns)
	if _, _, stderr := run(t, "", "import", "n/a.tftest.hcl"); strings.Contains(stderr, "left out") || !strings.Contains(stderr, "no readable module") {
		t.Error(stderr)
	}
}

// Inside a linked tests directory .. is the parent of the link's target, and the
// engines judge the directory that holds the link.
func TestImportInsideALinkedTestsDirectoryAsksForTheModule(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)
	runs := "run \"a\" {\n  command = plan\n  variables {\n    name = \"a\"\n  }\n}\n"
	put(t, "mod/main.tf", variable(rule(`var.name == "b"`)), "shared/main.tf", variable(rule(`var.name == "a"`)), "shared/tests/a.tftest.hcl", runs)
	if err := os.Symlink("../shared/tests", "mod/tests"); err != nil {
		t.Skip(err)
	}
	if err := os.Symlink("shared", "whole"); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		dir, line string
		code      int
		want      string
	}{
		{"mod/tests", "import a.tftest.hcl", 1, "Name the module directory with --module"},
		{"mod/tests", "import -", 1, "Name the module directory with --module"},
		{"mod/tests", "import --module ../../mod a.tftest.hcl", 0, "save as ../../mod/tftest.yaml"},
		{"mod/tests", "import --module .. a.tftest.hcl", 0, "save as ../tftest.yaml"},
		{"shared/tests", "import a.tftest.hcl", 0, "assumed the module is ..;"},
		{"shared/tests", "import -", 0, "assumed the module is ..;"},
		{"whole/tests", "import a.tftest.hcl", 0, "assumed the module is ..;"}, // both ways lead to shared
		{"mod", "import tests/a.tftest.hcl", 0, "assumed the module is .;"},
	} {
		t.Chdir(root + "/" + tt.dir)
		if code, out, stderr := run(t, runs, strings.Fields(tt.line)...); code != tt.code || !strings.Contains(stderr, tt.want) || code == 1 && out != "" {
			t.Errorf("%s in %s: exit %d, want %d and %q\n%s%s", tt.line, tt.dir, code, tt.code, tt.want, out, stderr)
		}
	}
}
