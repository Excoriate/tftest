# TFTest in GitHub Actions

Use the [TFTest Action](https://github.com/marketplace/actions/tftest-terraform-input-contracts) to check a Terraform module in a pull request or to put
`tftest` on your job's PATH. It builds the CLI from the Action revision,
not your repository. You don't need a cloud account or Terraform to run
the offline checks. The build downloads Go and its dependencies.

## Try it without a module

Save this as **`.github/workflows/tftest.yml`** on your default branch.
Choose **Actions → Check Terraform inputs → Run workflow**.

```yaml
name: Check Terraform inputs
on: workflow_dispatch
permissions: {}
jobs:
  smoke:
    runs-on: ubuntu-24.04
    timeout-minutes: 10
    steps:
      - uses: Excoriate/tftest@v0.1.2 # x-release-please-version
        with:
          command: install
      - name: Check a pattern without installing Terraform
        run: |
          tftest version
          tftest lint - <<'HCL'
          variable "name" {
            type = string
            validation {
              condition     = can(regex("^[a-z]+$", var.name))
              error_message = "Use lowercase letters."
            }
          }
          HCL
```

<!-- x-release-please-start-version -->

Look for `tftest v0.1.2` and `Valid regex pattern`. Change the pattern
to `"["` in a test copy. The same check should fail with
`Invalid regex pattern: missing closing ]`, not accept the broken rule.

<!-- x-release-please-end -->

[See the released Action run in a separate repository](https://github.com/Excoriate/homebrew-tap/actions/runs/51256374170).
That workflow also tests a deliberate failure. It expects two names to
pass even though one is too short. The workflow succeeds only if TFTest
fails the step with exit 1 and reports exactly one mismatch.

## Test your module on pull requests

This version assumes [the two quickstart files](../cli.md) are in the
root of your repository. It checks all four cases. For a module below
the root, change `path` to its directory. For a separate suite, replace
`path` with `suite: tests/names.yaml` and set `module` relative to the YAML file.

```yaml
name: Test module inputs
on: pull_request
permissions:
  contents: read
jobs:
  inputs:
    runs-on: ubuntu-24.04
    timeout-minutes: 10
    steps:
      - uses: actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1 # v7.0.1
        with:
          persist-credentials: false
      - uses: Excoriate/tftest@v0.1.2 # x-release-please-version
        id: cases
        with:
          path: .
          format: json
      - name: Read counts even when a case fails
        if: always() && steps.cases.outputs.report != ''
        env:
          REPORT: ${{ steps.cases.outputs.report }}
        run: jq '.counts' "$REPORT"
```

A rejected input is a **passing** case if you put it in `reject`.
Move one of those inputs to `accept` to see the job fail. The final step
reads the report; it doesn't undo the failure.

## Inputs and outputs

| Input | Default | What to set |
| --- | --- | --- |
| `command` | `test inputs` | `test inputs`, `lint`, `inspect`, `coverage`, `mutate`, `boundaries` or `install`. |
| `path` | Current directory | Module directory. For source checks, you can also use one native `.tf` file. After v0.1.1, `modules/...` checks every module below `modules` with `test inputs`, `lint`, `coverage` or `mutate`. |
| `suite` | None | Instead of `path`, specify a YAML file for `test inputs`, `coverage` or `mutate`. |
| `format` | `text` | `text`, `json`, `junit` or `sarif`. |

For a step with `id: cases`, read `steps.cases.outputs.exit-code`,
`steps.cases.outputs.report` and `steps.cases.outputs.cli` in the same job.

- **0:** all checks passed, or installation succeeded.
- **1:** a case failed, input was invalid or the CLI encountered an error.
- **2:** results are inconclusive or empty. Both 1 and 2 fail the step.
- No exit code? Check setup and compilation first. If no report was produced,
  the report path is empty.

**Log visibility:** the default `text` format prints the full report to
the workflow log, including paths and identifiers. The other formats write
the report to a temporary runner file and log only the exit status. The
Action uploads no artifacts. Only print fields you're comfortable sharing.

`command: install` takes no additional inputs. It puts the binary on PATH
for later steps. It doesn't install the [coding agent skill](agent-skill.md).
Use it for other commands and flags, such as `tftest release`, `tftest computed` or
`--baseline`; the Action's inputs don't cover them. Only run [plans and Go tests](../reference.md#terraform-execution)
on trusted code. They can contact services and run code with the job's access.

Use the versioned release above or pin the full commit from the matching
[GitHub release](https://github.com/Excoriate/tftest/releases) for an immutable
reference. For v0.1.0, use
`Excoriate/tftest@9d19d38f9dc095770ca7960cbaef9f22ee0254ef`.
A commit-pinned build reports `dev` rather than guessing its tag.
The examples target GitHub-hosted Ubuntu runners. See the [Action metadata](../../action.yml)
and [CLI reference](../reference.md) for all settings and report fields.
