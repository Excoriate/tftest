# Your first TFTest check

**Goal:** catch a change that would break a caller's three-letter name.
You only need the installed CLI and an empty directory. You don't need Go
at runtime, a Terraform binary, providers or a cloud account.

## 1. Install and locate the CLI

**With Homebrew:**

```bash
brew install excoriate/tap/tftest
command -v tftest
tftest version
```

If Homebrew asks for trust, review the [formula](https://github.com/Excoriate/homebrew-tap/blob/main/Formula/tftest.rb)
first. If you trust it, run `brew trust --formula excoriate/tap/tftest`
and retry the installation. You don't need to trust the whole tap.

Already installed the preview? Run `brew update` and
`brew upgrade excoriate/tap/tftest`. Compare `tftest version` to
`brew list --versions excoriate/tap/tftest`. The CLI prefixes its version
with `v`. If they disagree, use `type -a tftest` to find an older copy
earlier on your path. Homebrew builds the CLI from verified source, so the
installation needs network access and a Go toolchain that Homebrew manages.

**With Go 1.27.5 or later**, use this instead:

```bash
go install github.com/Excoriate/tftest/cmd/tftest@latest
```

If `tftest` isn't on your path, run `go env GOBIN`. An empty result means
Go normally installs commands under `$(go env GOPATH)/bin`. Add the
installation directory to `PATH`, then check `tftest version`. Compare it to the
[latest release](https://github.com/Excoriate/tftest/releases/latest).

## 2. Make a tiny module

Start somewhere new. In a terminal, run:

```bash
mkdir tftest-demo
cd tftest-demo
```

In that directory, save this as **`variables.tf`**:

```hcl
variable "name" {
  type = string
  validation {
    condition     = length(var.name) >= 3
    error_message = "Use at least three characters."
  }
  validation {
    condition     = can(regex("^[a-z]+$", var.name))
    error_message = "Use lowercase letters."
  }
}
```

Try the two source checks:

```bash
tftest inspect
tftest lint
```

Look for a required string with **2 validations** and a valid pattern.
Now change just
`"^[a-z]+$"` to `"["` and rerun `tftest lint`. Expect `ERROR pattern` at the
pattern, not a successful rejection. Restore the original pattern before moving on.

## 3. Say which names should work

Save this as **`tftest.yaml`** next to `variables.tf`:

```yaml
variables:
  name:
    accept: [abc, demo]
    reject: [ab, ABC]
```

```bash
tftest test inputs
tftest coverage
tftest mutate
```

Expect four passing cases, four coverage checks and three caught changes.
Why three? TFTest removes each validation in turn, then also tests the effect
of changing `>= 3` to `> 3`. It makes these changes in memory.
`abc` catches the last one.

**Try it:** remove `abc` from the accept list. The remaining cases still
pass, but mutation now reports a surviving edge and exits 1. Add `abc`
back. You've just seen a bug that ordinary rule coverage wouldn't catch.

## 4. Let TFTest look for missing cases

```bash
tftest suggest
```

You get two rejected names, `!abc` and `abc!`. Your suite has no name that is valid
except for one character at the start or the end, so nobody would notice if the `^` or
the `$` disappeared from the pattern.

**You decide whether each case is right.** `expect` is what the module does today, and
that may be the bug. To keep both, change the `reject` list to
`[ab, ABC, '!abc', abc!]`. Then `tftest mutate --thorough` passes.

Prefer to decide on screen? `tftest tui` shows the same cases one at a time and saves
the ones you accept.

## 5. Check your own module

No suite yet? `tftest init` drafts one from what the module does today. Review every
value, then save it:

```bash
tftest init > draft.yaml
```

Put `tftest.yaml` next to the module and run `tftest test inputs`
in that directory. For a [separate suite](reference.md#select-the-source),
set `module` relative to the YAML file and use `tftest test inputs --suite FILE`. Use
`tftest test inputs --format json` for a script. Check the exit code too.

| Exit | Meaning | Next step |
| --- | --- | --- |
| 0 | All reported checks passed | Try a boundary case or the mutation check. |
| 1 | A case failed or a check encountered an error | Read the first failure. Check the location, then the expectation. |
| 2 | Evidence is missing or inconclusive | Read [why a result is unknown](guides/verdicts.md#why-a-result-is-unknown). Verify unsupported behavior with Terraform. |

If you see `name case 3 reject`, count accepted examples first, then
rejected examples for that variable. In the suite above that's the first
rejection. The location for a mismatch points to the variable declaration,
not the YAML item. For `UNKNOWN expression`, check the whole validation
block against the [supported functions](guides/verdicts.md#what-tftest-reads).
`tftest` lists all commands and `tftest help COMMAND` explains one. The
[reference](reference.md) has the details and the limits.

If one rule reads two variables, [set the other one with `given`](reference.md#set-other-variables).

For a module with resources, remember that source checks don't plan or
apply anything. Only run [execution commands](reference.md#terraform-execution)
on trusted code. They can contact external services.

## Use TFTest with a coding agent

From your project root, run `tftest skills install --dry-run` to preview
the destination. Run `tftest skills install` to write the bundled skill to
`.agents/skills/tftest/`. If you use Claude Code, add `--agent claude`
to both commands.

[Choose a client and try the skill](guides/agent-skill.md) on the module
above. Ask whether your suite would catch a stricter minimum length.

**Next:** [run the bundled examples](../examples/README.md) ·
[run it on GitHub](guides/github-action.md) ·
[write a Go test](go.md) · [debug a failure](contributing.md) ·
[look up a flag](reference.md)
