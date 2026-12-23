# TFTest guides

Start with the question you need to answer. The first two guides use a
tiny module you can copy into an empty directory. Neither runs Terraform.

| I want to… | Start here | You'll know it worked when… |
| --- | --- | --- |
| Check a rule from my terminal | [CLI quickstart](cli.md) | Four cases pass, then removing one exposes a missing edge test. |
| Use TFTest in my Go tests | [Go quickstart](go.md) | `TestNameValidation` passes and a deliberately wrong rejection fails. |
| Explore everything in the repository | [Eight-step walkthrough](../examples/README.md) | You can show why a minimum of four breaks a caller that supplies `abc`. |
| Run checks on GitHub | [GitHub Action](guides/github-action.md) | The job checks a pattern, then fails if you break it. |
| Run a real plan | [Plan-only tests](../examples/README.md#7-check-the-same-cases-with-terraform) | Terraform reports 5 and 13 passing cases. |
| Debug or change TFTest | [Contributor walkthrough](contributing.md) | You can reproduce a failure and isolate the relevant Go test. |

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
