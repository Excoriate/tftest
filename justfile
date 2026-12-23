set minimum-version := '1.60.0'
set default-list
set shell := ['bash', '-eu', '-o', 'pipefail', '-c']

# Verify each module like a downstream consumer, outside the local workspace.
export GOWORK := 'off'

[private]
default:
    @just --list

# Check contributor tools. Terraform is optional: needed for plans, example and tf-fmt-check.
doctor:
    just --version
    go version
    go tool compile -V
    @[[ "$(go tool compile -V)" == "compile version $(go env GOVERSION)" ]] || { echo 'Go and compiler versions differ. Check GOROOT and PATH.' >&2; exit 1; }
    @[[ "$(go env CGO_ENABLED)" == 1 ]] || { echo 'Enable cgo and install a C compiler for race tests.' >&2; exit 1; }
    golangci-lint version

# Check both modules without editing their sources or applying Terraform.
ci: fmt-check tidy-check verify-deps vet lint test build contracts docs-test

# Run the library tests, including the race detector. No cloud account needed.
test:
    go test -mod=readonly -race -count=1 ./...

# Build the standalone TFTest CLI in bin/.
cli:
    go build -buildvcs=false -mod=readonly -o bin/tftest ./cmd/tftest

# Exercise every offline example, including intentional negative controls.
contracts: cli
    bash examples/check.sh ./bin/tftest

# Test the documented Go and CLI quickstarts as external consumers.
docs-test: cli
    bash scripts/check-consumer.sh

# Install the pinned docs builder and the local diagram renderer (Python 3.15).
site-setup:
    python3 -m venv build/docs-env
    build/docs-env/bin/python -m pip install --require-hashes --only-binary=:all: -r website/requirements.txt
    mkdir -p build/diagrams
    curl -fsSL https://registry.npmjs.org/mermaid/-/mermaid-13.0.0.tgz -o build/diagrams/mermaid.tgz
    echo 'b53f1c4cf2da9c6c17fc1f09c47e5468a53df95b946bf971de53fcd675e0400f  build/diagrams/mermaid.tgz' | shasum -a 256 -c -
    tar -xzf build/diagrams/mermaid.tgz -C build/diagrams --strip-components=1 package/dist/mermaid.min.js package/LICENSE

# Build the official handbook with strict links. Run site-setup first.
site:
    build/docs-env/bin/mkdocs build --strict -f website/mkdocs.yml
    @grep -Fq 'aria-label="Search TFTest documentation"' dist/pages/tftest/index.html || { echo 'Check the search dialog override against the installed Material theme.' >&2; exit 1; }

# Preview Pages at http://127.0.0.1:8000/tftest/ (Ctrl-C to stop).
site-serve: site
    python3 -m http.server 8000 --bind 127.0.0.1 --directory dist/pages

# Verify a published version via the public Go proxy, without a local replace.
[positional-arguments]
check-release tag:
    bash scripts/check-consumer.sh "$1"

# Check formatting in the bundled Terraform examples (no init).
tf-fmt-check:
    terraform fmt -check -recursive examples
    terraform fmt -check -recursive test/data

# Run passing and deliberately wrong cases with standalone Terraform (tested on 1.17.3).
plans: cli
    ./bin/tftest test plan examples/names
    ./bin/tftest test plan examples/catalog
    @status=0; result=$(./bin/tftest test plan --suite examples/wrong.yaml) || status=$?; echo "$result"; [[ "$status" == 1 && "$result" == *"ERROR native_error case_1"* && "$result" == *"UNKNOWN native_skip case_2"* ]]

# Record the README walkthrough from fresh CLI runs (Python, librsvg and ImageMagick).
demo: cli
    python3 scripts/demo.py

# Compile the library and the example tests without running their lifecycle.
build:
    go build -mod=readonly ./...
    go -C test/examples/simple test -mod=readonly -c -o /dev/null .

# Check the library and the example test package for common Go mistakes.
vet:
    go vet -mod=readonly ./...
    go -C test/examples/simple vet -mod=readonly ./...

# Run the configured Go linters on the library.
lint:
    golangci-lint config verify
    golangci-lint run --modules-download-mode=readonly ./... ./.agents/skills

# Verify the downloaded module cache against its recorded hashes in both modules.
verify-deps:
    go mod verify
    go -C test/examples/simple mod verify

# Check dependency integrity only; this does not scan for vulnerabilities.
security: verify-deps

# Fail on unformatted Go or Just sources. Use `just fmt` to repair.
fmt-check:
    just --fmt --check
    @files="$(gofmt -l cmd internal pkg .agents/skills/embed.go examples/sdk test/examples/simple)"; if [[ -n "$files" ]]; then printf 'Run just fmt:\n%s\n' "$files" >&2; exit 1; fi

# Format Go sources and the justfile in place.
fmt:
    gofmt -w cmd internal pkg .agents/skills/embed.go examples/sdk test/examples/simple
    just --fmt

# Detect stale manifests and checksums without rewriting them.
tidy-check:
    go mod tidy -diff
    go -C test/examples/simple mod tidy -diff

# Refresh both modules and synchronize the development workspace. Review the diff.
tidy:
    go mod tidy
    go -C test/examples/simple mod tidy
    GOWORK="$PWD/go.work" go work sync

# Run one real Terraform plan in a temporary directory (downloads hashicorp/random).
example:
    #!/usr/bin/env bash
    set -euo pipefail
    command -v terraform >/dev/null || { echo 'Install Terraform to run just example.' >&2; exit 1; }
    tmp=$(mktemp -d)
    trap 'rm -rf -- "$tmp"' EXIT
    fixture="$tmp/data/tf-random"
    mkdir -p "$fixture" "$tmp/examples/simple"
    cp test/data/tf-random/*.tf test/data/tf-random/.terraform.lock.hcl "$fixture/"
    go -C test/examples/simple test -mod=readonly -c -o "$tmp/example.test" .
    cd "$tmp/examples/simple"
    unset TF_VAR_tags TF_VAR_is_enabled TF_VAR_random_length_string TF_VAR_random_special_characters TF_VAR_random_length_password
    unset TF_DATA_DIR TF_CLI_ARGS TF_CLI_ARGS_init TF_CLI_ARGS_plan TF_CLI_ARGS_show TF_WORKSPACE
    "$tmp/example.test" -test.v -test.run '^TestSpecificResourcesExpectedChanges$' -test.timeout 5m | tee "$tmp/result" | grep -v 'logger.go:.*: {'
    grep -q '^--- PASS: TestSpecificResourcesExpectedChanges ' "$tmp/result"

# Check the repository YAML, Markdown and links with pinned pre-commit hooks.
repo-check:
    pre-commit run yamllint --all-files
    pre-commit run markdownlint --all-files
    pre-commit run markdown-link-check --all-files

# Run optional local Git hooks without installing them.
precommit:
    pre-commit run --all-files

# Rebuild the square logo and GitHub social card from the banner (librsvg).
brand:
    rsvg-convert --export-id=logo --width=512 img/tftest-banner.svg --output=img/tftest-logo.png
    rsvg-convert --export-id=logo --format=svg --width=256 img/tftest-banner.svg --output=img/tftest-logo.svg
    rsvg-convert --page-width=1280 --page-height=640 --top=140 img/tftest-banner.svg --output=img/tftest-social.png

# Add Nix-packaged checks to the host Go and Just toolchain.
dev:
    env -u GOWORK nix --extra-experimental-features 'nix-command flakes' develop --no-write-lock-file

# Search the optional Nix environment by package name.
[positional-arguments]
nix-search pkg:
    nix search nixpkgs --json --extra-experimental-features nix-command --extra-experimental-features flakes -- "$1" | jq -r 'to_entries[] | "\(.value.name) - \(.value.description)"'
