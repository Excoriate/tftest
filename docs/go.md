# Test a Terraform input from Go

This tutorial uses Go's testing package to check a variable validation without
running Terraform or contacting a provider. You need Go 1.27.5 or later and
basic familiarity with Go tests. Installing dependencies requires network access;
the test itself does not.

## Set up a new module

In a new directory, initialize a module and add the contract package:

```sh
mkdir my-contract-tests
cd my-contract-tests
go mod init example.com/my-contract-tests
go get github.com/Excoriate/tftest/pkg/contract@v0.1.0
```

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

## Use your own module

Replace the entire `contract.Parse(...)` assignment with
`module, loadResults := contract.Load("./module")` if your Terraform
files live in a `module/` directory next to the test. Keep the
`len(loadResults)` check. Change the cases and exact message to match
the behavior your callers need. Omit `message` to check only rejection.

For types, function signatures and return values, open the
[contract package on pkg.go.dev](https://pkg.go.dev/github.com/Excoriate/tftest/pkg/contract).
For a complete program outside a test, see the [SDK example](../examples/sdk/main.go).

This evaluator supports a [documented subset](reference.md#offline-evaluation),
not every Terraform expression or behavior. For real Terraform and Terratest
scenarios, see [Go and Terratest in the README](../README.md#add-tftest-to-a-go-module),
the [Go execution reference](reference.md#go-execution), and the
[architecture guide](architecture.md#use-the-go-api).
