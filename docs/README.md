# Test Terraform inputs before you plan

Change `length(var.name) >= 3` to `length(var.name) > 3` and `abc` stops
working. Would your tests notice? TFTest checks your module's validation
rules against examples you expect to pass or fail. No Terraform binary,
providers or cloud account required.

## Run your first check

- **[From the terminal](cli.md)** — install the CLI, copy a tiny module and
  test four names. Remove one case to see which breaking change goes unnoticed.
- **[With a coding agent](guides/agent-skill.md)** — install the bundled skill
  and ask whether your suite would catch a tighter limit.
- **[From Go](go.md)** — write a test with `testing.T`, then deliberately
  expect the wrong result. You'll see which case failed and why.
- **[In GitHub Actions](guides/github-action.md)** — try a workflow without
  a module first. Then check your own module on every pull request.

## Go further

[Follow the worked examples](../examples/README.md) to check a broken regex,
test a boundary and compare two versions of a module. To confirm the
results with Terraform, jump to the [plan-only checks](../examples/README.md#7-check-the-same-cases-with-terraform).

Working on TFTest itself? [Reproduce a failure](contributing.md) and stop
at the input decision in the Go debugger.

## Look something up

- [CLI flags and suite format](reference.md) — files, types, cases and error messages.
- [Offline limits](reference.md#offline-evaluation) — what an unknown means.
- [Execution boundaries](reference.md#terraform-execution) — what Terraform and Go may do.
- [CI reports](reference.md#reports-and-exit-codes) — text, JSON, JUnit, SARIF and exit status.
- [Architecture and Go API](architecture.md) — follow one name through two validations.
- [Terratest v2 migration](../README.md#migrating-to-terratest-v2) — update callers using explicit options.
- [Contributor checks and releases](../CONTRIBUTING.md) — reproduce the hosted checks.

**Use synthetic inputs.** Generated Terraform tests contain the case values.
Only run trusted plans and Go tests. Lifecycle tests can create and destroy infrastructure.
