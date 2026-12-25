# Test a variable, then test the tests

A caller depends on the name `abc`. You want to catch a change that would
reject it, without provisioning anything. This walkthrough uses one real
[module](names/variables.tf), two validation rules and five example inputs.

[Install TFTest](../README.md#install-the-cli). Run the commands from the
repository root, not from this directory. The first six steps need only
the CLI and these files. If you have only the CLI, [get the matching examples](../README.md#try-the-included-examples).
Commands marked **intentional failure** are meant to be run one at
a time. To check the expected exits automatically, run `bash examples/check.sh`
for the installed CLI or `just contracts` for this checkout.

## 1. Check the rule itself

```bash
tftest inspect examples/names
tftest lint examples/names
```

`inspect` shows an optional string input named `name`, two validations and an
output. `lint` checks two things here: the regex compiles, and the default
`dev` passes both rules. Try changing just the source:

| Command | Result | What to fix |
| --- | --- | --- |
| `tftest lint examples/broken` | `ERROR`, exit 1 | [The pattern](broken/variables.tf) is missing a closing bracket. Repair the regex before judging any input. |
| `tftest lint examples/bad-default` | `FAIL`, exit 1 | [The default](bad-default/variables.tf) is 0 but the rule requires at least 1. Decide which is correct. |
| `tftest lint examples/unknown` | `UNKNOWN`, exit 2 | [The pattern](unknown/variables.tf) comes from a local. Use Terraform directly to check it. |

Even `tftest test inputs examples/unknown` exits 2. Expecting a rejection
doesn't turn an unchecked regex into a working rule.

## 2. Check the examples

The [suite](names/tftest.yaml) lists examples, not a second copy of the regex:

```yaml
variables:
  name:
    accept: [abc, abcdefgh]
    reject: [ab, abcdefghi, ABC]
```

```bash
tftest test inputs examples/names
tftest test inputs --suite examples/messages.yaml
```

The first command reports **5 passed**. An expected rejection is a passing
test. The second runs [two more cases](messages.yaml). For `DEV` it requires
the text `Use lowercase letters.` exactly. A punctuation change breaks that
test, so only pin a message if the wording matters to callers.

**Intentional failure:** `tftest test inputs --suite examples/wrong.yaml`
expects `ab` to pass. Look for `name case 1 accept: rejected; expected acceptance`.
Case numbers let you find the input without printing it in the report.

## 3. Look at the edges

```bash
tftest boundaries examples/names
```

TFTest finds the comparisons against 3 and 8. It probes each limit and its
immediate neighbors using strings of lowercase `a` characters.

| Length | 2 | 3 | 4 | 7 | 8 | 9 |
| --- | --- | --- | --- | --- | --- | --- |
| Observed | Reject | Accept | Accept | Accept | Accept | Reject |

Here `PASS` means the probe got an answer. If the author accidentally changes
the minimum to 4, the probes move too. To hold the module to a requirement
that does **not** move with the source, supply your own range:

```bash
tftest property examples/names --var name --min 3 --max 8 --count 1000 --seed 7
```

This checks both ends, their outside neighbors and seeded samples. **Change
only `--min 3` to `--min 2`**. The first sample fails: you now expect a
two-letter name to pass. Keep the seed, bounds and count to replay it.

## 4. Find the missing tests

```bash
tftest coverage examples/names
tftest coverage --suite examples/weak.yaml
```

Both suites cover both rules. For each rule, coverage needs an accepted name
and a name rejected **only** by that rule. `ab` isolates the length rule;
`ABC` isolates the character rule. In [the incomplete suite](incomplete.yaml),
`XY` breaks both rules at once. Run `tftest coverage --suite examples/incomplete.yaml`
to see two missing isolated rejections (exit 1).

Can a suite cover both rules and still miss a breaking change? Try these
commands separately. Only the second should fail.

```bash
tftest test inputs --suite examples/weak.yaml
tftest mutate --suite examples/weak.yaml
```

The [weak suite](weak.yaml) catches removal of either rule. But changing
`>= 3` to `> 3` or `<= 8` to `< 8` doesn't affect `demo`, `ABCD` or `ab`.
Two changes **survive**. That means no case noticed them.

## 5. Test both limits

```bash
tftest mutate examples/names
```

Now all four changes are caught. The full suite includes `abc` and `abcdefgh`.
A report of `killed by suite case 1` means that case caught the change.
TFTest never edits your module.

Try the same idea against a real edit. [This candidate](tighter/variables.tf)
raises the minimum to 4 and updates the message. **Intentional failure:**

```bash
tftest compare examples/names --against examples/tighter
```

Look for `FAIL changed name case 1 accept` and four passes. A caller that
supplies `abc` would break. A passing comparison would only establish that
the tested cases still work.

To look for calls that are not in your suite, use `release`. **Intentional failure:**

```bash
tftest release examples/names --against examples/tighter
```

It finds a call that the new rule rejects, and says that the default changed too. Add
`--cases` to see the call. If `release` finds nothing, that is not proof: it does not
compare resources or output values, and its search has limits.

### Let TFTest propose cases

```bash
tftest suggest --suite examples/weak.yaml
tftest suggest examples/names
tftest init examples/names
```

For the weak suite you get four cases: both length limits, and two names that show why
the pattern needs `^` and `$`. Even the full suite misses the last two. `init` drafts a
whole suite when you have none.

These commands print input values and write no file. Each `expect` is what the module
does **today**, so a bug in the rule ends up in the draft. Read every case before you
keep it.

## 6. Try other input types and reports

```bash
tftest inspect examples/catalog
tftest test inputs examples/catalog --format json
tftest property examples/catalog --var replicas --min 1 --max 5 --seed 7
tftest coverage examples/names --format junit
tftest lint examples/broken --format sarif
```

The [catalog](catalog/main.tf) checks membership in a local list of stages,
a numeric range, each element of a list and an object with an optional port.
[Its 13 cases](catalog/tftest.yaml) include an empty list and an enabled
service with no port. The latter gets the declared default, 443.
The last command deliberately exits 1 and reports the broken pattern's location.
See [report fields and exit codes](../docs/reference.md#reports-and-exit-codes).

### Test a rule that reads two variables

In [the service module](service/main.tf), production needs two replicas and other
environments need one. [Its suite](service/tftest.yaml) sets `environment` with `given`:

```yaml
- variable: replicas
  value: 1
  given: {environment: prod}
  expect: reject
  message: Run at least one replica, and two in prod.
```

```bash
tftest test inputs examples/service
```

Look for **8 passed**.

### See which values must be known at plan

A caller may pass a value that exists only after apply, such as a new subnet's ID.

```bash
tftest computed examples/service
```

| Input | Answer | Why |
| --- | --- | --- |
| `var.replicas count` | `must-be-known` | Terraform needs the number to plan the copies. |
| `var.subnets for_each` | `must-be-known` | The keys of the map name the resources. |
| `var.subnets[*] for_each` | `plan` | With known keys, the subnet IDs may be computed. |
| `var.replicas rule 1` | `can-wait` | Plan can pass, and the rule then fails during apply. |

All of these are `PASS`: the question has an answer. The answers hold for the accepted
cases in this suite. See [their limits](../docs/guides/release.md#values-known-only-after-apply).

### Check every module at once

**Intentional failure:** some of these modules are broken on purpose.

```bash
tftest lint examples/...
```

The `Modules:` line counts them. In your own repository, you can
[record the failures you have today](../docs/guides/existing-module.md#set-known-failures-aside) and
fail only on new ones.

## 7. Check the same cases with Terraform

Use a standalone Terraform binary on `PATH` (tested with 1.17.3), or add
`--engine tofu`. These modules don't use providers. **Generated HCL contains your input values.**
Use synthetic data. Only run plans against code you trust.

```bash
tftest generate examples/names
tftest test plan examples/names
tftest test plan examples/catalog
```

The first command prints five runs but executes nothing. The third run expects
a failure on `var.name` for `ab`. The two plan commands run Terraform in
temporary directories. Look for 5 and 13 passes respectively.

**Intentional failure:** `tftest test plan --suite examples/wrong.yaml`
produces an error for the first case and skips the second on Terraform 1.17.3.
Fix the first error before interpreting the rest. Run `just plans` to check all
three outcomes. See [what the runner copies](../docs/reference.md#terraform-execution).

`tftest verify examples/names` asks a different question: do TFTest and the engine give
the same answer for each value? It passes when they agree, even if your expectation is
wrong.

Already have native tests? Turn them into a suite:

```bash
tftest generate examples/names > names.tftest.hcl
tftest import names.tftest.hcl --module examples/names
```

You get the five cases back.

## 8. Call TFTest from Go or select a Terratest test

With Go 1.27.5, run:

```bash
go run ./examples/sdk
tftest test go test/examples/simple --run TestWithVarOptionsInvalid
```

The [SDK program](sdk/main.go) loads the module, checks two cases and prints
a report. The [named Go test](../test/examples/simple/with_options_test.go)
checks that a missing variable file produces the expected error. Neither
example deploys anything. Go can download dependencies on first use.

For a real Terratest plan, run `just example` with Terraform and provider
access. It checks changes to `random_id.this`. **Do not run the whole test
package as a shortcut.** [TestLifecycle](../test/examples/simple/basic_options_test.go)
applies and destroys resources.

Next: [use your own module](../docs/reference.md) ·
[follow one case through the code](../docs/architecture.md).
