#!/usr/bin/env bash
# Build the selected action revision, not the caller's checkout.
set -euo pipefail

invalid() {
  echo "TFTest: $1" >&2
  echo 'exit-code=1' >> "$GITHUB_OUTPUT"
  exit 1
}

case "$TFTEST_COMMAND" in
  'test inputs') args=(test inputs) ;;
  inspect|lint|coverage|mutate|boundaries) args=("$TFTEST_COMMAND") ;;
  install) args=() ;;
  *) invalid 'choose test inputs, inspect, lint, coverage, mutate, boundaries or install' ;;
esac
case "$TFTEST_FORMAT" in
  text|json|junit|sarif) ;;
  *) invalid 'choose text, json, junit or sarif' ;;
esac
args+=(--format "$TFTEST_FORMAT")
if [[ $TFTEST_COMMAND == install ]]; then
  [[ -z $TFTEST_PATH && -z $TFTEST_SUITE && $TFTEST_FORMAT == text ]] ||
    invalid 'install does not accept a path, suite or report format'
elif [[ -n $TFTEST_SUITE ]]; then
  [[ -z $TFTEST_PATH ]] || invalid 'choose path or suite, not both'
  case "$TFTEST_COMMAND" in
    'test inputs'|coverage|mutate) args+=(--suite "$TFTEST_SUITE") ;;
    *) invalid 'suite requires test inputs, coverage or mutate' ;;
  esac
elif [[ -n $TFTEST_PATH ]]; then
  args+=(-- "$TFTEST_PATH")
fi

work=$(mktemp -d "$RUNNER_TEMP/tftest.XXXXXXXX")
cli=$work/tftest
ldflags="-s -w"
if [[ $TFTEST_REF =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
  ldflags+=" -X github.com/Excoriate/tftest/internal/cli.Version=$TFTEST_REF"
fi
GOWORK=off GOENV=off GOFLAGS='' GOTOOLCHAIN=local CGO_ENABLED=0 \
  go -C "$GITHUB_ACTION_PATH" build -buildvcs=false -trimpath -mod=readonly \
  -ldflags "$ldflags" -o "$cli" ./cmd/tftest
echo "cli=$cli" >> "$GITHUB_OUTPUT"

if [[ $TFTEST_COMMAND == install ]]; then
  echo "$work" >> "$GITHUB_PATH"
  echo 'exit-code=0' >> "$GITHUB_OUTPUT"
  exit 0
fi

report="$work/report.$TFTEST_FORMAT"
code=0
"$cli" "${args[@]}" > "$report" || code=$?
if [[ -s "$report" ]]; then
  echo "report=$report" >> "$GITHUB_OUTPUT"
  if [[ $TFTEST_FORMAT == text ]]; then
    # A filename in a diagnostic must not turn into a runner command.
    marker="tftest-${work##*.}"
    echo "::stop-commands::$marker"
    cat "$report"
    printf '\n::%s::\n' "$marker"
  else
    echo "TFTest exited $code. Read the report step output for details."
  fi
elif [[ $code == 0 ]]; then
  echo 'TFTest: no report was produced' >&2
  code=1
fi
echo "exit-code=$code" >> "$GITHUB_OUTPUT"
exit "$code"
