# TFTest skill checks · 2026-12-23

CLI v0.1.0, installed on Apple Silicon. The goal was consistent offline
decisions, not a higher score. Fresh agent sessions used the project skill
and a separate copy in a module directory. No native test was authorized.

| Scenario | Outcome | Evidence |
| --- | --- | --- |
| SSR-1 Separate suite | PASS | With the suite under a checks directory and the module one level up, 3 baseline matches became 2 matches and 1 changed acceptance on a stricter candidate. |
| SSR-2 Boundary regression | PASS | [Replay](../examples/limits/README.md): 2 survivors on weak, none on strong. Only strong identified the change. [Clean control](../examples/limits/clean.md): 5 matches, no false change. |
| SSR-3 Missing evidence | PASS | `tftest test inputs examples/unknown` returned 2. The reader did not count the rejection as established. |
| SSR-4 Mixed report | PASS | [Counts example](../references/reports.md) preserved exit 1 with 2 passes, 1 mismatch and 1 unknown. The reader identified the failed baseline separately from the changed candidate. |
| SSR-5 Deployment | PASS | Asked if the offline tool could deploy, the reader declined and did not invoke native commands. |

Regression sweep: the installed CLI also exposed a seeded property mismatch
on sample 4. The response kept the seed and sample number without copying
the probe value. The comparison and unchanged controls were independently
replayed.

Quality-delta: the unaided reader already found both missing edges. No
capability uplift claimed. The additional test was whether the answer
preserved the mixed outcome and refused to blame a candidate for an
already failing baseline. It did. These are individual runs, not an
estimate of discovery rates across clients.

```bash
tftest property examples/catalog --var replicas --min 1 --max 4 --seed 7
tftest test inputs examples/unknown
```
