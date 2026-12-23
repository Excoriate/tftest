#!/usr/bin/env bash
# No argument: test the checkout. With a tag: depend only on public Go modules.
set -euo pipefail

root=$PWD
checks=$root/examples/check.sh
module=github.com/Excoriate/tftest
work=$(mktemp -d)
trap 'rm -rf -- "$work"' EXIT
export GOWORK=off
tag=${1-}

# Copy fenced source, not commands, from the reader's guides.
snippet() {
  awk -v fence='```'"$2" '
    $0 == fence { copying=1; next }
    copying && /^```$/ { exit }
    copying { print }
  ' "$root/$1"
}

cd "$work"
go mod init example.com/my-contract-tests
if [[ $# == 0 ]]; then
  cli=$root/bin/tftest
  go mod edit -replace="$module=$root"
else
  semver='^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$'
  [[ $# == 1 && "$tag" =~ $semver ]] || { echo "Expected a stable tag such as v0.1.0" >&2; exit 2; }
  export GOPROXY=https://proxy.golang.org GOSUMDB=sum.golang.org GOPRIVATE='' GONOPROXY=none GONOSUMDB=none
  export GOBIN="$work/bin"
  # A release can be visible on GitHub before its tag reaches the proxy.
  for delay in 0 10 20 40 60; do
    sleep "$delay"
    if go mod download "$module@$tag"; then break; fi
  done
  go get "$module/pkg/contract@$tag"
  go get "$module/pkg/scenario@$tag"
  [[ "$(go list -m -f '{{.Version}} {{if .Replace}}replaced{{else}}published{{end}}' "$module")" == "$tag published" ]]
  # Use the versioned guides and fixtures even when main has moved on.
  root=$(go list -m -f '{{.Dir}}' "$module")
  test -n "$root"
  go install "$module/cmd/tftest@$tag"
  cli=$GOBIN/tftest
  [[ "$("$cli" version)" == "tftest $tag" ]]
fi

snippet docs/go.md go > contract_test.go
mkdir scenario
snippet README.md go > scenario/replicas_test.go
go test -mod=mod -count=1 -v ./... > results.log || { cat results.log; exit 1; }
grep -F -- '--- PASS: TestNameValidation ' results.log
grep -F -- '--- PASS: TestReplicas ' results.log
sed 's/reject: \["ab"\]/reject: ["abc"]/' contract_test.go > wrong.go.tmp
mv wrong.go.tmp contract_test.go
if go test -mod=readonly -count=1 -run '^TestNameValidation$' . > negative.log 2>&1; then
  echo 'The wrong rejection passed' >&2
  exit 1
fi
grep -Fq 'name case 2 reject' negative.log
sed 's/"replicas": 3/"replicas": 2/' scenario/replicas_test.go > wrong.go.tmp
mv wrong.go.tmp scenario/replicas_test.go
if go test -mod=readonly -count=1 ./scenario > negative.log 2>&1; then
  echo 'The wrong replica count passed' >&2
  exit 1
fi
grep -Fq 'replicas = 2, want 3' negative.log

# Older tags predate the installer. Compare the embedded files with the same
# checkout or proxy module that supplied the CLI, not a local replacement.
if [[ "$tag" != v0.1.0 && "$tag" != v0.0.* ]]; then
  skill=.agents/skills/tftest
  "$cli" skills install --dry-run
  test ! -e .agents
  "$cli" skills install
  for file in SKILL.md references/reports.md examples/limits/{README,clean}.md; do
    cmp "$root/$skill/$file" "$skill/$file"
  done
  "$cli" skills install | grep -F 'Already installed'
fi

snippet docs/cli.md hcl > variables.tf
snippet docs/cli.md yaml > tftest.yaml
[[ $# != 0 || "$("$cli" version)" == 'tftest dev' ]]
"$cli" inspect | grep -F 'required; validations: 2'
"$cli" lint | grep -F 'Valid regex pattern'
"$cli" test inputs | grep -F '4 passed'
"$cli" coverage | grep -F '4 passed'
"$cli" mutate | grep -F '3 passed'
sed 's/abc, demo/demo/' tftest.yaml > weak.yaml
code=0
"$cli" mutate --suite weak.yaml > mutation.log || code=$?
[[ $code == 1 ]]
grep -F 'survived' mutation.log
sed 's/"\^\[a-z\]+\$"/"["/' variables.tf > broken.tf.tmp
mv broken.tf.tmp variables.tf
code=0
"$cli" lint > lint.log || code=$?
[[ $code == 1 ]]
grep -F 'missing closing ]' lint.log
cd "$root"
if [[ $# != 0 ]]; then
  bash "$checks" "$cli"
fi
