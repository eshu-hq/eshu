#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq

set -euo pipefail

script_dir="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
stub="${script_dir}/fixtures/ci-image-mirror-crane-stub.sh"

scratch="$(mktemp -d)"
trap 'rm -rf -- "${scratch}"' EXIT

export CRANE_CALLS="${scratch}/calls"
export CRANE_STATE="${scratch}/state"
mkdir -p "${CRANE_STATE}"
: > "${CRANE_CALLS}"

readonly golang_digest='sha256:e48d0fb2a2d1aa6959b08cc4424ac6ec0f166af3812b6beec13b56dfc401c674'

# Source lookup returns the pinned golang:1.26.12-alpine digest.
got="$(bash "${stub}" digest "mirror.gcr.io/library/golang:1.26.12-alpine@${golang_digest}")"
if [[ "${got}" != "${golang_digest}" ]]; then
  printf 'unexpected golang source digest: got %s, want %s\n' "${got}" "${golang_digest}" >&2
  exit 1
fi

# Retired 1.26.11-alpine source tag must be rejected fail-closed.
if bash "${stub}" digest "mirror.gcr.io/library/golang:1.26.11-alpine@sha256:ae52b5bc6ed045a9ed26ab03dc19327a802a9cc9aa8b27ed57f5c6b60579b0bb" >/dev/null 2>&1; then
  printf 'stub accepted retired golang:1.26.11-alpine tag\n' >&2
  exit 1
fi

# Destination digest lookup fails before copy, succeeds after --no-clobber copy.
if bash "${stub}" digest "ghcr.io/eshu-hq/ci-mirror-golang@${golang_digest}" >/dev/null 2>&1; then
  printf 'stub reported destination digest present before copy\n' >&2
  exit 1
fi
bash "${stub}" cp --no-clobber \
  "mirror.gcr.io/library/golang:1.26.12-alpine@${golang_digest}" \
  "ghcr.io/eshu-hq/ci-mirror-golang@${golang_digest}"
got="$(bash "${stub}" digest "ghcr.io/eshu-hq/ci-mirror-golang@${golang_digest}")"
if [[ "${got}" != "${golang_digest}" ]]; then
  printf 'unexpected golang destination digest after copy: got %s, want %s\n' "${got}" "${golang_digest}" >&2
  exit 1
fi

printf 'PASS: ci-image-mirror crane stub accepts golang:1.26.12-alpine and rejects retired 1.26.11-alpine\n'
