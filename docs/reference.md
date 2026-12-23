# CLI and input contract reference

Start with the [walkthrough](../examples/README.md) for a runnable example.
Use `tftest --help` for the command list and `tftest version` to identify a
build. Homebrew sets the version at build time. Go installs report the
embedded module version. A local `just cli` build reports `dev`.

## Agent skill installer

`tftest skills install [--agent NAME] [--global] [--dry-run]` writes the
bundled skill under the current directory. `--agent` selects `codex`
(default), `claude`, `copilot` or `cursor`. `--global` uses your home directory
instead. `--dry-run` checks the destination without writing. No positional
path or report format is accepted.

Exit 0 prints a preview, a successful install or an existing match to
stdout. Exit 1 reports a usage error, conflict or filesystem error on
stderr. See [destinations and recovery](guides/agent-skill.md#choose-a-destination)
or run `tftest skills --help`.

## Select the source

Run `tftest COMMAND [PATH] [flags]`. The default path is the current directory.

- `inspect`, `lint`, `boundaries` and `property` take a module directory, a
  single native `.tf` file or `-` for standard input. A single file does
  **not** load its neighbors. Use the directory for cross-file references.
- `test inputs`, `coverage`, `mutate`, `compare`, `generate` and `test plan` read
  `PATH/tftest.yaml`. To select another file, use `--suite FILE` **instead**
  of a positional path. The file's `module` is relative to that file's directory,
  not to the shell. Omit it to use the suite's directory.
- `compare` also requires `--against NEW_DIR`, relative to the shell. The
  candidate needs source files, not its own suite.
- `test go` takes the Go package directory and `--run TestName`.

For example, to keep tests outside your module, copy
[the message suite](../examples/messages.yaml) to a test directory, set
`module: ../path/to/module` and change the variable and cases. Then run
`tftest test inputs --suite path/to/tests/tftest.yaml` from your project root.

## Define the cases

```yaml
module: names
variables:
  name:
    accept: [dev]
    reject: [DEV]
    message: Use lowercase letters.
```

- Write one YAML document with a nonempty `variables` mapping. Use Terraform
  variable names, not `var.name`. Each must have at least one case in
  `accept` or `reject`. Both fields take lists. For a list input, nest the
  list inside the cases, as in `accept: [[api, app], []]`.
- Use strings, booleans, finite numbers, nulls, lists and objects with string
  keys. Quote strings like `"001"` to preserve their type. Unknown fields,
  duplicate keys, aliases and merges are invalid.
- `message` is optional, nonempty and applies to **every rejection** for that
  variable. At least one rejecting rule must produce that exact string.
  Split the suite if different rejections require different wording.
- Cases run one variable at a time. Other inputs use their defaults.
  Offline checks evaluate the target's rules, not the entire module. If a
  rule needs another required value, provide a default where appropriate
  or use a native Terraform test that supplies all required inputs.
- Variables are sorted by name. Within one variable, accepted examples come
  first, then rejected examples, in list order. Input reports number cases
  per variable from 1. Mutations and generated Terraform runs use the
  one-based position across the whole suite.

## Offline evaluation

TFTest reads immediate native `.tf` files, not child modules. JSON
configuration and overrides return `UNKNOWN`. It reads variable declarations,
local expressions and output names. It does not validate resource schemas,
resolve the dependency graph or compute output values. Use Terraform itself
to validate the complete configuration.

`lint` checks constant patterns in validation conditions, including nested
`regex` and `regexall` calls, and tests defaults on validated variables.
It checks the regex return type too: mixing named and unnamed captures is
invalid. A pattern read from a local or variable is not a constant here,
even if Terraform could resolve it. A malformed constant is an error,
**not** a successful negative case. Without a pattern, a validated default
or an identified issue, lint has nothing to report and exits 2.

`test inputs` converts cases to the declared type, applies optional object
defaults and evaluates validation conditions. A non-nullable input given
null uses its declared default if there is one. An unconvertible value,
unresolved result or variable without validations does not prove a rejection.
A rejection requires a false condition. A passing positive case does not
exercise the rejection message.

Supported expressions include HCL operators, conditionals, collections,
traversals, comprehensions, resolvable locals and these functions:

```text
alltrue  anytrue  can   contains  join   keys   length  lower
regex    regexall split trimspace try    upper  values
```

Unsupported calls, argument expansion, unresolved references and cyclic
locals can yield `UNKNOWN` even inside `can` or `try`. TFTest checks the
expression before evaluating it; supported dynamic failures such as a
regex that doesn't match can still be caught by `can`. This is a bounded
Go evaluator, not an implementation of every Terraform version or function.

## Explore and compare

| Command | What it checks | What it cannot establish |
| --- | --- | --- |
| `boundaries` | Probes each direct integer comparison on a number or `length(var.name)` for a string, in either operand order. Tries the limit and neighbors against all the variable's rules. | The intended range. A rejected probe can be a successful observation. |
| `property` | Checks your inclusive `--min` and `--max` for `--var NAME` against generated integers or lowercase ASCII string lengths. | Values outside the sampled domain, arbitrary alphabets or a custom predicate. |
| `coverage` | For each rule, looks for a passing accepted case and a passing rejection where only that rule failed. | Coverage of every branch within a compound condition. |
| `mutate` | Disables rules individually and swaps `>` with `>=` or `<` with `<=` in each condition, one comparison at a time. | That every possible bug is detectable. A surviving change can be equivalent under other rules. |
| `compare` | Replays baseline expectations on a candidate; flags removed tested inputs, loss of their validations and changed outcomes. | Full API compatibility, unrelated declarations or behavior for untested inputs. |

Mutation and comparison first require a passing baseline. An unsupported
evaluation does not count as catching a change. Mutation numbers comparison
edges in source order. It never writes the modified condition to disk.

Both generators support thresholds from −4096 to 4096; lengths start at
zero. `property` takes `--count` from 4 to 100000 (default 1000) and an
unsigned `--seed` (default 1). The first four samples target the endpoints,
then one below and one above. Remaining dimensions come from the specified
range extended by two on both sides. Negative lengths become zero. On the
first mismatch, rerun with the same build, module, bounds, count and seed.

## Terraform execution

`generate` writes native `.tftest.hcl` to stdout, **including case values**.
It translates the suite without checking the module or invoking Terraform.
Review the result before saving it. Each run uses `command = plan`. Reject
cases use `expect_failures = [var.name]`, which identifies the variable,
not a particular rule or message. Neither native command accepts `message`.

`test plan` requires a standalone Terraform executable on `PATH` (tested
with 1.17.3). Use trusted, self-contained modules with defaults for all
other inputs. The CLI allows five minutes for the run.

1. Copy regular root `.tf` files and the optional `.terraform.lock.hcl` into a
   temporary directory. Reject symlinked module files, JSON and overrides.
   Do not copy state, existing tests, `.tfvars`, local submodules or assets.
2. Check declarations and validation patterns. Invalid or uncheckable patterns
   stop execution. To test a dynamic pattern, review the generated HCL and
   use Terraform directly in an isolated copy of the module.
3. Write only the generated test, set a temporary home and CLI config, and
   discard inherited Terraform options and variable overrides. Run
   `terraform init -backend=false -input=false`, then `terraform test -json`
   filtered to the generated file.
4. Check each run against the summary and process exit. Report skipped cases
   as unknown after a failure. Remove the temporary directory on normal return.

**Plan-only is not a sandbox.** Initialization can download providers and
modules. Plans can run provider code, read files and contact services.
Wrappers that depend on the caller's home directory may not work. For an
initialization error, check the binary and whether the module depends on
files that weren't copied. For an incomplete report, check Terraform's
version, required inputs and the first failing run in a trusted environment.
TFTest does not print raw Terraform logs.

## Go execution

`tftest test go DIR --run TestName` selects one top-level test. Use `Test`
followed by an uppercase ASCII letter, digit or underscore, then letters,
digits or underscores. Patterns and subtest paths are not accepted. The
adapter anchors the name, clears `GOFLAGS` and runs
`go test -json -count=1 -mod=readonly` in that directory. The named test must finish successfully;
a missing or skipped test is unknown. A failed test or command exits 1.

Only run trusted packages. Package initialization, `TestMain`, subtests and
the named test run with your access. They can apply or destroy resources.
Run the same selection directly with Go if you need logs; review logs for
sensitive data before sharing them.

## Reports and exit codes

Use `--format` on check commands. Usage errors go to stderr. `generate`
emits HCL rather than a report.

| Format | Output |
| --- | --- |
| `text` (default) | One line per check, source location when available, then counts. |
| `json` | `results[]` with `status`, `code`, `subject`, `message`, `range`; `counts` with `total`, `pass`, `fail`, `error`, `unknown`. HCL uses `Filename`, `Start` and `End`. |
| `junit` | One XML test suite. Failures, errors and unknowns become `failure`, `error` and `skipped`. |
| `sarif` | SARIF 2.1.0. Passes are omitted, failures and errors use level `error`, unknowns use `note`. The original outcome is in `properties.status`. |

For a CI step, let the command's status reach the runner:

```bash
tftest test inputs examples/names --format junit > results.xml
```

- **0:** all applicable checks passed.
- **1:** at least one `FAIL` (expectation missed) or `ERROR` (invalid source,
  input, usage or execution problem). This takes precedence over unknowns.
- **2:** at least one `UNKNOWN` and no failures or errors, or nothing to check.
  An invalid or empty YAML suite is an input error, not an empty check.

Keep the exit code even if a dashboard ignores skipped tests or notes.
Diagnostics include identifiers, paths and probe dimensions, not case values,
validation text or raw subprocess logs. Use synthetic values in suites,
especially when generating HCL.
