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

# YAML treats CR, NEL, LS and PS as line breaks; awk and rg split on \n only.
# Any of them lets a "comment" line carry live keys past the textual mirror
# pin below, so the workflow may not contain one anywhere (#12499).
[[ -r "${workflow}" ]] || fail "workflow is not readable: ${workflow}"
break_rc=0
rg -n '\r|\x{0085}|\x{2028}|\x{2029}' "${workflow}" >&2 || break_rc=$?
[[ "${break_rc}" -ne 0 ]] ||
  fail 'workflow holds a hidden line break (CR, U+0085, U+2028 or U+2029; lines above)'
[[ "${break_rc}" -eq 1 ]] || fail "hidden line break scan failed (rg exit ${break_rc})"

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

# Textual on purpose: the mirror jobs are pinned verbatim below. The slice
# keys on a `  name:` header line, so a decoy header inside a block scalar is
# read as the job instead of the real one; that limit is accepted and tracked
# in eshu-hq/eshu#12576.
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

# Pinned top-level `on` triggers (#12499). An added event
# (pull_request_target, schedule), a widened push filter, or a reshaped
# dispatch/call contract runs release or mirror jobs on an unguarded path,
# so the event set, the push filter, and the input contracts are pinned to
# today's exact shape. Duplicate keys are last-wins single lookups, so each
# is counted like the duplicate-if: guard above; a second block fails.
on_blocks="$(yq ea -o=json -I=0 '[to_entries | .[] | select(.key == "on" or .key == true)] | length' "${workflow}")" ||
  fail 'workflow triggers cannot be read from the workflow'
if rg -qv '^1$' <<< "${on_blocks}"; then
  fail 'top-level on: trigger block is missing or duplicated'
fi
dispatch_count="$(yq ea -o=json -I=0 '[(.on // .true) | to_entries | .[] | select(.key == "workflow_dispatch")] | length' "${workflow}")" ||
  fail 'workflow triggers cannot be read from the workflow'
if rg -qv '^1$' <<< "${dispatch_count}"; then
  fail 'duplicate workflow_dispatch trigger'
fi
mode_input_count="$(yq ea -o=json -I=0 '[(.on // .true) | .workflow_dispatch.inputs | to_entries | .[] | select(.key == "mode")] | length' "${workflow}")" ||
  fail 'workflow triggers cannot be read from the workflow'
if rg -qv '^1$' <<< "${mode_input_count}"; then
  fail 'duplicate mode input'
fi
mode_default_count="$(yq ea -o=json -I=0 '[(.on // .true) | .workflow_dispatch.inputs.mode | to_entries | .[] | select(.key == "default")] | length' "${workflow}")" ||
  fail 'workflow triggers cannot be read from the workflow'
if rg -qv '^1$' <<< "${mode_default_count}"; then
  fail 'duplicate mode default'
fi
expected_on_keys='["push","workflow_call","workflow_dispatch"]'
on_keys="$(yq ea -o=json -I=0 '[to_entries | .[] | select(.key == "on" or .key == true) | (.value | to_entries | .[].key)]' "${workflow}")" ||
  fail 'workflow triggers cannot be read from the workflow'
on_partition="$(jq -r --argjson expected "${expected_on_keys}" \
  'if sort == $expected then "ok" else "keys \(tojson)" end' <<< "${on_keys}")"
[[ "${on_partition}" == ok ]] ||
  fail "workflow triggers differ from the pinned event set: ${on_partition}"
push_pin="$(yq ea -o=json -I=0 '(.on // .true) | .push' "${workflow}" |
  jq -r --argjson expected '{"tags":["v*"]}' 'if . == $expected then "ok" else "shape \(tojson)" end')" ||
  fail 'push trigger cannot be read from the workflow'
[[ "${push_pin}" == ok ]] ||
  fail "push trigger differs from the pinned tag-only filter: ${push_pin}"
expected_dispatch_inputs='["expected_sha","mode","platforms"]'
dispatch_inputs="$(yq ea -o=json -I=0 '[(.on // .true) | .workflow_dispatch.inputs | to_entries | .[].key] | sort' "${workflow}")" ||
  fail 'workflow triggers cannot be read from the workflow'
inputs_pin="$(jq -r --argjson expected "${expected_dispatch_inputs}" \
  'if . == $expected then "ok" else "keys \(tojson)" end' <<< "${dispatch_inputs}")"
[[ "${inputs_pin}" == ok ]] ||
  fail "workflow_dispatch inputs differ from the pinned set: ${inputs_pin}"
mode_pin="$(yq ea -o=json -I=0 '(.on // .true) | .workflow_dispatch.inputs.mode | {"keys": ([to_entries | .[].key] | sort), "type": .type, "required": .required, "options": .options}' "${workflow}" |
  jq -r --argjson expected '{"keys":["default","description","options","required","type"],"options":["release","ci-mirrors-publish","ci-mirrors-verify-public"],"required":true,"type":"choice"}' 'if . == $expected then "ok" else "shape \(tojson)" end')" ||
  fail 'workflow_dispatch mode input cannot be read from the workflow'
[[ "${mode_pin}" == ok ]] ||
  fail "workflow_dispatch mode input is not the pinned release choice: ${mode_pin}"
platforms_pin="$(yq ea -o=json -I=0 '(.on // .true) | .workflow_dispatch.inputs.platforms | {"keys": ([to_entries | .[].key] | sort), "type": .type, "required": .required, "default": .default, "options": .options}' "${workflow}" |
  jq -r --argjson expected '{"default":"linux/amd64","keys":["default","description","options","required","type"],"options":["linux/amd64","linux/amd64,linux/arm64"],"required":false,"type":"choice"}' 'if . == $expected then "ok" else "shape \(tojson)" end')" ||
  fail 'workflow_dispatch platforms input cannot be read from the workflow'
[[ "${platforms_pin}" == ok ]] ||
  fail "workflow_dispatch platforms input is not the pinned platform choice: ${platforms_pin}"
sha_pin="$(yq ea -o=json -I=0 '(.on // .true) | .workflow_dispatch.inputs.expected_sha | {"keys": ([to_entries | .[].key] | sort), "type": .type, "required": .required}' "${workflow}" |
  jq -r --argjson expected '{"keys":["description","required","type"],"required":false,"type":"string"}' 'if . == $expected then "ok" else "shape \(tojson)" end')" ||
  fail 'workflow_dispatch expected_sha input cannot be read from the workflow'
[[ "${sha_pin}" == ok ]] ||
  fail "workflow_dispatch expected_sha input is not the pinned reviewed-SHA contract: ${sha_pin}"
expected_call='{"inputs":{"plan_gates":{"required":true,"type":"string"},"plan_jobs":{"required":true,"type":"string"},"plan_mode":{"required":true,"type":"string"}}}'
call_shape="$(yq ea -o=json -I=0 '(.on // .true) | .workflow_call' "${workflow}" | jq -c -S .)" ||
  fail 'workflow_call contract cannot be read from the workflow'
[[ "${call_shape}" == "${expected_call}" ]] ||
  fail 'workflow_call inputs differ from the pinned plan contract'

# Pinned workflow-level settings (#12499). Top-level permissions, env, and
# defaults merge into every job, including the mirror jobs pinned verbatim
# below, so each is pinned to today's exact value.
# A second `permissions` key (a scalar such as write-all) is invisible to the
# map-only key check below and to the first-value read after it, so the count
# is pinned to exactly one, like `on:` above.
top_perm_count="$(yq ea -o=json -I=0 '[to_entries | .[] | select(.key == "permissions")] | length' "${workflow}")" ||
  fail 'top-level permissions cannot be read from the workflow'
if rg -qv '^1$' <<< "${top_perm_count}"; then
  fail 'top-level permissions block is missing or duplicated'
fi
top_perm_keys="$(yq ea -o=json -I=0 '[to_entries | .[] | select(.key == "permissions") | (.value | select(tag == "!!map") | to_entries | .[].key)] | sort' "${workflow}")" ||
  fail 'top-level permissions cannot be read from the workflow'
perm_keys_pin="$(jq -r --argjson expected '["contents"]' \
  'if . == $expected then "ok" else "keys \(tojson)" end' <<< "${top_perm_keys}")"
[[ "${perm_keys_pin}" == ok ]] ||
  fail "top-level permissions differ from the pinned contents-read grant: ${perm_keys_pin}"
top_perm_value="$(yq ea -o=json -I=0 '[to_entries | .[] | select(.key == "permissions") | .value] | .[0]' "${workflow}" |
  jq -r --argjson expected '{"contents":"read"}' 'if . == $expected then "ok" else "value \(tojson)" end')" ||
  fail 'top-level permissions cannot be read from the workflow'
[[ "${top_perm_value}" == ok ]] ||
  fail "top-level permissions differ from the pinned contents-read grant: ${top_perm_value}"
expected_env_keys='["CGO_CFLAGS","CI_BUILDKIT_IMAGE","ESHU_ALPINE_IMAGE","ESHU_GO_IMAGE","ESHU_XX_IMAGE","IMAGE_NAME","IMAGE_PLATFORMS","REGISTRY"]'
top_env_keys="$(yq ea -o=json -I=0 '[to_entries | .[] | select(.key == "env") | (.value | select(tag == "!!map") | to_entries | .[].key)] | sort' "${workflow}")" ||
  fail 'top-level env cannot be read from the workflow'
env_keys_pin="$(jq -r --argjson expected "${expected_env_keys}" \
  'if . == $expected then "ok" else "keys \(tojson)" end' <<< "${top_env_keys}")"
[[ "${env_keys_pin}" == ok ]] ||
  fail "top-level env keys differ from the pinned set: ${env_keys_pin}"
expected_env='{"CGO_CFLAGS":"-O2 -g -std=gnu17","CI_BUILDKIT_IMAGE":"ghcr.io/eshu-hq/ci-mirror-buildkit@sha256:cec9f139f45e93c5c69c60f8b07cfad9f43f4ef6b6a6cd917527fea5ff2e3dea","ESHU_ALPINE_IMAGE":"ghcr.io/eshu-hq/ci-mirror-alpine@sha256:48b0309ca019d89d40f670aa1bc06e426dc0931948452e8491e3d65087abc07d","ESHU_GO_IMAGE":"ghcr.io/eshu-hq/ci-mirror-golang@sha256:e48d0fb2a2d1aa6959b08cc4424ac6ec0f166af3812b6beec13b56dfc401c674","ESHU_XX_IMAGE":"ghcr.io/eshu-hq/ci-mirror-xx@sha256:0c6a569797744e45955f39d4f7538ac344bfb7ebf0a54006a0a4297b153ccf0f","IMAGE_NAME":"${{ github.repository }}","IMAGE_PLATFORMS":"${{ github.event_name == '\''pull_request'\'' && '\''linux/amd64'\'' || (github.event_name == '\''workflow_dispatch'\'' && (inputs.platforms || '\''linux/amd64'\'') || '\''linux/amd64,linux/arm64'\'') }}","REGISTRY":"ghcr.io"}'
top_env_value="$(yq ea -o=json -I=0 '[to_entries | .[] | select(.key == "env") | .value] | .[0]' "${workflow}" | jq -c -S .)" ||
  fail 'top-level env cannot be read from the workflow'
[[ "${top_env_value}" == "${expected_env}" ]] ||
  fail 'top-level env differs from the pinned key/value set'
top_defaults="$(yq ea -o=json -I=0 '[to_entries | .[] | select(.key == "defaults")] | length' "${workflow}")" ||
  fail 'top-level defaults cannot be read from the workflow'
if rg -qv '^0$' <<< "${top_defaults}"; then
  fail 'top-level defaults: change how mirror-job run: steps execute'
fi
for mirror_job in publish-ci-service-mirrors verify-public-ci-service-mirrors; do
  mirror_defaults="$(yq -r ".jobs[\"${mirror_job}\"] | has(\"defaults\")" "${workflow}")" ||
    fail "${mirror_job} job cannot be read from the workflow"
  [[ "${mirror_defaults}" == "false" ]] ||
    fail "${mirror_job} carries a defaults: block"
done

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

# Every partition job declares its own permissions or is allowlisted to
# inherit the pinned top level; no partition job may call a reusable
# workflow instead of running its pinned steps (#12499).
for job in "${expected_jobs[@]}"; do
  has_permissions="$(yq -r ".jobs[\"${job}\"] | has(\"permissions\")" "${workflow}")" ||
    fail "${job} job cannot be read from the workflow"
  [[ "${has_permissions}" == "true" || "${job}" == "changes" ]] ||
    fail "${job} inherits top-level permissions without an allowlist entry"
  has_uses="$(yq -r ".jobs[\"${job}\"] | has(\"uses\")" "${workflow}")" ||
    fail "${job} job cannot be read from the workflow"
  [[ "${has_uses}" == "false" ]] ||
    fail "${job} calls a reusable workflow instead of running pinned steps"
done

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
  crane_line="$(rg -n -m1 '^      - name: Install pinned crane$' <<< "${body}" || true)"
  rg -Uq '^      - name: Install ripgrep\n        run: scripts/ci/install-apt-packages.sh ripgrep$' \
    <<< "${body}" || fail "${job} lacks the pinned ripgrep installer"
  installer_line="$(rg -n -m1 '^      - name: Install ripgrep$' <<< "${body}" || true)"
  test_line="$(rg -n -m1 '^      - name: Test publisher safety contract$' <<< "${body}" || true)"
  # The crane and ripgrep steps are proven present above; a renamed or removed
  # safety test would otherwise surface as a misleading ordering failure.
  [[ -n "${test_line}" ]] || fail "${job} safety test step is missing"
  [[ -n "${crane_line}" && -n "${installer_line}" &&
    "${crane_line%%:*}" -lt "${test_line%%:*}" &&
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
copy_line="$(rg -n -m1 '^      - name: Copy exact upstream indexes$' <<< "${publisher_body}" || true)"
login_line="$(rg -n -m1 '^      - name: Log in to GHCR$' <<< "${publisher_body}" || true)"
verify_line="$(rg -n -m1 '^      - name: Verify anonymous digests$' <<< "${verifier_body}" || true)"
publish_test_line="$(rg -n -m1 '^      - name: Test publisher safety contract$' <<< "${publisher_body}" || true)"
verify_test_line="$(rg -n -m1 '^      - name: Test publisher safety contract$' <<< "${verifier_body}" || true)"
[[ -n "${copy_line}" && -n "${login_line}" && -n "${publish_test_line}" &&
  "${publish_test_line%%:*}" -lt "${login_line%%:*}" &&
  "${login_line%%:*}" -lt "${copy_line%%:*}" ]] ||
  fail 'publisher safety test and login must precede the copy'
[[ -n "${verify_line}" && -n "${verify_test_line}" && "${verify_test_line%%:*}" -lt "${verify_line%%:*}" ]] ||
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
# The text slice reads a decoy job header inside a block scalar instead of the
# real job (accepted limit, eshu-hq/eshu#12576).
for spec in 'publish-ci-service-mirrors:ci-image-mirror-publish-job.txt' \
  'verify-public-ci-service-mirrors:ci-image-mirror-verify-public-job.txt'; do
  job="${spec%%:*}"
  fixture="${repo_root}/scripts/dev/fixtures/${spec#*:}"
  [[ -f "${fixture}" ]] || fail "${job} pinned step-list fixture is missing"
  actual="$(job_body "${job}" | awk '!/^[[:space:]]*(#|$)/')"
  [[ "${actual}" == "$(< "${fixture}")" ]] ||
    fail "${job} differs from its pinned step list in scripts/dev/fixtures/${spec#*:}; a changed or added step, env key, or permission needs a reviewed fixture update"
done

# Exact permissions per job, values included (#12499). The pin makes a new or
# widened scope need a reviewed edit; it does not remove today's scopes. The
# three build jobs already hold packages, id-token and attestations write on
# pull_request runs (eshu-hq/eshu#12576). `[]` means the job declares none and
# inherits the pinned top-level contents-read grant.
release_build_perms='[{"attestations":"write","contents":"read","id-token":"write","packages":"write"}]'
read_only_perms='[{"contents":"read"}]'
for job in "${expected_jobs[@]}"; do
  case "${job}" in
    changes) expected_perms='[]' ;;
    build-and-push-image | build-and-push-mock-images | build-and-push-console-image)
      expected_perms="${release_build_perms}"
      ;;
    verify-scanner-digest-pins) expected_perms='[{"attestations":"read","contents":"read"}]' ;;
    promote-moving-tags | publish-ci-service-mirrors)
      expected_perms='[{"contents":"read","packages":"write"}]'
      ;;
    attach-release-sbom) expected_perms='[{"actions":"read","contents":"write"}]' ;;
    verify-apk-floors | verify-satellite-gates | verify-reproducibility | verify-public-ci-service-mirrors)
      expected_perms="${read_only_perms}"
      ;;
    *) fail "no pinned permissions for job: ${job}" ;;
  esac
  actual_perms="$(yq ea -o=json -I=0 \
    "[.jobs[\"${job}\"] | to_entries | .[] | select(.key == \"permissions\") | .value]" \
    "${workflow}" | jq -c -S .)" || fail "${job} permissions cannot be read from the workflow"
  [[ "${actual_perms}" == "${expected_perms}" ]] ||
    fail "${job} permissions differ from the pinned grant: ${actual_perms}"
done

if [[ "$#" -eq 0 ]]; then
  # The seeded RED self-checks live in a sibling so both files stay well
  # under the 500-line tooling cap (test-pre-enqueue-check.sh precedent).
  source "${repo_root}/scripts/dev/test-docker-publish-ci-mirror-mode-cases.sh"
  run_mirror_mode_selftests
fi

printf 'PASS: mirror jobs preserve calls, SHA fence, and least-privilege permissions; release jobs stay excluded\n'
