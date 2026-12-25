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
expect 0
# The checks below need a CLI that is newer than v0.1.1.
case $("$tool" version) in 'tftest v0.0.'* | 'tftest v0.1.0' | 'tftest v0.1.1') exit 0 ;; esac
expect 0 help test inputs
expect 0 lint examples/names --format pretty --color never
expect 1 lint examples/broken --format pretty --color always
expect 1 lnit examples/names
expect 1 lint examples/names --fromat json
expect 0 completion bash
expect 0 completion zsh
expect 0 completion fish
expect 0 test inputs --suite - < <(sed 's|^module: .*|module: examples/names|' examples/messages.yaml)
expect 0 report < <("$tool" lint examples/names --format json)
expect 1 report --format sarif < <("$tool" lint examples/broken --format json)
expect 2 report < <("$tool" lint examples/unknown --format json)
expect 1 report < /dev/null
expect 1 lint examples/...
expect 2 test inputs examples/... --format json
expect 0 coverage examples/names/...
expect 2 mutate examples/broken/...
expect 1 inspect examples/...
known=$(mktemp -d)
trap 'rm -r "$known"' EXIT
expect 1 mutate --suite examples/weak.yaml --baseline "$known/baseline.json"
expect 1 mutate --suite examples/weak.yaml --write-baseline "$known/baseline.json"
expect 0 mutate --suite examples/weak.yaml --baseline "$known/baseline.json"
expect 1 coverage --suite examples/incomplete.yaml --baseline "$known/baseline.json"
mkdir -p "$known/m/idle"
cp -R examples/names "$known/m/names"
chmod -R u+w "$known/m/names" # the Go module cache is read-only
cat examples/bad-default/variables.tf > "$known/m/names/size.tf"
expect 1 lint "$known/m/..." --write-baseline "$known/lint.json"
expect 0 lint "$known/m/..." --baseline "$known/lint.json"
printf 'output "x" {\n  value = 1\n}\n' > "$known/m/idle/main.tf"
expect 0 lint "$known/m/..." --baseline "$known/lint.json" --format json
expect 2 lint "$known/m/idle/..."
sed 's/default = 0/default = -1/' examples/bad-default/variables.tf > "$known/m/names/size.tf"
expect 1 lint "$known/m/..." --baseline "$known/lint.json"
expect 1 mutate examples/names --thorough
expect 0 suggest --suite examples/weak.yaml
expect 1 suggest examples/broken
expect 0 init examples/names
expect 2 init examples/unknown
expect 0 computed examples/catalog
expect 0 test inputs examples/service
expect 0 mutate examples/service
expect 0 computed examples/service
expect 1 release examples/names --against examples/tighter
expect 0 release examples/names --against examples/names --format junit
expect 2 release examples/names --against examples/tighter --cases
"$tool" generate examples/names > "$known/names.tftest.hcl"
expect 0 import "$known/names.tftest.hcl" --module examples/names
expect 1 import examples/README.md
expect 1 tui examples/names < /dev/null
expect 1 tui examples/...
mkdir "$known/older"
cat > "$known/older/main.tf" <<'EOF'
variable "name" {
  type    = string
  default = null
  validation {
    condition     = var.name == null || length(var.name) > 3
    error_message = "Use more than 3 characters."
  }
}
EOF
expect 0 lint "$known/older"
expect 2 lint "$known/older" --older-engines
expect 0 lint examples/names --older-engines
expect 1 inspect examples/names --older-engines
expect 1 tui examples/names --older-engines < /dev/null
mkdir "$known/runs"
cat > "$known/runs/main.tf" <<'EOF'
variable "x" {
  type = number
  validation {
    condition     = var.x > var.y
    error_message = "x must be above y."
  }
}
variable "y" {
  type = number
}
EOF
cat > "$known/runs/a.tftest.hcl" <<'EOF'
variables { x = 1 }
run "a" {
  command = plan
  variables { y = 0 }
}
run "b" {
  command = plan
  variables { y = 2 }
}
EOF
"$tool" import "$known/runs/a.tftest.hcl" > "$known/runs/tftest.yaml"
expect 1 test inputs "$known/runs"
mkdir "$known/runs/torn"
echo 'variable {' > "$known/runs/torn/main.tf"
expect 1 coverage "$known/runs/torn/..."
printf 'module: %s\nvariables:\n  name:\n    accept: [dev]\n' "$PWD/examples/names" > "$known/runs/torn/tftest.yaml"
expect 0 test inputs "$known/runs/torn"
expect 1 test inputs "$known/runs/torn/..."
