# Add TFTest to modules you already have

Draft a suite, reuse native tests, check many modules in one run and set old failures
aside.

## Draft and strengthen a suite

```bash
tftest init > draft.yaml
tftest suggest
```

`init` drafts a suite from what the module does today. `suggest` prints a case for each
small change to a rule that your suite would miss.

**The draft records bugs too.** `expect` states what the module does now, not what it
should do. Read every value before you keep a case. An edit without a suggestion may
still have one: the search is limited.

`init`, `suggest`, `import` and `release --cases` print suite YAML on stdout and notes
on stderr. They **print input values** and never write a file.

`tftest tui [PATH]` shows the same suggestions one at a time in a full-screen view.
You see the rule, the cases that protect it and the proposed case.

- `a` saves the case to your suite; `d` skips it; `c` copies it; `q` quits.
- It changes only the suite file, keeps the rest of its text, and refuses if the file
  changed in the meantime.
- It needs a terminal of at least 80x24. In a pipe, use `coverage` and `suggest`.

## Import native tests

`tftest import tests/names.tftest.hcl` prints a suite for the `run` blocks of a native
test file. A run that expects one variable to fail becomes a rejected case. Other runs
become accepted cases, with their other values under `given`. A value can appear in
several cases, because the values around it differ from run to run.

Some things have no place in a suite. They are listed on stderr, and the exit code is
then 2:

- assertions; the inputs of that run are still imported
- runs that expect several failures, or a failure of something other than a variable
- numbers so small that Terraform reads them as zero, such as `1e-1000000000`
- runs that expect one variable to fail while another one fails too, or while the default
  of another one cannot be checked offline
- runs of another module, with `plan_options`, or that apply and expect a failure
- values that are not constants, such as `run.setup.id`, and values whose type YAML
  cannot keep, such as `tolist([1])`

A value for a variable that the module does not declare is left out and named. That does
not change the exit code.

The module is the file's directory, or its parent if the file is in `tests/`. Use
`--module DIR` for another place. Values in `.tfvars` files are not read; you get a
warning if there are any.

Inside a `tests` directory that is a symlink, `import` asks you to name the module with
`--module`.

`verify` checks the cases that were imported. It cannot tell you about a run that was
left out, so read the list.

## Check many modules

End the path in `/...` to run `lint`, `test inputs`, `coverage` or `mutate` on every
module below a directory:

```bash
tftest test inputs modules/...
```

You get one report and one exit code. `lint` visits directories with `.tf` files; the
other three visit directories with a `tftest.yaml`. They skip `.git`, `.terraform`,
`.terragrunt-cache` and symlinks.

- A module that cannot be read fails the run, also when it has no suite, or when the suite
  beside it tests another module.
- A `tftest.yaml` that is a directory, a pipe or a broken link is an error.
- A module with nothing to check is named and does not decide the exit code. If no
  module has anything to check, the exit code is 2.
- The suite commands name each module that has validations but no suite, or only JSON or
  override files. That does not change the exit code, so read the
  `Validations without a suite` line.

With `--format json`, `junit` or `sarif`, these notes go to stderr.

## Set known failures aside

Adopt a check before every old failure is fixed. Record today's failures, then fail
only on new ones:

```bash
tftest lint modules/... --write-baseline known.json
tftest lint modules/... --baseline known.json
```

`lint`, `test inputs`, `coverage` and `mutate` take both flags. One file can serve all
four.

- `--write-baseline` keeps the exit code of the run, so the first command still
  exits 1 if something fails. It replaces only the entries for this command and path.
- The file changes only after the whole report was written, and keeps its permissions. A
  read-only file, or one that something else changed during the run, is refused. Do not
  record into one file from two runs at once.
- Known failures stay in the report, marked as known. In JSON and SARIF they are still
  failures. In JUnit they are `skipped` with `type="FAIL"`, so that a CI dashboard does
  not turn red for them. `tftest report` does not know about baselines: it exits 1 for a
  known failure.
- `ERROR` and `UNKNOWN` are never known. If you replace a failing case with another
  failing case, the new one fails the run.
- An entry belongs to the module directory and suite that were checked, so modules can link
  to one shared suite. A link to the baseline is the same file.
- A run changes only the entries of the suites it opened. `DIR/...` opens every `tftest.yaml`
  and no other suite, and entries of a suite or module it cannot read stay.
- Paths in the file count from where the file is. If you pipe a baseline in, as in
  `--baseline <(git show main:known.json)`, they count from the working directory.
- An entry that no longer matches is reported and does not fail the run.

**Keep the file beside the suite.** It holds a digest of each failing case, not the
value. Someone who has only the baseline could still guess a short value from it.
