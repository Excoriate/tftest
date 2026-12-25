---
name: tftest
description: >-
  Use the TFTest CLI to check Terraform variable validation offline, diagnose
  tftest.yaml mismatches or UNKNOWN results, find missing boundary cases
  with coverage and mutation, and compare a candidate module against its
  callers' expectations. Not for terraform test, plan/apply, Terratest Go
  execution or GitHub Actions setup.
compatibility: Requires a trusted tftest executable on PATH or an explicitly selected local build.
metadata:
  builder_provenance: true
  substrate: "findings"
  builder_version: "2.1.0"
---

# TFTest CLI

## Enforcement Contract

MUST and NEVER are binding. A missing prerequisite leaves that claim
BLOCKED, not passed. Report the narrowest result you can establish.

This skill is read-only. NEVER run `terraform`, `tofu`, `tftest test plan`,
`tftest verify` or `tftest test go` as a fallback. Plans can run provider code;
Go tests can change infrastructure. NEVER print or save generated HCL as a diagnostic:
`generate` includes the case values and does not check the module. `suggest`,
`init`, `import` and `release --cases` print values too: run them only when the caller
asks for cases. NEVER open `tftest tui`, which can change the suite, and NEVER write a
baseline to turn a failing run green.

## Triage the question

**Mental model:** source describes a rule, a suite states the caller's
expectation, and a mutation asks whether the suite notices a particular
edit. None of those is a Terraform plan.

| Question | Offline command | What the answer covers |
| --- | --- | --- |
| What does the module declare? | `tftest inspect DIR` | Inputs, outputs and locals, not evaluated resources |
| Is the pattern itself broken? | `tftest lint DIR` | Constant regexes and validated defaults |
| Do these examples behave as promised? | `tftest test inputs DIR` | Matching accept/reject cases, one variable at a time |
| Did we exercise each rule? | `tftest coverage DIR` | A positive witness and a rejection failing only that rule |
| Would a small edit escape? | `tftest mutate DIR` | In-memory rule removals and inclusive/exclusive flips |
| Which case is missing? | `tftest suggest DIR` | Today's verdict for each missed edit, which may be the bug |
| Did a candidate break callers? | `tftest compare OLD --against NEW` | Old expectations replayed on new source |
| Would it break other calls? | `tftest release OLD --against NEW` | A bounded search. "No break found" is not compatibility |
| Can this input be computed? | `tftest computed DIR` | Only the accepted cases in the suite. `PASS` means answered; read the code |
| What happens around a limit? | `tftest boundaries DIR` | Observations, not a verdict about intended policy |
| Does it match an independent range? | `tftest property DIR --var size --min 1 --max 5 --seed 7` | Sampled integers or lowercase string lengths, inclusive bounds |

The property example uses synthetic bounds. NEVER infer the intended range
from the implementation and then claim independent confirmation. For a
counterexample, keep the same build, bounds, count and seed for replay.

### H-SOURCE: locate the contract before interpreting the result

CONDITION: The suite is separate, or two revisions are involved.

ACTION: MUST replace the positional directory with `--suite FILE` for a
separate suite. Resolve its `module` relative to the YAML file, but
`--against` relative to the shell. Example:
`tftest compare --suite checks/inputs.yaml --against proposal`.

REASONING: Each directory normally supplies its own `tftest.yaml`. Comparing
two independent green runs can miss a regression if expectations changed.
The candidate needs source, not a second suite.

## Run the check

These gates are binding. If a target or executable is uncertain, the run
is BLOCKED until identified; NEVER install tools or change the suite to
get a green result.

1. MUST establish the intended module, question and permissions. If two
   targets fit, ask which one. A source-only check reads immediate native
   `.tf` files. A single file or stdin (`-`) excludes neighboring files.
2. MUST confirm a trusted binary with `command -v tftest` and
   `tftest version`, or use the caller's explicit build throughout.
   If absent, point to the [install guide](https://excoriate.github.io/tftest/cli/)
   and stop. `tftest help COMMAND` explains one command. If it is unknown, the
   binary is older than this skill: report that instead of guessing.
3. MUST choose the smallest applicable check above. For suite checks,
   missing expectations block the verdict. Offer a synthetic example
   instead of modifying the caller's files:

   ```yaml
   variables:
     name:
       accept: [abc, abcdefgh]
       reject: [ab, ABC, abcdefghi]
   ```

   List inputs need nested lists. Quote numeric-looking strings. Other
   variables use defaults, or the values under `given`. An optional `message` applies to every rejection
   for that variable; a message mismatch can fail a correct rejection.
4. MUST capture the command's own exit code and its report together.
   For automation, append `--format json`; read `results` and `counts`.
   A parser's success does not replace the check's exit status.
   Usage errors can have only stderr. A missing or unreadable report
   never proves success. For scripts, see the optional
   [report example](references/reports.md) for a mixed result.

## Classification and next step

### H-PROOF: distinguish a failed expectation from missing evidence

CONDITION: A command returned nonzero, or a caller expects rejection.

ACTION: MUST separate each result, including unknowns alongside failures.

- **0:** all reported checks passed, or `--baseline` marks each failure as known.
  State the tested scope and any known failures.
- **1:** at least one `FAIL` or `ERROR`, or a usage problem. A
  `mismatch` is a missed expectation. An invalid regex is a source error,
  not a valid rejection. Check the code before proposing a change.
- **2:** unknown or empty with no failures or errors. For example, lint
  may have nothing to check. A computed pattern or unsupported function
  can leave even a rejection inside `can` or `try` unproven.

REASONING: Exit 1 takes precedence over unknowns. A successful rejection
needs a false validation condition, not just an error or skipped result.
A declaration range identifies the variable, not necessarily the bad
expression or YAML item.

### H-WITNESS: challenge a green suite

CONDITION: The question is about breakage or the strength of the tests.

ACTION: MUST establish that baseline inputs pass before attributing a
change or interpreting mutations. Stop on a failing baseline. Separate
simulated edits from actual `changed` or `removed` results. For a surviving
edge, suggest an input exactly at the limit that satisfies the other rules.

REASONING: A survivor shows that the tested examples didn't distinguish
that edit. Another rule can make it equivalent. At a strict limit,
the exact boundary is outside the range; at an inclusive limit it is
inside, provided other rules allow it. Use the caller's policy.

A comparison checks outcomes, not necessarily which rule rejected a case.
Coverage shows that **some** case isolates a rule, not which case did.
If the question is about a particular rejection, NEVER infer rule identity
from aggregate coverage. Look for an existing suite with that one rejection
and a positive control, targeted separately at each revision. Compare the
isolated witnesses and source conditions, not just rule numbers. Without
those controls, report the gap. Only `compare` and `release` accept `--against`.

**Return** the scoped verdict first, then binary version, check and target,
exit, counts, relevant status/code, safe identifier and one next step.
MUST distinguish observed from proposed checks. NEVER copy whole subjects
or ranges: property and boundary subjects can include probe values. Keep
only safe names, case or sample numbers, seed and safe relative locations.
Omit private paths, case values, validation text, state and raw logs. For input cases,
count from 1 per variable, accepts before rejects. Mutation witnesses use
suite-wide positions with variables sorted by name.

## Example Reasoning

H-WITNESS separates simulated edits from real changes. Both suites
exercise each rule and pass against the old module:

```text
Same candidate, different expectations tested
├── Weak suite    → 2 simulated edits escape → 0 changed cases
└── Strong suite  → 0 simulated edits escape → 1 changed case
```

The two survivors don't mean the candidate changed both limits. Only
the replay establishes the changed outcome. H-PROOF keeps a computed regex
inconclusive even if the suite expected rejection.

## Structure Declaration

| Layer | Status | Role |
| --- | --- | --- |
| `examples/` | INCLUDED | Optional [worked comparison](examples/limits/README.md) for rule versus edge coverage |
| `references/` | INCLUDED | Optional [report example](references/reports.md) when CI hides a mixed outcome |
| `knowledge/` | OMITTED | A duplicate function list risks drift from the [CLI reference](https://excoriate.github.io/tftest/reference/) |
| `scripts/` | OMITTED | A wrapper risks masking the CLI exit behind a successful parser |
| `tests/` | OMITTED | Repository contract checks catch command drift; no separate adapter exists |
| `assets/` | OMITTED | A fixed template risks copying the wrong policy; inline YAML is synthetic |
