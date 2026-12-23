---
description: "Read when a parser or dashboard hides a TFTest failure or unknown. Keep the original exit without publishing raw subjects."
---

# When a report looks greener than the run

A shell pipeline normally returns the last command's status. A JSON parser
can succeed on a failed check. This Bash example saves TFTest's exit first.
It uses only **counts** for display. It expects a trusted binary and a
suite at `checks/inputs.yaml`. The parentheses confine the exit to a
subshell. No report file is written.

```bash
(
  status=0
  report=$(tftest test inputs --suite checks/inputs.yaml --format json) || status=$?
  if ! printf '%s\n' "$report" | jq -se 'if length == 1 then .[0].counts | objects else false end'; then
    printf '%s\n' 'No readable TFTest counts' >&2
    if [ "$status" -eq 0 ]; then exit 1; fi
  fi
  exit "$status"
)
```

This optional example needs jq. Run without shell tracing. If jq is absent,
run TFTest directly and review its status and report locally. Don't paste
raw JSON or stderr into a shared log.

## Mixed example

A module checks a numeric minimum and a regex stored in a local. Four
cases give two matches, one incorrect acceptance expectation and one
unresolved rejection. The state of the first case printed doesn't decide
the command result.

```text
4 cases
├── 2 PASS
├── 1 FAIL mismatch       → exit 1 takes precedence
└── 1 UNKNOWN pattern     → rejection is still unproven
```

JUnit shows unknowns as skipped; SARIF uses notes. Neither display means
that the case passed. For a private diagnosis, read status and code together
with the variable name and case number. A property failure can put a probe
value in the subject itself. Share the sample number and seed, not the
whole subject. Verify the input baseline before comparing a candidate.
