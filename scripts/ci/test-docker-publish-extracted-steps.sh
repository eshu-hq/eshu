#!/usr/bin/env bash
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
workflow="${root}/.github/workflows/docker-publish.yml"
scratch="$(mktemp -d)"
# #8673: keep fixture repos out of the host git-ai daemon's Trace2 tracking.
# The daemon keys on its Trace2 socket env; any git process that emits to it
# teaches the daemon the fixture path (fixtures and their gate runs inherit
# this env). GIT_TRACE2_EVENT=0 disables the event stream (same convention as
# test-verify-moved-file-refs.sh); PERF likewise. Teardown retries stay as
# belt-and-braces.
export GIT_TRACE2_EVENT=0 GIT_TRACE2_PERF=0
trap 'rm -r -- "${scratch}"' EXIT

workflow_run() {
  local step="$1"
  STEP_NAME="${step}" yq -r '.jobs[] | .steps[]? | select(.name == strenv(STEP_NAME)) | .run' "${workflow}"
}

# The step must be exactly this command. run_selection below runs the same command
# literally, so the proof does not pass the workflow text to a shell as a variable
# (the Docker Hub login gate cannot tell what such a variable runs).
selection_run="$(workflow_run 'Decide release artifact lanes')"
[[ "${selection_run}" == 'bash scripts/ci/select-docker-publish-lanes.sh' ]] || {
  echo 'FAIL: selection step does not execute the production selector' >&2
  exit 1
}
# GitHub expression bindings are literal YAML bytes in this wiring check.
# shellcheck disable=SC2016
for binding in 'PR_BASE_SHA: ${{ github.event.pull_request.base.sha }}' \
  'PR_HEAD_SHA: ${{ github.event.pull_request.head.sha }}' \
  'BEFORE_SHA: ${{ github.event.before }}'; do
  rg -Fq "${binding}" "${workflow}" || { echo "FAIL: missing ${binding}" >&2; exit 1; }
done

# #12080: the trivy-image mock legs in security-scan.yml must be exactly the
# images docker-publish.yml tags. The publish step tags
# eshu-hq/eshu-<component>:sha-<full SHA> for each matrix component, so each
# scan leg must carry image eshu-<component>, repository
# eshu-hq/eshu-<component>, and tag_style sha — no leg missing, none extra,
# and the root (tag_style auto) leg is the only non-mock leg. Without this
# tie a typo'd repository or a flipped tag_style scans a ref that was never
# pushed and skips green on the resolver's 404.
security_workflow="${root}/.github/workflows/security-scan.yml"
# GitHub expression bindings are literal YAML bytes in this wiring check.
# shellcheck disable=SC2016
mock_tags="$(yq -r '.jobs."build-and-push-mock-images".steps[] | select(.name == "Build and push mock image") | .with.tags' "${workflow}")"
# shellcheck disable=SC2016
[[ "${mock_tags}" == '${{ env.REGISTRY }}/eshu-hq/eshu-${{ matrix.component }}:sha-${{ github.sha }}' ]] || {
  echo "FAIL: mock publish tags are not eshu-hq/eshu-<component>:sha-<SHA>: ${mock_tags}" >&2
  exit 1
}
mock_components="$(yq -r '.jobs."build-and-push-mock-images".strategy.matrix.include[].component' "${workflow}" | LC_ALL=C sort)"
[[ -n "${mock_components}" ]] || { echo 'FAIL: no mock components in docker-publish.yml' >&2; exit 1; }
console_tags="$(yq -r '.jobs."build-and-push-console-image".steps[] | select(.name == "Build and push console image") | .with.tags' "${workflow}")"
# shellcheck disable=SC2016
[[ "${console_tags}" == '${{ env.REGISTRY }}/eshu-hq/eshu-console:sha-${{ github.sha }}' ]] || {
  echo "FAIL: console publish tags are not eshu-hq/eshu-console:sha-<SHA>: ${console_tags}" >&2
  exit 1
}
expected_legs="$(printf 'eshu-console\teshu-hq/eshu-console\tsha')"$'\n'
while IFS= read -r component; do
  expected_legs+="$(printf 'eshu-%s\teshu-hq/eshu-%s\tsha' "${component}" "${component}")"$'\n'
done <<< "${mock_components}"
expected_legs="$(printf '%s' "${expected_legs%$'\n'}" | LC_ALL=C sort)"
actual_legs="$(yq -r '.jobs."trivy-image".strategy.matrix.include[] | select(.image != "eshu") | [.image, .repository, .tag_style] | @tsv' "${security_workflow}" | LC_ALL=C sort)"
[[ "${actual_legs}" == "${expected_legs}" ]] || {
  echo 'FAIL: trivy-image non-root legs do not match the docker-publish mock + console tags' >&2
  printf 'expected:\n%s\nactual:\n%s\n' "${expected_legs}" "${actual_legs}" >&2
  exit 1
}
# #12080: the root leg must name the repository docker-publish actually
# pushes (env.IMAGE_NAME), not a hardcoded literal, or a repository rename
# leaves the root image unscanned while this guard stays green. Pin both
# sides to the same expression so they cannot diverge on a rename.
# GitHub expression bindings are literal YAML bytes in this wiring check.
# shellcheck disable=SC2016
image_name="$(yq -r '.env.IMAGE_NAME' "${workflow}")"
[[ "${image_name}" == '${{ github.repository }}' ]] || {
  echo "FAIL: docker-publish env.IMAGE_NAME is not \${{ github.repository }}: ${image_name}" >&2
  exit 1
}
root_leg="$(yq -r '.jobs."trivy-image".strategy.matrix.include[] | select(.image == "eshu") | [.repository, .tag_style] | @tsv' "${security_workflow}")"
# shellcheck disable=SC2016
[[ "${root_leg}" == "$(printf '${{ github.repository }}\tauto')" ]] || {
  echo "FAIL: trivy-image root leg repository is not \${{ github.repository }} with tag_style auto: ${root_leg}" >&2
  exit 1
}
# The resolve step forwards the leg's matrix values into the resolver:
# REPOSITORY selects which eshu-hq repo to resolve and TAG_STYLE selects
# the tag scheme, mirroring the matrix legs pinned above. Without this tie
# a leg whose env still names a renamed repository, or a flipped tag_style,
# scans a ref that was never pushed and skips green on the resolver's 404.
# Scoped to the resolve step so a same-named binding elsewhere cannot
# satisfy the pin.
# GitHub expression bindings are literal YAML bytes in this wiring check.
# shellcheck disable=SC2016
resolve_env="$(STEP_NAME='Resolve image reference from triggering workflow_run' yq -r '.jobs."trivy-image".steps[] | select(.name == strenv(STEP_NAME)) | .env' "${security_workflow}")"
# shellcheck disable=SC2016
for binding in 'REPOSITORY: ${{ matrix.repository }}' \
  'TAG_STYLE: ${{ matrix.tag_style }}'; do
  printf '%s\n' "${resolve_env}" | rg -Fq "${binding}" || { echo "FAIL: resolve step env missing ${binding}" >&2; exit 1; }
done

repo="${scratch}/repo"
mkdir -p "${repo}/scripts/ci"
ln -s "${root}/scripts/ci/select-docker-publish-lanes.sh" "${repo}/scripts/ci/select-docker-publish-lanes.sh"
git -C "${repo}" init -q -b main
git -C "${repo}" config user.name CI
git -C "${repo}" config user.email ci@example.invalid
printf 'FROM scratch\n' > "${repo}/Dockerfile"
git -C "${repo}" add Dockerfile
git -C "${repo}" commit -qm base
base="$(git -C "${repo}" rev-parse HEAD)"
git -C "${repo}" update-ref refs/remotes/origin/main "${base}"
printf 'RUN true\n' >> "${repo}/Dockerfile"
git -C "${repo}" commit -qam image-change
image_head="$(git -C "${repo}" rev-parse HEAD)"

run_selection() {
  local event="$1" head="$2" pr_base="${3:-${base}}" ref_type="${4:-branch}"
  : > "${scratch}/output"
  (cd "${repo}" && GITHUB_OUTPUT="${scratch}/output" GITHUB_EVENT_NAME="${event}" \
    GITHUB_REF_TYPE="${ref_type}" GITHUB_SHA="${head}" PR_BASE_SHA="${pr_base}" \
    PR_HEAD_SHA="${head}" BEFORE_SHA="${base}" bash scripts/ci/select-docker-publish-lanes.sh)
}
# The Helm chart lane moved to eshu-hq/eshu-deploy under #8871: only the
# eshu-side image, apkfloors, scannerpins, and satellites lanes remain
# selectable here.
for mode in tag workflow_dispatch; do
  if [[ "${mode}" == tag ]]; then
    run_selection push "${base}" "${base}" tag
  else
    run_selection workflow_dispatch "${base}"
  fi
  for lane in image apkfloors scannerpins satellites mocks console; do
    rg -q "^${lane}=true$" "${scratch}/output"
  done
done
run_selection merge_group "${image_head}"
rg -q '^image=true$' "${scratch}/output"
rg -q '^apkfloors=true$' "${scratch}/output"
rg -q '^scannerpins=true$' "${scratch}/output"
rg -q '^satellites=false$' "${scratch}/output" # root Dockerfile is not a satellite path.
rg -q '^mocks=true$' "${scratch}/output" # the mock stages live in the root Dockerfile.
mkdir -p "${repo}/go"
printf 'package sample\n' > "${repo}/go/sample.go"
git -C "${repo}" add go/sample.go
git -C "${repo}" commit -qm go
run_selection merge_group "$(git -C "${repo}" rev-parse HEAD)"
rg -q '^image=true$' "${scratch}/output" # Dockerfile is still in merge-base range.
git -C "${repo}" update-ref refs/remotes/origin/main "${image_head}"
run_selection merge_group "$(git -C "${repo}" rev-parse HEAD)"
rg -q '^image=false$' "${scratch}/output"
go_head="$(git -C "${repo}" rev-parse HEAD)"
run_selection pull_request "${go_head}" "${image_head}"
rg -q '^image=true$' "${scratch}/output"
git -C "${repo}" update-ref refs/remotes/origin/main "${go_head}"
run_selection merge_group "${go_head}"
rg -q '^image=false$' "${scratch}/output"
rg -q '^apkfloors=false$' "${scratch}/output"
rg -q '^scannerpins=false$' "${scratch}/output"
rg -q '^satellites=false$' "${scratch}/output"
git -C "${repo}" add scripts/ci/select-docker-publish-lanes.sh
git -C "${repo}" commit -qm selector-helper
selector_head="$(git -C "${repo}" rev-parse HEAD)"
run_selection merge_group "${selector_head}"
rg -q '^image=true$' "${scratch}/output"
rg -q '^apkfloors=true$' "${scratch}/output"
rg -q '^scannerpins=true$' "${scratch}/output"
rg -q '^satellites=true$' "${scratch}/output"
rg -q '^mocks=true$' "${scratch}/output"
rg -q '^console=true$' "${scratch}/output"
git -C "${repo}" update-ref refs/remotes/origin/main "${selector_head}"
# #8879: a lone touch to the lane self-test selects the satellites lane
# (whose coverage it carries) and nothing else.
selftest_base="$(git -C "${repo}" rev-parse HEAD)"
printf '# selftest\n' >> "${repo}/scripts/ci/test-docker-publish-extracted-steps.sh"
git -C "${repo}" add scripts/ci/test-docker-publish-extracted-steps.sh
git -C "${repo}" commit -qm lane-selftest
run_selection pull_request "$(git -C "${repo}" rev-parse HEAD)" "${selftest_base}"
rg -q '^image=false$' "${scratch}/output"
rg -q '^apkfloors=false$' "${scratch}/output"
rg -q '^scannerpins=false$' "${scratch}/output"
rg -q '^satellites=true$' "${scratch}/output"
rg -q '^mocks=true$' "${scratch}/output"
rg -q '^console=true$' "${scratch}/output"
git -C "${repo}" update-ref refs/remotes/origin/main "$(git -C "${repo}" rev-parse HEAD)"
# Console SPA image: changes confined to docker/console, go/cmd/console,
# apps/console, or the root Node lockfile/version files select only the
# console lane — never the 45-minute root image build.
for console_path in docker/console/Dockerfile go/cmd/console/main.go apps/console/src/App.tsx package.json package-lock.json .nvmrc; do
  console_base="$(git -C "${repo}" rev-parse HEAD)"
  mkdir -p "${repo}/$(dirname "${console_path}")"
  printf '# console\n' >> "${repo}/${console_path}"
  git -C "${repo}" add "${console_path}"
  git -C "${repo}" commit -qm "${console_path##*/}"
  run_selection pull_request "$(git -C "${repo}" rev-parse HEAD)" "${console_base}"
  rg -q '^image=false$' "${scratch}/output"
  rg -q '^apkfloors=false$' "${scratch}/output"
  rg -q '^scannerpins=false$' "${scratch}/output"
  rg -q '^satellites=false$' "${scratch}/output"
  rg -q '^mocks=false$' "${scratch}/output"
  rg -q '^console=true$' "${scratch}/output"
  git -C "${repo}" update-ref refs/remotes/origin/main "$(git -C "${repo}" rev-parse HEAD)"
done
# Shared buildinfo package imported by go/cmd/console and root binaries must
# select both image and console lanes.
buildinfo_base="$(git -C "${repo}" rev-parse HEAD)"
mkdir -p "${repo}/go/internal/buildinfo"
printf 'package buildinfo\n' > "${repo}/go/internal/buildinfo/buildinfo.go"
git -C "${repo}" add go/internal/buildinfo/buildinfo.go
git -C "${repo}" commit -qm buildinfo-change
run_selection pull_request "$(git -C "${repo}" rev-parse HEAD)" "${buildinfo_base}"
rg -q '^image=true$' "${scratch}/output"
rg -q '^console=true$' "${scratch}/output"
rg -q '^mocks=false$' "${scratch}/output"
git -C "${repo}" update-ref refs/remotes/origin/main "$(git -C "${repo}" rev-parse HEAD)"
# #11889: a change confined to one mock's own package selects only the mocks
# lane — the mock binaries never ship in the runtime image, so the image,
# apkfloors, scannerpins, and satellites lanes stay off.
for mock_path in go/cmd/mock-oidc-idp/main.go go/cmd/mock-github/server.go go/cmd/mock-saml-idp/server.go; do
  mock_base="$(git -C "${repo}" rev-parse HEAD)"
  mkdir -p "${repo}/$(dirname "${mock_path}")"
  printf '# mock\n' >> "${repo}/${mock_path}"
  git -C "${repo}" add "${mock_path}"
  git -C "${repo}" commit -qm "${mock_path##*/}"
  run_selection pull_request "$(git -C "${repo}" rev-parse HEAD)" "${mock_base}"
  rg -q '^image=false$' "${scratch}/output"
  rg -q '^apkfloors=false$' "${scratch}/output"
  rg -q '^scannerpins=false$' "${scratch}/output"
  rg -q '^satellites=false$' "${scratch}/output"
  rg -q '^mocks=true$' "${scratch}/output"
  git -C "${repo}" update-ref refs/remotes/origin/main "$(git -C "${repo}" rev-parse HEAD)"
done
# #11889: a generic Go change outside the mock packages selects the image
# lane but not the mocks lane. This uses its own path: the pre-existing
# unrelated-go case below truncates go/internal/other/other.go with >, which
# is a no-op once that file is committed.
generic_base="$(git -C "${repo}" rev-parse HEAD)"
mkdir -p "${repo}/go/internal/unrelated"
printf 'package unrelated\n' > "${repo}/go/internal/unrelated/unrelated.go"
git -C "${repo}" add go/internal/unrelated/unrelated.go
git -C "${repo}" commit -qm unrelated-mock-go
run_selection pull_request "$(git -C "${repo}" rev-parse HEAD)" "${generic_base}"
rg -q '^image=true$' "${scratch}/output"
rg -q '^mocks=false$' "${scratch}/output"
rg -q '^console=false$' "${scratch}/output"
git -C "${repo}" update-ref refs/remotes/origin/main "$(git -C "${repo}" rev-parse HEAD)"

# #7762: the runtime image tool verifier and its suite select the image lane,
# whose verify-reproducibility job runs them against the built rootfs. The
# scanner destination image builds were removed from eshu with #9741 (port
# into eshu-scanner-worker in progress, #8878 box 10), so no scanner image verifier selects a lane here anymore; the
# shared rootfs-resolve library the runtime verifier sources still does.
for tool_script in scripts/verify-runtime-image-tools.sh scripts/test-verify-runtime-image-tools.sh scripts/lib/rootfs-resolve.sh; do
  tool_base="$(git -C "${repo}" rev-parse HEAD)"
  mkdir -p "${repo}/$(dirname "${tool_script}")"
  printf '#!/usr/bin/env bash\n' > "${repo}/${tool_script}"
  git -C "${repo}" add "${tool_script}"
  git -C "${repo}" commit -qm "${tool_script##*/}"
  run_selection pull_request "$(git -C "${repo}" rev-parse HEAD)" "${tool_base}"
  rg -q '^image=true$' "${scratch}/output"
  rg -q '^apkfloors=false$' "${scratch}/output"
  rg -q '^satellites=false$' "${scratch}/output"
done
# The reproducibility build asserts the canonical mirror digests from
# specs/ci-images.v1.json and feeds them to the runtime image build, so a
# change to either file must select the image lane (whose
# verify-reproducibility job consumes both). Otherwise the registry selects
# docker-image-reproducibility while every publish job skips, and the
# aggregator fails closed (#8397).
for repro_file in specs/ci-images.v1.json scripts/ci/build-reproducibility-image.sh; do
  repro_base="$(git -C "${repo}" rev-parse HEAD)"
  mkdir -p "${repo}/$(dirname "${repro_file}")"
  printf '# repro\n' > "${repo}/${repro_file}"
  git -C "${repo}" add "${repro_file}"
  git -C "${repo}" commit -qm "${repro_file##*/}"
  run_selection pull_request "$(git -C "${repo}" rev-parse HEAD)" "${repro_base}"
  rg -q '^image=true$' "${scratch}/output"
  rg -q '^apkfloors=false$' "${scratch}/output"
  rg -q '^satellites=false$' "${scratch}/output"
done
# #9491: the scanner digest pin verifier, its suite, and the relocated pin
# leaf (#8878) select the scannerpins lane, while unrelated paths leave it
# off.
for pins_path in scripts/verify-scanner-digest-pins.sh scripts/test-verify-scanner-digest-pins.sh scripts/check-scanner-freshness.sh scripts/test-check-scanner-freshness.sh go/internal/collector/scannercomponent/manifest.go; do
  pins_base="$(git -C "${repo}" rev-parse HEAD)"
  mkdir -p "${repo}/$(dirname "${pins_path}")"
  printf '# pins\n' > "${repo}/${pins_path}"
  git -C "${repo}" add "${pins_path}"
  git -C "${repo}" commit -qm "${pins_path##*/}"
  run_selection pull_request "$(git -C "${repo}" rev-parse HEAD)" "${pins_base}"
  rg -q '^scannerpins=true$' "${scratch}/output"
done
pins_base="$(git -C "${repo}" rev-parse HEAD)"
mkdir -p "${repo}/go/internal/other"
printf 'package other\n' > "${repo}/go/internal/other/other.go"
git -C "${repo}" add go/internal/other/other.go
git -C "${repo}" commit -qm unrelated-go
run_selection pull_request "$(git -C "${repo}" rev-parse HEAD)" "${pins_base}"
rg -q '^scannerpins=false$' "${scratch}/output"
rg -q '^satellites=false$' "${scratch}/output"
# #9491: the shared installer the scannerpins live job uses is a registry
# trigger for this gate, so a lone touch must select the scannerpins lane;
# otherwise the registry selects the gate while every publish job skips and
# the aggregator fails closed.
retry_base="$(git -C "${repo}" rev-parse HEAD)"
mkdir -p "${repo}/scripts/ci"
printf '# retry\n' > "${repo}/scripts/ci/go-install-retry.sh"
git -C "${repo}" add scripts/ci/go-install-retry.sh
git -C "${repo}" commit -qm go-install-retry
run_selection pull_request "$(git -C "${repo}" rev-parse HEAD)" "${retry_base}"
rg -q '^scannerpins=true$' "${scratch}/output"
# #9503: the non-Go staleness inputs the content-hash section watches (the
# base-image spec and the module files) select the scannerpins lane, while
# the reproducibility builder stays image-only; otherwise the registry
# selects scanner-digest-pins while every publish job skips and the
# aggregator fails closed.
for nongo_path in specs/ci-images.v1.json go/go.mod go/go.sum; do
  nongo_base="$(git -C "${repo}" rev-parse HEAD)"
  mkdir -p "${repo}/$(dirname "${nongo_path}")"
  printf '# nongo\n' > "${repo}/${nongo_path}"
  git -C "${repo}" add "${nongo_path}"
  git -C "${repo}" commit -qm "${nongo_path##*/}"
  run_selection pull_request "$(git -C "${repo}" rev-parse HEAD)" "${nongo_base}"
  rg -q '^scannerpins=true$' "${scratch}/output"
  if [[ "${nongo_path}" == go/go.* ]]; then
    rg -q '^console=true$' "${scratch}/output"
  fi
done
builder_base="$(git -C "${repo}" rev-parse HEAD)"
printf '# builder again\n' >> "${repo}/scripts/ci/build-reproducibility-image.sh"
git -C "${repo}" add scripts/ci/build-reproducibility-image.sh
git -C "${repo}" commit -qm builder-again
run_selection pull_request "$(git -C "${repo}" rev-parse HEAD)" "${builder_base}"
rg -q '^image=true$' "${scratch}/output"
rg -q '^scannerpins=false$' "${scratch}/output"
rg -q '^satellites=false$' "${scratch}/output"
# #8879: the satellite Dockerfiles and per-arch pin files feed the satellite
# digest-gate builds (satellites lane) and the --dockerfile apk audit
# (apkfloors lane). Any other lane combination leaves a registry-selected
# gate with every publish job skipped and the aggregator fails closed.
for sat_path in docker/satellites/ocr/Dockerfile docker/satellites/transcription/Dockerfile specs/satellite-pins/ocr.amd64.json specs/satellite-pins/transcription.arm64.json specs/satellite-pins/README.md; do
  sat_base="$(git -C "${repo}" rev-parse HEAD)"
  mkdir -p "${repo}/$(dirname "${sat_path}")"
  printf '# satellite pins\n' > "${repo}/${sat_path}"
  git -C "${repo}" add "${sat_path}"
  git -C "${repo}" commit -qm "${sat_path##*/}"
  run_selection pull_request "$(git -C "${repo}" rev-parse HEAD)" "${sat_base}"
  rg -q '^image=false$' "${scratch}/output"
  rg -q '^apkfloors=true$' "${scratch}/output"
  rg -q '^scannerpins=false$' "${scratch}/output"
  rg -q '^satellites=true$' "${scratch}/output"
done
# #12080: the two collector seed Dockerfiles carry apk floors the
# --dockerfile audit covers (apkfloors lane), so a seed-only change must
# select that lane like a satellite Dockerfile does. Without a dedicated
# seed arm above go/*, a seed path selects only the image lane, the
# verify-apk-floors job skips, and no workflow ever audits the seed floors.
for seed_path in go/cmd/collector-document-import/Dockerfile.seed go/cmd/collector-media-import/Dockerfile.seed; do
  seed_base="$(git -C "${repo}" rev-parse HEAD)"
  mkdir -p "${repo}/$(dirname "${seed_path}")"
  printf '# seed floors\n' > "${repo}/${seed_path}"
  git -C "${repo}" add "${seed_path}"
  git -C "${repo}" commit -qm "${seed_path##*/}"
  run_selection pull_request "$(git -C "${repo}" rev-parse HEAD)" "${seed_base}"
  rg -q '^image=false$' "${scratch}/output"
  rg -q '^apkfloors=true$' "${scratch}/output"
  rg -q '^scannerpins=false$' "${scratch}/output"
  rg -q '^satellites=false$' "${scratch}/output"
  rg -q '^mocks=false$' "${scratch}/output"
done
# #10248: a pull_request run diffs the PR head against the branch point, not
# against the payload base.sha. base.sha is the base branch tip when the event
# fired, so a PR branched before later main commits diffed against it picked up
# the reverse of those main commits and selected lanes (a 45-minute image
# build) the PR never touched. Every case below runs the production selector in
# a fresh repo: main moves from the branch point B0 to T by editing Go, and the
# PR branch stays at B0 with a docs-only change, or a Go change for the control.
lanes="${scratch}/lanes"
mkdir -p "${lanes}/scripts/ci" "${lanes}/docs" "${lanes}/go"
ln -s "${root}/scripts/ci/select-docker-publish-lanes.sh" "${lanes}/scripts/ci/select-docker-publish-lanes.sh"
git -C "${lanes}" init -q -b main
git -C "${lanes}" config user.name CI
git -C "${lanes}" config user.email ci@example.invalid
printf 'FROM scratch\n' > "${lanes}/Dockerfile"
printf '# docs\n' > "${lanes}/docs/a.md"
printf 'package sample\n' > "${lanes}/go/sample.go"
git -C "${lanes}" add Dockerfile docs go
git -C "${lanes}" commit -qm branch-point
lanes_b0="$(git -C "${lanes}" rev-parse HEAD)"
git -C "${lanes}" checkout -q -b pr-docs
printf '# note\n' >> "${lanes}/docs/a.md"
git -C "${lanes}" commit -qam pr-docs-change
lanes_docs_head="$(git -C "${lanes}" rev-parse HEAD)"
git -C "${lanes}" checkout -q -b pr-go "${lanes_b0}"
printf '// pr\n' >> "${lanes}/go/sample.go"
git -C "${lanes}" commit -qam pr-go-change
lanes_go_head="$(git -C "${lanes}" rev-parse HEAD)"
git -C "${lanes}" checkout -q main
printf '// main\n' >> "${lanes}/go/sample.go"
git -C "${lanes}" commit -qam main-moves
lanes_tip="$(git -C "${lanes}" rev-parse HEAD)"

run_lanes() {
  local head="$1" pr_base="$2"
  : > "${scratch}/output"
  (cd "${lanes}" && GITHUB_OUTPUT="${scratch}/output" GITHUB_EVENT_NAME=pull_request \
    GITHUB_REF_TYPE=branch GITHUB_SHA="${head}" PR_BASE_SHA="${pr_base}" \
    PR_HEAD_SHA="${head}" BEFORE_SHA="${lanes_b0}" bash scripts/ci/select-docker-publish-lanes.sh)
}
# Payload base.sha is main's tip T, ahead of the PR's branch point.
run_lanes "${lanes_docs_head}" "${lanes_tip}"
rg -q '^image=false$' "${scratch}/output" || {
  echo 'FAIL: a docs-only PR behind main selected the image lane from the moved base' >&2
  exit 1
}
rg -q '^apkfloors=false$' "${scratch}/output"
rg -q '^scannerpins=false$' "${scratch}/output"
# Control: the payload base is the branch point itself (a rebased PR).
run_lanes "${lanes_docs_head}" "${lanes_b0}"
rg -q '^image=false$' "${scratch}/output"
# No merge base (a payload base with unrelated history): keep the payload value
# rather than fail the lane selection.
git -C "${lanes}" checkout -q --orphan unrelated
git -C "${lanes}" rm -rfq --cached . >/dev/null
printf 'x\n' > "${lanes}/unrelated.txt"
git -C "${lanes}" add unrelated.txt
git -C "${lanes}" commit -qm unrelated-root
lanes_unrelated="$(git -C "${lanes}" rev-parse HEAD)"
git -C "${lanes}" checkout -q -f main
run_lanes "${lanes_docs_head}" "${lanes_unrelated}"
rg -q '^image=true$' "${scratch}/output" || {
  echo 'FAIL: a payload base with no merge base did not fall back to the payload diff' >&2
  exit 1
}
# A PR that does change Go still selects the image lane while main has moved.
run_lanes "${lanes_go_head}" "${lanes_tip}"
rg -q '^image=true$' "${scratch}/output" || {
  echo 'FAIL: a Go-changing PR behind main did not select the image lane' >&2
  exit 1
}
printf 'PASS: production workflow selector steps execute with expected event behavior\n'
