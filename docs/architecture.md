# How TFTest checks a Terraform module

A plan can show which value Terraform received. To find out whether a
validation would reject the **wrong** value, you also need to read the
rule and try examples against it. TFTest keeps those two jobs separate.
The offline path stops in Go. Only an explicit execution request runs
Terraform or a Go test.

```mermaid
flowchart TD
    Entry["tftest CLI or Go caller"]
    Entry -->|offline checks| Check["pkg/contract<br/>HCL and cty"]
    Entry -->|generate or test plan| Gen["native.Generate<br/>Suite to plan-only HCL"]
    Entry -->|test go| Runner["native.GoTest<br/>One trusted Go test"]
    Check -->|evaluate source and cases| D["diagnostic.Result"]
    Gen -->|generate| File["HCL with case values"]
    Gen -->|test plan| TF["native.Plan<br/>Terraform init and test"]
    TF --> D
    Runner -->|test events| D
    Runner -->|scenario tests| TT["pkg/scenario<br/>Terratest v2"]
    D --> R["report.Write<br/>Text, JSON, JUnit, SARIF"]
    D --> Exit["diagnostic.ExitCode"]
    classDef offline fill:#d8fff1,stroke:#167565,color:#102a31
    classDef execution fill:#ede8ff,stroke:#694cc9,color:#201b41
    class Check,Gen,File offline
    class Runner,TT,TF execution
```

Green boxes run offline. Violet boxes execute external code. The CLI parses a suite with
`contract.ParseSuite` before passing its cases to either evaluation or native
generation. The Go adapter reports the test process's result, not a second
interpretation of Terratest's plan. Existing scenario tests can keep calling
Terratest through TFTest without using the CLI.

## Trace one rejected name

Run `tftest test inputs examples/names`. The fifth example is `ABC`. The suite
expects a rejection. The variable has two rules: length and lowercase letters.

```mermaid
sequenceDiagram
    participant CLI
    participant Loader
    participant Evaluator
    participant Reporter
    CLI->>Loader: Read the suite and module
    Loader-->>CLI: Five cases and two rules
    CLI->>Evaluator: Check case 5 expecting rejection
    Evaluator->>Evaluator: Validate the constant regex before calling can
    Evaluator->>Evaluator: Length passes and lowercase check fails
    Evaluator-->>CLI: PASS because case 5 expected rejection
    CLI->>Reporter: Format the five results
    Reporter-->>CLI: Report written with five passes
```

1. [The loader](../pkg/contract/load.go) keeps source ranges and HCL
   expressions. The [suite decoder](../pkg/contract/suite.go) gives the
   case a typed value and an independent expectation.
2. [Patterns](../pkg/contract/patterns.go) visits calls inside the condition.
   It asks cty what type the regex would return. A malformed pattern fails
   here. A dynamic pattern is unknown. Neither reaches the acceptance check.
3. [Evaluate](../pkg/contract/eval.go) converts the value, resolves relevant
   locals and evaluates both rules. Three letters satisfy the length rule.
   The valid regex doesn't match uppercase letters, so `can` returns false.
   The rule rejects the value, just as the caller expected.
4. [Coverage](../pkg/contract/coverage.go) can use this case as evidence for
   the lowercase rule because the length rule passed. With `XY`, both rules
   fail. That still satisfies a rejection case but isolates neither rule.
5. [Mutate](../pkg/contract/mutate.go) can disable the lowercase rule in a
   copy. Now `ABC` passes the only remaining constraint. The expectation
   fails, proving that this case detects the missing rule.

The [reporter](../pkg/report/report.go) receives outcomes and source locations,
not the raw case objects. It doesn't need to parse terminal output to produce
machine-readable reports.

## Use the Go API

Run `go run ./examples/sdk` from the repository root. The [complete program](../examples/sdk/main.go)
constructs its cases in Go. It checks loading diagnostics **before** using
the module, writes a report and returns the same exit status as the CLI.

| Task | API and caller responsibility |
| --- | --- |
| Read declarations | `contract.Load(path)` or `contract.Parse(filename, bytes)` returns a module **and issues**. Stop on issues; the module may be partial. A clean load returns no issues, not a passing test result. |
| Read a suite | `contract.ParseSuite(bytes)` returns a `Suite`. The SDK does not know the file's directory. Resolve `Suite.Module` relative to the YAML file yourself. |
| Inspect or lint | `contract.Inspect(m)`, `contract.Patterns(variable)`, `contract.Lint(m)`. The parsed model includes defaults and expressions; avoid logging it. |
| Exercise inputs | `contract.TestInputs(m, suite)` or `contract.Evaluate(m, case)`. A single evaluation also returns rule truth values when known. |
| Explore | `contract.Boundaries(m)` and `contract.CheckProperty(m, property)`. Set `Variable`, `Min`, `Max`, `Count` and `Seed` explicitly. CLI defaults do not populate Go structs. |
| Check test strength | `contract.Coverage(m, suite)`, `contract.Mutate(m, suite)` and `contract.Compare(base, candidate, suite)`. Use a module from the loader for mutation; it retains the original condition text. |
| Generate or execute | [native.Generate(suite), native.Plan(ctx, dir, suite)](../pkg/native/native.go) and [native.GoTest(ctx, dir, name)](../pkg/native/go.go). The caller owns the context and timeout. |
| Deliver results | `report.Write(writer, format, results)` returns an I/O or format error. Check it before calling [diagnostic.ExitCode(results)](../pkg/diagnostic/result.go). |

For plan assertions such as expected resource changes, use the existing
[scenario stages](../pkg/scenario/stage.go). For example,
`PlanWithSpecificVariableValueToExpect` checks a variable in the resulting
plan. It does not inspect the validation's source or prove that other inputs
would fail. See the [Terratest v2 migration](../README.md#migrating-to-terratest-v2)
and [execution limits](reference.md#terraform-execution).
