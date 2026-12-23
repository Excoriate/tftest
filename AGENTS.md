# TFTest

TFTest checks Terraform input contracts offline and wraps Terratest for explicit execution.

## Setup at the repository root

- Use Go from `go.mod`, Just and golangci-lint as listed in [CONTRIBUTING.md](CONTRIBUTING.md).
  Run `just doctor` first. Race tests need cgo and a C compiler.
- Run `just cli` to build **./bin/tftest** from this checkout. Its
  `version` command reports `dev`. Bare `tftest` can be a different release.
  For help using the installed CLI on a module, see
  [the TFTest skill](.agents/skills/tftest/SKILL.md).
- Run `just ci` before submitting. It sets `GOWORK=off`, tests the root
  module and **compiles, but does not run**, the separate example tests.

## Where things live and how to validate changes

- **CLI and Go:** `cmd/tftest` delegates to `internal/cli`. Keep evaluation
  in `pkg/contract`, outcomes in `pkg/diagnostic` and formats in `pkg/report`.
  Run `just contracts` for offline controls and `just docs-test` for external
  Go and CLI consumers.
- **Execution:** `pkg/native` runs explicit Terraform or Go commands;
  `pkg/scenario` wraps Terratest. Run `just test` for the root Go tests.
- **Guides:** edit Markdown in `docs/`, `examples/README.md` or
  `CONTRIBUTING.md`. The latter two also feed Pages via `website/guides.py`.
  Use `just site-setup` then `just site` for a strict build.
  Run `just repo-check` for prose and YAML.
- **Automation:** `action.yml` calls `scripts/action.sh`. Hosted checks
  live in `.github/workflows/`.

## Safety

- Never edit generated files in `build/`, `bin/` or `dist/`.
- Keep unsupported expressions inconclusive, even inside `can` or `try`.
  An error is not an expected rejection.
- Never run the whole `test/examples/simple` suite as a smoke test.
  Its lifecycle tests can create or delete real infrastructure. Only run
  explicitly authorized, trusted targets. Even `just plans` and
  `just example` run Terraform.
- Never include case values, validation text, state or raw tool output
  in diagnostics. Generated HCL includes the inputs: use synthetic data.
- **Publishing:** release-please owns `CHANGELOG.md` and
  `.release-please-manifest.json`. Test release selection with
  `bash scripts/test-release-candidate.sh`, not by creating a tag.
