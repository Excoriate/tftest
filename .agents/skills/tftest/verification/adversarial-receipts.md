# Independent review · TFTest v0.1.0

| Challenge | Decision | Evidence after revision |
| --- | --- | --- |
| Two simulated changes mistaken for two real regressions | RESOLVE | The [example](../examples/limits/README.md) separates the suites and shows the stronger baseline. Only one accepted case changes. |
| A property subject can contain a value | RESOLVE | Sample 4 with seed 7 exposes a value in the raw subject. The [report example](../references/reports.md) displayed counts only and preserved the original exit. |
| A green comparison can hide a change of rejecting rule | RESOLVE | Independent replay had 4/4 coverage on each revision. With only one reject and a positive control, the second rule lost its isolated witness. The skill no longer infers attribution from coverage. |
| Automatic discovery on every host | REBUT | Tested project discovery in Pi Roam only. The direct instruction path is available on other clients. |

Reviewers used the installed CLI, synthetic cases and read-only checks.
These tests do not establish native Terraform behavior or model-independent
performance.
