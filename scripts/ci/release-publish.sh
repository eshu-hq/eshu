#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
#
# docker-publish.yml "attach-release-sbom": the only publisher of a GitHub
# Release. It waits for build.yml's draft, attaches the image SBOM, verifies the
# exact asset set and the checksums, then publishes (eshu#12715). Publishing is
# irreversible under Immutable Releases, so every check runs first.
#
# Usage: release-publish.sh <sbom-path>
# RELEASE_POLL_ATTEMPTS x RELEASE_POLL_INTERVAL bounds the wait (default 30m).

set -euo pipefail

# shellcheck source=scripts/ci/release-lib.sh
source "$(dirname "${BASH_SOURCE[0]}")/release-lib.sh"

sbom="${1:?usage: release-publish.sh <sbom-path>}"
[[ "$(basename "${sbom}")" == "${RELEASE_SBOM_ASSET}" && -s "${sbom}" ]] ||
  release_fail "SBOM must be a non-empty file named ${RELEASE_SBOM_ASSET}: ${sbom}"
attempts="${RELEASE_POLL_ATTEMPTS:-180}"
interval="${RELEASE_POLL_INTERVAL:-10}"

draft=""
seen="no draft release"
for ((attempt = 1; attempt <= attempts; attempt++)); do
  if releases="$(release_list_for_tag)"; then
    release_finish_if_published "${releases}"
    release_refuse_extra_drafts "${releases}"
    if [[ "$(release_count "${releases}" true)" == "1" ]]; then
      candidate="$(release_pick "${releases}" true)"
      if release_has_assets "${candidate}" "${RELEASE_BUILD_ASSETS[@]}"; then
        draft="${candidate}"
        break
      fi
      seen="draft assets: $(release_asset_summary "${candidate}")"
    fi
  else
    printf '::warning::release: listing releases failed (attempt %d)\n' "${attempt}" >&2
    seen="release list unavailable"
  fi
  sleep "${interval}"
done
[[ -n "${draft}" ]] ||
  release_fail "timed out after ${attempts} x ${interval}s waiting for the ${RELEASE_TAG}" \
    "draft with all build assets (last seen: ${seen}). Check build.yml Create Release."

release_id="$(printf '%s' "${draft}" | jq -r '.id')"
release_path="/repos/${GITHUB_REPOSITORY}/releases/${release_id}"

release_delete_asset "${draft}" "${RELEASE_SBOM_ASSET}"
release_upload_asset "${draft}" "${sbom}"

# The id and name of every asset, to prove nothing changed under the checks.
asset_identity() {
  printf '%s' "$1" | jq -c '[.assets[] | [.id, .name]] | sort'
}

draft="$(gh api "${release_path}")"
release_is_complete "${draft}" ||
  release_fail "draft ${RELEASE_TAG} must hold exactly ${RELEASE_BUILD_ASSETS[*]} ${RELEASE_SBOM_ASSET};" \
    "found: $(release_asset_summary "${draft}")"
verified="$(asset_identity "${draft}")"

work="$(mktemp -d)"
trap 'rm -rf -- "${work}"' EXIT
for name in "${RELEASE_BUILD_ASSETS[@]}"; do
  asset_id="$(printf '%s' "${draft}" |
    jq -r --arg name "${name}" '.assets[] | select(.name == $name) | .id')"
  gh api -H 'Accept: application/octet-stream' \
    "/repos/${GITHUB_REPOSITORY}/releases/assets/${asset_id}" >"${work}/${name}"
done

# sha256sum -c passes a file that omits a binary, so check the list first.
listed="$(awk '{print $2}' "${work}/SHA256SUMS" | LC_ALL=C sort)"
wanted="$(printf '%s\n' "${RELEASE_BUILD_ASSETS[@]}" | awk '$0 != "SHA256SUMS"' | LC_ALL=C sort)"
[[ "${listed}" == "${wanted}" ]] ||
  release_fail "SHA256SUMS must list exactly the four binaries, got: ${listed//$'\n'/ }"
(cd "${work}" && sha256sum --strict -c SHA256SUMS) ||
  release_fail "checksum verification failed for the ${RELEASE_TAG} draft"

draft="$(gh api "${release_path}")"
[[ "$(printf '%s' "${draft}" | jq -r '.draft')" == "true" &&
  "$(asset_identity "${draft}")" == "${verified}" ]] ||
  release_fail "draft ${RELEASE_TAG} changed during verification; not publishing"

published="$(gh api -X PATCH "${release_path}" -f "tag_name=${RELEASE_TAG}" -F draft=false)"
[[ "$(printf '%s' "${published}" | jq -r '.draft')" == "false" ]] ||
  release_fail "publishing ${RELEASE_TAG} did not clear the draft flag"
printf 'published release %s\n' "${RELEASE_TAG}"
