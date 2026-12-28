#!/usr/bin/env bash
set -euo pipefail

# Selects the eshu-side docker-publish lanes (image, apkfloors, scannerpins,
# mocks) from the changed paths. The Helm chart lane moved to
# eshu-hq/eshu-deploy under #8871: eshu-deploy's chart-release.yml owns chart
# publication, so the chart lane and its triggers (deploy/helm/*,
# push-helm-chart.sh) no longer live here. Only image, apkfloors,
# scannerpins, and mocks remain. The satellite digest-gate lane is
# gone: it moved with its collectors to
# eshu-hq/eshu-collector-document-import and
# eshu-hq/eshu-collector-media-import. The mocks lane publishes the
# three E2E-only mock IdP/counterparty images (issue #11889). The console image
# lane moved to eshu-hq/eshu-console with the frontend extraction.

if [[ "${GITHUB_REF_TYPE}" == tag || "${GITHUB_EVENT_NAME}" == workflow_dispatch ]]; then
  {
    echo 'image=true'
    echo 'apkfloors=true'
    echo 'scannerpins=true'
    echo 'mocks=true'
  } >> "${GITHUB_OUTPUT}"
  exit 0
fi

merge_group_lane=false
case "${GITHUB_EVENT_NAME}" in
  pull_request)
    head_sha="${PR_HEAD_SHA}"
    # Diff the PR head against its branch point, not the payload base.sha: that
    # is the base branch tip when the event fired, so a PR branched before later
    # main commits picks up the reverse of those commits and selects lanes it
    # never touched (#10248). The merge ref's first parent has the same flaw
    # here (it is a main tip too); only the merge base is the PR's own range.
    # Fall back to the payload value when no merge base resolves.
    base_sha="$(git merge-base "${PR_BASE_SHA}" "${head_sha}" 2>/dev/null || true)"
    base_sha="${base_sha:-${PR_BASE_SHA}}"
    ;;
  merge_group)
    merge_group_lane=true
    head_sha="${GITHUB_SHA}"
    base_sha="$(git merge-base origin/main "${head_sha}")"
    ;;
  *)
    base_sha="${BEFORE_SHA}"
    head_sha="${GITHUB_SHA}"
    if [[ "${base_sha}" =~ ^0+$ ]]; then
      base_sha="$(git rev-parse "${head_sha}^")"
    fi
    ;;
esac

image=false
apkfloors=false
scannerpins=false
mocks=false
while IFS= read -r path; do
  case "${path}" in
    Dockerfile)
      image=true
      apkfloors=true
      scannerpins=true
      mocks=true
      ;;
    .dockerignore)
      image=true
      ;;
    scripts/verify-apk-floors.sh|scripts/test-verify-apk-floors.sh|scripts/fixtures/apk-floors/*)
      apkfloors=true
      ;;
    # Scanner digest pins (#9491): the drift-gate verifier with its
    # self-test, and the relocated scannercomponent leaf carrying the pins
    # (#8878), must run the scannerpins lane (self-test plus the live
    # anchored-tag and attestation checks). This arm stays above go/*,
    # which matches the same paths first and sets only the image lane.
    scripts/verify-scanner-digest-pins.sh|scripts/test-verify-scanner-digest-pins.sh|scripts/check-scanner-freshness.sh|scripts/test-check-scanner-freshness.sh|go/internal/collector/scannercomponent/*)
      scannerpins=true
      ;;
    # Shared installer used by the scannerpins live job (pinned crane
    # install): a lone touch must still select this gate's lane, or the
    # registry selects the gate while every publish job skips and the
    # aggregator fails closed.
    scripts/ci/go-install-retry.sh)
      scannerpins=true
      ;;
    scripts/verify-runtime-image-tools.sh|scripts/test-verify-runtime-image-tools.sh)
      image=true
      ;;
    # The shared rootfs-resolve library the runtime image verifier sources
    # must run the image lane (build + reproducibility + verify). The
    # scanner destination image builds were removed from eshu with #9741 (port
    # into eshu-scanner-worker in progress, #8878 box 10), so no scanner verifier selects a lane here anymore.
    scripts/lib/rootfs-resolve.sh)
      image=true
      ;;
    # The reproducibility build asserts the canonical mirror digests from
    # specs/ci-images.v1.json and feeds them to the runtime image build, so a
    # change to either file must run the image lane (build + reproducibility).
    # Without this the registry selects docker-image-reproducibility while
    # every publish job skips, and the aggregator fails closed.
    # The base-image spec change is worth a pins re-verification, so it
    # also runs the scannerpins lane; the reproducibility builder itself
    # stays image-only.
    specs/ci-images.v1.json)
      image=true
      scannerpins=true
      ;;
    scripts/ci/build-reproducibility-image.sh)
      image=true
      ;;
    # Lane self-test: the mocks-lane coverage lives in
    # this script (#11889), so a lone touch must run that lane —
    # otherwise the registry selects its gate while every publish job
    # skips and the aggregator fails closed.
    scripts/ci/test-docker-publish-extracted-steps.sh)
      mocks=true
      ;;
    # Scanner module files: a go.mod/go.sum bump is worth a pins
    # re-verification, so it runs the scannerpins lane as well as the image
    # lane (the Go build reads go.mod/go.sum).
    # Stays above go/*, which matches the same paths first.
    go/go.mod|go/go.sum)
      if [[ "${merge_group_lane}" == false ]]; then
        image=true
      fi
      scannerpins=true
      ;;
    # Mock counterparty images (#11889): a change confined to a mock's own
    # package selects only the mocks lane. This arm stays above go/*, which
    # matches the same paths first and would otherwise also select the image
    # lane — but mock binaries never ship in the runtime image, so a
    # mock-only change must not run the 45-minute image build.
    go/cmd/mock-oidc-idp/**|go/cmd/mock-github/**|go/cmd/mock-saml-idp/**)
      mocks=true
      ;;
    go/*)
      if [[ "${merge_group_lane}" == false ]]; then
        image=true
      fi
      ;;
    .github/workflows/docker-publish.yml|.github/workflows/docker-publish-pr.yml|scripts/ci/select-docker-publish-lanes.sh)
      image=true
      apkfloors=true
      scannerpins=true
      mocks=true
      ;;
  esac
done < <(git diff --name-only "${base_sha}" "${head_sha}")
{
  echo "image=${image}"
  echo "apkfloors=${apkfloors}"
  echo "scannerpins=${scannerpins}"
  echo "mocks=${mocks}"
} >> "${GITHUB_OUTPUT}"
