# Install the TFTest skill for a coding agent

Ask your agent, “Would our tests catch a stricter minimum length?” The
**tftest** skill shows it how to check the examples your callers rely on,
look for a missing boundary case and explain an inconclusive result. It
uses the TFTest CLI, not a Terraform plan.

## Install in one project

[Install the CLI](../cli.md#1-install-and-locate-the-cli) and make sure
your agent can run it too. From the directory where you want the skill
(usually your repository root), check which binary you're using:

```bash
tftest version
tftest skills --help
```

If you see `unknown command`, [upgrade the CLI](#upgrade-or-remove-the-skill)
first. **v0.1.0 doesn't include the installer.**

Preview the default location, then install if it's the right one:

```bash
tftest skills install --dry-run
```

Expect `Would install: ".agents/skills/tftest/SKILL.md"` in a new project.
For a different agent or a personal install, [choose a destination](#choose-a-destination)
before continuing.

```bash
tftest skills install
```

Look for `Installed` and the path to `SKILL.md`. The command runs without
prompts or network access. It doesn't search for a Git root, edit your
Terraform files, change agent settings or grant permission to run commands.
The [GitHub Action](github-action.md) option `command: install` puts the
**CLI** on a runner's PATH. It doesn't install this skill.

## Choose a destination

Pick **one** location your client reads. Run `tftest skills install --agent NAME`
with a name from the table. The default is `codex`. Add `--global` for a
personal copy under your home directory instead of the current directory.
TFTest adds `tftest/SKILL.md` under the folder shown.

| Client | `--agent` | Project folder | With `--global` |
| --- | --- | --- | --- |
| [Codex](https://developers.openai.com/codex/skills/) | `codex` | `.agents/skills/` | `~/.agents/skills/` |
| [Claude Code](https://code.claude.com/docs/en/skills) | `claude` | `.claude/skills/` | `~/.claude/skills/` |
| [GitHub Copilot CLI](https://docs.github.com/en/copilot/how-tos/copilot-cli/customize-copilot/add-skills) | `copilot` | `.github/skills/` | `~/.copilot/skills/` |
| [Cursor Agents Window](https://cursor.com/docs/context/skills) | `cursor` | `.cursor/skills/` | `~/.cursor/skills/` |

For example, to use Claude Code across your local projects:

```bash
tftest skills install --agent claude --global --dry-run
```

If the path is correct, repeat without `--dry-run`:

```bash
tftest skills install --agent claude --global
```

Some clients, including Copilot CLI, also read the default `.agents/skills/`.
Check for an existing copy before installing a second one. A personal install
doesn't put the skill on a teammate's machine or a remote runner.

## Try it on a module

Open the project in your agent. Check its skill list for **tftest**.
If it's missing, reload skills or start a new session. In Copilot CLI, use
`/skills reload` and `/skills get tftest`. In Claude Code, try `/reload-skills`.
Discovery depends on your client, workspace trust and settings.

With the [quickstart module and suite](../cli.md#2-make-a-tiny-module)
in the current directory, ask:

> Use the tftest skill to check this module and its tftest.yaml. Would the
> suite catch a change from a minimum length of 3 to 4? Stay offline.
> Don't edit files or run Terraform.

Expect the agent to identify the accepted three-letter name as the case
that catches the change. Remove that case yourself and ask again. The
remaining cases pass, but `tftest mutate` reports a surviving edit. Restore
the case. A passing coverage count alone doesn't answer the question.

If your agent can't load skills, point it directly at the installed
`SKILL.md` and ask it to follow those instructions. If it can't find the
binary, check `command -v tftest` and `tftest version` in the agent's
environment, not just your terminal. The skill is guidance, not a sandbox.

## What gets installed

The CLI carries four files from its own build. Review them before sharing
the project folder with your team:

- [SKILL.md](../../.agents/skills/tftest/SKILL.md) describes the checks and how to interpret them.
- [references/reports.md](../../.agents/skills/tftest/references/reports.md) explains a report with both a failure and an unknown.
- [examples/limits/README.md](../../.agents/skills/tftest/examples/limits/README.md) and
  [clean.md](../../.agents/skills/tftest/examples/limits/clean.md) compare two suites and show a control.
  Their commands use the TFTest repository's examples, not your project's files.

The links show the current source. Your installed files match your binary.
There are no executable scripts. You don't need a TFTest checkout.

## Upgrade or remove the skill

Upgrade the binary with the package manager you used. For Homebrew, run
`brew update`, then `brew upgrade excoriate/tap/tftest`. For Go, repeat
`go install github.com/Excoriate/tftest/cmd/tftest@latest`. Check
`type -a tftest` if an old version still runs.

Upgrading the CLI **doesn't change an installed skill**. Repeat your
original install command with `--dry-run`, including the same agent and
scope. A preview checks existing files, not whether a future write will
succeed.

- **Already installed:** all four bundled files match. Other files in
  the folder are left alone. No action is needed.
- **Different or missing file:** review the indicated path. Move the
  entire `tftest` folder somewhere outside skill discovery as a backup.
  Rerun the install, compare the two copies and reapply any edits you
  want to keep. There is no force option.
- **File or symlink in the way:** inspect it before changing anything.
  TFTest expects ordinary directories and files below the selected base.
  Choose a different scope if the existing path is intentional.
- **Permission denied:** confirm the destination. Use a project you can
  write to or a personal install. Don't run the installer with `sudo`.

To uninstall, move just the selected `tftest` folder out of the skills
directory and reload your agent. Keep any local edits. Leave sibling
skills and the CLI in place.
