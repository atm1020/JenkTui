#!/usr/bin/env bash
# Decide whether e2e-regression.yml runs a suite as one job or as shard jobs that
# all boot the same published seeded image. Prints GitHub step outputs.
# Usage: bash dev/pre2e/plan-legs.sh smoke|full auto|off
set -euo pipefail

if [[ $# != 2 || ( $1 != smoke && $1 != full ) || ( $2 != auto && $2 != off ) ]]; then
  echo 'usage: bash dev/pre2e/plan-legs.sh smoke|full auto|off' >&2
  exit 2
fi
count=4

# One job, which gets its image the way it did before sharding.
single() {
  printf 'mode=single\nlegs=[{"shard":"","suffix":""}]\nreason=%s\n' "$1"
  exit 0
}
[[ $1 == full ]] || single "the $1 suite is not sharded"
[[ $2 == auto ]] || single 'sharding is off'
exists=$(bash "$(dirname -- "$0")/seeded-image.sh" exists)
[[ $exists == exists=true ]] || single 'no published seeded image for this revision'

tag=$(go run ./dev/smoke tag)
legs=
for ((i = 1; i <= count; i++)); do
  legs+=${legs:+,}$(printf '{"shard":"%s/%s","suffix":"-shard-%s-of-%s"}' "$i" "$count" "$i" "$count")
done
printf 'mode=sharded\nlegs=[%s]\nshard_count=%s\nimage_hash=%s\n' "$legs" "$count" "${tag##*:}"
printf 'reason=published seeded image %s\n' "$tag"
