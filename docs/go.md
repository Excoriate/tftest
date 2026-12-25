# Test a Terraform input from Go

This tutorial uses Go's testing package to check a variable validation without
running Terraform or contacting a provider. You need Go 1.27.5 or later and
basic familiarity with Go tests. Installing dependencies requires network access;
the test itself does not.

## Set up a new module

In a new directory, initialize a module and add the contract package:

<!-- x-release-please-start-version -->

```sh
mkdir my-contract-tests
cd my-contract-tests
go mod init example.com/my-contract-tests
go get github.com/Excoriate/tftest/pkg/contract@v0.1.2
```

<!-- x-release-please-end -->

Save this complete test as `contract_test.go`:

```go
package contract_test

import (
    "testing"

    "github.com/Excoriate/tftest/pkg/contract"
    "github.com/Excoriate/tftest/pkg/diagnostic"
)

func TestNameValidation(t *testing.T) {
    module, loadResults := contract.Parse("variables.tf", []byte(`
variable "name" {
  type = string
  validation {
    condition     = length(var.name) >= 3
    error_message = "Use at least three characters."
  }
}
`))
    // Parse returns an empty result slice on success. Do not evaluate an
    // incomplete or invalid module, even when a diagnostic is UNKNOWN.
    if len(loadResults) != 0 {
        t.Fatalf("load diagnostics: %+v", loadResults)
    }

    suite, err := contract.ParseSuite([]byte(`
variables:
  name:
    accept: ["dev"]
    reject: ["ab"]
    message: "Use at least three characters."
`))
    if err != nil {
        t.Fatalf("parse suite: %v", err)
    }
    results := contract.TestInputs(module, suite)
    if code := diagnostic.ExitCode(results); code != 0 {
        t.Fatalf("contract exit code %d: %+v", code, results)
    }
}
```

```sh
go test -v
```

You should see `TestNameValidation` pass. The first case
expects `dev` to be accepted; the second expects `ab` to be rejected with the
specified message. `ExitCode` returns 0 for all passing results, 1 for a
failure or error, and 2 for unknown or empty results, provided there is no
failure or error. An unsupported expression can yield UNKNOWN; it is not proof
that Terraform accepts or rejects the input.

**Make it fail.** Temporarily change `reject: ["ab"]` to
`reject: ["abc"]` and run `go test -v` again. It should fail: `abc` meets the
condition, contrary to the rejection expectation. The diagnostic identifies
`name case 2 reject`: case numbers are one-based per variable, with accept
cases before reject cases. Restore `ab` and confirm the test passes again.

## Write shorter tests

`pkg/contracttest` does the loading and the error checks for you. You need a release
after v0.1.1:

```sh
go get github.com/Excoriate/tftest/pkg/contracttest@latest
```

Save this module as `module/variables.tf`:

```hcl
variable "name" {
  type = string
  validation {
    condition     = can(regex("^[a-z]{3,8}$", var.name))
    error_message = "Use 3 to 8 lowercase letters."
  }
}
```

Save this as `name_test.go`, next to the `module` directory:

```go
package contract_test

import (
    "regexp"
    "testing"

    "github.com/Excoriate/tftest/pkg/contracttest"
)

func TestName(t *testing.T) {
    module := contracttest.Load(t, "module")
    contracttest.Run(t, module,
        contracttest.Accept("name", "dev"),
        contracttest.Reject("name", "ab", contracttest.Message("Use 3 to 8 lowercase letters.")),
        contracttest.Reject("name", "DEV"),
    )
}

func FuzzName(f *testing.F) {
    module := contracttest.Load(f, "module")
    service := regexp.MustCompile(`\A[a-z]{3,8}\z`)
    contracttest.FuzzString(f, module, "name", service.MatchString, "dev", "ab", "DEV")
}
```

```sh
go test -v -run TestName
go test -run 'TestName/name/reject/1$'
```

Each case is a subtest named `name/accept/1`, `name/reject/1` and so on. A failure
points to the line in your test that wrote the case, and never prints the value.

- Values are plain Go: strings, numbers, slices, maps, or structs with `json` tags.
- Use a **pointer** for an optional struct field, as in ``Port *int `json:"port,omitempty"` ``.
  A nil pointer leaves the attribute out, and a pointer to 0 tests 0. A plain `int` with
  `omitempty` fails the case when it is 0, because Go would drop it and the module would
  use its default. So does a field that another field with the same JSON name hides.
- Write numbers with decimals as text for `contract.FormatSuite`, `native.Generate`,
  `PlanWith` and `Verify`:
  `cty.MustParseNumberVal("0.1")`. A Go float such as `0.1` is not exactly 0.1, so they refuse
  it. The functions of `native` also refuse a list, set or map when neither the test file nor the declared type
  can keep it.
- `contracttest.Given("environment", "prod")` sets another variable for one case.
- A case that TFTest cannot decide fails. `contracttest.AllowUnknown()` skips it
  instead. **`go test` hides skipped cases unless you add `-v`**, so use `-v` in CI.

### Fuzz a rule against its consumer

`FuzzName` compares the module with a second rule that you write in Go. Take it from
what the consumer of the value accepts, not from the module.

```sh
go test -fuzz FuzzName -fuzztime 30s -fuzzminimizetime 1x
```

Plain `go test` checks only the listed seeds. With `-fuzz`, Go searches for a string on
which the two rules disagree and saves it under `testdata/fuzz`. Keep
`-fuzzminimizetime 1x`: without it, Go can spend most of the time shrinking inputs that
did not fail. A run without a finding does not prove that the rules are equal.

`FuzzString` sets no other variables. A rule that needs one without a default cannot be
decided, and fails.

## Use your own module

In the first test, replace the entire `contract.Parse(...)` assignment with
`module, loadResults := contract.Load("./module")` if your Terraform
files live in a `module/` directory next to the test. Keep the
`len(loadResults)` check. Change the cases and exact message to match
the behavior your callers need. Omit `message` to check only rejection.

For types, function signatures and return values, open the
[contract package on pkg.go.dev](https://pkg.go.dev/github.com/Excoriate/tftest/pkg/contract).
For a complete program outside a test, see the [SDK example](../examples/sdk/main.go).

This evaluator supports a [documented subset](guides/verdicts.md#what-tftest-reads),
not every Terraform expression or behavior. For real Terraform and Terratest
scenarios, see [Go and Terratest in the README](../README.md#add-tftest-to-a-go-module),
the [Go execution reference](reference.md#go-execution), and the
[architecture guide](architecture.md#use-the-go-api).
