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

func TestGenerateQuotesForKeys(t *testing.T) {
	object := func(names ...string) cty.Value {
		values := map[string]cty.Value{}
		for _, name := range names {
			values[name] = cty.True
		}
		return cty.ObjectVal(values)
	}
	nested := cty.TupleVal([]cty.Value{cty.ObjectVal(map[string]cty.Value{"for": object("for", "in")})})
	for _, tt := range []struct {
		value cty.Value
		want  string
	}{
		{object("for"), "{\n      \"for\" = true\n    }"},
		{object("a", "for"), "{\n      a   = true\n      for = true\n    }"}, // valid as it is
		{nested, "[{\n      \"for\" = {\n        \"for\" = true\n        in    = true\n      }\n    }]"},
	} {
		s := contract.Suite{Cases: []contract.Case{{Variable: "o", Value: tt.value, Accept: true, Given: map[string]cty.Value{"p": tt.value}}}}
		b, err := Generate(s)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(b), "o = "+tt.want) || !strings.Contains(string(b), "p = "+tt.want) {
			t.Errorf("got\n%s\nwant\n%s", b, tt.want)
		}
		roundTrip(t, s)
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

func TestExitStatusMustMatch(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "main.tf"), []byte("variable \"name\" {}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	s := contract.Suite{Cases: []contract.Case{{Variable: "name", Value: cty.StringVal("x"), Accept: true}}}
	for _, tt := range []struct {
		status, report string
		exit           int
	}{
		{"pass", summary("pass", 1, 0, 0, 0), 1},
		{"fail", summary("fail", 0, 1, 0, 0), 0},
	} {
		bin := t.TempDir()
		script := fmt.Sprintf("#!/bin/sh\n[ \"$1\" = init ] && exit 0\nprintf '%%s\\n' '%s' '%s'\nexit %d\n", strings.TrimSpace(eventRun(1, tt.status)), strings.TrimSpace(tt.report), tt.exit)
		if err := os.WriteFile(filepath.Join(bin, "terraform"), []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", bin)
		if got := Plan(context.Background(), dir, s); len(got) != 1 || got[0].Code != "protocol" || got[0].Status != diagnostic.Error {
			t.Errorf("exit %d with status %s: %v", tt.exit, tt.status, got)
		}
	}
}

// fakeLauncher installs a manager and its launcher the way a package does: both
// in one directory, linked onto PATH. The launcher starts only with a store that
// holds a version, and fails if it sees more of the user than that store.
func fakeLauncher(t *testing.T, manager, program, store, auto string) (marker string) {
	t.Helper()
	cellar, bin := t.TempDir(), t.TempDir()
	marker = filepath.Join(cellar, "downloaded")
	script := fmt.Sprintf(`#!/bin/sh
[ "$%[2]s" = false ] || { : > %[3]q; exit 7; }
[ -n "$TF_VAR_name$TENV_GITHUB_TOKEN$AWS_SECRET_ACCESS_KEY" ] && exit 6
[ -d "$HOME/.tenv" ] && exit 5
[ -f "$%[1]s/installed" ] || exit 4
[ "$1" = test ] || exit 0
printf '%%s\n' '%[4]s' '%[5]s'
`, store, auto, marker, strings.TrimSpace(eventRun(1, "pass")), strings.TrimSpace(summary("pass", 1, 0, 0, 0)))
	for name, body := range map[string]string{manager: "#!/bin/sh\n", program: script} {
		if err := os.WriteFile(filepath.Join(cellar, name), []byte(body), 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Join(cellar, program), filepath.Join(bin, program)); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	t.Setenv("TF_VAR_name", "secret")
	t.Setenv("TENV_GITHUB_TOKEN", "secret")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "secret")
	t.Setenv(auto, "true")
	t.Setenv(store, "")
	t.Setenv("HOME", t.TempDir())
	return marker
}

func TestLauncherFindsInstalledVersions(t *testing.T) {
	s := contract.Suite{Cases: []contract.Case{{Variable: "name", Value: cty.StringVal("x"), Accept: true}}}
	installed := func(dir string) string {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "installed"), nil, 0600); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	for _, tt := range []struct {
		manager, store, auto string
		engine               Engine
	}{
		{"tenv", "TENV_ROOT", "TENV_AUTO_INSTALL", Terraform},
		{"tenv", "TENV_ROOT", "TENV_AUTO_INSTALL", Tofu},
		{"tfenv", "TFENV_CONFIG_DIR", "TFENV_AUTO_INSTALL", Terraform},
		{"tofuenv", "TOFUENV_CONFIG_DIR", "TOFUENV_AUTO_INSTALL", Tofu},
	} {
		t.Run(tt.manager+"/"+string(tt.engine), func(t *testing.T) {
			dir := writeModule(t, "variable \"name\" {}\n")
			marker := fakeLauncher(t, tt.manager, string(tt.engine), tt.store, tt.auto)
			got := PlanWith(context.Background(), dir, s, tt.engine)
			if len(got) != 1 || got[0].Code != "init" || !strings.Contains(got[0].Message, "the "+tt.manager+" launcher found no usable installed version") {
				t.Errorf("no version installed: %v", got)
			}
			t.Setenv(tt.store, installed(t.TempDir()))
			if got = PlanWith(context.Background(), dir, s, tt.engine); diagnostic.ExitCode(got) != 0 {
				t.Errorf("version store in %s: %v", tt.store, got)
			}
			if got = Verify(context.Background(), dir, s, tt.engine); got[0].Code == "init" {
				t.Errorf("Verify: %v", got)
			}
			if _, err := os.Stat(marker); err == nil {
				t.Error("the launcher was allowed to download")
			}
		})
	}
	t.Run("tenv default directory", func(t *testing.T) {
		fakeLauncher(t, "tenv", "terraform", "TENV_ROOT", "TENV_AUTO_INSTALL")
		installed(filepath.Join(os.Getenv("HOME"), ".tenv"))
		if got := Plan(context.Background(), writeModule(t, "variable \"name\" {}\n"), s); diagnostic.ExitCode(got) != 0 {
			t.Errorf("got %v", got)
		}
	})
}

func TestLauncherEnvironmentIsMinimal(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	for i := range launchers {
		t.Setenv(launchers[i].store, "")
		if got := launchers[i].env(); len(got) != 1 || got[0] != launchers[i].autoInstall+"=false" {
			t.Errorf("%s without a store: %v", launchers[i].name, got)
		}
		t.Setenv(launchers[i].store, home)
		if got := launchers[i].env(); len(got) != 2 || got[1] != launchers[i].store+"="+home {
			t.Errorf("%s with a store: %v", launchers[i].name, got)
		}
	}
	if got := (*launcher)(nil).env(); got != nil {
		t.Errorf("standalone engine: %v", got)
	}
}

// A Go caller can pass a path the command line would have resolved.
func TestCopyReadsTheParentOfALinkAsTheSystemDoes(t *testing.T) {
	t.Chdir(t.TempDir())
	for name, text := range map[string]string{"main.tf": "# wrong\n", "real/main.tf": "# right\n", "real/tests/keep": ""} {
		if err := os.MkdirAll(filepath.Dir(name), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("real/tests", "tests"); err != nil {
		t.Skip(err)
	}
	box, issues := isolate("tests/..", contract.Suite{}, Terraform)
	if box == nil {
		t.Fatal(issues)
	}
	defer box.remove()
	if got, err := os.ReadFile(filepath.Join(box.dir, "main.tf")); string(got) != "# right\n" {
		t.Errorf("copied %q, %v", got, err)
	}
}
