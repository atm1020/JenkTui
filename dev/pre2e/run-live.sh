#!/usr/bin/env bash
# Run from the checkout root, using the existing disposable LTS image.
set -euo pipefail

if [[ $# != 2 || ( $1 != smoke && $1 != full ) ]]; then
  echo 'usage: bash dev/pre2e/run-live.sh smoke|full NEW_OUTPUT_DIR' >&2
  exit 2
fi
suite=$1
mkdir -- "$2"
output=$(cd -- "$2" && pwd -P)
work=$(mktemp -d)
started=$SECONDS
child=
finish() {
  local rc=$? elapsed=$((SECONDS - started))
  rm -rf -- "$work"
  printf 'PR E2E %s: exit=%s, suite wall time=%ss (initial smoke target: 300s)\n' "$suite" "$rc" "$elapsed"
  if [[ -n ${GITHUB_STEP_SUMMARY:-} ]]; then
    printf 'Suite wall time: %ss (includes builds and cleanup; initial smoke target: 300s).\n\n' "$elapsed" >> "$GITHUB_STEP_SUMMARY"
  fi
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
timeout --kill-after=90s 8m "$work/e2e" -suite "$suite" \
  -evidence-root "$work/evidence" -state-root "$work/state" \
  -failure-output "$output/failure-bundles" &
child=$!
wait "$child"
