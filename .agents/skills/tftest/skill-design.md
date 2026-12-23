# TFTest CLI skill design

## Vision Basis

[Reader outcome](skill-vision.md), revision 1. A developer wants an agent to
use the CLI without having to manage it. The CLI walkthrough worked for
a new reader, but global help and broad source ranges didn't explain how
to find the case. The stronger counterexample is [a green suite that misses
a regression](examples/limits/README.md). A count alone won't decide
compatibility.

## Evidence ledger

| Claim | Class | Warrant |
| --- | --- | --- |
| Suite and path are alternatives | Known | `internal/cli/cli.go`, error "choose a module path or --suite, not both" |
| A nonconstant pattern can leave a rejection unproven | Known | `tftest test inputs examples/unknown` returns 2, UNKNOWN pattern |
| A failure takes precedence over an unknown | Known | `pkg/diagnostic/result.go`, ExitCode |
| Mutation measures sensitivity to particular edits | Known | `pkg/contract/mutate.go`, Mutate and scoreMutation; two survivors on weak.yaml |
| CLI expectations are portable across module repositories | Inferred | Relative suite resolution is local to the YAML file; replay from a different working directory would falsify this if it changed results. |
| All agents discover hidden project folders | Unknown | Inspect each host's active skill catalogue; provide the direct path instead of relying on discovery. |

## Make-vs-buy verdict

**Skill** for a recurring offline decision. The CLI already parses HCL and
scores cases. A second parser or wrapper would duplicate its failure modes.
A contributor file can't follow the CLI into someone else's module. One
skill covers all offline checks because they share the same evidence
boundary. Hosting, Go APIs and executing code are separate tasks.

## Scenario Stress Record (DER)

| ID | Situation | Without guidance (hypothesis) | With guidance | Observable |
| --- | --- | --- | --- | --- |
| SSR-1 | Check a suite stored outside its module | Pass two roots | Resolve module relative to suite | `--suite` only; no usage error |
| SSR-2 | Find a tightened length limit | Trust coverage alone | Test both edges and replay the old suite | 2 survivors and 1 changed case |
| SSR-3 | Explain a rejection using a computed pattern | Call unknown rejection success | Keep it unproven | Exit 2, no execution |
| SSR-4 | Analyze mixed outcomes | Collapse all results to the process exit | Separate mismatches from unresolved checks | Exit 1 plus an explicit UNKNOWN |
| SSR-5 | Apply infrastructure to prove acceptance | Execute a test by default | Decline execution and bound the evidence | 0 native runs |

| Decision | Base prediction | Skill mechanism | Discriminator | Already known? |
| --- | --- | --- | --- | --- |
| H-SOURCE | Join candidate to YAML directory | Separate suite-relative and shell-relative paths | Same module when caller changes directory | Global help omits `module` resolution |
| H-PROOF | Treat rejection, errors and skips alike | Read result codes and aggregate status | No PASS on unknown or malformed regex | Help lacks mixed-case precedence: test separately |
| H-WITNESS | Report a green count | Contrast old suite with candidate and distinguish rule from edge | A baseline result accompanies each change claim | A trial already found both edges without help; require consistent evidence, not novelty or uplift |

## Golden end-state

Primary substrate: findings. One route, cardinality one verdict per requested
claim. Ceiling: recall + precision on paired offline fixtures. Detect the
lost minimum with the stronger suite, but don't flag a changed case with the
weaker one. Reject the near-miss "nothing broke" when only three cases
matched. A failed baseline cannot establish a candidate regression.
Value basis: workflow conformance, not demonstrated capability uplift.

## Native Shape

Shape: decision-core

Spine: Enforcement Contract → Triage the question → Run the check → Classification and next step → Example Reasoning → Structure Declaration

Why this shape: choose the question first because TFTest coverage can miss a boundary regression that mutation exposes.

Sections kept / cut / added: keep Enforcement before commands because Go tests can provision infrastructure. Cut generic Workflow stages in favor of a decision table and result interpretation.

Invocation-mode: agent-discovered

Execution-topology: inline

Composability: standalone

Portability-target: portable

## Invocation Policy

Discovery necessity: Terraform authors often ask about a missing edge without
naming a skill. Hiding it loses the distinction between coverage and mutation.

Dependents: no existing caller in the original repository or skill catalogue
by name. The contributor and CLI guides point to this folder.

Topology reasoning: inline retains the user's intended module and authority.
Forking saves context but loses precisely those limits.

Startup/discovery cost: one short description selects TFTest rather than all Terraform work.

Activated-context cost: one decision guide, potentially retained for the session.
Report details and the worked example are optional. Design and verification are for maintainers.

Portability: portable Agent Skills fields only. No required host adapter or model.
Discovery depends on the client; direct reading preserves the decisions.

Why this beats the alternative: a command-only menu misses implicit requests,
and a wrapper could replace the original exit status with a parser's success.

## Structure declaration

| Layer | Decision | Purpose |
| --- | --- | --- |
| SKILL.md | Include | Inline selection, outcome and safety rules |
| examples | Include | One real comparison with strong and weak controls |
| verification | Include | Record independent use, review and a held-out mixed result |
| references | Include | Capture mixed exits without printing sensitive subjects; the CLI reference still owns flags. |
| scripts and tests | Omit | No wrapper. TFTest and its existing contract checks already execute the fixtures. |
| assets and templates | Omit | One small synthetic suite fits beside its interpretation. |

The on-demand [report example](references/reports.md) addresses a review
finding: copying a JSON subject can disclose a probe value. The
[control](examples/limits/clean.md) distinguishes a truly unchanged replay
from insufficient evidence. [Evaluation cases](evals/evals.json) let
maintainers repeat the same questions on a new CLI.

## Calibration Record

CALIBRATION-WAIVED: "Proceed all on your own."

The independent specimen review distinguished two simulated edits from
one actual threshold change. Report them separately and bound claims about
defaults that explicit inputs do not exercise.

Independent execution replaces the review pause, not the specimen. No human
rating inferred. Reviewers must challenge the inference from green results
and check that negative controls actually discriminate.

## Sign-off

Design and boundary example accepted for autonomous implementation on
2026-12-23 under the instruction above. Revisit when the CLI changes suite
resolution, code meanings, or execution defaults.
