package cli

import (
	"bytes"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/Excoriate/tftest/internal/ui"
	"github.com/Excoriate/tftest/pkg/diagnostic"
	"github.com/hashicorp/hcl/v2"
)

func TestPresent(t *testing.T) {
	pipe, screen, plain := Terminal{}, Terminal{Output: true, Color: true}, Terminal{Output: true}
	for _, tt := range []struct {
		name          string
		term          Terminal
		format, color string
		wantFormat    string
		wantColor     bool
	}{
		{"pipe", pipe, "", colorAuto, "text", false},
		{"screen", screen, "", colorAuto, "pretty", true},
		{"screen without color", plain, "", colorAuto, "pretty", false},
		{"explicit text on a screen", screen, "text", colorAuto, "text", true},
		{"pretty into a pipe", pipe, "pretty", colorAuto, "pretty", false},
		{"color into a pipe", pipe, "pretty", colorAlways, "pretty", true},
		{"always beats NO_COLOR", plain, "", colorAlways, "pretty", true},
		{"never", screen, "", colorNever, "pretty", false},
	} {
		if f, c := tt.term.present(tt.format, tt.color); f != tt.wantFormat || c != tt.wantColor {
			t.Errorf("%s: got %s, %v", tt.name, f, c)
		}
	}
}

func TestWantsColor(t *testing.T) {
	for _, tt := range []struct {
		screen           bool
		noColor, termVar string
		want             bool
	}{
		{true, "", "xterm-256color", true},
		{true, "", "", true},
		{true, "1", "xterm", false},
		{true, "0", "xterm", false}, // any nonempty value counts
		{true, "", "dumb", false},
		{false, "", "xterm", false},
	} {
		env := map[string]string{"NO_COLOR": tt.noColor, "TERM": tt.termVar}
		if got := wantsColor(tt.screen, func(k string) string { return env[k] }); got != tt.want {
			t.Errorf("%+v: got %v", tt, got)
		}
	}
}

func TestDetectTerminalOnAFile(t *testing.T) {
	f, err := os.Create(filepath.Join(t.TempDir(), "out"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if got := DetectTerminal(f, f, func(string) string { return "" }); got != (Terminal{}) {
		t.Fatalf("a file is not a terminal: %+v", got)
	}
}

// The terminal picks a view. It never changes the exit code or an explicit format.
func TestTerminalChangesOnlyTheDefaultView(t *testing.T) {
	t.Chdir("../../examples")
	screen := Terminal{Output: true, Color: true, Width: 72}
	at := func(term Terminal, args ...string) (int, string) {
		var out, stderr bytes.Buffer
		code := RunTerminal(t.Context(), args, strings.NewReader(""), &out, &stderr, term)
		if stderr.Len() > 0 {
			t.Fatalf("%v: %s", args, &stderr)
		}
		return code, out.String()
	}
	for _, dir := range []string{"names", "broken", "unknown"} {
		wantCode, text := at(Terminal{}, "lint", dir)
		code, pretty := at(screen, "lint", dir)
		if code != wantCode || pretty == text || !strings.Contains(pretty, "\x1b[") {
			t.Errorf("%s: exit %d, want %d and the pretty view:\n%s", dir, code, wantCode, pretty)
		}
		if _, plain := at(screen, "lint", dir, "--color", "never"); strings.Contains(plain, "\x1b") || plain == text {
			t.Errorf("%s: --color never must keep the pretty view without color:\n%s", dir, plain)
		}
		if _, forced := at(Terminal{}, "lint", dir, "--format", "pretty"); strings.Contains(forced, "\x1b") || forced == text {
			t.Errorf("%s: pretty in a pipe must have no color:\n%s", dir, forced)
		}
		for _, format := range []string{"text", "json", "junit", "sarif"} {
			_, want := at(Terminal{}, "lint", dir, "--format", format)
			if _, got := at(screen, "lint", dir, "--format", format, "--color", "always"); got != want {
				t.Errorf("%s: %s changed at a terminal", dir, format)
			}
		}
	}
}

func TestRendererGetsTheDecidedOptions(t *testing.T) {
	t.Chdir("../../examples")
	results := []diagnostic.Result{diagnostic.New(diagnostic.Fail, "c", "s", "m", hcl.Range{})}
	// The same report fits only one of the last two screens.
	for _, term := range []Terminal{{Output: true, Width: 40}, {Output: true, Color: true, Width: 120}, {Output: true, Height: 3}, {Output: true, Height: 50}} {
		var got, want bytes.Buffer
		q := request{command: commandNamed("lint"), color: colorAuto}
		if code, err := q.write(&got, io.Discard, term, outcome{results: results}, nil); code != 1 || err != nil {
			t.Fatal(code, err)
		}
		if err := ui.Render(&want, "lint", results, ui.Options{Color: term.Color, Width: term.Width, Height: term.Height}); err != nil {
			t.Fatal(err)
		}
		if got.String() != want.String() {
			t.Errorf("%+v: got\n%s\nwant\n%s", term, &got, &want)
		}
	}
}

func TestReportWithoutInputDoesNotWaitForTheKeyboard(t *testing.T) {
	var out, stderr bytes.Buffer
	in := strings.NewReader(`{"results":[]}`)
	if code := RunTerminal(t.Context(), []string{"report"}, in, &out, &stderr, Terminal{Input: true}); code != 1 || out.Len() != 0 || in.Len() == 0 || !strings.Contains(stderr.String(), "piped JSON") {
		t.Fatalf("exit %d: %s%s", code, &out, &stderr)
	}
	if code := RunTerminal(t.Context(), []string{"report", "-"}, in, &out, &stderr, Terminal{Input: true}); code != 2 {
		t.Fatalf("an explicit - reads anyway: exit %d", code)
	}
}

func TestSourceShowsOnlyTerraformFiles(t *testing.T) {
	outside := t.TempDir()
	dir := t.TempDir()
	t.Chdir(dir)
	for _, name := range []string{"main.tf", "tftest.yaml", "x.tfvars", filepath.Join(outside, "other.tf")} {
		if err := os.WriteFile(name, []byte("body"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir("dir.tf", 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "other.tf"), "link.tf"); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	other := filepath.Join(outside, "other.tf")
	for _, tt := range []struct {
		name          string
		module, local bool
	}{
		{"main.tf", true, true},
		{other, true, false},     // tftest lint ../elsewhere may show it, a document may not
		{"link.tf", true, false}, // a link out of the directory
		{"tftest.yaml", false, false},
		{"x.tfvars", false, false},
		{"dir.tf", false, false},
		{"missing.tf", false, false},
		{"<stdin>", false, false},
	} {
		if _, err := moduleSource(tt.name); (err == nil) != tt.module {
			t.Errorf("moduleSource(%s): %v", tt.name, err)
		}
		if _, err := localSource(tt.name); (err == nil) != tt.local {
			t.Errorf("localSource(%s): %v", tt.name, err)
		}
	}
}

// Opening a named pipe waits for a writer, so only its type may be looked at.
func TestSourceNeverOpensAPipe(t *testing.T) {
	files := fstest.MapFS{"pipe.tf": {Mode: fs.ModeNamedPipe}, "main.tf": {Data: []byte("body")}}
	for name, want := range map[string]bool{"main.tf": true, "pipe.tf": false} {
		opened := false
		open := func() (fs.File, error) { opened = true; return files.Open(name) }
		if _, err := readTerraform(name, open, files.Stat); (err == nil) != want || opened != want {
			t.Errorf("%s: opened %v, %v", name, opened, err)
		}
	}
}

// A document can name any file. Only Terraform files below here are quoted.
func TestReportQuotesOnlyLocalSource(t *testing.T) {
	outside := t.TempDir()
	t.Chdir(t.TempDir())
	src := []byte("variable \"x\" {\n  validation {\n    condition = can(regex(\"[\", var.x))\n    error_message = \"m\"\n  }\n}\n")
	other := filepath.Join(outside, "other.tf")
	for _, name := range []string{"main.tf", other} {
		if err := os.WriteFile(name, src, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	const line = `can(regex("[", var.x))`
	for name, want := range map[string]bool{"main.tf": true, other: false} {
		if _, out, _ := run(t, "", "lint", name, "--format", "pretty"); !strings.Contains(out, line) {
			t.Fatalf("control: lint %s shows no source: %s", name, out)
		}
		_, doc, _ := run(t, "", "lint", name, "--format", "json")
		if code, out, stderr := run(t, doc, "report", "--format", "pretty"); code != 1 || strings.Contains(out, line) != want {
			t.Errorf("%s: exit %d: %s%s", name, code, out, stderr)
		}
	}
}

func TestStdinModuleShowsItsSource(t *testing.T) {
	src := `variable "name" {
  validation {
    condition     = can(regex("[", var.name))
    error_message = "secret error"
  }
}`
	var out, stderr bytes.Buffer
	code := Run(t.Context(), []string{"lint", "-", "--format", "pretty"}, strings.NewReader(src), &out, &stderr)
	if code != 1 || !strings.Contains(out.String(), `can(regex("[", var.name))`) || strings.Contains(out.String(), "secret") {
		t.Fatalf("exit %d: %s%s", code, &out, &stderr)
	}
}
