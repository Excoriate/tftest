package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func script(t *testing.T, shell string) string {
	t.Helper()
	code, out, stderr := run(t, "", "completion", shell)
	if code != 0 || stderr != "" {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	return out
}

func shellRun(t *testing.T, shell string, args ...string) string {
	t.Helper()
	path, err := exec.LookPath(shell)
	if err != nil {
		t.Skipf("%s is not installed", shell)
	}
	cmd := exec.CommandContext(t.Context(), path, args...)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir()}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%s: %v\n%s", shell, err, out)
	}
	return string(out)
}

func TestScriptsNameEveryCommandAndFlag(t *testing.T) {
	for _, shell := range commandNamed(completionCmd).arg.choices {
		s := script(t, shell)
		prefix := "--"
		if shell == "fish" {
			prefix = "-l "
		}
		for _, c := range commands {
			for _, word := range strings.Fields(c.name) {
				if !strings.Contains(s, word) {
					t.Errorf("%s: no %s", shell, word)
				}
			}
			for _, f := range c.flags {
				if !strings.Contains(s, prefix+f.name) {
					t.Errorf("%s: no --%s", shell, f.name)
				}
			}
		}
		for line := range strings.Lines(s) {
			if strings.Contains(line, "$(tftest") || strings.HasPrefix(strings.TrimSpace(line), "tftest ") {
				t.Errorf("%s: the script would run tftest: %s", shell, line)
			}
		}
	}
}

// What bash itself passes for each command line, including its split at =.
func TestBashCompletes(t *testing.T) {
	file := filepath.Join(t.TempDir(), "tftest.bash")
	if err := os.WriteFile(file, []byte(script(t, "bash")), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct{ words, want string }{
		{"tftest mu", "mutate"},
		{"tftest te", "test"},
		{"tftest test ", "inputs plan go --help"},
		{"tftest test p", "plan"},
		{"tftest skills ", "install --help"},
		{"tftest mutate --s", "--suite"},
		{"tftest lint --s", ""},
		{"tftest lint --format j", "json junit"},
		{"tftest lint --format = j", "json junit"},
		{"tftest lint --format = ", "pretty text json junit sarif"},
		{"tftest test inputs --color n", "never"},
		{"tftest skills install --agent c", "codex claude copilot cursor"},
		{"tftest skills install --d", "--dry-run"},
		{"tftest completion z", "zsh"},
		{"tftest help mu", "mutate"},
		{"tftest property --var ", ""},
		{"tftest zzz", ""},
		{"tftest zzz --f", ""},
	} {
		words := strings.Split(tt.words, " ")
		const code = `source "$1"; shift; COMP_WORDS=("$@"); COMP_CWORD=$(($#-1)); _tftest; echo "${COMPREPLY[*]}"`
		got := strings.TrimSpace(shellRun(t, "bash", append([]string{"--noprofile", "--norc", "-c", code, "bash", file}, words...)...))
		if got != tt.want {
			t.Errorf("%q: got %q, want %q", tt.words, got, tt.want)
		}
	}
}

// Stand-ins print what the script hands to zsh's completion system. The real
// system needs a terminal.
func TestZshHandsOverTheRightSpecs(t *testing.T) {
	file := filepath.Join(t.TempDir(), "tftest.zsh")
	if err := os.WriteFile(file, []byte(script(t, "zsh")), 0o600); err != nil {
		t.Fatal(err)
	}
	const code = `compdef() { registered=$2 }
_describe() { print -rl -- "at $CURRENT" "${(@P)2}" }
_arguments() { print -rl -- "after $words[1]" "$@" }
source "$1"; shift; words=("$@"); CURRENT=$#; [[ $registered == tftest ]] && _tftest`
	for _, tt := range []struct{ words, want, not string }{
		{"tftest mu", "mutate:Disable rules", "plan:"},
		{"tftest test ", "plan:Run generated tests", "mutate"},
		{"tftest mutate ", "after mutate\n--thorough[", "--run"},
		{"tftest test go ", "after go\n--run=", "--suite"},
		{"tftest lint --format ", ":(pretty text json junit sarif)", "--suite"},
		{"tftest skills install ", "--dry-run[", "--format"},
	} {
		got := shellRun(t, "zsh", append([]string{"-f", "-c", code, "zsh", file}, strings.Split(tt.words, " ")...)...)
		if !strings.Contains(got, tt.want) || strings.Contains(got, tt.not) {
			t.Errorf("%q: got %s", tt.words, got)
		}
	}
}

func TestFishParses(t *testing.T) {
	file := filepath.Join(t.TempDir(), "tftest.fish")
	if err := os.WriteFile(file, []byte(script(t, "fish")), 0o600); err != nil {
		t.Fatal(err)
	}
	shellRun(t, "fish", "--no-execute", file)
}
