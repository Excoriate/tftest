# Debugging TFTest

For checkout setup and the full `just ci` check, see [Contributing](../CONTRIBUTING.md). Run the commands below from the repository root. They use offline fixtures and do not run Terraform.

## Narrow the test

Start with the package that owns the behavior; [architecture](architecture.md) maps the components. List its top-level tests, then run one test verbosely to see its subtest names:

```bash
go test -mod=readonly ./internal/cli -list '^Test'
go test -mod=readonly ./internal/cli -run '^TestNoExternalProgramsNeeded$' -count=1 -v
```

Select the exact subtest with a slash-separated regular expression. Go replaces spaces in subtest names with underscores; escape the dot because this is a regular expression:

```bash
go test -mod=readonly ./internal/cli -run '^TestNoExternalProgramsNeeded$/^test_inputs_--suite_wrong\.yaml$' -count=1 -v
```

Check the `=== RUN` line: an incorrect selector can report `PASS` with `no tests to run`. This subtest passes because it expects the deliberately wrong suite to fail; that is different from the CLI result below.

## Reproduce the failure

Build the checkout's CLI and run the same input directly:

```bash
just cli
./bin/tftest test inputs --suite examples/wrong.yaml
```

The command exits 1: case 1 says `FAIL mismatch` because the suite expects `ab` to be accepted, but the name validation rejects it. Case 2 passes. The summary reports one failed case. The suite's `module: names` is resolved relative to the suite file.

Compare two controls:

```bash
./bin/tftest test inputs examples/names
./bin/tftest test inputs examples/unknown
```

The first exits 0 with five passing cases. The second exits 2 with `UNKNOWN`: its regex pattern is not constant, so the offline evaluator cannot establish the result. It is not a proven validation failure. See the [reference](reference.md) for the documented offline subset and exit meanings.

## Stop at the first case

`./bin/tftest` runs the checkout. Bare `tftest` follows your `PATH`. Compare
`command -v tftest` and `tftest version` with `./bin/tftest version`:
`just cli` produces `tftest dev`, even in a checkout of the release tag.

To see the expectation that causes the mismatch, build a **separate**
debug binary. This disables optimization and inlining. Use the synthetic
fixture below, never a suite containing real credentials.

```bash
go build -buildvcs=false -mod=readonly -gcflags='all=-N -l' -o ./bin/tftest-debug ./cmd/tftest
./bin/tftest-debug test inputs --suite examples/wrong.yaml
```

Expect the same exit 1. If you have Delve (tested with 1.28.0) and local
debugging permissions, start a new session:

```bash
dlv exec ./bin/tftest-debug -- test inputs --suite examples/wrong.yaml
```

At the `(dlv)` prompt, enter one command per line:

```text
break github.com/Excoriate/tftest/pkg/contract.(*evaluator).evaluate
continue
print c.Variable
print c.Accept
clear 1
continue
exit
```

At the first stop in [evaluate](../pkg/contract/engine.go), expect `"name"`
and `true`. That's the **suite's expectation**, not the rule's answer.
Clear the breakpoint (use the number Delve printed if it isn't 1) and
continue. The rule rejects the name, so you see the same mismatch.

## Fix the expectation without changing the shipped example

In a fresh checkout, put a new suite next to the debug binary in `bin/`:

```bash
cat > bin/fixed.yaml <<'YAML'
module: ../examples/names
variables:
  name:
    accept: [abc]
    reject: [ab]
YAML
./bin/tftest test inputs --suite bin/fixed.yaml
```

Expect **2 passed**. You changed the expectation, not the validation. If
the minimum length itself is wrong, change the module instead and keep
your caller's requirement in the test. Run `just ci` before proposing a fix.
