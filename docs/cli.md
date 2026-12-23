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
go install github.com/Excoriate/tftest/cmd/tftest@v0.1.0
```

If `tftest` isn't on your path, run `go env GOBIN`. An empty result means
Go normally installs commands under `$(go env GOPATH)/bin`. Add the
installation directory to `PATH`, then check `tftest version`. For this
release, expect `tftest v0.1.0`.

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

## 4. Check your own module

Put `tftest.yaml` next to the module and run `tftest test inputs`
in that directory. For a [separate suite](reference.md#select-the-source),
set `module` relative to the YAML file and use `tftest test inputs --suite FILE`. Use
`tftest test inputs --format json` for a script. Check the exit code too.

| Exit | Meaning | Next step |
| --- | --- | --- |
| 0 | All reported checks passed | Try a boundary case or the mutation check. |
| 1 | A case failed or a check encountered an error | Read the first failure. Check the location, then the expectation. |
| 2 | Evidence is missing or inconclusive | Check [supported expressions](reference.md#offline-evaluation). Verify unsupported behavior with Terraform. |

If you see `name case 3 reject`, count accepted examples first, then
rejected examples for that variable. In the suite above that's the first
rejection. The location for a mismatch points to the variable declaration,
not the YAML item. For `UNKNOWN expression`, check the whole validation
block against the [supported functions](reference.md#offline-evaluation).
`tftest --help` lists all commands; the [reference](reference.md) explains
each flag.

For a module with resources, remember that source checks don't plan or
apply anything. Only run [execution commands](reference.md#terraform-execution)
on trusted code. They can contact external services.

## Use TFTest with a coding agent

If your agent reads project skills from `.agents/skills/`, copy the
[complete tftest folder](../.agents/skills/tftest/) there from a trusted
checkout. Keep any existing skill of the same name. Start a new session
with the CLI on its path. Otherwise, point your agent at
[the instructions](../.agents/skills/tftest/SKILL.md) directly.

Try: “Use TFTest on this module and its suite. Would the tests notice if
the minimum length increased by one? Stay offline and don't edit files.”
Look for the specific change the suite caught or missed, not just a
coverage count. The skill doesn't install software or grant permissions.

**Next:** [run the bundled examples](../examples/README.md) ·
[run it on GitHub](guides/github-action.md) ·
[write a Go test](go.md) · [debug a failure](contributing.md) ·
[look up a flag](reference.md)
