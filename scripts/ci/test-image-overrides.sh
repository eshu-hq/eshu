#!/usr/bin/env bash
# Prove CI image overrides reach the Dockerfile and standby build consumers.
set -euo pipefail
root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
cd "${root}"
failures=0
for variable in ESHU_XX_IMAGE ESHU_GO_IMAGE ESHU_ALPINE_IMAGE; do
  if ! rg -q "^ARG ${variable}=" Dockerfile || ! rg -q "^FROM .*\\\$\\{${variable}\\}" Dockerfile; then
    printf 'FAIL: Dockerfile has no %s override\n' "${variable}" >&2
    failures=$((failures + 1))
  fi
done
if ! rg -q 'image=.*ESHU_LIVE_POSTGRES_IMAGE' scripts/ci/live-postgres-standby-fixture.sh; then
  printf 'FAIL: standby fixture ignores CI image override\n' >&2
  failures=$((failures + 1))
fi
# Check the actual workflow environment, including callers outside the five
# direct Compose workflows. A correct helper is insufficient if CI omits pins.
for workflow in e2e-tests test golden-corpus-gate ifa-proofs live-backend-tests; do
  for variable in POSTGRES_IMAGE NEO4J_IMAGE ESHU_XX_IMAGE ESHU_GO_IMAGE ESHU_ALPINE_IMAGE; do
    expected="$(jq -r --arg name "${variable}" '.images[] | select(.env == $name) | .destination + "@" + .digest' specs/ci-images.v1.json)"
    actual="$(yq -r ".env.${variable} // \"\"" ".github/workflows/${workflow}.yml")"
    if [[ "${actual}" != "${expected}" ]]; then
      printf 'FAIL: %s does not pass canonical %s pin\n' "${workflow}" "${variable}" >&2
      failures=$((failures + 1))
    fi
  done
  if [[ "$(yq -r '.env.ESHU_CI_IMAGES // ""' ".github/workflows/${workflow}.yml")" != 1 ]]; then
    printf 'FAIL: %s does not enable the CI overlay\n' "${workflow}" >&2
    failures=$((failures + 1))
  fi
done
for pair in 'live-postgres ESHU_LIVE_POSTGRES_IMAGE postgres ^(live-postgres-readiness|calibration)-' 'live-postgres POSTGRES_IMAGE postgres ^scheduled-' 'live-postgres NEO4J_IMAGE neo4j .' 'reducer-contention-gate POSTGRES_IMAGE postgres .'; do
  read -r workflow variable service job_re <<< "${pair}"
  expected="$(jq -r --arg name "${variable}" '.images[] | select(.env == $name) | .destination + "@" + .digest' specs/ci-images.v1.json)"
  services="$(yq -o=json '.jobs' ".github/workflows/${workflow}.yml" | jq --arg name "${service}" --arg re "${job_re}" '[to_entries[] | select(.key | test($re)) | .value.services[$name] // empty]')"
  if ! jq -e --arg expected "${expected}" 'length > 0 and all(.[]; .image == $expected and .credentials == null)' <<< "${services}" >/dev/null; then
    printf 'FAIL: %s %s service (%s) is not an anonymous canonical GHCR pull\n' "${workflow}" "${service}" "${job_re}" >&2
    failures=$((failures + 1))
  fi
done
expected="$(jq -r '.images[] | select(.env == "CI_BUILDKIT_IMAGE") | .destination + "@" + .digest' specs/ci-images.v1.json)"
if [[ "$(yq -r '.env.CI_BUILDKIT_IMAGE // ""' .github/workflows/docker-publish.yml)" != "${expected}" ]]; then
  echo 'FAIL: Docker publication has no canonical BuildKit mirror' >&2
  failures=$((failures + 1))
fi
# Three Buildx setups: main image, tag-promotion, and reproducibility. Every
# one must pin the canonical mirror image; the count pins against a silent
# extra setup.
builders="$(yq -o=json '.jobs' .github/workflows/docker-publish.yml | jq '[.[] | .steps[]? | select((.uses // "") | startswith("docker/setup-buildx-action@"))]')"
if ! jq -e 'length == 3 and all(.[]; .with["driver-opts"] == "image=${{ env.CI_BUILDKIT_IMAGE }}")' <<< "${builders}" >/dev/null; then
  echo 'FAIL: a Buildx setup still uses an implicit image' >&2
  failures=$((failures + 1))
fi
# PR build workflow mirrors the same canonical image pins and pins both
# Buildx setups (main image, repro).
for variable in CI_BUILDKIT_IMAGE ESHU_XX_IMAGE ESHU_GO_IMAGE ESHU_ALPINE_IMAGE; do
  expected="$(jq -r --arg name "${variable}" '.images[] | select(.env == $name) | .destination + "@" + .digest' specs/ci-images.v1.json)"
  actual="$(yq -r ".env.${variable} // \"\"" .github/workflows/docker-publish-pr.yml)"
  if [[ "${actual}" != "${expected}" ]]; then
    printf 'FAIL: docker-publish-pr does not pass canonical %s pin\n' "${variable}" >&2
    failures=$((failures + 1))
  fi
done
pr_builders="$(yq -o=json '.jobs' .github/workflows/docker-publish-pr.yml | jq '[.[] | .steps[]? | select((.uses // "") | startswith("docker/setup-buildx-action@"))]')"
if ! jq -e 'length == 2 and all(.[]; .with["driver-opts"] == "image=${{ env.CI_BUILDKIT_IMAGE }}")' <<< "${pr_builders}" >/dev/null; then
  echo 'FAIL: a PR Buildx setup still uses an implicit image' >&2
  failures=$((failures + 1))
fi
# Smoke helper for the ci-tools image stays valid bash, exits 64 without args,
# and matches its documented name in scripts/ci/tools.README.md.
if ! bash -n scripts/ci/smoke-tools-image.sh; then
  echo 'FAIL: scripts/ci/smoke-tools-image.sh failed bash -n' >&2
  failures=$((failures + 1))
fi
smoke_rc=0
smoke_err="$(bash scripts/ci/smoke-tools-image.sh 2>&1)" || smoke_rc=$?
if [[ "${smoke_rc}" -ne 64 ]] || [[ "${smoke_err}" != *"usage:"* ]]; then
  printf 'FAIL: scripts/ci/smoke-tools-image.sh no-arg check got rc=%s err=%s (want rc=64 + usage)\n' "${smoke_rc}" "${smoke_err}" >&2
  failures=$((failures + 1))
fi
if ! rg --fixed-strings --quiet 'scripts/ci/smoke-tools-image.sh' scripts/ci/tools.README.md; then
  echo 'FAIL: scripts/ci/tools.README.md must reference scripts/ci/smoke-tools-image.sh' >&2
  failures=$((failures + 1))
fi
[[ "${failures}" == 0 ]]
