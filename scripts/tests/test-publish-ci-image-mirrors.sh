#!/usr/bin/env bash
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
publisher="${repo_root}/scripts/dev/publish-ci-image-mirrors.sh"
mirror_doc="${repo_root}/docs/internal/ci-service-image-mirrors.md"
scratch="$(mktemp -d)"
trap 'rm -r -- "${scratch}"' EXIT

cp "${repo_root}/scripts/tests/fixtures/ci-image-mirror-crane-stub.sh" "${scratch}/crane"
chmod +x "${scratch}/crane"

export CRANE_BIN="${scratch}/crane"
export CRANE_CALLS="${scratch}/calls"
export CRANE_STATE="${scratch}"

fail() {
  printf 'FAIL: %s\n' "$*" >&2
  exit 1
}

expect_failure() {
  if "$@" > "${scratch}/out" 2>&1; then
    fail "unexpected success: $*"
  fi
}

check_documented_copies() {
  local document="$1" command source destination row
  local count=0
  while IFS= read -r command; do
    read -r _ _ source destination <<< "${command}"
    printf -v row "| \`%s\` | \`%s\` | \`%s\` |" "${source}" "${destination}" "${source##*@}"
    rg -Fqx -- "${row}" "${document}" || return 1
    count=$((count + 1))
  done < <(rg '^cp --no-clobber ' "${CRANE_CALLS}" | sort -u)
  [[ "${count}" -eq 4 ]] || return 1
  [[ "$(rg -c '^\| `mirror\.gcr\.io/library/' "${document}")" -eq 4 ]]
}

expect_failure bash "${publisher}" unknown
[[ ! -e "${CRANE_CALLS}" ]] || fail 'invalid mode called crane'

export GITHUB_REPOSITORY=attacker/fork
export GITHUB_EVENT_NAME=workflow_dispatch
export GITHUB_REF=refs/heads/main
expect_failure bash "${publisher}" publish
[[ ! -e "${CRANE_CALLS}" ]] || fail 'fork context called crane'

export GITHUB_REPOSITORY=eshu-hq/eshu
export GITHUB_REF=refs/heads/feature
expect_failure bash "${publisher}" publish
[[ ! -e "${CRANE_CALLS}" ]] || fail 'feature ref called crane'

export GITHUB_REF=refs/heads/main
export GITHUB_EVENT_NAME=pull_request
expect_failure bash "${publisher}" publish
[[ ! -e "${CRANE_CALLS}" ]] || fail 'PR event called crane'

export GITHUB_EVENT_NAME=workflow_dispatch
export GITHUB_SHA=aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa
export EXPECTED_REVIEWED_SHA=bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb
expect_failure bash "${publisher}" publish
[[ ! -e "${scratch}/alpine" ]] || fail 'unreviewed SHA was copied'
export EXPECTED_REVIEWED_SHA="${GITHUB_SHA}"
export CRANE_BAD_SOURCE=true
expect_failure bash "${publisher}" publish
[[ ! -e "${scratch}/alpine" ]] || fail 'wrong source digest was copied'
unset CRANE_BAD_SOURCE

bash "${publisher}" publish > "${scratch}/out"
[[ "$(rg -c '^cp --no-clobber ' "${CRANE_CALLS}")" == 4 ]] || fail 'not exactly four guarded copies'
check_documented_copies "${mirror_doc}" || fail 'operator image table differs from publisher copies'
sed 's/sha256:0115267ab5a509022df9319c77be365cef335adb71556c75f60f5360ee247e71/sha256:0000000000000000000000000000000000000000000000000000000000000000/' \
  "${mirror_doc}" > "${scratch}/drifted-doc.md"
if check_documented_copies "${scratch}/drifted-doc.md"; then
  fail 'seeded operator image-table drift was not detected'
fi
rg -q '^cp --no-clobber mirror.gcr.io/library/postgres:18-alpine@sha256:0115267ab5a509022df9319c77be365cef335adb71556c75f60f5360ee247e71 ghcr.io/eshu-hq/ci-postgres-alpine@sha256:0115267ab5a509022df9319c77be365cef335adb71556c75f60f5360ee247e71$' "${CRANE_CALLS}" || fail 'Alpine source/destination mismatch'
rg -q '^cp --no-clobber mirror.gcr.io/library/postgres:18.6-bookworm@sha256:afc7e2d441324c0388fa80c3d24f733b4194a4eb7f47dd8ee2b08eb1a24a647c ghcr.io/eshu-hq/ci-postgres-bookworm@sha256:afc7e2d441324c0388fa80c3d24f733b4194a4eb7f47dd8ee2b08eb1a24a647c$' "${CRANE_CALLS}" || fail 'Bookworm source/destination mismatch'
rg -q '^cp --no-clobber mirror.gcr.io/library/neo4j:2026-community@sha256:eabfbb042bdaca2fd5e1950db1329b22c794eee80f0eacc4e7a729d44b2e863f ghcr.io/eshu-hq/ci-neo4j-community@sha256:eabfbb042bdaca2fd5e1950db1329b22c794eee80f0eacc4e7a729d44b2e863f$' "${CRANE_CALLS}" || fail 'Neo4j source/destination mismatch'
rg -q '^cp --no-clobber mirror.gcr.io/library/golang:1.26.12-alpine@sha256:e48d0fb2a2d1aa6959b08cc4424ac6ec0f166af3812b6beec13b56dfc401c674 ghcr.io/eshu-hq/ci-mirror-golang@sha256:e48d0fb2a2d1aa6959b08cc4424ac6ec0f166af3812b6beec13b56dfc401c674$' "${CRANE_CALLS}" || fail 'Golang source/destination mismatch'
if rg -q '^cp .*ghcr.io/eshu-hq/ci-[^@: ]+:[^@ ]+$' "${CRANE_CALLS}"; then
  fail 'publisher attempted a mutable tag destination'
fi

# After bootstrap, the publisher must reject the temporary branch.
export GITHUB_REF=refs/heads/fix/ci-owned-image-mirror-20261009
expect_failure bash "${publisher}" publish
[[ "$(rg -c '^cp --no-clobber ' "${CRANE_CALLS}")" == 4 ]] || fail 'bootstrap ref copied existing digests'
export GITHUB_REF=refs/heads/main
bash "${publisher}" publish > "${scratch}/out"
[[ "$(rg -c '^cp --no-clobber ' "${CRANE_CALLS}")" == 4 ]] || fail 'same-byte rerun tried to recopy existing digests'

export CRANE_BAD_DEST=true
expect_failure bash "${publisher}" publish
[[ "$(rg -c '^cp --no-clobber ' "${CRANE_CALLS}")" == 4 ]] || fail 'wrong-byte existing digest was copied over'
unset CRANE_BAD_DEST

# A first run may stop after one digest; the next run must preserve it and resume.
rm -- "${scratch}/bookworm" "${scratch}/neo4j"
export CRANE_COPY_FAIL_ON=bookworm
expect_failure bash "${publisher}" publish
unset CRANE_COPY_FAIL_ON
[[ -f "${scratch}/alpine" && -f "${scratch}/golang" && ! -f "${scratch}/bookworm" && ! -f "${scratch}/neo4j" ]] ||
  fail 'partial first run changed unexpected tags'
bash "${publisher}" publish > "${scratch}/out"
[[ -f "${scratch}/bookworm" && -f "${scratch}/neo4j" && -f "${scratch}/golang" ]] || fail 'partial run did not resume'

# A concurrent publisher can win between the precheck and no-clobber copy.
rm -- "${scratch}/neo4j"
export CRANE_RACE_TARGET=neo4j
bash "${publisher}" publish > "${scratch}/out"
unset CRANE_RACE_TARGET
[[ -f "${scratch}/neo4j" ]] || fail 'race winner not accepted after digest recheck'

export CRANE_BAD_DEST=true
expect_failure bash "${publisher}" verify-public
unset CRANE_BAD_DEST

before_copies="$(rg -c '^cp --no-clobber ' "${CRANE_CALLS}")"
bash "${publisher}" verify-public > "${scratch}/out"
[[ "$(rg -c '^cp --no-clobber ' "${CRANE_CALLS}")" == "${before_copies}" ]] || fail 'verification wrote a destination'

# The stub's own contract runs here so the mirror jobs' safety step covers it.
bash "${repo_root}/scripts/tests/test-ci-image-mirror-crane-stub.sh" || fail 'crane stub contract failed'

printf 'PASS: publisher rejects unsafe contexts, validates sources and destinations, and verifies without writing\n'
