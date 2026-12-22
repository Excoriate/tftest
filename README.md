# ![TFTest — Terraform testing in Go](img/tftest-banner.svg)

**Did Terraform reject the name because it was invalid, or because the regex was broken?**
Both can make `can(regex(...))` return `false`. TFTest checks the pattern first.
Then it tests which values your module accepts, without running Terraform,
installing a provider or writing a second module.

Use the **CLI** for a quick check or call the same checks from **Go**.
For questions like “Will this plan change `random_id.this`?”, TFTest wraps
[Terratest](https://terratest.gruntwork.io/) so you don't need a plan parser.

[Run the examples](examples/README.md) · [CLI and YAML reference](docs/reference.md) ·
[How it works](docs/architecture.md) · [Go and Terratest](#add-tftest-to-a-go-module)

## Install the CLI

```bash
brew install excoriate/tap/tftest
tftest version
```

The [Homebrew formula](https://github.com/Excoriate/homebrew-tap/blob/main/Formula/tftest.rb)
builds a checksum-pinned preview from source. It needs network access and Go
at install time. The offline checks need neither at run time.

To build this checkout instead, use Go 1.27.5 from the repository root:

```bash
GOWORK=off go build -mod=readonly -o bin/tftest ./cmd/tftest
export PATH="$PWD/bin:$PATH"
tftest --help
```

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

If you installed with Homebrew and don't have the source, these commands
create a fresh checkout of the [preview](https://github.com/Excoriate/tftest/tree/c184423167e2cf4ba31aac3ed48ef37b8997a1d4/examples)
that the formula builds. Skip this step if you already have the examples.

```bash
git clone --no-checkout https://github.com/Excoriate/tftest.git tftest-preview
cd tftest-preview
git switch --detach c184423167e2cf4ba31aac3ed48ef37b8997a1d4
```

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

![CLI recording: detect a malformed regex, check five names, probe both limits, then catch two changes a weaker suite missed](img/tftest-demo.gif)

[Follow the recording in text](examples/README.md) or run
`bash examples/check.sh` to verify the offline examples, including the
intentional failures.

## Choose a check

- **Read the module:** `inspect` lists declarations. `lint` checks patterns
  and defaults. Neither runs Terraform.
- **Test inputs:** `test inputs` checks examples and optional rejection
  messages. `boundaries` shows what happens near a limit. `property` tests
  a range you specify independently.
- **Test your tests:** `coverage` finds rules with missing cases. `mutate`
  changes one rule at a time in memory. `compare` replays your cases against
  a candidate module.
- **Use Terraform:** `generate` prints plan-only tests **including case values**.
  `test plan` runs them. [See the isolation limits](docs/reference.md#terraform-execution).
- **Use Go:** [run the SDK example](examples/sdk/main.go), check
  [options without Terraform](#check-a-variable-without-running-terraform)
  or [a real plan](#check-a-real-plan) with `just example`. That recipe never
  applies the plan. Select trusted tests only with `test go`:
  [TestLifecycle](test/examples/simple/basic_options_test.go) **applies and
  destroys resources.**

Offline evaluation covers a [subset of Terraform](docs/reference.md#offline-evaluation).
For checks, exit **0** means all passed, **1** means a failure or error,
and **2** means incomplete evidence or no applicable checks. Use
`--format json`, `junit` or `sarif` in automation. Don't ignore the exit code.

TFTest is pre-1.0. The CLI and contract SDK described here are a preview,
not part of v0.0.17. See [the original design question](https://github.com/Excoriate/tftest/issues/44)
and the [project board](https://github.com/users/Excoriate/projects/7).

## Add TFTest to a Go module

To try the **contract SDK** in this checkout, run `go run ./examples/sdk`.
See [the package map and call sequence](docs/architecture.md) before integrating
the SDK into your tests.

To use the **preview** in your own Go module, pin the same source revision
as the Homebrew formula:

```bash
go get github.com/Excoriate/tftest/pkg/contract@c184423167e2
```

For the older **scenario API** in the [published release](https://github.com/Excoriate/tftest/releases/tag/v0.0.17),
run this in your own Go module:

```bash
go get github.com/Excoriate/tftest/pkg/scenario@v0.0.17
```

That release predates the Terratest v2 migration. To try the current code
without changing an existing project, use the temporary module below.

### Migrating to Terratest v2

This checkout uses **Terratest v2.0.0**. TFTest's own import path stays the same.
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

To try the migration before a release, use a throwaway copy of your Go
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

With **Go 1.27.5**, start in the root of a TFTest checkout and switch to a
temporary directory:

```bash
export CONSUMER_SOURCE="$PWD"
cd "$(mktemp -d)"
```

These commands point a new Go module at the checkout, copy the test from
this README and run it. Go may download dependencies on the first run.

<!-- consumer-check: replicas where=outside -->

```bash
go mod init example.com/check
go mod edit -replace="github.com/Excoriate/tftest=$CONSUMER_SOURCE"
sed -n '/^```go$/,/^```$/p' "$CONSUMER_SOURCE/README.md" | sed '1d;$d' > replicas_test.go
go test -mod=mod -v
```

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
See [Contributing](CONTRIBUTING.md) for setup and `just ci`.

[Report a vulnerability privately](https://github.com/Excoriate/tftest/security/advisories/new)
· [Security policy](SECURITY.md) · [Apache License 2.0](LICENSE)
