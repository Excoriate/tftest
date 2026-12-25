# What an offline result means

`test inputs`, `lint`, `coverage` and the other offline checks read your source in Go.
They answer one question: **does this validation accept or reject this value?** They do
not answer whether the whole module plans.

## What one case covers

TFTest looks at the variable that the case tests and at the variables under `given`. It
evaluates their rules and error messages, and everything those read: locals, other
variables, and the rules of those other variables.

It does **not** judge the rest of the module. A plan checks every variable, so a case can
pass offline and still fail in a plan. For example:

```hcl
variable "min" {
  type = number
  validation {
    condition     = var.min > 0
    error_message = "min must be positive."
  }
}

variable "max" {
  type    = number
  default = 10
  validation {
    condition     = var.max >= var.min
    error_message = "max must be at least min."
  }
}
```

```yaml
variables:
  min:
    accept: [20]
```

The rule of `min` accepts 20, so the offline check passes. But `max` keeps its default,
10, and its own rule then fails. Terraform refuses the plan:

```console
$ tftest test inputs
PASS match min case 1 accept: as expected (variables.tf:1:1)
Summary: 1 total, 1 passed, 0 failed, 0 errors, 0 unknown

$ tftest verify
UNKNOWN engine min case 1 accept: offline accepts this value; terraform could not run it either way (variables.tf:1:1)
Summary: 1 total, 0 passed, 0 failed, 0 errors, 1 unknown
```

**Run `tftest verify` when you need the answer for the whole module.** It runs each case
in a real plan and exits 2 here. It [executes Terraform](../reference.md#terraform-execution),
so use it only on code you trust.

Then write the missing case. The rule belongs to `max`, so test `max`:

```yaml
cases:
  - {variable: max, value: 10, given: {min: 20}, expect: reject}
```

These problems do not change the result of a case that does not read them:

- another variable whose default its own rule rejects (`lint` reports it)
- another variable whose error message fails (`lint` reports it)
- a local, output, `count` or `for_each` that fails

Nor does something TFTest cannot evaluate in the rule of a variable that keeps its default,
even if the tested rule reads that variable: an unsupported function, but also a misspelled
one, or a resource that is not declared. **Run `lint` beside `test inputs`.** It reports such
a rule as `UNKNOWN`, exit 2.

Terraform also judges each rule once before it knows any value. What happens there holds for
every value:

- A rule that is false, such as `var.x == "a" && false`, rejects everything, so every `accept`
  case fails. If the rule would hold for the value itself, as in
  `try(null == (var.x > 2), true)` with `a`, the message says
  `rejected, whatever the value is`.
- A rule that fails, such as `[][0] || var.x == "a"`, stops every plan. The case is `UNKNOWN`
  with `evaluation failed, whatever the inputs are`.

Two problems stop every case, because no plan of the module can work: a reference cycle
between variables and locals, and a `var` or `local` that is not declared. Both are an
`ERROR`, also in `lint`, `inspect` and `boundaries`. TFTest looks for undeclared names in
variables, locals, outputs, resources, data sources, ephemeral resources, modules, checks,
imports and the providers in use. It can miss some:

- A cycle through the output of a child module, because TFTest does not read child modules.
- An undeclared name when TFTest sees only part of the module: one `.tf` file of several,
  standard input, or a directory with `.tofu` files.
- An undeclared name in the `id`, `identity` or `to` of an `import` block that has a
  `for_each`, in a `backend`, `cloud` or `encryption` block, in an `action` block, or in a
  provider that only an `import` uses.

## What TFTest reads

TFTest reads the `.tf` files directly in the module directory, not child modules. JSON
configuration and override files return `UNKNOWN`. It reads variables, locals, output
names, and the `count` and `for_each` of resources, data sources and modules. It does not
check resource schemas or compute output values.

Rules can use operators, conditionals, collections, `for`, locals and these functions:

```text
alltrue  anytrue   can         contains  endswith  join
keys     length    lower       regex     regexall  split
startswith  strcontains  trimspace  try  upper  values
```

## Why a result is unknown

`UNKNOWN` means that TFTest makes no claim. It is never a pass: the exit code is 2, or 1
if something else failed. The message names the cause, for example
`Undecided: function cidrhost is not supported offline`.

| Cause | What to do |
| --- | --- |
| A function that is not in the list above, even inside `can` or `try` | Check the case with `tftest test plan`. |
| A regex pattern that comes from a local or a variable | Write the pattern in the rule, or test it with Terraform. |
| A function that fails for this value, such as `length(null)` | Terraform refuses that plan. Guard the value first, for example with `var.x == null ? false : length(var.x) > 3`. |
| `contains` looks for a null, also inside `can` or `try` | Guard the value in the same way. Terraform before 1.16 and OpenTofu before 1.13 refuse the null, later versions accept it. |
| A case with a `message`, when several rules reject the value and you ask for `--older-engines` | Test a value that only one rule rejects. OpenTofu prints only the first message, Terraform prints them all. Without the flag, TFTest answers as Terraform does. |
| An error message that shows a `sensitive` or `ephemeral` variable, when the value is rejected | Remove the variable from the message. Terraform refuses to print it. |
| A character that Unicode versions treat differently, in `upper`, `lower`, `length`, a regex class or a comparison. Inside `can`, `try` or a conditional, also when the answer may not need it | Use another character in the case. Engines can disagree about this one. |
| Two objects or maps are compared before all their values are known | Compare the attributes one by one. Terraform itself can answer either way. |
| A number in the module, one that a rule calculates and uses again, or a text that a rule uses as a number, outside 1e-1000 to 1e1000 or longer than 10,000 characters | Use a number inside those limits. |
| An older engine, if you ask for one | See the next section. |

A malformed pattern is an `ERROR`, not a rejection, also inside `can`.

## Null guards and older engines

`var.x == null || length(var.x) > 3` is a common rule. With a null value, Terraform
1.12 and later accept it. Terraform 1.10 and 1.11 and OpenTofu 1.9 evaluate both sides
of `||` and refuse the plan. `&&` differs in the same way.

TFTest follows the current engines: Terraform 1.12 and later, OpenTofu 1.10 and
later. It has been compared with Terraform 1.14.6 and 1.17.3 and with OpenTofu 1.9.1 and
1.13.13.

If callers still run older versions, add `--older-engines` to any offline check that
evaluates rules. A result that would differ there becomes `UNKNOWN` and says why. This
form of the rule works on all versions:

```hcl
condition = var.x == null ? true : length(var.x) > 3
```
