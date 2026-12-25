# Formal checks of the exit code

A pipeline trusts one number. These checks cover one rule about it:

> A run exits 0 only if it saw every module, checked at least one, and found
> nothing but passes and failures that the baseline records. A failure, an error, an
> interruption or something unreadable exits 1. Anything undecided exits 2.

## Run them

You need Python 3.11, Java and Go. TLC comes from the
[TLA+ 1.7.4 release](https://github.com/tlaplus/tlaplus/releases/tag/v1.7.4);
the workflow pins its checksum.

```bash
export TLA2TOOLS_JAR=/path/to/tla2tools.jar
python3 verification/fv.py --manifest verification/obligations.toml gate
python3 verification/fv.py --manifest verification/obligations.toml controls
```

`gate` checks the rule. `controls` plants defects in a copy and fails unless each one
is caught. After you change a file that a check reads, review the mapping below, run
`fv.py ... lock` and show the lock's diff in the pull request.

## What is checked

| Check | Method | Covers |
| --- | --- | --- |
| `outcome-model` | TLC explores every state of `models/Outcome.tla` | Three modules, every set of outcomes, unreadable directories, a baseline or none, an interruption at any point |
| `outcome-model-can-pass` | TLC finds an example | The model is not one that refuses everything |
| `outcome-code` | Go tests named `TestLaw...` in `internal/cli` | Every set of outcomes for three modules; `lint` on real trees in all five formats; an interrupted `test inputs` |

The first two are about the model. The third observes the real code. No tool here
proves the Go code itself.

## How the model maps to the code

| Model | Code |
| --- | --- |
| `Visit` | `request.tour` and `checkOne` in `internal/cli/many.go` |
| `readable` is false | the error branch of the walk in `request.tour` |
| `Interrupt` | a cancelled context, reported after the walk |
| `"known"` | a failure that `ledger.match` marks in `internal/cli/baseline.go` |
| an empty set | a visit with `idle` set |
| `Open`, `ExitCode` | `outcome.split`, `outcome.exitCode` and `diagnostic.ExitCode` |

## What is not checked

- Whether the evaluator gives the right verdict. Tests compare it with Terraform and
  OpenTofu.
- Whether a baseline recognizes the right failure.
- More than three modules, files that change during a run, and Windows.
- The exit codes of commands that print YAML, and of the interactive view.
- `fv.py`, TLC, Java and the Go compiler are trusted.
