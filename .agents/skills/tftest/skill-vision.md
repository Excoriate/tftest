# What a TFTest answer will let a caller decide

An agent working in a Terraform project will be able to answer a narrow
question: does this source still accept the inputs its callers rely on, and
how would we notice if it stopped? The useful result will be a decision about
specific evidence, not the fact that a command completed. A reviewer will
know which contract was checked, which cases need attention and what to do
next. When the evidence does not justify a decision, the agent will say
exactly what is missing. A complete list of commands will never take priority
over that distinction.

A developer will be able to supply a directory, a separate suite, a candidate
revision or a failing check. They will not need to know TFTest’s word for the
question. Another agent reviewing a pull request will be able to pass along
the same context, the intended behavior and the limits on execution. It will
get back a result it can cite without forwarding a private report. The choice
of check will follow the claim the caller wants to make, rather than a fixed
sequence of increasingly expensive tests.

## When coverage is green

Imagine a module requiring lowercase names of three through eight characters.
The suite accepts a four-character name. It rejects a short lowercase name
and a long-enough uppercase name. Every example can behave as expected.
Both rules can have a positive witness and an isolated negative witness. An
answer that says “all rules covered, safe to merge” will still miss a breaking
change. Tightening either inclusive limit by one will not affect those cases.

The better answer will distinguish “did we see both rules work?” from “would
the suite detect this change?” When asked the second question the agent will
test the distinction. It will identify the surviving comparisons, propose
accepted names at the two limits and explain why the other rule must still
pass. An uppercase name at the lower limit would confound the check. The
agent will distinguish an observed result from a suggested follow-up. If
given read-only access it will leave the suite unchanged. When the developer
chooses to strengthen the suite, they will know which result ought to change
and which ought to stay green.

A surviving comparison will not by itself prove a defect in the module.
Another rule might make the change unobservable. The answer will point to
a discriminating input or explain what prevents one, not prescribe edits
until every possible change appears caught. A single passing sample will
not become a promise about every value in the input domain.

## When a rejection looks convincing

Suppose a validation wraps a regex call in `can`. A developer asks whether
a rejected name proves that the validation protects them. A malformed pattern
can fail even for a good name. Counting it as a successful negative case
would reward a module that rejects every caller. The agent will separate an
invalid literal from a legitimate non-match. It will point the developer to
the source error before asking them to change a test expectation.

Now suppose the expression obtains the pattern from a local. The offline
checker may not be able to establish what Terraform would do. The answer
will distinguish this limit from a syntax error and from a failed
expectation. It will preserve the inconclusive result, even if a test report
presents it as a skip. Where another case has a definite failure, it will
report both, not let the aggregate exit status erase the unknown. The reader
will know which claim still needs evidence without being told to trust the
module or launch a plan.

## When two directories disagree

A suite under a test directory can refer to an older module somewhere else.
A candidate directory may have no suite at all. The agent will identify
the baseline selected by the suite and the candidate selected by the caller.
It will not silently replay each version’s own tests and interpret two green
results as compatibility. A passing baseline followed by a changed case on
the candidate will tell a reviewer which prior expectation no longer holds.
An already failing baseline will leave the change unattributed. The agent
will not correct an inconvenient expectation merely to make the comparison
run.

The reviewer will be able to find a case without seeing its value. A variable
and an ordinal in the accept or reject sequence will often be more useful
than a source location alone. The declaration may span multiple rules, and
a source position will not necessarily identify the precise failing function.
An answer that quotes real credentials or reveals a validation message to
make the example easier to recognize will have failed the task.

## Where the answer will stop

The unit of analysis will be a variable contract in one module, with a second
source tree only when the question asks about a change. Other inputs can
affect the result through their defaults. These checks will not certify
provider behavior, resource changes, state, or an entire API. A user who
only has source will still be able to learn what is declared and whether
a constant pattern is valid. Without independent expectations the agent
will not invent the caller’s policy from the expression under test.

The ordinary path will work without Terraform, credentials, a cloud account
or newly created infrastructure. An agent will surface a missing executable
or an ambiguous target instead of installing software, scanning unrelated
directories or widening the task. Native tests, the Go SDK and hosted
automation will have their own entry points. A request to apply a module
will not be reinterpreted as permission to execute a test suite. Conversely,
if an offline check cannot resolve a question, the agent will still return
the bounded evidence already obtained and a specific next decision for the
caller. That will be a useful outcome even when the decision is “not proven.”
