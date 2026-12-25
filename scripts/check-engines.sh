#!/usr/bin/env bash
# Compare TFTest's verdicts with the Terraform and OpenTofu on PATH. The same tests
# skip in `just test` when an engine is missing; here each one must report a passing
# comparison with each engine.
set -euo pipefail

cd "$(dirname "$0")/.."
export GOWORK=off GOENV=off GOFLAGS='' # a -skip or -run from outside would drop comparisons

terraform version
tofu version

tests=(
  TestComputedInputsMatchEngines
  TestEngineAnswersMatchConsole
  TestVerdictsMatchEngines
  TestGoValuesMatchTheEngines
  TestImportAgreesWithRealEngines
  TestImportKeepsTheVerdictInRealEngines
  TestRealEnginesNeedEveryRequiredInput
  TestVerifyRealEngines
)
pattern=$(IFS='|'; echo "^(${tests[*]})\$")

log=$(mktemp)
trap 'rm -f -- "$log"' EXIT
go test -mod=readonly -count=1 -v -run "$pattern" \
  ./pkg/contract ./pkg/contracttest ./pkg/native | tee "$log"

if grep -E '^ *--- SKIP: ' "$log"; then
  echo 'An engine comparison was skipped.' >&2
  exit 1
fi
for name in "${tests[@]}"; do
  grep -q "^--- PASS: $name " "$log" || { echo "$name did not run." >&2; exit 1; }
  for engine in terraform tofu; do
    grep -Eq "^ +--- PASS: $name/([0-9]+_)?$engine " "$log" || { echo "$name did not compare with $engine." >&2; exit 1; }
  done
done
