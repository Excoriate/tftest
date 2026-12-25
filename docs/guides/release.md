# Before you release a module

Look for calls that the new version breaks, and find out which inputs a caller must know
at plan.

## Check a release

```bash
tftest release examples/names --against examples/tighter
```

`release` compares inputs, rules and output names. It also searches for a call that one
version accepts and the other does not. If `OLD_DIR/tftest.yaml` exists, its cases are
tried as whole calls against each input whose declaration or rules changed. An input
that a case leaves out keeps the default of each version. A changed default is also listed
as `UNKNOWN`. A suite that is there but cannot be read is an error.

- **`FAIL`:** a break, such as a removed variable, a new required input, a type that no
  longer converts, or a rule that rejects a call the old version accepts. The report
  names no value. Add `--cases` to print the calls as suite YAML.
- **`UNKNOWN`:** a change that the search could not settle. This includes a message that
  now shows an input which may be null or a list, a changed default, a changed `sensitive` setting, an input that became `ephemeral`, and most
  loosened rules. A local, output, `count` or `for_each` that engines may treat
  differently is listed as well.
- **`PASS no_break`:** nothing was found. That is **not** proof of compatibility.
  Resources and output values are not compared, and a new local or output that uses an
  unsupported function is not listed.

`compare` replays only the cases you wrote. Use it to keep promises that you already have
in a suite.

## Values known only after apply

A caller can pass a value that does not exist yet, such as the ID of a new resource.
`tftest computed` makes each part of your accepted cases unknown in turn and says what
that does to every rule, `count` and `for_each` that reads the input.

| Answer | Meaning | Status |
| --- | --- | --- |
| `plan` | Plan settles it anyway. For `count` and `for_each`, the value may be computed. | `PASS` |
| `can-wait` | Plan can pass and leave the rule until apply. | `PASS` |
| `must-be-known` | Plan fails, because `count` or `for_each` needs the value. | `PASS` |
| `engine-dependent` | Engines before Terraform 1.12 and OpenTofu 1.10 answer in another way than later ones. The message says which one waits or fails, if that is known. The caller's value can decide this too. | `PASS`; `UNKNOWN` with `--older-engines` |
| `undecided` | TFTest makes no claim, or the caller's value decides. | `UNKNOWN` |

`PASS` means that the question has an answer. It does not mean that the answer suits
you, so read the code or the message.

"The caller's value decides" means that plan can already know something about an unknown
value: that it is not null, how it starts (`"app-${id}"`), or a range for a number or
length. `count = var.id == null ? 0 : 1` works with one caller and fails with another.

- Every answer holds for the accepted cases in your suite. Another value of a second
  variable can change it. An input without an accepted case is `UNKNOWN`.
- A `count` or `for_each` that compares a length with a very large number, from 65,536
  characters or 1,024 items, can be `undecided`: TFTest does not build values that long.
- The answer covers the rule's error message too, also for an input that only the message
  reads. A function there that TFTest does not
  support makes it `undecided`.
- `precondition`, `postcondition`, `check` and `dynamic` blocks are not analyzed, nor
  is a value that reaches a `count` through another resource.
