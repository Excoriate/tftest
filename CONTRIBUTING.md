# Contributing to TFTest

For a bug, [open an issue](https://github.com/Excoriate/tftest/issues/new/choose)
with a small Go test or CLI example that reproduces it. For a new API or a breaking change,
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

If you use Nix, keep Go and Just on your host `PATH` and run `just dev`
to add golangci-lint, pre-commit, Git and jq. On Intel Macs, the last
compatible Nix package set only supplies Git and jq here; install the linter
and pre-commit separately. Run `just doctor` inside the shell. The old shell supplied outdated Go and Just versions. The new one
doesn't install Terraform, Dagger or unrelated project generators.

Follow [Debug a failure](docs/contributing.md) for a focused edit/test loop.

### Switching from Task to Just

The legacy Taskfiles are retired. There is no Task installation or shim.
Replace `task go-ci` with `just ci`, `task pc-run` with `just precommit`,
and `task golang:go-test` with `just test`. For style checks, use
`just fmt-check vet lint`. Just doesn't load the old Task dotenv files.
Automatic apply, destroy and cleanup shortcuts have no replacements.
The plan-only commands below are the supported way to check the examples.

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
exit code. `just docs-test` runs the CLI and Go quickstarts outside the
checkout, including deliberately wrong expectations. Both run in `just ci`.
Hosted CI runs `bash scripts/test-release-candidate.sh` (requires jq and
Bash) to check release selection without publishing. It checks Terraform formatting and runs plan-only examples.
Reproduce those checks with `just tf-fmt-check plans` and a standalone Terraform binary
on `PATH` (tested with 1.17.3). No provider is needed for these two modules.
The final suite intentionally produces one error and one skipped run. The
recipe checks both outcomes.

For an optional Terraform plan, `just example` uses an isolated copy of the
[random provider fixture](test/data/tf-random/). It needs Terraform 1.6 or later
and access to the provider. Look for `--- PASS: TestSpecificResourcesExpectedChanges`.
Don't run the entire example module as a substitute: `TestLifecycle` also
applies and destroys resources.

## Check the GitHub Action

Run `bash scripts/test-action.sh` from the repository root with jq installed.
The test builds in a temporary directory, passes a path containing spaces
and checks successful, failed and inconclusive reports. CI also runs
[the composite Action](action.yml) directly, including CLI-only installation.
Use the [consumer workflow](docs/guides/github-action.md) in another repository
to verify the released ref. A GitHub release and a Marketplace listing are
separate: check the listed version before announcing availability.

## Preview the documentation site

Edit the Markdown in `docs/`, [the worked examples](examples/README.md) or
this file. GitHub Pages builds those same files. No generated HTML belongs
in a pull request.

With Python 3.15, Just, curl, tar and shasum installed, run:

```bash
just site-setup
just site-serve
```

Open `http://127.0.0.1:8000/tftest/`. Check the changed page, its links
and any code you expect a reader to copy. Stop with Ctrl-C and rerun
`just site-serve` after edits. Use `just site` for a strict build without
the preview server. If you change the builder version, regenerate
`website/requirements.txt` with the command in its header and rerun setup.

The **Documentation** workflow builds the site on pull requests. After
push CI passes on the current `main`, the workflow rebuilds and publishes
the site. To retry a failed deployment, inspect **Actions → Documentation →
Publish documentation** first, then run **Documentation** on `main`.
This does not rerun or block the TFTest release workflow.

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

## Check a release

GitHub Actions runs [release-please](.github/workflows/release.yaml) after
successful push CI on the current release branch tip. Review the generated
version and changelog in its PR. After that PR merges, the next successful
push build lets release-please create the GitHub release and Go module tag.
The workflow checks the pending release's merge commit separately if main
advanced. A newer green commit cannot stand in for a failed release commit.
If the release is still pending, check CI for that exact merge first, then
re-run the Release workflow for the current successful push if necessary.
Don't edit generated release files or move a published tag.

The workflow then installs the tagged CLI and tests the Go examples through
the public Go proxy without a local replacement. Reproduce this step with
`just check-release v0.1.0`. If it fails, check the tag and release before
retrying. A proxy delay is not a reason to publish again. Use **Actions →
Release → Run workflow** on main with the existing tag to repeat only the
consumer check. [The tap](https://github.com/Excoriate/homebrew-tap) owns the
formula. After the Go check passes, run **TFTest formula** on the tap's
`main` branch with the same tag. Check the existing formula and run status
before retrying a failed promotion. Verify `tftest version` and
`brew test excoriate/tap/tftest` separately after updating Homebrew.

## Open a pull request

Use a short title such as `fix: reject missing variable files` or
`docs: explain plan assertions`. In the [pull request template](.github/PULL_REQUEST_TEMPLATE.md),
link the issue if there is one, explain the change for callers and report which
checks ran. If existing tests need to change, include a migration example.
Keep credentials, state, saved plans and unredacted logs out of the diff.
