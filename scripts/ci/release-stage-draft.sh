#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
#
# build.yml "Create Release": put the four binaries and SHA256SUMS on a draft
# release for the tag. This script never publishes; release-publish.sh
# (docker-publish.yml) does that once the image SBOM is attached (eshu#12715).
#
# Usage: release-stage-draft.sh <asset-dir>

set -euo pipefail

# shellcheck source=scripts/ci/release-lib.sh
source "$(dirname "${BASH_SOURCE[0]}")/release-lib.sh"

asset_dir="${1:?usage: release-stage-draft.sh <asset-dir>}"
for name in "${RELEASE_BUILD_ASSETS[@]}"; do
  [[ -s "${asset_dir}/${name}" ]] || release_fail "missing or empty asset ${asset_dir}/${name}"
done

releases="$(release_list_for_tag)"
release_refuse_extra_drafts "${releases}"
release_finish_if_published "${releases}"

if [[ "$(release_count "${releases}" true)" == "0" ]]; then
  create_flags=(--draft --verify-tag --title "${RELEASE_TAG}" --generate-notes)
  if [[ "${RELEASE_TAG}" == *-* ]]; then
    create_flags+=(--prerelease)
  fi
  gh release create "${RELEASE_TAG}" --repo "${GITHUB_REPOSITORY}" "${create_flags[@]}"
  # The release list can lag the create call.
  for _ in {1..10}; do
    releases="$(release_list_for_tag)"
    [[ "$(release_count "${releases}" true)" == "0" ]] || break
    sleep 3
  done
  release_refuse_extra_drafts "${releases}"
  [[ "$(release_count "${releases}" true)" == "1" ]] ||
    release_fail "draft for ${RELEASE_TAG} was created but is not listed"
fi
draft="$(release_pick "${releases}" true)"

# Replace any earlier attempt. All old assets go first, so the publisher never
# sees a full set while old and new files are mixed.
for name in "${RELEASE_BUILD_ASSETS[@]}"; do
  release_delete_asset "${draft}" "${name}"
done
for name in "${RELEASE_BUILD_ASSETS[@]}"; do
  release_upload_asset "${draft}" "${asset_dir}/${name}"
done
printf 'draft release %s holds the build assets; docker-publish.yml publishes it\n' "${RELEASE_TAG}"
