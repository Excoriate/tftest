# Upgrade from v0.1.1

Your suites and commands keep working. A few results change, because v0.1.1 was wrong
or could not decide. Upgrade, then compare the exit codes of your pipeline:

```bash
tftest version
tftest lint modules/...
tftest test inputs modules/...
```

If nothing turned red, you have nothing to do. If something did, find its message below.
The new results were compared with real plans in Terraform 1.14.6 and 1.17.3 and in
OpenTofu 1.9.1 and 1.13.13. The number limits are a limit of TFTest: the engines accept
such numbers.

## A check that passed is now an error

Exit 1. Except for the messages about a suite, a plan fails too, so fix the module. Do not
remove the test.

| What the message says | What happened | What to do |
| --- | --- | --- |
| `rejected, whatever the value is; expected acceptance` (`FAIL`) | Terraform judges the rule before it knows any value, and it is false there. | Fix the rule. |
| `The validation fails in error_message` | The message itself cannot be computed. Terraform computes it for accepted values too. | Fix the expression in `error_message`. |
| `local.NAME fails for this case` | The rule reads a local that fails, also after `\|\|`. | Fix the local. |
| `Default of NAME is rejected by its own validation` | The rule reads another variable, and that one has a bad default. | Fix the default, or set the variable under [`given`](../reference.md#set-other-variables). |
| `Reference cycle` or `NAME is not declared` | No plan of this module can work, even if the tested rule does not read that part. `lint`, `inspect` and `boundaries` report it too. | Remove the cycle, or declare the name. |
| `duplicate key; an earlier one is the same text after Unicode normalization` | Two keys look different in the file but are one name to Terraform. v0.1.1 kept either value. | Remove one of them. |
| `Sensitive must be a constant boolean`, or the same for `ephemeral`; `Description must be a constant string` | The setting has a value that Terraform refuses. | Fix the setting. |
| `This name is reserved and cannot be a variable` | Terraform reserves names such as `source`, `count` and `version`. | Rename the variable. |
| A `module` or `suite` error in a check of `DIR/...` | The tree holds a broken module beside a suite that tests another one, or a `tftest.yaml` that is no regular file. | Fix or remove it. |
| `a number outside the supported range` in a suite | Suites take numbers from 1e-1000 to 1e1000, at most 10,000 characters long. | Use a smaller or shorter number. |

## A check that passed is now unknown

Exit 2. TFTest cannot confirm the old answer.

| What the message says | What happened | What to do |
| --- | --- | --- |
| `in error_message, var.NAME is sensitive` (or `ephemeral`) | The value is rejected, but Terraform refuses to print the message. | Remove the variable from `error_message`. |
| `evaluation failed, whatever the inputs are` | The rule fails before Terraform knows any value, so every plan fails. | Fix the rule. |
| `function contains got a null` | Terraform before 1.16 and OpenTofu before 1.13 refuse the plan. Later versions look for the null in the list. | Guard it: `var.x == null ? false : contains(...)`. |
| `function alltrue failed` or `function anytrue failed` | The argument is a map, or holds an item that is not a boolean. A plan fails. | Pass a list of booleans. For a map, use `values(var.x)`. |
| `depends on the Unicode version of the engine` | `upper`, `lower`, `length`, a regex class or a comparison met a character that engines treat differently. | Use another character in the case. |
| `a number outside the supported range` in the module, or `a text becomes a number outside the supported range` | The same limits as in a suite. | Use a number inside the limits. |

Inside `can`, a function that fails counts as `false` instead. So
`can(alltrue(var.x))` with a map changes from accepted to rejected, and a case that expects
`accept` now fails. Terraform rejects the value as well: correct the expectation or the
rule.

## A check that was unknown or failed is now decided

These become a definite pass or fail. A new pass needs no action. If the result is a new
`FAIL`, decide whether the rule or the case is wrong.

| What the rule or suite uses | v0.1.1 | Now |
| --- | --- | --- |
| `startswith`, `endswith`, `strcontains` | `UNKNOWN` | decided |
| `length` of an object | `UNKNOWN`; `FAIL` inside `try` or `can` | decided |
| `alltrue` or `anytrue` over a list with a null item | `UNKNOWN`; `FAIL` inside `can` | decided; null counts as not true |
| A condition that gives the text `"true"` or `"false"` | `UNKNOWN` | decided |
| A `message` in the suite that differs from the module only in white space at the ends | `FAIL` | `PASS` |
| A rejection whose message is null, blank or a number | `UNKNOWN` | `PASS` |
| `type = list` or `type = map` | `ERROR` | read as `list(any)` or `map(any)` |
| A number or boolean as a regex pattern; `nullable = "false"`; an empty or null `error_message` beside an accepted value | `ERROR` | decided; `lint` still reports the message |
| An unquoted number such as `1e400`, or a long number with underscores, for an `any` input | `FAIL` | `PASS`; read as the number you wrote |

For a `string` input, quote such a number: v0.1.1 read a plain `1e400` as text, and it is
now a number with 401 digits.

Two results go from `UNKNOWN` to `ERROR`: a rejection whose message fails, and a rule that
reads a failing local inside `can`. Fix the message or the local.

## What stays the same

- Rules such as `var.x == null || length(var.x) > 3` keep their v0.1.1 result. If you
  support Terraform before 1.12 or OpenTofu before 1.10, read about
  [null guards and older engines](verdicts.md#null-guards-and-older-engines).
- A problem that the tested rule does not read still does not change a case. A plan can
  fail where the offline check passes. [See an example](verdicts.md#what-one-case-covers)
  and use the new `verify` to find such cases.
- The columns and field names of `text`, `json`, `junit` and `sarif`.

## Update your scripts

| Change | What to do |
| --- | --- |
| At a terminal you now see the `pretty` format. Pipes and files still get `text`. | Add `--format text` to see the old view. |
| Messages changed: an `UNKNOWN` names its cause, suite errors name the line, and `test plan` names a variable without a value. | Read `status` and `code` from `--format json`; do not match messages. |
| `tftest version EXTRA` and `tftest help UNKNOWN` now fail. | Remove the extra word. |
| `tftest help COMMAND` explains that command. v0.1.1 printed the general help. | Use `tftest help` for the general help. |
| `test plan` works with the version that `tenv`, `tfenv` or `tofuenv` selected. v0.1.1 stopped with exit 1. | Nothing. A check that failed for this reason can now pass. |
| A pipe that ends in `.tf` in the module directory is an `ERROR`. v0.1.1 waited for it. | Move it out of the module. |
| An empty value is an error: `tftest lint ""` and `--suite ""`. v0.1.1 used the default without a word. | Leave the argument out, or set the variable that your script passes. |
| `..` after a symlink means the parent of the directory it leads to, as for `ls` and other programs. v0.1.1 went back by name and could read another module. | Check paths such as `tests/..` if `tests` is a link. |
| `--suite -` reads standard input. | For a file named `-`, write `--suite ./-`. |
| An interrupted command exits 1. v0.1.1 could finish with exit 0 after Ctrl-C. | Nothing, unless a script relied on it. |
| `generate` quotes an object key named `for`. The old output was not valid HCL. | Generate the file again. |

An installed agent skill does not change with the CLI.
[Install the new copy](agent-skill.md#upgrade-or-remove-the-skill).

## What is new

| To do this | Use |
| --- | --- |
| Find a missing case, or draft a first suite | [`suggest`, `init` and `tui`](existing-module.md#draft-and-strengthen-a-suite), `mutate --thorough` |
| Test a rule that reads two variables | [`given` and `cases`](../reference.md#set-other-variables) in the suite |
| See which inputs must be known at plan | [`computed`](release.md#values-known-only-after-apply) |
| Look for calls that a new version breaks | [`release`](release.md#check-a-release) |
| Reuse `.tftest.hcl` files | [`import`](existing-module.md#import-native-tests) |
| Check many modules and set old failures aside | [`DIR/...`](existing-module.md#check-many-modules) and [`--baseline`](existing-module.md#set-known-failures-aside) |
| Compare TFTest with a real engine | [`verify` and `--engine tofu`](../reference.md#terraform-execution) |
| Write cases or fuzz a rule in Go | [`pkg/contracttest`](../go.md#write-shorter-tests) |
| Convert reports, complete commands in your shell | [`report`](../reference.md#convert-or-filter-a-report) and [`completion`](../reference.md#shell-completion) |
