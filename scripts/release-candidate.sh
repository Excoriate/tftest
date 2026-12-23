#!/usr/bin/env bash
# Read-only GitHub preflight for the single root component managed by release-please.
set -euo pipefail
api="repos/$GITHUB_REPOSITORY"

require_ci() {
  gh api --paginate --slurp "$api/actions/runs/$1/jobs" |
    jq -e --arg sha "$2" 'any(.[].jobs[]; .head_sha == $sha and .name == "CI required" and .conclusion == "success")' >/dev/null ||
    { echo "Missing successful CI required for $2" >&2; exit 1; }
}

require_ci "$CI_RUN" "$TESTED"
# release-please publishes merged PRs with its pending label, which may predate this push.
pending=$(gh api --paginate --slurp "$api/pulls?state=closed&base=$BRANCH&per_page=100" |
  jq -r '[.[][] | select(.merged_at and any(.labels[]; .name == "autorelease: pending"))] |
    if length == 0 then empty
    elif length == 1 and .[0].user.login == "github-actions[bot]" then .[0].merge_commit_sha
    else error("Expected one pending release-please merge") end')

if [[ -n "$pending" ]]; then
  [[ "$pending" =~ ^[0-9a-f]{40}$ ]]
  if [[ "$pending" != "$TESTED" ]]; then
    gh api "$api/compare/$pending...$TESTED" | jq -e '.status == "ahead"' >/dev/null
    run=$(gh api "$api/actions/workflows/ci.yml/runs?event=push&branch=$BRANCH&head_sha=$pending&per_page=1" |
      jq -er '.workflow_runs[0] | select(.conclusion == "success") | .id')
    require_ci "$run" "$pending"
  fi
  tag=$(gh api "$api/contents/.release-please-manifest.json?ref=$pending" --jq .content |
    base64 --decode | jq -er '"v" + .["."]')
  semver='^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$'
  [[ "$tag" =~ $semver ]]
  gh api "$api/git/matching-refs/tags/$tag" |
    jq -e --arg ref "refs/tags/$tag" 'all(.[]; .ref != $ref)' >/dev/null
  echo "Verified release candidate $tag at $pending"
fi
test "$(gh api "$api/commits/$BRANCH" --jq .sha)" = "$TESTED"
echo "candidate=$pending" >> "$GITHUB_OUTPUT"
