#!/usr/bin/env bash
# Decide whether e2e-regression.yml runs a suite as one job or as shard jobs that
# all boot the same published seeded image. Prints GitHub step outputs.
# Usage: bash dev/pre2e/plan-legs.sh smoke|full auto|off
# With JENKTUI_SEEDED_REQUIRE=true a full run at auto gets shards or fails.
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
# without_image falls back to one job, which only an optional caller may do.
without_image() {
  if [[ ${JENKTUI_SEEDED_REQUIRE:-false} == true ]]; then
    echo "plan-legs: the published seeded image is required: $1" >&2
    exit 1
  fi
  single "$1"
}
if ! found=$(bash "$(dirname -- "$0")/seeded-image.sh" resolve); then
  echo '::warning::could not read the seeded image registry, the suite runs as one job' >&2
  without_image 'the seeded image registry could not be read'
fi
[[ $found == exists=true* ]] || without_image 'no published seeded image for this revision'
field() { sed -n "s/^$1=//p" <<<"$found"; }
tag=$(field tag)
legs=
for ((i = 1; i <= count; i++)); do
  legs+=${legs:+,}$(printf '{"shard":"%s/%s","suffix":"-shard-%s-of-%s"}' "$i" "$count" "$i" "$count")
done
printf 'mode=sharded\nlegs=[%s]\nshard_count=%s\nimage_hash=%s\n' "$legs" "$count" "${tag##*:}"
printf 'seeded_digest=%s\nbase_digest=%s\n' "$(field seeded_digest)" "$(field base_digest)"
printf 'reason=published seeded image %s\n' "$tag"
