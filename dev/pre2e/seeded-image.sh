#!/usr/bin/env bash
# Pull, build, and publish the seeded Jenkins image that CI reuses by its hash.
# Run from the checkout root. stdout holds only name=value lines for
# GITHUB_OUTPUT, everything else goes to stderr.
# Usage: bash dev/pre2e/seeded-image.sh exists
#        bash dev/pre2e/seeded-image.sh prepare
#        bash dev/pre2e/seeded-image.sh verify SUMMARY_JSON
#        bash dev/pre2e/seeded-image.sh push SUMMARY_JSON
# Optional env vars:
#   JENKTUI_SEEDED_REGISTRY  container repository (default: ghcr.io/atm1020/jenktui-smoke-seeded; empty disables registry pull)
#   JENKTUI_SEEDED_PULL      set to false to skip pulling and build locally
#   JENKTUI_SEEDED_REQUIRE   set to true to fail prepare instead of building when the pull does not work
#   JENKTUI_PLAIN_IMAGE      plain Jenkins image (default: docker-jenkins-lts:latest)
set -euo pipefail

registry=${JENKTUI_SEEDED_REGISTRY-ghcr.io/atm1020/jenktui-smoke-seeded}
registry=${registry,,}
pull_enabled=${JENKTUI_SEEDED_PULL:-true}
plain=${JENKTUI_PLAIN_IMAGE:-docker-jenkins-lts:latest}
tag=
hash=unknown
server=
remote_seeded=
remote_base=

warn() { echo "seeded-image: warning: $*" >&2; }

read_tag() {
  local out
  out=$(go run ./dev/smoke tag) && [[ $out =~ ^jenktui-smoke-seeded:[0-9a-f]+$ ]] || return 1
  tag=$out
  hash=${out#*:}
}

read_platform() {
  local p
  p=$(docker version --format '{{.Server.Os}}/{{.Server.Arch}}') && [[ $p == */* ]] || return 1
  server=$p
  if [[ -n $registry && -n $tag ]]; then
    local suffix=${server/\//-}
    remote_seeded=${registry}:${hash}-${suffix}
    remote_base=${registry}:${hash}-${suffix}-base
  fi
}

image_field() { docker image inspect --format "$1" "$2"; }

layers_match() {
  local base layers
  base=$(image_field '{{json .RootFS.Layers}}' "$1") &&
    layers=$(image_field '{{json .RootFS.Layers}}' "$2") &&
    [[ $layers == "${base%]}"* ]]
}

exists() {
  if [[ -n $registry ]] && read_tag && read_platform &&
    docker manifest inspect "$remote_seeded" >/dev/null 2>&1 &&
    docker manifest inspect "$remote_base" >/dev/null 2>&1; then
    printf 'exists=true\n'
  else
    printf 'exists=false\n'
  fi
}

# pull_cached pulls both the seeded image and its base from the registry and
# tags them locally only after platform, fixture label, and shared layers match.
pull_cached() {
  docker pull "$remote_seeded" >&2 &&
    docker pull "$remote_base" >&2 &&
    [[ $(image_field '{{.Os}}/{{.Architecture}}' "$remote_seeded") == "$server" ]] &&
    [[ $(image_field '{{.Os}}/{{.Architecture}}' "$remote_base") == "$server" ]] &&
    [[ $(image_field '{{index .Config.Labels "jenktui.smoke.fixture"}}' "$remote_seeded") == "$hash" ]] &&
    layers_match "$remote_base" "$remote_seeded" &&
    docker tag "$remote_seeded" "$tag" >&2 &&
    docker tag "$remote_base" "$plain" >&2
}

prepare() {
  local outcome=none line
  read_tag || warn 'could not compute the seeded image tag'
  if [[ -n $registry && $pull_enabled != false && -n $tag ]] && read_platform; then
    if pull_cached; then
      outcome=registry
    else
      warn "could not use ${remote_seeded}, building instead"
    fi
  fi
  if [[ $outcome != registry && ${JENKTUI_SEEDED_REQUIRE:-false} == true ]]; then
    outcome=unavailable
    warn 'the published seeded image is required, not building it again'
  elif [[ $outcome != registry ]]; then
    docker build -t "$plain" -f dev/docker/Dockerfile dev/docker >&2
    if go run ./dev/smoke build-image >&2; then
      outcome=built
    else
      warn 'the seeded image build failed, the suite will seed from scratch'
    fi
  fi
  line="Seeded Jenkins image: outcome=$outcome, hash=$hash, seconds=$SECONDS"
  echo "$line" >&2
  if [[ -n ${GITHUB_STEP_SUMMARY:-} ]]; then
    printf '%s\n\n' "$line" >> "$GITHUB_STEP_SUMMARY" || true
  fi
  printf 'outcome=%s\n' "$outcome"
  [[ $outcome != unavailable ]]
}

# booted succeeds when the suite started from the image that now has the tag of
# this hash, and the plain image is the one it was built from.
booted() {
  local summary=$1 id
  id=$(jq -r --arg hash "$hash" '.environment
    | select(.startup_mode == "pre-seeded" and .fixture_image_hash == $hash)
    | .image | capture(" \\((?<id>sha256:[0-9a-f]+)\\)$").id' "$summary") &&
    [[ -n $id && $(image_field '{{.Id}}' "$tag") == "$id" ]] &&
    layers_match "$plain" "$tag"
}

verify() {
  if ! read_tag || ! booted "$1"; then
    warn 'the suite did not start from the seeded image of this fixture hash'
    return 1
  fi
}

push_images() {
  local summary=$1
  if [[ -z $registry ]]; then
    warn 'cannot push without JENKTUI_SEEDED_REGISTRY'
    return 1
  fi
  if ! read_tag || ! read_platform; then
    warn 'could not compute the seeded image tag or Docker platform'
    return 1
  fi
  # Only an image that the suite really started from is worth publishing.
  if ! booted "$summary"; then
    warn 'not pushing, the suite did not start from the image of this fixture hash'
    return 1
  fi
  docker tag "$plain" "$remote_base" >&2
  docker tag "$tag" "$remote_seeded" >&2
  docker push "$remote_base" >&2
  docker push "$remote_seeded" >&2
  echo "seeded-image: pushed $remote_seeded and $remote_base" >&2
  printf 'pushed=true\n'
}

case "${1:-} $#" in
  'exists 1') exists ;;
  'prepare 1') prepare ;;
  'verify 2') verify "$2" ;;
  'push 2') push_images "$2" ;;
  *)
    echo 'usage: bash dev/pre2e/seeded-image.sh exists | prepare | verify SUMMARY_JSON | push SUMMARY_JSON' >&2
    exit 2
    ;;
esac
