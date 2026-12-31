#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
#
# Focused unit test for scripts/ci/release-lib.sh. Pins the exact
# eshu-admin-* binary asset list and SHA256SUMS ordering expected by
# release-stage-draft.sh and release-publish.sh.

set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"

GITHUB_REPOSITORY="eshu-hq/eshu"
GITHUB_REF_NAME="v0.0.0-test"
export GITHUB_REPOSITORY GITHUB_REF_NAME

# shellcheck source=scripts/ci/release-lib.sh
source "${repo_root}/scripts/ci/release-lib.sh"

expected=(
	eshu-admin-linux-x86_64
	eshu-admin-linux-arm64
	eshu-admin-macos-arm64
	eshu-admin-macos-x86_64
	SHA256SUMS
)

if [[ "${#RELEASE_BUILD_ASSETS[@]}" -ne "${#expected[@]}" ]]; then
	printf 'expected %d build assets, got %d\n' "${#expected[@]}" "${#RELEASE_BUILD_ASSETS[@]}" >&2
	exit 1
fi

for i in "${!expected[@]}"; do
	if [[ "${RELEASE_BUILD_ASSETS[$i]}" != "${expected[$i]}" ]]; then
		printf 'asset[%d] = %q, want %q\n' "$i" "${RELEASE_BUILD_ASSETS[$i]}" "${expected[$i]}" >&2
		exit 1
	fi
done

if [[ "${RELEASE_SBOM_ASSET}" != "eshu-image-sbom.spdx.json" ]]; then
	printf 'RELEASE_SBOM_ASSET = %q, want eshu-image-sbom.spdx.json\n' "${RELEASE_SBOM_ASSET}" >&2
	exit 1
fi

printf 'release-lib tests passed\n'
