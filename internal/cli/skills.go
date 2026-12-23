package cli

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/Excoriate/tftest/.agents/skills"
	"github.com/spf13/pflag"
)

const skillsHelp = `Install the bundled TFTest skill for offline Terraform input checks.

Usage: tftest skills install [--agent NAME] [--global] [--dry-run]

  --agent NAME  Choose where your agent looks for skills:
                codex (default)  .agents/skills
                claude           .claude/skills
                copilot          .github/skills (.copilot/skills with --global)
                cursor           .cursor/skills
  --global      Use your home directory instead of the current directory
  --dry-run     Check the destination and show what would change without writing

TFTest adds tftest/SKILL.md, examples and a reference. No downloads or prompts.
An identical copy is left alone. A different or incomplete copy stops installation.

  tftest skills install --dry-run
  tftest skills install
  tftest skills install --agent claude --global
`

func skillCommand(ctx context.Context, args []string, out io.Writer) error {
	if len(args) == 0 || args[0] == "--help" || args[0] == "-h" {
		_, err := io.WriteString(out, skillsHelp)
		return err
	}
	if args[0] != "install" {
		return errors.New("expected skills install; use tftest skills --help")
	}
	flags := pflag.NewFlagSet("skills install", pflag.ContinueOnError)
	flags.SetOutput(io.Discard)
	agent := flags.String("agent", "codex", "skill location")
	global := flags.Bool("global", false, "install under the user home directory")
	preview := flags.Bool("dry-run", false, "preview only")
	if err := flags.Parse(args[1:]); errors.Is(err, pflag.ErrHelp) {
		_, err = io.WriteString(out, skillsHelp)
		return err
	} else if err != nil {
		return fmt.Errorf("%w; use tftest skills --help", err)
	}
	if flags.NArg() != 0 {
		return errors.New("skills install takes no paths; use --agent to choose a destination")
	}
	dir, err := agentDir(*agent, *global)
	if err != nil {
		return err
	}
	base := "."
	if *global {
		base, err = os.UserHomeDir()
		if err != nil || !filepath.IsAbs(base) {
			return errors.New("cannot locate an absolute home directory for --global")
		}
	}
	path := filepath.Join(base, dir, "skills", "tftest", "SKILL.md")
	status, err := installSkill(ctx, base, dir, *preview)
	if err != nil {
		return fmt.Errorf("cannot install %q: %w", path, err)
	}
	_, err = fmt.Fprintf(out, "%s: %q\n", status, path)
	if err == nil && !*preview {
		_, err = fmt.Fprintln(out, "Reload your agent's skills or start a new session. Ask it to use tftest for an offline input check.")
	}
	return err
}

func agentDir(agent string, global bool) (string, error) {
	switch agent {
	case "codex":
		return ".agents", nil
	case "claude":
		return ".claude", nil
	case "copilot":
		if global {
			return ".copilot", nil
		}
		return ".github", nil
	case "cursor":
		return ".cursor", nil
	default:
		return "", errors.New("choose --agent codex, claude, copilot or cursor")
	}
}

func installSkill(ctx context.Context, base, dir string, preview bool) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	root, err := os.OpenRoot(base)
	if err != nil {
		return "", err
	}
	defer root.Close()

	parent := filepath.Join(dir, "skills")
	dst := filepath.Join(parent, "tftest")
	for _, name := range []string{dir, parent, dst} {
		info, err := root.Lstat(name)
		if errors.Is(err, fs.ErrNotExist) {
			if preview {
				return "Would install", nil
			}
			err = publishSkill(ctx, root, dir)
			if err == nil {
				return "Installed", nil
			}
			if !errors.Is(err, fs.ErrExist) {
				return "", err
			}
			// A concurrent installer may have published first. Verify its copy.
			break
		}
		if err != nil {
			return "", err
		}
		if !info.IsDir() {
			return "", fmt.Errorf("%q must be a directory, not a file or symlink", name)
		}
	}
	if err := checkSkill(root, parent); err != nil {
		return "", fmt.Errorf("%w; nothing overwritten. Review and move the existing tftest folder aside before retrying", err)
	}
	return "Already installed", nil
}

// Check directories before their children. Never follow links to compare files.
func checkSkill(root *os.Root, parent string) error {
	return fs.WalkDir(skills.TFTest, "tftest", func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		path := filepath.Join(parent, name)
		info, err := root.Lstat(path)
		if err != nil {
			return err
		}
		if entry.IsDir() && info.IsDir() {
			return nil
		}
		if entry.IsDir() || !info.Mode().IsRegular() {
			return fmt.Errorf("unexpected file type at %q", path)
		}
		want, err := skills.TFTest.ReadFile(name)
		if err != nil {
			return err
		}
		if info.Size() == int64(len(want)) {
			got, err := root.ReadFile(path)
			if err != nil {
				return err
			}
			if bytes.Equal(got, want) {
				return nil
			}
		}
		return fmt.Errorf("%q differs from the bundled skill", path)
	})
}

// Stage outside the skills directory so discovery never sees a partial copy.
func publishSkill(ctx context.Context, root *os.Root, agent string) error {
	if err := root.MkdirAll(filepath.Join(agent, "skills"), 0o755); err != nil {
		return err
	}
	dir, err := root.OpenRoot(agent)
	if err != nil {
		return err
	}
	defer dir.Close()

	stage := ".tftest-" + rand.Text()
	if err := dir.Mkdir(stage, 0o755); err != nil {
		return err
	}
	err = fs.WalkDir(skills.TFTest, "tftest", func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if name == "tftest" {
			return nil
		}
		path := filepath.Join(stage, strings.TrimPrefix(name, "tftest/"))
		if entry.IsDir() {
			return dir.Mkdir(path, 0o755)
		}
		data, err := skills.TFTest.ReadFile(name)
		if err != nil {
			return err
		}
		return dir.WriteFile(path, data, 0o644)
	})
	if err == nil {
		err = ctx.Err()
	}
	if err == nil {
		err = dir.Rename(stage, filepath.Join("skills", "tftest"))
	}
	if err != nil {
		return errors.Join(err, dir.RemoveAll(stage))
	}
	return nil
}
