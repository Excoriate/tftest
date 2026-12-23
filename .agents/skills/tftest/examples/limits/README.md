# Would these tests catch tighter limits?

**Only the stronger suite detects both simulated edge changes and the
candidate's tighter minimum.** I used TFTest v0.1.0 at
the TFTest repository root. Both suites target the same lowercase name with
inclusive length limits of 3 and 8.

| Offline command | Exit | Observation |
| --- | ---: | --- |
| `tftest test inputs --suite examples/weak.yaml` | 0 | All 3 expectations match. |
| `tftest coverage --suite examples/weak.yaml` | 0 | Both validations have positive and isolated negative witnesses. |
| `tftest mutate --suite examples/weak.yaml` | 1 | Removing either rule is detected, but both comparison changes survive. |
| `tftest test inputs examples/names` | 0 | All 5 baseline expectations match. |
| `tftest mutate examples/names` | 0 | All 4 edits are detected. |
| `tftest compare --suite examples/weak.yaml --against examples/tighter` | 0 | All 3 cases still match. This suite misses the regression. |
| `tftest compare examples/names --against examples/tighter` | 1 | `FAIL changed` on `name case 1 accept`; the other 4 still match. |

## Expected finding

The candidate raises the minimum length to 4 and leaves the maximum at 8.
It also changes the default; these explicit cases don't test that change.
The weak suite lacks accepted examples at both limits. Add an accepted
lowercase string of each exact length, then rerun the inputs and mutation
checks. There is no need to change the module or run Terraform.
