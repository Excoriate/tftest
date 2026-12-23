#!/usr/bin/env bash
# Run from the repository root. No Terraform executable or provider required.
set -euo pipefail
tool=${1:-tftest}
expect() {
  local expected=$1 status=0
  shift
  "$tool" "$@" || status=$?
  if [[ "$status" != "$expected" ]]; then
    echo "$*: got $status, expected $expected" >&2
    exit 1
  fi
}
expect 0 inspect examples/names
expect 0 inspect examples/catalog
expect 0 lint examples/names
expect 1 lint examples/broken
expect 1 lint examples/bad-default
expect 2 test inputs examples/unknown
expect 2 lint examples/unknown
expect 0 test inputs examples/names
expect 0 test inputs examples/catalog --format json
expect 0 test inputs --suite examples/messages.yaml
expect 1 test inputs --suite examples/wrong.yaml
expect 0 boundaries examples/names
expect 0 property examples/names --var name --min 3 --max 8 --count 1000 --seed 7
expect 1 property examples/names --var name --min 2 --max 8 --count 1000 --seed 7
expect 0 property examples/catalog --var replicas --min 1 --max 5 --seed 7
expect 0 test inputs --suite examples/weak.yaml
expect 0 coverage --suite examples/weak.yaml
expect 1 lint examples/broken --format sarif
expect 0 coverage examples/names --format junit
expect 1 coverage --suite examples/incomplete.yaml
expect 0 mutate examples/names
expect 1 mutate --suite examples/weak.yaml
expect 1 compare examples/names --against examples/tighter --format sarif
expect 0 generate examples/names
