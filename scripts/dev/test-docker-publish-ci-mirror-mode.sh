#!/usr/bin/env bash
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
workflow="${1:-${repo_root}/.github/workflows/docker-publish.yml}"

fail() {
  printf 'FAIL: %s\n' "$*" >&2
  exit 1
}

for tool in yq jq; do
  command -v "${tool}" > /dev/null || fail "required tool not found: ${tool}"
done

# Job names and `if:` values come from a YAML parse, not from indentation
# (#12499): flow style, `key :`, anchors, tags, and `? key` are all job keys.
#
# Prints the job's `if:` only when it is the sole `if:` key and a plain scalar.
# A lookup takes the last duplicate key, and a `>-` block parses to the same
# string as the pinned one-line form, so both print nothing here.
job_condition() {
  yq -r ".jobs[\"$1\"] | select(([keys | .[] | select(. == \"if\")] | length) == 1)
    | .if | select(style == \"\")" "${workflow}" ||
    fail "$1 job cannot be read from the workflow"
}

# Textual on purpose: the mirror jobs are pinned verbatim below.
job_body() {
  local job="$1"
  awk -v wanted="  ${job}:" '
    /^  ["\047]?[A-Za-z_][A-Za-z0-9_-]*["\047]?:[[:space:]]*(#.*)?$/ {
      if (in_job) exit
      in_job = ($0 == wanted)
    }
    in_job { print }
  ' "${workflow}"
}

step_body() {
  local wanted="      - name: $2"
  awk -v wanted="${wanted}" '
    /^      - (name|uses):/ {
      if (in_step) exit
      in_step = ($0 == wanted)
    }
    in_step { print }
  ' <<< "$1"
}

require_unconditional_step() {
  local step="$1" name="$2"
  [[ -n "${step}" ]] || fail "${name} step is missing"
  if rg -q '^        (if|continue-on-error)[[:space:]]*:' <<< "${step}"; then
    fail "${name} step can be skipped or its failure ignored"
  fi
}

expected_release_condition() {
  local guard="github.event_name != 'workflow_dispatch' || inputs.mode == 'release'"
  local release
  case "$1" in
    changes)
      release="${guard}"
      ;;
    verify-apk-floors)
      release="(${guard}) && (github.event_name == 'pull_request' && needs.changes.outputs.apkfloors == 'true')"
      ;;
    verify-scanner-digest-pins)
      release="(${guard}) && (github.event_name == 'pull_request' && needs.changes.outputs.scannerpins == 'true')"
      ;;
    # #8879: the satellites proof runs on pull_request and push alike (the
    # pin files are arch-specific, so the main push must prove what the PR
    # plan cannot schedule from trusted definitions). No pull_request
    # restriction, unlike the token-floor audits above.
    verify-satellite-gates)
      release="(${guard}) && needs.changes.outputs.satellites == 'true'"
      ;;
    build-and-push-image|verify-reproducibility)
      release="(${guard}) && needs.changes.outputs.image == 'true'"
      ;;
    build-and-push-mock-images)
      release="(${guard}) && needs.changes.outputs.mocks == 'true'"
      ;;
    build-and-push-console-image)
      release="(${guard}) && needs.changes.outputs.console == 'true'"
      ;;
    promote-moving-tags)
      release="(${guard}) && needs.changes.outputs.image == 'true' && needs.build-and-push-image.result == 'success' && ((github.event_name == 'push' && github.ref == 'refs/heads/main') || github.event_name == 'workflow_dispatch')"
      ;;
    attach-release-sbom)
      release="(${guard}) && needs.changes.outputs.image == 'true' && github.ref_type == 'tag'"
      ;;
    *) fail "unknown release job: $1" ;;
  esac
  printf '${{ (github.event_name != '\''pull_request'\'' || contains(fromJSON(inputs.plan_jobs || '\''[]'\''), '\''%s'\'')) && (%s) }}\n' "$1" "${release}"
}

rg -q '^  workflow_dispatch:$' "${workflow}" || fail 'manual dispatch missing'
# The mode default is parsed from its own input (#12499): a whole-file
# `default: release` match stays green when the release default moves onto
# another input. YAML 1.1 reads `on:` as boolean true on some parsers, so
# read both keys.
mode_default="$(yq -r '(.on // .true) | .workflow_dispatch.inputs.mode.default // ""' "${workflow}")" ||
  fail 'workflow dispatch inputs cannot be read from the workflow'
[[ "${mode_default}" == "release" ]] ||
  fail "workflow_dispatch mode default is '${mode_default}', expected 'release'"

# An added job cannot silently bypass the mirror-mode partition: a new
# publish job joins the partition only with the exact guarded release
# fence asserted below.
# The chart lane (package-and-push-chart) moved to eshu-deploy's
# chart-release.yml under #8871; it is no longer part of this partition.
expected_jobs=(changes verify-apk-floors build-and-push-image
  build-and-push-mock-images build-and-push-console-image
  promote-moving-tags verify-reproducibility verify-satellite-gates
  verify-scanner-digest-pins attach-release-sbom publish-ci-service-mirrors
  verify-public-ci-service-mirrors)
# Every key of every `jobs` map in every document, duplicates kept.
actual_jobs="$(yq ea -o=json -I=0 \
  '[to_entries | .[] | select(.key == "jobs") | .value | keys | .[]]' \
  "${workflow}")" || fail 'workflow YAML cannot be parsed'
partition="$(jq -r '. as $actual | $ARGS.positional as $expected
  | if ($actual | sort) == ($expected | sort) then "ok"
    else "unexpected \($actual - $expected | tojson), missing \($expected - $actual | tojson), " +
      "duplicated \($actual | group_by(.) | map(select(length > 1) | .[0]) | tojson)"
    end' --args "${expected_jobs[@]}" <<< "${actual_jobs}")"
[[ "${partition}" == ok ]] ||
  fail "workflow jobs differ from the guarded release-plus-mirror partition: ${partition}"

for job in changes verify-apk-floors build-and-push-image \
  build-and-push-mock-images build-and-push-console-image promote-moving-tags \
  verify-reproducibility verify-satellite-gates verify-scanner-digest-pins attach-release-sbom; do
  condition="$(job_condition "${job}")"
  [[ "${condition}" == "$(expected_release_condition "${job}")" ]] ||
    fail "${job} release condition differs from its guarded exact shape"
done
sbom_condition="$(job_condition attach-release-sbom)"
[[ "${sbom_condition}" == *"needs.changes.outputs.image == 'true' && github.ref_type == 'tag'"* ]] ||
  fail 'release SBOM job no longer requires an image tag release'

for spec in 'publish-ci-service-mirrors:ci-mirrors-publish' \
  'verify-public-ci-service-mirrors:ci-mirrors-verify-public'; do
  job="${spec%%:*}"
  mode="${spec#*:}"
  condition="$(job_condition "${job}")"
  expected_condition="github.event_name == 'workflow_dispatch' && inputs.mode == '${mode}' && github.repository == 'eshu-hq/eshu' && github.ref == 'refs/heads/main'"
  [[ "${condition}" == "${expected_condition}" ]] ||
    fail "${job} is not limited to its exact mode on eshu-hq/eshu main"
done

publisher_body="$(job_body publish-ci-service-mirrors)"
verifier_body="$(job_body verify-public-ci-service-mirrors)"
for job in publish-ci-service-mirrors verify-public-ci-service-mirrors; do
  body="$(job_body "${job}")"
  crane_step="$(step_body "${body}" 'Install pinned crane')"
  require_unconditional_step "${crane_step}" "${job} pinned crane install"
  rg -Fqx -- '        run: GOBIN="${RUNNER_TEMP}" scripts/ci/go-install-retry.sh github.com/google/go-containerregistry/cmd/crane@v0.20.6' \
    <<< "${crane_step}" || fail "${job} lacks the pinned crane install command"
  crane_line="$(rg -n -m1 '^      - name: Install pinned crane$' <<< "${body}")"
  rg -Uq '^      - name: Install ripgrep\n        run: scripts/ci/install-apt-packages.sh ripgrep$' \
    <<< "${body}" || fail "${job} lacks the pinned ripgrep installer"
  installer_line="$(rg -n -m1 '^      - name: Install ripgrep$' <<< "${body}")"
  test_line="$(rg -n -m1 '^      - name: Test publisher safety contract$' <<< "${body}")"
  [[ -n "${test_line}" && "${crane_line%%:*}" -lt "${test_line%%:*}" &&
    "${installer_line%%:*}" -lt "${test_line%%:*}" ]] ||
    fail "${job} installs a tool after its safety test"
  safety_step="$(step_body "${body}" 'Test publisher safety contract')"
  require_unconditional_step "$(step_body "${body}" 'Install ripgrep')" "${job} ripgrep install"
  require_unconditional_step "${safety_step}" "${job} publisher safety test"
  rg -q '^        run: bash scripts/dev/test-publish-ci-image-mirrors.sh$' <<< "${safety_step}" ||
    fail "${job} does not run its publisher safety test"
done
copy_step="$(step_body "${publisher_body}" 'Copy exact upstream indexes')"
verify_step="$(step_body "${verifier_body}" 'Verify anonymous digests')"
login_step="$(step_body "${publisher_body}" 'Log in to GHCR')"
require_unconditional_step "${copy_step}" 'publisher copy'
require_unconditional_step "${verify_step}" 'public verification'
require_unconditional_step "${login_step}" 'publisher GHCR login'
rg -q '^          CRANE_BIN: \$\{\{ runner.temp \}\}/crane$' <<< "${copy_step}" ||
  fail 'publisher copy step lacks the pinned crane binary binding'
rg -q '^          CRANE_BIN: \$\{\{ runner.temp \}\}/crane$' <<< "${verify_step}" ||
  fail 'public verifier step lacks the pinned crane binary binding'
copy_line="$(rg -n -m1 '^      - name: Copy exact upstream indexes$' <<< "${publisher_body}")"
login_line="$(rg -n -m1 '^      - name: Log in to GHCR$' <<< "${publisher_body}")"
verify_line="$(rg -n -m1 '^      - name: Verify anonymous digests$' <<< "${verifier_body}")"
publish_test_line="$(rg -n -m1 '^      - name: Test publisher safety contract$' <<< "${publisher_body}")"
verify_test_line="$(rg -n -m1 '^      - name: Test publisher safety contract$' <<< "${verifier_body}")"
[[ -n "${copy_line}" && -n "${login_line}" &&
  "${publish_test_line%%:*}" -lt "${login_line%%:*}" &&
  "${login_line%%:*}" -lt "${copy_line%%:*}" ]] ||
  fail 'publisher safety test and login must precede the copy'
[[ -n "${verify_line}" && "${verify_test_line%%:*}" -lt "${verify_line%%:*}" ]] ||
  fail 'public safety test must precede verification'
rg -q '^        run: bash scripts/dev/publish-ci-image-mirrors.sh publish$' <<< "${copy_step}" ||
  fail 'publisher job does not run the pinned publisher'
rg -q '^          EXPECTED_REVIEWED_SHA: \$\{\{ inputs.expected_sha \}\}$' <<< "${copy_step}" ||
  fail 'publisher job does not bind the reviewed SHA input'
rg -q '^      packages: write$' <<< "${publisher_body}" ||
  fail 'publisher job lacks package-write permission'
rg -q '^        uses: docker/login-action@v3$' <<< "${login_step}" ||
  fail 'publisher job lacks GHCR login'
rg -q '^          password: \$\{\{ secrets.GITHUB_TOKEN \}\}$' <<< "${login_step}" ||
  fail 'publisher login lacks the job-scoped GitHub token'

rg -q '^        run: bash scripts/dev/publish-ci-image-mirrors.sh verify-public$' <<< "${verify_step}" ||
  fail 'public verifier job does not run anonymous verification'
rg -q '^      contents: read$' <<< "${verifier_body}" ||
  fail 'public verifier job lacks read-only contents permission'
if rg -q '^      packages:|docker/login-action|secrets.GITHUB_TOKEN' <<< "${verifier_body}"; then
  fail 'public verifier job can access GHCR credentials or packages permission'
fi

# Pin each mirror job verbatim, comments and blank lines aside. A step, env key,
# or permission ADDED to the job that holds packages: write and the GHCR login
# passes every targeted check above, so the whole job text must match a fixture.
for spec in 'publish-ci-service-mirrors:ci-image-mirror-publish-job.txt' \
  'verify-public-ci-service-mirrors:ci-image-mirror-verify-public-job.txt'; do
  job="${spec%%:*}"
  fixture="${repo_root}/scripts/dev/fixtures/${spec#*:}"
  [[ -f "${fixture}" ]] || fail "${job} pinned step-list fixture is missing"
  actual="$(job_body "${job}" | awk '!/^[[:space:]]*(#|$)/')"
  [[ "${actual}" == "$(< "${fixture}")" ]] ||
    fail "${job} differs from its pinned step list in scripts/dev/fixtures/${spec#*:}; a changed or added step, env key, or permission needs a reviewed fixture update"
done

if [[ "$#" -eq 0 ]]; then
  # The seeded RED self-checks live in a sibling so both files stay well
  # under the 500-line tooling cap (test-pre-enqueue-check.sh precedent).
  source "${repo_root}/scripts/dev/test-docker-publish-ci-mirror-mode-cases.sh"
  run_mirror_mode_selftests
fi

printf 'PASS: mirror jobs preserve calls, SHA fence, and least-privilege permissions; release jobs stay excluded\n'
