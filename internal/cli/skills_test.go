package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func runSkills(t *testing.T, want int, args ...string) string {
	t.Helper()
	var out, stderr bytes.Buffer
	got := Run(t.Context(), append([]string{"skills"}, args...), nil, &out, &stderr)
	if got != want || (got == 0 && stderr.Len() != 0) || (got != 0 && out.Len() != 0) {
		t.Fatalf("skills %q: exit %d (want %d), stdout %q, stderr %q", args, got, want, out.String(), stderr.String())
	}
	return out.String() + stderr.String()
}

func TestSkillInstall(t *testing.T) {
	src, err := filepath.Abs("../../.agents/skills/tftest")
	if err != nil {
		t.Fatal(err)
	}
	project := t.TempDir()
	t.Chdir(project)
	t.Setenv("PATH", "")
	if msg := runSkills(t, 0, "install", "--dry-run"); !strings.Contains(msg, "Would install") {
		t.Fatal(msg)
	}
	if _, err := os.Stat(".agents"); !os.IsNotExist(err) {
		t.Fatal("preview must not create even the parent directory")
	}
	dst := filepath.Join(".agents", "skills", "tftest")
	if msg := runSkills(t, 0, "install"); !strings.Contains(msg, filepath.Join(dst, "SKILL.md")) {
		t.Fatal(msg)
	}
	files := []string{"SKILL.md", "references/reports.md", "examples/limits/README.md", "examples/limits/clean.md"}
	for _, name := range files {
		want, err := os.ReadFile(filepath.Join(src, name))
		if err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(filepath.Join(dst, name))
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("installed %s differs from source: %v", name, err)
		}
	}
	if entries, err := os.ReadDir(dst); err != nil || len(entries) != 3 {
		t.Fatalf("unexpected payload: %v, %v", entries, err)
	}
	if msg := runSkills(t, 0, "install"); !strings.Contains(msg, "Already installed") {
		t.Fatal(msg)
	}

	local := filepath.Join(dst, "references", "reports.md")
	if err := os.WriteFile(local, []byte("my private edits"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"install", "--dry-run"}, {"install"}} {
		msg := runSkills(t, 1, args...)
		if !strings.Contains(msg, "reports.md") || strings.Contains(msg, "private edits") {
			t.Fatal(msg)
		}
	}
	if got, err := os.ReadFile(local); err != nil || string(got) != "my private edits" {
		t.Fatal("local edits lost")
	}
}

func TestSkillLocations(t *testing.T) {
	for _, tc := range []struct{ agent, project, user string }{
		{"codex", ".agents", ".agents"},
		{"claude", ".claude", ".claude"},
		{"copilot", ".github", ".copilot"},
		{"cursor", ".cursor", ".cursor"},
	} {
		t.Run(tc.agent, func(t *testing.T) {
			home, project := t.TempDir(), t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("USERPROFILE", home)
			t.Chdir(project)
			runSkills(t, 0, "install", "--agent", tc.agent, "--global")
			if entries, err := os.ReadDir(project); err != nil || len(entries) != 0 {
				t.Fatal("global install wrote to project")
			}
			runSkills(t, 0, "install", "--agent", tc.agent)
			for _, dir := range []string{filepath.Join(project, tc.project), filepath.Join(home, tc.user)} {
				if _, err := os.Stat(filepath.Join(dir, "skills", "tftest", "SKILL.md")); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestSkillHelpAndMisuseNeverInstall(t *testing.T) {
	t.Chdir(t.TempDir())
	for _, args := range [][]string{nil, {"--help"}, {"install", "--help"}} {
		if msg := runSkills(t, 0, args...); !strings.Contains(msg, "--dry-run") || !strings.Contains(msg, "--global") {
			t.Fatal(msg)
		}
	}
	for _, args := range [][]string{{"install", "--agent", "typo"}, {"install", "other"}, {"install", "--force"}, {"install", "--format", "json"}, {"unknown"}} {
		runSkills(t, 1, args...)
	}
	if entries, err := os.ReadDir("."); err != nil || len(entries) != 0 {
		t.Fatal("help or usage error wrote files")
	}
}

func TestSkillInstallRejectsLinksAndPartialCopies(t *testing.T) {
	for _, name := range []string{".agents", ".agents/skills", ".agents/skills/tftest", ".agents/skills/tftest/references"} {
		t.Run(name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			outside := t.TempDir()
			if err := os.MkdirAll(filepath.Dir(name), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(outside, name); err != nil {
				t.Skipf("symlinks unavailable: %v", err)
			}
			runSkills(t, 1, "install")
			if entries, err := os.ReadDir(outside); err != nil || len(entries) != 0 {
				t.Fatal("wrote through a link")
			}
		})
	}
	t.Chdir(t.TempDir())
	if err := os.MkdirAll(".agents/skills/tftest", 0o700); err != nil {
		t.Fatal(err)
	}
	runSkills(t, 1, "install")
	if entries, err := os.ReadDir(".agents/skills/tftest"); err != nil || len(entries) != 0 {
		t.Fatal("claimed an existing directory")
	}
}

func TestSkillCancellationBeforeInstall(t *testing.T) {
	t.Chdir(t.TempDir())
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	var out, stderr bytes.Buffer
	got := Run(ctx, []string{"skills", "install"}, nil, &out, &stderr)
	if got != 1 || out.Len() != 0 || !strings.Contains(stderr.String(), "canceled") {
		t.Fatalf("exit %d, stdout %q stderr %q", got, &out, &stderr)
	}
	if _, err := os.Stat(".agents"); !os.IsNotExist(err) {
		t.Fatal("canceled request created directories")
	}
}

func TestConcurrentSkillInstall(t *testing.T) {
	t.Chdir(t.TempDir())
	var wg sync.WaitGroup
	const callers = 12
	results := make([]string, callers)
	for i := range results {
		wg.Go(func() {
			var out, stderr bytes.Buffer
			if code := Run(t.Context(), []string{"skills", "install"}, nil, &out, &stderr); code != 0 {
				t.Errorf("exit %d: %s", code, &stderr)
			}
			results[i] = out.String()
		})
	}
	wg.Wait()
	installed := 0
	for _, msg := range results {
		if strings.HasPrefix(msg, "Installed:") {
			installed++
		} else if !strings.HasPrefix(msg, "Already installed:") {
			t.Errorf("unexpected result: %q", msg)
		}
	}
	if installed != 1 {
		t.Fatalf("got %d installations, want one", installed)
	}
	for _, path := range []string{".agents", ".agents/skills"} {
		if entries, err := os.ReadDir(path); err != nil || len(entries) != 1 {
			t.Fatalf("unexpected files in %s: %v, %v", path, entries, err)
		}
	}
}
