# CLI and input contract reference

Start with the [walkthrough](../examples/README.md) for a runnable example.
Run `tftest` for the list of commands and `tftest help COMMAND` for the flags of
one. `tftest version` identifies a build. Homebrew sets the version at build time.
Go installs report the embedded module version. A local `just cli` build reports
`dev`.

**On this page:** [source](#select-the-source) ·
[suite format](#define-the-cases) · [offline limits](#offline-evaluation) ·
[commands](#explore-and-compare) ·
[Terraform and OpenTofu](#terraform-execution) · [Go tests](#go-execution) ·
[reports and exit codes](#reports-and-exit-codes)

**By task:** [understand a result](guides/verdicts.md) ·
[add TFTest to existing modules](guides/existing-module.md) ·
[check a release](guides/release.md) · [upgrade from v0.1.1](guides/upgrade.md)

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

- `inspect`, `lint`, `boundaries`, `property` and `init` take a module directory, a
  single native `.tf` file or `-` for standard input. A single file does
  **not** load its neighbors. Use the directory for cross-file references.
- `test inputs`, `coverage`, `mutate`, `suggest`, `computed`, `compare`, `generate`,
  `test plan`, `verify` and `tui` read `PATH/tftest.yaml`. To select another file,
  use `--suite FILE` **instead** of a positional path. The file's `module` is
  relative to that file's directory, not to the shell. Omit it to use the suite's
  directory. After a symlink, `..` means the parent of the directory it leads to.
- `--suite -` reads the suite from standard input. Its `module` is then relative to
  the working directory. `tui` needs a real file.
- `compare` and `release` also require `--against NEW_DIR`, relative to the shell. The
  candidate needs source files, not its own suite. `release` works without any suite.
- `import` takes a `.tftest.hcl` file, and `report` a JSON report. Both accept `-`.
- `test go` takes the Go package directory and `--run TestName`.
- `lint`, `test inputs`, `coverage` and `mutate` also accept `DIR/...` for
  [every module below a directory](guides/existing-module.md#check-many-modules).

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

- Write one YAML document with a nonempty `variables` mapping, a nonempty
  [`cases` list](#set-other-variables), or both. Use Terraform variable names, not
  `var.name`. Each entry in `variables` must have at least one case in
  `accept` or `reject`. Both fields take lists. For a list input, nest the
  list inside the cases, as in `accept: [[api, app], []]`.
- Use strings, booleans, finite numbers, nulls, lists and objects with string
  keys. Quote strings like `"001"` to preserve their type. Unknown fields,
  duplicate keys, aliases and merges are invalid. Two keys that differ only in how
  Unicode writes a letter are duplicates. Numbers must be between 1e-1000 and
  1e1000 and at most 10,000 characters long.
- `message` is optional, nonempty and applies to **every rejection** for that
  variable. At least one rejecting rule must produce that exact string. White space at both
  ends does not count, because Terraform does not print it.
  If different rejections need different wording, write them under `cases`.
- Cases run one variable at a time. Other inputs use their defaults unless you
  [give them a value](#set-other-variables). Offline checks evaluate the rules
  [that the case depends on](guides/verdicts.md#what-one-case-covers), not the entire module.
- Variables are sorted by name. Within one variable, accepted examples come
  first, then rejected examples, in list order. The `cases` list follows in the order
  you wrote it. Input reports number cases per variable from 1. Mutations and
  generated Terraform runs use the one-based position across the whole suite.

### Set other variables

A rule can read more than one variable. Use `given` to set the others:

```yaml
given: {environment: prod}
variables:
  replicas:
    accept: [2]
cases:
  - variable: replicas
    value: 1
    expect: reject
    message: Run at least one replica, and two in prod.
  - variable: replicas
    value: 1
    given: {environment: dev}
    expect: accept
```

- `given` at the top applies to every case. `given` in one case wins over it.
- Each entry in `cases` needs `variable`, `value` and `expect: accept` or
  `expect: reject`. `given` is optional, and so is `message` for a rejection.
- `given` cannot set the variable that the case tests. A name the module does not
  declare, a value of the wrong type or a value that the variable's own rules reject
  is an `ERROR given`. Terraform would refuse that run.

The [service example](../examples/service/tftest.yaml) uses both forms.

## Offline evaluation

An offline `PASS` means that the tested rules treat this value as you expect. **It does
not mean that the module plans.** A default of another variable can still fail in a real
plan. Read [an example](guides/verdicts.md#what-one-case-covers), and run
`tftest verify` to check the whole module.

`lint` checks constant patterns in validation conditions, including nested
`regex` and `regexall` calls, and tests defaults on validated variables. It judges each
default separately, so one bad default does not hide the others.
It checks the regex return type too: mixing named and unnamed captures is
invalid. A pattern read from a local or variable is not a constant here,
even if Terraform could resolve it. A malformed constant is an error,
**not** a successful negative case. Without a pattern, a validated default
or an identified issue, lint has nothing to report and exits 2.

`test inputs` converts cases to the declared type, applies optional object
defaults and evaluates validation conditions. A non-nullable input given
null uses its declared default if there is one. An unconvertible value,
unresolved result or variable without validations does not prove a rejection.
A rejection requires a false condition. A message that fails or that the engine refuses
to print is reported, not ignored.

See [the supported functions and files](guides/verdicts.md#what-tftest-reads),
[why a result is unknown](guides/verdicts.md#why-a-result-is-unknown) and
[older engines](guides/verdicts.md#null-guards-and-older-engines). TFTest is a bounded Go
evaluator, not an implementation of every Terraform version or function.

## Explore and compare

| Command | What it does | What it cannot establish |
| --- | --- | --- |
| `boundaries` | Probes each direct integer comparison on a number or `length(var.name)` for a string, in either operand order. Tries the limit and neighbors against all the variable's rules. | The intended range. A rejected probe can be a successful observation. |
| `property` | Checks your inclusive `--min` and `--max` for `--var NAME` against generated integers or lowercase ASCII string lengths. | Values outside the sampled domain, arbitrary alphabets or a custom predicate. |
| `coverage` | For each rule, looks for a passing accepted case and a passing rejection where only that rule failed. | Coverage of every branch within a compound condition. |
| `mutate` | Disables rules individually and swaps `>` with `>=` or `<` with `<=` in each condition, one comparison at a time. | That every possible bug is detectable. A surviving change can be equivalent under other rules. |
| `mutate --thorough` | Also swaps `&&` and `\|\|`, drops a leading `^` or trailing `$` from a pattern, and changes one allowed value in a list. | The same. It covers lists written in the rule or in a local, not in another variable's default. |
| [`suggest`](guides/existing-module.md#draft-and-strengthen-a-suite) | Prints a case for each edit of `mutate --thorough` that your suite misses. | That `expect` is right. It states what the module does today. An edit without a suggestion may still have one. |
| [`init`](guides/existing-module.md#draft-and-strengthen-a-suite) | Drafts a suite from what the module does today. | What the module should do. The draft records bugs too. |
| [`import`](guides/existing-module.md#import-native-tests) | Turns a `.tftest.hcl` file into a suite. | Anything about the runs it lists as left out. |
| [`computed`](guides/release.md#values-known-only-after-apply) | Shows which inputs must be known at plan. | Anything beyond the accepted cases in your suite. |
| `compare` | Replays baseline expectations on a candidate; flags removed tested inputs, loss of their validations and changed outcomes. | Full API compatibility, unrelated declarations or behavior for untested inputs. |
| [`release`](guides/release.md#check-a-release) | Searches for calls that the old version accepts and the new one rejects. | Compatibility. "No break found" is the result of a limited search. |

Mutation, suggestions and comparison first require a passing baseline. An unsupported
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
not a particular rule or message. `generate` and `test plan` do not accept `message`.

Two commands run an engine on your module:

- `test plan` checks your expectations with real plans.
- `verify` asks whether TFTest's offline answers are right. `PASS` means that TFTest and
  the engine agree about a value, even if your suite expects something else. `ERROR`
  means that they disagree. Rejection messages are not compared. If the engine cannot run
  a case, the result is `UNKNOWN`: something
  [outside the case](guides/verdicts.md#what-one-case-covers) fails, or a
  [null guard needs a newer version](guides/verdicts.md#null-guards-and-older-engines).

Both use `terraform` from `PATH`. Add `--engine tofu` for OpenTofu. They were tested
with Terraform 1.14.6 and OpenTofu 1.9.1, and `test plan` also with Terraform 1.17.3.
Use trusted, self-contained modules. Every variable without a default needs a value
under `given`; otherwise the result names what is missing. The CLI allows five minutes
for the run.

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

**Version managers.** TFTest recognizes the `tenv`, `tfenv` and `tofuenv` launchers and
tells them not to install anything. It uses the version you selected globally: a
`.terraform-version` or `.opentofu-version` file inside the module is not read. `tenv`
was tested for real. `tfenv` and `tofuenv` were tested only with stand-ins.

**Plan-only is not a sandbox.** Initialization can download providers and
modules. Plans can run provider code, read files and contact services.
Other wrappers that depend on the caller's home directory may not work. For an
initialization error, check the binary and whether the module depends on
files that weren't copied. For an incomplete report, check the engine's
version, required inputs and the first failing run in a trusted environment.
TFTest does not print raw engine logs.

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
| `pretty` | For a person: failures first, the source line, and a next step. The default at a terminal. |
| `text` | One line per check, source location when available, then counts. The default in a pipe or a file. |
| `json` | `results[]` with `status`, `code`, `subject`, `message`, `range`; `counts` with `total`, `pass`, `fail`, `error`, `unknown`. HCL uses `Filename`, `Start` and `End`. |
| `junit` | One XML test suite. Failures, errors and unknowns become `failure`, `error` and `skipped`. |
| `sarif` | SARIF 2.1.0. Passes are omitted, failures and errors use level `error`, unknowns use `note`. The original outcome is in `properties.status`. |

Only `pretty` uses color. `--color always` or `never` overrides the choice; `auto`
respects `NO_COLOR` and `TERM=dumb`. `pretty` quotes only the first line of a block,
the condition of a rule with its literals, and settings that hold no value of yours. It
shows nothing from a `sensitive` or `ephemeral` variable. It still names the location.

For a CI step, let the command's status reach the runner:

```bash
tftest test inputs examples/names --format junit > results.xml
```

- **0:** all applicable checks passed, or every failure is
  [in the baseline](guides/existing-module.md#set-known-failures-aside).
- **1:** at least one `FAIL` (expectation missed) or `ERROR` (invalid source,
  input, usage or execution problem). This takes precedence over unknowns.
- **2:** at least one `UNKNOWN` and no failures or errors, or nothing to check.
  An invalid or empty YAML suite is an input error, not an empty check.

`init`, `suggest`, `import` and `release --cases` print YAML instead. For them, 0 means
complete, 1 an error, and 2 that something is missing; stderr says what.
`tui` exits 0 when you close it with `q`. An interrupted command exits 1, also `tui` after
Ctrl-C, and leaves a baseline unchanged unless the new one was already saved. `test plan`
and `verify` stop the engine and remove their temporary files. Do not press Ctrl-C
during a `test go` that creates something: the Go test stops too, without its cleanup, and
can leave resources behind. If a program stops only the TFTest process, the Go test goes on.

Keep the exit code even if a dashboard ignores skipped tests or notes.
Reports include identifiers, paths and probe dimensions, not case values,
validation text or raw subprocess logs. The one exception is `pretty`, which quotes the
source line of a rule. The commands that print YAML or HCL, and
`tui`, do show values. Use synthetic values in suites.

A [formal model and matching tests](../verification/README.md) check the exit code
rule: no run exits 0 after an error, an unknown or a new failure. They cover the exit
code only, not whether each verdict is right.

### Convert or filter a report

`tftest report [FILE]` reads TFTest JSON and writes any format, so other tools can
work in between:

```bash
tftest lint examples/names --format json | tftest report --format junit
```

The counts and the exit code come from the results that arrive. If you filter out a
failure, the exit code changes too. A field or status that TFTest does not know is an
error, and so is a file or directory name with a control character.

### Shell completion

`tftest completion bash`, `zsh` or `fish` prints a script. `tftest help completion`
shows how to load it. The fish script has not been tested in a real fish shell.
