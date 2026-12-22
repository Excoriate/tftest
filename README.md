# ![TFTest — Terraform testing in Go](img/tftest-banner.svg)

**Will this plan change `random_id.this`?** TFTest lets you ask that question
in a Go test. It wraps [Terratest](https://terratest.gruntwork.io/) so you
can check a plan without writing a plan parser.

- [Check inputs](#check-a-variable-without-running-terraform) without running Terraform.
- [Check a real plan](#check-a-real-plan) with `just example`. It never applies the plan.
- [Test the lifecycle](test/examples/simple/basic_options_test.go) with
  `TestLifecycle`. This test **applies and destroys** resources.

This is a pre-1.0 Go library. [Fixture-free validation](https://github.com/Excoriate/tftest/issues/44)
is a design proposal, not a shipped feature. Follow the [project board](https://github.com/users/Excoriate/projects/7)
for progress.

## Add TFTest to a Go module

For the [published release](https://github.com/Excoriate/tftest/releases/tag/v0.0.17),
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
