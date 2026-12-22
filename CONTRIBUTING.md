# Contributing to TFTest

For a bug, [open an issue](https://github.com/Excoriate/tftest/issues/new/choose)
with a small Go test that reproduces it. For a new API or a breaking change,
check the [project board](https://github.com/users/Excoriate/projects/7) and
discuss the use case before writing code. For a security concern, read the
[security policy](SECURITY.md) and [report it privately on GitHub](https://github.com/Excoriate/tftest/security/advisories/new).

## Set up a checkout

Fork the repository, clone your fork and create a branch. Use
[Go 1.27.5](https://go.dev/dl/), [just 1.60.0](https://just.systems/man/en/installation.html)
and [golangci-lint 2.16.0](https://golangci-lint.run/docs/welcome/install/local/)
on your `PATH`. From the repository root:

```bash
just
just doctor
just test
```

`just` lists the recipes. Check the versions reported by `just doctor` if a
command is missing or fails locally. Go downloads missing modules on the first
run. `just test` uses Go's race detector, so enable cgo and have a C compiler
available. The unit tests need neither Terraform nor cloud credentials.

## Make and verify a change

1. Add a test that fails for the behavior you want to fix. Use temporary
   directories and synthetic values. Keep live providers out of unit tests.
2. Make the smallest change that passes the test. Update the [README](README.md)
   or the [contract](examples/README.md) and [Terratest examples](test/examples/simple/) when the public API or its use changes.
3. Run `just fmt` to format Go files and the `justfile`. If dependencies
   changed, run `just tidy` and review the changes to both modules and the
   Go workspace.
4. Run `just ci` before opening a pull request. It checks the checkout without
   fixing it. Use `just lint`, `just test` or `just build` to isolate a failure.

`just verify-deps` (also available as `just security`) verifies dependency
checksums for both Go modules. It does not scan for vulnerabilities. GitHub
runs CodeQL and checks dependency updates separately.

For the repository checks, install [pre-commit](https://pre-commit.com/) 4.7.0.
`just repo-check` checks YAML, Markdown and links, including external URLs.
`just precommit` runs all the hooks without installing them in Git. These
commands download hook environments on first use.

Run `just contracts` to build the CLI and check every offline example's
exit code. CI runs it separately from `just ci`. To compare both example
suites with Terraform, run `just plans` with a standalone Terraform binary
on `PATH` (tested with 1.14.6). No provider is needed for these two modules.
The final suite intentionally produces one error and one skipped run. The
recipe checks both outcomes.

For an optional Terraform plan, `just example` uses an isolated copy of the
[random provider fixture](test/data/tf-random/). It needs Terraform 1.6 or later
and access to the provider. Look for `--- PASS: TestSpecificResourcesExpectedChanges`.
Don't run the entire example module as a substitute: `TestLifecycle` also
applies and destroys resources.

## Update the artwork

Edit the [banner](img/tftest-banner.svg), the source for the test-tube mark
and the illustration. Run `just brand` with `rsvg-convert` from librsvg
(tested with 2.63.5) to rebuild the [vector logo](img/tftest-logo.svg),
[square PNG](img/tftest-logo.png) and [1280 × 640 social card](img/tftest-social.png).
Review the exports before committing. GitHub's **Settings → General → Social
preview** uses a separate upload of the social card.

Rebuild the [recording](img/tftest-demo.gif) with `just demo`. It requires
Python 3, `rsvg-convert` and ImageMagick 7 (`magick`). The [recorder](scripts/demo.py)
runs the freshly built CLI, checks exit codes, removes repeated source
locations and adds captions. Inspect all five scenes after changing command
output. Fonts can vary across machines.

## Open a pull request

Use a short title such as `fix: reject missing variable files` or
`docs: explain plan assertions`. In the [pull request template](.github/PULL_REQUEST_TEMPLATE.md),
link the issue if there is one, explain the change for callers and report which
checks ran. If existing tests need to change, include a migration example.
Keep credentials, state, saved plans and unredacted logs out of the diff.
