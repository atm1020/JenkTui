#!/usr/bin/env bash
# Run from the checkout root, using the existing disposable LTS image.
# INDEX/COUNT runs one shard of the full suite, as in `go run ./dev/e2e -shard`,
# and records in NEW_OUTPUT_DIR/leg.json which CI run and attempt, revision and
# shard the evidence beside it belongs to, for `go run ./dev/e2e -shard-verify`.
# Optional env vars:
#   E2E_TIMEOUT         timeout passed to GNU timeout (default: 8m smoke, 35m full)
#   E2E_TARGET_SECONDS  advisory target printed in summary (default: 300 smoke, 1800 full)
set -euo pipefail

usage() {
  echo 'usage: bash dev/pre2e/run-live.sh smoke|full NEW_OUTPUT_DIR [INDEX/COUNT]' >&2
  exit 2
}
[[ ( $# == 2 || $# == 3 ) && ( $1 == smoke || $1 == full ) ]] || usage
suite=$1
selection=(-suite "$suite")
if [[ $# == 3 ]]; then
  [[ $suite == full && $3 =~ ^[1-9][0-9]*/[1-9][0-9]*$ ]] || usage
  selection=(-shard "$3")
fi
if [[ $suite == full ]]; then
  run_timeout=${E2E_TIMEOUT:-35m}
  target_seconds=${E2E_TARGET_SECONDS:-1800}
else
  run_timeout=${E2E_TIMEOUT:-8m}
  target_seconds=${E2E_TARGET_SECONDS:-300}
fi
mkdir -- "$2"
output=$(cd -- "$2" && pwd -P)
if [[ $# == 3 ]]; then
  sha=$(git rev-parse HEAD)
  printf '{"run_id":"%s","run_attempt":"%s","sha":"%s","shard":"%s"}\n' \
    "${GITHUB_RUN_ID:-local}" "${GITHUB_RUN_ATTEMPT:-0}" "$sha" "$3" > "$output/leg.json"
  chmod 0600 "$output/leg.json"
fi
work=$(mktemp -d)
started=$SECONDS
child=
finish() {
  local rc=$? elapsed=$((SECONDS - started)) summary_src='' summary_md=''
  if [[ -d $work/evidence ]]; then
    summary_src=$(find "$work/evidence" -mindepth 2 -maxdepth 2 -name summary.json -type f | head -n 1 || true)
    if [[ -n $summary_src ]]; then
      cp -- "$summary_src" "$output/summary.json" || true
      chmod 0600 "$output/summary.json" || true
    fi
  fi
  rm -rf -- "$work" || true
  printf 'E2E %s: exit=%s, suite wall time=%ss (initial target: %ss)\n' "$suite" "$rc" "$elapsed" "$target_seconds"
  if [[ -n ${GITHUB_STEP_SUMMARY:-} ]]; then
    printf 'Suite wall time: %ss (includes builds and cleanup; initial %s target: %ss).\n\n' "$elapsed" "$suite" "$target_seconds" >> "$GITHUB_STEP_SUMMARY" || true
  fi
  if [[ -f $output/summary.json ]]; then
    summary_md=$(go run ./dev/pre2e -summary "$output/summary.json" 2>&1 || true)
    if [[ -n $summary_md ]]; then
      printf '%s\n' "$summary_md"
      if [[ -n ${GITHUB_STEP_SUMMARY:-} ]]; then
        printf '%s\n' "$summary_md" >> "$GITHUB_STEP_SUMMARY" || true
      fi
    fi
  fi
  exit "$rc"
}
interrupt() {
  if [[ -n $child ]]; then
    kill -TERM "$child" 2>/dev/null || true
    wait "$child" || true
  fi
  exit 130
}
trap finish EXIT
trap interrupt INT TERM

# Invoke the built binary, not `go run`, so timeout/cancellation reaches
# the suite's signal handler. Give teardown a grace period before a hard kill.
go build -o "$work/e2e" ./dev/e2e
timeout --kill-after=90s "$run_timeout" "$work/e2e" "${selection[@]}" \
  -evidence-root "$work/evidence" -state-root "$work/state" \
  -failure-output "$output/failure-bundles" &
child=$!
wait "$child"
