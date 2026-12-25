# ![TFTest — Terraform testing in Go](img/tftest-banner.svg)

[![Latest stable release](https://img.shields.io/github/v/release/Excoriate/tftest?label=release&color=7452c7)](https://github.com/Excoriate/tftest/releases/latest) [![CI on main](https://github.com/Excoriate/tftest/actions/workflows/ci.yml/badge.svg?branch=main&event=push)](https://github.com/Excoriate/tftest/actions/workflows/ci.yml?query=branch%3Amain+event%3Apush) [![Go Reference](https://pkg.go.dev/badge/github.com/Excoriate/tftest/pkg/contract.svg)](https://pkg.go.dev/github.com/Excoriate/tftest/pkg/contract)

**[Documentation](https://excoriate.github.io/tftest/)** · [CLI quickstart](docs/cli.md) · [Agent skill](docs/guides/agent-skill.md) · [Go quickstart](docs/go.md) · [GitHub Actions](docs/guides/github-action.md) · [Examples](examples/README.md)

**Did Terraform reject the name because it was invalid, or because the regex was broken?**
Both can make `can(regex(...))` return `false`. TFTest checks the pattern first.
Then it tests which values your module accepts, without running Terraform,
installing a provider or writing a second module.

Use the **CLI** for a quick check or call the same checks from **Go**.
For questions like “Will this plan change `random_id.this`?”, TFTest wraps
[Terratest](https://terratest.gruntwork.io/) so you don't need a plan parser.

Want to try it without a checkout? [Install the CLI](#install-the-cli)
and [catch a broken regex](#catch-a-broken-pattern) in one command.
To test your own rules, start with [four example inputs](docs/cli.md#3-say-which-names-should-work).

Using a coding agent? [Install the TFTest skill](#install-the-agent-skill)
to check a module offline and explain failures without running a plan.

## Run TFTest in GitHub Actions

Find [TFTest on GitHub Marketplace](https://github.com/marketplace/actions/tftest-terraform-input-contracts).
After checking out a module with `tftest.yaml`, add this step to your job:

<!-- x-release-please-start-version -->

```yaml
- uses: Excoriate/tftest@v0.1.0
  with:
    command: test inputs
    path: .
```

<!-- x-release-please-end -->

A mismatch or an inconclusive result fails the step. No Terraform binary or
cloud credentials are needed. To install the CLI for later steps instead,
use only `command: install`. [Try the complete workflow and read results](docs/guides/github-action.md).

## Install the CLI

```bash
brew install excoriate/tap/tftest
tftest version
```

The [Homebrew formula](https://github.com/Excoriate/homebrew-tap/blob/main/Formula/tftest.rb)
builds from a checksum-pinned source archive. Installation needs network
access and Go. Offline checks need neither at run time. See the
[installation guide](docs/cli.md#1-install-and-locate-the-cli) if Homebrew
asks you to trust the formula. Upgrading from a preview? Run `brew update`,
then `brew upgrade excoriate/tap/tftest`.

Prefer Go? Install the latest CLI instead:

```bash
go install github.com/Excoriate/tftest/cmd/tftest@latest
```

Make sure your Go binary directory is on `PATH`. Use `command -v tftest`
and `tftest version` to check which copy you're running. To build from a
checkout, run `just cli` and use `./bin/tftest` explicitly.

## Install the agent skill

From your project root, preview the destination, then install:

```bash
tftest skills install --dry-run
tftest skills install
```

This adds `.agents/skills/tftest/SKILL.md` and its supporting files.
It works offline and won't overwrite local edits. For Claude Code, add
`--agent claude` to both commands. Run `tftest skills --help` or see
[client locations, personal installs and upgrades](docs/guides/agent-skill.md).

## Catch a broken pattern

Try this in any directory. The missing `]` is deliberate.

```bash
tftest lint - <<'HCL'
variable "name" {
  type = string
  validation {
    condition     = can(regex("[", var.name))
    error_message = "Use lowercase letters."
  }
}
HCL
```

Look for `ERROR pattern name: Invalid regex pattern: missing closing ]` and
exit **1**. Replace `"["` with `"^[a-z]+$"` and run it again. The pattern now
passes. That tells you it compiles, not that it accepts the right names.

## Try the included examples

<!-- x-release-please-start-version -->

If you only have the CLI, get the examples for v0.1.0. Skip this step if
you're already in the checkout.

```bash
git clone --branch v0.1.0 --depth 1 https://github.com/Excoriate/tftest.git
cd tftest
```

<!-- x-release-please-end -->

### Find a test that would miss a breaking change

In [the names module](examples/names/variables.tf), a name must contain
3 to 8 lowercase letters. From the root of this checkout:

```bash
tftest test inputs examples/names
tftest coverage examples/names
tftest mutate examples/names
```

The [five cases](examples/names/tftest.yaml) pass. Now try
`tftest mutate --suite examples/weak.yaml`. The smaller suite accepts
`demo` and rejects `ABCD` and `ab`. It still passes if the minimum changes
from 3 to 4. Only a name right at that edge, such as `abc`, exposes the change.
`tftest suggest --suite examples/weak.yaml` prints the cases it misses.

![CLI recording: detect a malformed regex, check five names, catch two changes a weaker suite missed, then print two more suggested cases](img/tftest-demo.gif)

[Follow the recording in text](examples/README.md) or run
`bash examples/check.sh` to check the **installed** CLI, including intentional
failures. To build and test this **checkout** instead, run `just contracts`.

## Choose a check

- **Read the module:** `inspect` lists declarations. `lint` checks patterns
  and defaults. Neither runs Terraform.
- **Test inputs:** `test inputs` checks examples and optional rejection
  messages. `boundaries` shows what happens near a limit. `property` tests
  a range you specify independently.
- **Test your tests:** `coverage` finds rules with missing cases. `mutate`
  changes one rule at a time in memory. `suggest` prints the cases you miss, and
  `tui` lets you accept them on screen.
- **Start or reuse a suite:** `init` drafts one from the module. `import` reads a
  `.tftest.hcl` file. Review a draft: it records bugs too.
- **Release a module:** `compare` replays your cases against a new version. `release`
  searches for other calls that would break. Finding none is not proof.
- **Plan with computed values:** `computed` shows which inputs must be known at plan,
  for the accepted cases in your suite.
- **Check many modules:** end the path in `/...`, and
  [set known failures aside](docs/guides/existing-module.md#set-known-failures-aside) with `--baseline`.
- **Use Terraform or OpenTofu:** `generate` prints plan-only tests **including case values**.
  `test plan` runs them. `verify` compares TFTest's answers with the engine's.
  [See the isolation limits](docs/reference.md#terraform-execution).
- **Use Go:** [write cases and fuzz rules with contracttest](docs/go.md#write-shorter-tests),
  [run the SDK example](examples/sdk/main.go), check
  [options without Terraform](#check-a-variable-without-running-terraform)
  or [a real plan](#check-a-real-plan) with `just example`. That recipe never
  applies the plan. Select trusted tests only with `test go`:
  [TestLifecycle](test/examples/simple/basic_options_test.go) **applies and
  destroys resources.**

Offline evaluation covers a [subset of Terraform](docs/guides/verdicts.md).
For checks, exit **0** means all passed, **1** means a failure or error,
and **2** means incomplete evidence or no applicable checks. Use
`--format json`, `junit` or `sarif` in automation. Don't ignore the exit code.
Run `tftest help COMMAND` for the flags of one command.

TFTest is pre-1.0. [Upgrading from v0.1.1?](docs/guides/upgrade.md) A few results
change. See the [release notes](https://github.com/Excoriate/tftest/releases),
[original design question](https://github.com/Excoriate/tftest/issues/44)
and [project board](https://github.com/users/Excoriate/projects/7).

## Add TFTest to a Go module

Use Go 1.27.5 or later. In your own module, choose the package you need:

<!-- x-release-please-start-version -->

```bash
# Test input validations without Terraform
go get github.com/Excoriate/tftest/pkg/contract@v0.1.0

# Or use Terratest scenarios for plans and lifecycle tests
go get github.com/Excoriate/tftest/pkg/scenario@v0.1.0
```

<!-- x-release-please-end -->

[Write your first contract test](docs/go.md) in an empty directory, or run
`go run ./examples/sdk` from the checkout. The [package map](docs/architecture.md)
shows how to check diagnostics before using a module.

### Migrating to Terratest v2

[TFTest v0.0.17](https://github.com/Excoriate/tftest/releases/tag/v0.0.17) predates the contract SDK and still uses Terratest v1.
TFTest v0.1.0 uses **Terratest v2.0.0**. TFTest's own import path stays the same.
If you only call `scenario.New` or `scenario.NewWithOptions` and pass their
options directly to a stage, your code can stay as it is.

If you construct `terraform.Options`, implement `scenario.Config` or
`scenario.Stage`, or use `pkg/terratestopts`, update the import in every
package that shares options with TFTest. The old and new types are not
interchangeable.

```diff
- import "github.com/gruntwork-io/terratest/modules/terraform"
+ import "github.com/gruntwork-io/terratest/modules/terraform/v2"
```

To test local edits before a release, use a throwaway copy of your Go
module. From that copy, point Go at the absolute path to this checkout:

```bash
go mod edit -replace=github.com/Excoriate/tftest=/path/to/tftest
go mod tidy
```

Compile your test package with `go test -c ./path/to/tests` before running
any infrastructure scenarios. Keep the local `replace` out of commits.
For other Terratest helpers, see the [upstream migration guide](https://terratest.gruntwork.io/docs/migrating-to-v2/overview/).

## Check a variable without running Terraform

This test creates a temporary Terraform module and checks that TFTest passes
`replicas = 3` to Terratest. It tests the **input**, not the resulting plan.
No Terraform binary, provider or cloud credentials are needed.

```go
package example

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Excoriate/tftest/pkg/scenario"
)

func TestReplicas(t *testing.T) {
	dir := t.TempDir()
	module := []byte(`variable "replicas" { type = number }`)
	if err := os.WriteFile(filepath.Join(dir, "main.tf"), module, 0600); err != nil {
		t.Fatal(err)
	}

	s, err := scenario.NewWithOptions(t, dir, scenario.WithVars(map[string]any{"replicas": 3}))
	if err != nil {
		t.Fatal(err)
	}
	if got := s.GetTerraformOptions().Vars["replicas"]; got != 3 {
		t.Fatalf("replicas = %v, want 3", got)
	}
}
```

<!-- x-release-please-start-version -->

To try this against the published package, start at the root of the
v0.1.0 examples checkout and switch to a temporary directory:

```bash
export CONSUMER_SOURCE="$PWD"
cd "$(mktemp -d)"
```

<!-- x-release-please-end -->

These commands download the package, copy the test from this README and
run it. Go may download dependencies on the first run.

<!-- x-release-please-start-version -->

<!-- consumer-check: replicas where=outside -->

```bash
go mod init example.com/check
go get github.com/Excoriate/tftest/pkg/scenario@v0.1.0
sed -n '/^```go$/,/^```$/p' "$CONSUMER_SOURCE/README.md" | sed '1d;$d' > replicas_test.go
go test -v
```

<!-- x-release-please-end -->

Look for `--- PASS: TestReplicas`. Change just the input to `2` and rerun
`go test -v` to see `replicas = 2, want 3`. If TFTest reports no Terraform
files, check that the directory you passed contains a `.tf` file.

## Check a real plan

Back in the checkout (`cd "$CONSUMER_SOURCE"`), `just example` runs an isolated plan against the
[random provider fixture](test/data/tf-random/). It needs Terraform 1.6 or
later and access to the provider. It does not apply the plan.

- [Basic scenarios](test/examples/simple/basic_options_test.go) use `scenario.New`
  and `PlanStage`, then show how to check for changes to `random_id.this`.
  **Do not run the whole suite for a plan-only check:** `TestLifecycle` applies
  and destroys resources.
- [Scenario options](test/examples/simple/with_options_test.go) show how to pass
  variables or a `.tfvars` file and check the value in the plan.
- [Stage methods](pkg/scenario/stage.go) check create, update and delete actions.
  [Validation helpers](pkg/validation/) check module and variable file paths.
  The [AWS adapter](pkg/cloudprovider/aws.go) is optional.

## Contributing

Run `just` for the task menu or `just test` for unit tests without cloud access.
See [Contributing](CONTRIBUTING.md) for setup and `just ci`, or [debug a failing case](docs/contributing.md).

[Report a vulnerability privately](https://github.com/Excoriate/tftest/security/advisories/new)
· [Security policy](SECURITY.md) · [Apache License 2.0](LICENSE)
