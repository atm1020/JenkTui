#!/usr/bin/env bash
# Verify that the current git checkout matches the intended ref and/or commit SHA,
# rather than silently running against a default branch.
# Usage: bash dev/pre2e/verify-ref.sh [EXPECTED_REF] [EXPECTED_SHA]
set -euo pipefail

expected_ref=${1:-}
expected_sha=${2:-}

if [[ -z $expected_ref && -z $expected_sha ]]; then
  echo "verify-ref: at least one of EXPECTED_REF or EXPECTED_SHA is required" >&2
  exit 2
fi
if [[ $expected_ref == *$'\n'* || $expected_ref == *$'\r'* ]]; then
  echo "verify-ref: expected ref must not contain newlines" >&2
  exit 2
fi
if [[ -n $expected_ref && $expected_ref == -* ]]; then
  echo "verify-ref: invalid ref starting with '-': $expected_ref" >&2
  exit 2
fi
if [[ -n $expected_sha && ! $expected_sha =~ ^[0-9a-f]{40}$ ]]; then
  echo "verify-ref: expected SHA must be 40 lowercase hex chars, got: $expected_sha" >&2
  exit 2
fi

actual_sha=$(git rev-parse --verify 'HEAD^{commit}')

if [[ -n $expected_sha && $actual_sha != "$expected_sha" ]]; then
  echo "verify-ref: HEAD ($actual_sha) does not match expected SHA ($expected_sha)" >&2
  exit 1
fi

if [[ -n $expected_ref ]]; then
  resolved_sha=
  if [[ $expected_ref =~ ^[0-9a-f]{40}$ ]]; then
    resolved_sha=$(git rev-parse --verify --quiet "${expected_ref}^{commit}" || true)
  else
    for candidate in \
      "$expected_ref" \
      "refs/tags/$expected_ref" \
      "refs/heads/$expected_ref" \
      "refs/remotes/origin/$expected_ref"; do
      if resolved_sha=$(git rev-parse --verify --quiet "${candidate}^{commit}"); then
        break
      fi
      resolved_sha=
    done
  fi
  if [[ -z $resolved_sha ]]; then
    echo "verify-ref: could not resolve expected ref: $expected_ref" >&2
    exit 1
  fi
  if [[ $actual_sha != "$resolved_sha" ]]; then
    echo "verify-ref: HEAD ($actual_sha) does not match ref '$expected_ref' ($resolved_sha)" >&2
    exit 1
  fi
fi

printf 'verified_sha=%s\n' "$actual_sha"
if [[ -n $expected_ref ]]; then
  printf 'verified_ref=%s\n' "$expected_ref"
fi
