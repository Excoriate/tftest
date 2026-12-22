#!/usr/bin/env bash
# Drive the same preflight as Release against a local, read-only GitHub fixture.
set -euo pipefail
export GITHUB_REPOSITORY=example/tftest BRANCH=main CI_RUN=2
export TESTED=bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb
export earlier=aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa
GITHUB_OUTPUT=$(mktemp)
export GITHUB_OUTPUT
trap 'rm -f -- "$GITHUB_OUTPUT"' EXIT

gh() {
  case "$*" in
    */runs/2/jobs) echo '[{"jobs":[{"name":"CI required","head_sha":"'"$TESTED"'","conclusion":"success"}]}]' ;;
    */pulls\?*)
      if [[ "$scenario" == prepare ]]; then echo '[[]]'; return; fi
      sha=$earlier
      if [[ "$scenario" == fresh ]]; then sha=$TESTED; fi
      echo '[[{"merged_at":"today","user":{"login":"github-actions[bot]"},"labels":[{"name":"autorelease: pending"}],"merge_commit_sha":"'"$sha"'"}]]' ;;
    */compare/*)
      if [[ "$scenario" == unrelated ]]; then echo '{"status":"diverged"}'; else echo '{"status":"ahead"}'; fi ;;
    */ci.yml/runs\?*) echo '{"workflow_runs":[{"id":1,"conclusion":"success"}]}' ;;
    */runs/1/jobs)
      sha=$earlier
      if [[ "$scenario" == wrong-sha ]]; then sha=$TESTED; fi
      outcome=success
      if [[ "$scenario" == failed ]]; then outcome=failure; fi
      echo '[{"jobs":[{"name":"CI required","head_sha":"'"$sha"'","conclusion":"'"$outcome"'"}]}]' ;;
    */contents/.release-please-manifest.json*)
      if [[ "$scenario" == preview ]]; then echo '{".":"0.1.0-rc.1"}'; else echo '{".":"0.1.0"}'; fi | base64 ;;
    */matching-refs/tags/v0.1.0)
      if [[ "$scenario" == duplicate ]]; then echo '[{"ref":"refs/tags/v0.1.0"}]'; else echo '[]'; fi ;;
    */commits/main*)
      if [[ "$scenario" == stale ]]; then echo "$earlier"; else echo "$TESTED"; fi ;;
    *) echo "Unexpected API call: $*" >&2; return 1 ;;
  esac
}
export -f gh
export scenario
for scenario in prepare fresh advanced failed wrong-sha unrelated duplicate preview stale; do
  : > "$GITHUB_OUTPUT"
  code=0
  bash scripts/release-candidate.sh || code=$?
  case "$scenario" in
    prepare) [[ $code == 0 && $(cat "$GITHUB_OUTPUT") == candidate= ]] ;;
    fresh) [[ $code == 0 && $(cat "$GITHUB_OUTPUT") == "candidate=$TESTED" ]] ;;
    advanced) [[ $code == 0 && $(cat "$GITHUB_OUTPUT") == "candidate=$earlier" ]] ;;
    *) [[ $code != 0 && ! -s "$GITHUB_OUTPUT" ]] ;;
  esac
  echo "PASS: $scenario"
done
