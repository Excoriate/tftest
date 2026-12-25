#!/usr/bin/env bash
# Run the composite action's Bash step from a different, deliberately broken Go workspace.
set -euo pipefail

export GITHUB_ACTION_PATH="$PWD"
tmp=$(mktemp -d)
trap 'rm -rf -- "$tmp"' EXIT
export RUNNER_TEMP="$tmp/runner temp" GITHUB_OUTPUT="$tmp/outputs" GITHUB_PATH="$tmp/paths"
export TFTEST_REF=v0.1.0 TFTEST_COMMAND='test inputs' TFTEST_FORMAT=json TFTEST_PATH='' TFTEST_SUITE=''
mkdir -p "$RUNNER_TEMP" "$tmp/caller"
cd "$tmp/caller"
echo 'not a workspace' > go.work
export GOFLAGS=-not-a-go-flag GOWORK="$PWD/go.work"
fixture='-name with spaces'
cp -R "$GITHUB_ACTION_PATH/examples/names" "./$fixture"
run() {
  : > "$GITHUB_OUTPUT"
  local code=0
  bash "$GITHUB_ACTION_PATH/scripts/action.sh" > "$tmp/log" 2>&1 || code=$?
  [[ $code == "$1" ]] || { cat "$tmp/log"; exit 1; }
  grep -Fx "exit-code=$1" "$GITHUB_OUTPUT"
  report=$(sed -n 's/^report=//p' "$GITHUB_OUTPUT")
}

TFTEST_PATH=$fixture
run 0
jq -e '.counts.pass == 5' "$report"
first=$report
TFTEST_PATH=''
TFTEST_SUITE="$GITHUB_ACTION_PATH/examples/wrong.yaml"
run 1
jq -e '.counts.fail == 1' "$report"
if grep -Fq 'name case 1' "$tmp/log"; then
  echo 'Unexpected JSON diagnostic in the workflow log' >&2
  exit 1
fi
TFTEST_FORMAT=text
run 1
grep -Fq 'FAIL mismatch name case 1' "$tmp/log"
TFTEST_FORMAT=json
jq -e '.counts.pass == 5' "$first"
TFTEST_COMMAND=lint
run 1
test -z "$report"
TFTEST_SUITE=''
TFTEST_PATH="$GITHUB_ACTION_PATH/examples/unknown"
run 2
jq -e '.counts.unknown == 1' "$report"
TFTEST_PATH="$GITHUB_ACTION_PATH/examples/..."
TFTEST_COMMAND='test inputs'
run 2
if grep -Fq 'examples/' "$tmp/log"; then
  echo 'A module path in the workflow log, although the format is json' >&2
  exit 1
fi
TFTEST_COMMAND=inspect
TFTEST_PATH='private/...'
run 1
if grep -Fq 'private' "$tmp/log"; then
  echo 'A path in the workflow log without a report, although the format is json' >&2
  exit 1
fi
TFTEST_FORMAT=text
run 1
grep -Fq 'inspect takes one module' "$tmp/log"
TFTEST_FORMAT=json
TFTEST_COMMAND='test go'
run 1
test -z "$report"
TFTEST_COMMAND=install
TFTEST_FORMAT=text
TFTEST_PATH=''
run 0
test -z "$report"
cli="$(cat "$GITHUB_PATH")/tftest"
test "$("$cli" version)" = "tftest $TFTEST_REF"
test ! -e .agents
"$cli" skills install
cmp .agents/skills/tftest/SKILL.md "$GITHUB_ACTION_PATH/.agents/skills/tftest/SKILL.md"
