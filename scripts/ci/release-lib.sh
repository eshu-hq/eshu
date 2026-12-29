# shellcheck shell=bash
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
#
# Shared helpers for release-stage-draft.sh (build.yml) and release-publish.sh
# (docker-publish.yml). Sourced, not executed.
#
# The repository has GitHub Immutable Releases enabled (eshu#12715): a published
# release accepts no more assets, so assets go onto a draft and the draft is
# published last. Every call addresses a release or asset by numeric id from the
# release list, because the by-tag endpoint does not return drafts and tag
# lookup is ambiguous when two drafts share a tag.
#
# Requires GH_TOKEN, GITHUB_REPOSITORY and GITHUB_REF_NAME.

: "${GITHUB_REPOSITORY:?}" "${GITHUB_REF_NAME:?}"

RELEASE_TAG="${GITHUB_REF_NAME}"
# Upload order matters: SHA256SUMS goes last.
RELEASE_BUILD_ASSETS=(
  eshu-admin-linux-x86_64
  eshu-admin-linux-arm64
  eshu-admin-macos-arm64
  eshu-admin-macos-x86_64
  SHA256SUMS
)
RELEASE_SBOM_ASSET=eshu-image-sbom.spdx.json

release_fail() {
  printf '::error::release: %s\n' "$*" >&2
  exit 1
}

# Prints a JSON array of every release for the tag, drafts included.
release_list_for_tag() {
  local pages
  pages="$(gh api "/repos/${GITHUB_REPOSITORY}/releases" --paginate)" || return 1
  printf '%s' "${pages}" |
    jq -cs --arg tag "${RELEASE_TAG}" 'add // [] | map(select(.tag_name == $tag))'
}

# Prints how many releases in the JSON array on $1 have draft == $2.
release_count() {
  printf '%s' "$1" | jq --argjson draft "$2" 'map(select(.draft == $draft)) | length'
}

# Prints the first release in the JSON array on $1 with draft == $2.
release_pick() {
  printf '%s' "$1" | jq -c --argjson draft "$2" 'map(select(.draft == $draft)) | first'
}

# Succeeds when release $1 has every named asset fully uploaded.
release_has_assets() {
  local release="$1"
  shift
  printf '%s' "${release}" | jq -e \
    '[.assets[] | select(.state == "uploaded") | .name] as $have | $ARGS.positional - $have == []' \
    --args "$@" >/dev/null
}

# Succeeds when release $1 has exactly the build assets plus the SBOM.
release_is_complete() {
  printf '%s' "$1" | jq -e \
    '([.assets[] | select(.state == "uploaded") | .name] | sort) == ($ARGS.positional | sort)
       and (.assets | length) == ($ARGS.positional | length)' \
    --args "${RELEASE_BUILD_ASSETS[@]}" "${RELEASE_SBOM_ASSET}" >/dev/null
}

# Prints "name(state)" for each asset of release $1.
release_asset_summary() {
  printf '%s' "$1" | jq -r '[.assets[] | "\(.name)(\(.state))"] | sort | join(" ")'
}

# Exits 0 for a complete published release (safe rerun) and fails for an
# incomplete one, which GitHub will not let anyone repair.
release_finish_if_published() {
  local releases="$1" published
  [[ "$(release_count "${releases}" false)" != "0" ]] || return 0
  published="$(release_pick "${releases}" false)"
  if release_is_complete "${published}"; then
    printf 'release %s is already published with all assets; nothing to do\n' "${RELEASE_TAG}"
    exit 0
  fi
  release_fail "${RELEASE_TAG} is published but incomplete (immutable; assets:" \
    "$(release_asset_summary "${published}")). Cut a new tag."
}

release_refuse_extra_drafts() {
  local drafts
  drafts="$(release_count "$1" true)"
  [[ "${drafts}" -le 1 ]] ||
    release_fail "${drafts} draft releases exist for ${RELEASE_TAG}; delete the extra drafts and rerun"
}

# Deletes the asset named $2 from release $1, if present.
release_delete_asset() {
  local release="$1" name="$2" id
  for id in $(printf '%s' "${release}" |
    jq -r --arg name "${name}" '.assets[] | select(.name == $name) | .id'); do
    gh api -X DELETE "/repos/${GITHUB_REPOSITORY}/releases/assets/${id}" >/dev/null
  done
}

# Uploads file $2 to release $1 through its upload_url.
release_upload_asset() {
  local release="$1" file="$2" url
  url="$(printf '%s' "${release}" | jq -r '.upload_url | split("{")[0]')"
  gh api -X POST "${url}?name=$(basename "${file}")" \
    -H 'Content-Type: application/octet-stream' --input "${file}" >/dev/null
  printf 'uploaded %s\n' "$(basename "${file}")"
}
