#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
workflow="${1:-${repo_root}/.github/workflows/docker-publish.yml}"
pr_workflow="${2:-${repo_root}/.github/workflows/docker-publish-pr.yml}"
caller_workflow="${3:-${repo_root}/.github/workflows/test.yml}"

fail() {
  printf 'FAIL: %s\n' "$*" >&2
  exit 1
}

for tool in yq jq rg; do
  command -v "${tool}" > /dev/null || fail "required tool not found: ${tool}"
done

check_file_hygiene() {
  local file="$1" label="$2" break_rc=0 doc_count
  [[ -r "${file}" ]] || fail "${label} is not readable: ${file}"
  rg -n '\r|\x{0085}|\x{2028}|\x{2029}' "${file}" >&2 || break_rc=$?
  [[ "${break_rc}" -ne 0 ]] ||
    fail "${label} holds a hidden line break (CR, U+0085, U+2028 or U+2029; lines above)"
  [[ "${break_rc}" -eq 1 ]] || fail "hidden line break scan failed on ${label} (rg exit ${break_rc})"
  doc_count="$(yq ea -o=json -I=0 '[.] | length' "${file}")" ||
    fail "${label} YAML cannot be parsed"
  [[ "${doc_count}" == "1" ]] ||
    fail "${label} must be a single YAML document, got ${doc_count}"
}

check_file_hygiene "${workflow}" "workflow"
check_file_hygiene "${pr_workflow}" "PR workflow"
check_file_hygiene "${caller_workflow}" "caller workflow"

# Prints the job's `if:` only when it is the sole `if:` key and a plain scalar.
job_condition() {
  local file="$1" job="$2"
  yq -r ".jobs[\"${job}\"] | select(([keys | .[] | select(. == \"if\")] | length) == 1)
    | .if | select(style == \"\")" "${file}" ||
    fail "${job} job cannot be read from ${file}"
}

expected_release_condition() {
  local guard="github.event_name != 'pull_request' && (github.event_name != 'workflow_dispatch' || inputs.mode == 'release')"
  # #12181: every publish job runs only when nothing failed, nothing was
  # cancelled, and the release-approval gate succeeded (v* tag run, human
  # approved) or skipped (non-tag run, which needs no approval). The status
  # functions also defeat the implicit success() wrap, so the skipped gate
  # on non-tag runs lets the existing guard decide.
  local gate="!failure() && !cancelled() && (needs.release-approval.result == 'success' || needs.release-approval.result == 'skipped')"
  case "$1" in
    changes)
      printf '${{ %s }}\n' "${guard}"
      ;;
    release-approval)
      printf '${{ startsWith(github.ref, '\''refs/tags/v'\'') && (github.event_name == '\''push'\'' || (github.event_name == '\''workflow_dispatch'\'' && inputs.mode == '\''release'\'')) }}\n'
      ;;
    verify-satellite-gates)
      printf '${{ %s && needs.changes.outputs.satellites == '\''true'\'' }}\n' "${guard}"
      ;;
    verify-reproducibility)
      printf '${{ !failure() && !cancelled() && needs.build-and-push-image.result == '\''success'\'' && %s && needs.changes.outputs.image == '\''true'\'' }}\n' "${guard}"
      ;;
    build-and-push-image)
      printf '${{ %s && %s && needs.changes.outputs.image == '\''true'\'' }}\n' "${gate}" "${guard}"
      ;;
    build-and-push-mock-images)
      printf '${{ %s && %s && needs.changes.outputs.mocks == '\''true'\'' }}\n' "${gate}" "${guard}"
      ;;
    build-and-push-console-image)
      printf '${{ %s && %s && needs.changes.outputs.console == '\''true'\'' }}\n' "${gate}" "${guard}"
      ;;
    promote-moving-tags)
      printf '${{ %s && %s && needs.changes.outputs.image == '\''true'\'' && needs.build-and-push-image.result == '\''success'\'' && ((github.event_name == '\''push'\'' && github.ref == '\''refs/heads/main'\'') || github.event_name == '\''workflow_dispatch'\'') }}\n' "${gate}" "${guard}"
      ;;
    attach-release-sbom)
      printf '${{ %s && %s && needs.changes.outputs.image == '\''true'\'' && needs.build-and-push-image.result == '\''success'\'' && github.ref_type == '\''tag'\'' }}\n' "${gate}" "${guard}"
      ;;
    *) fail "unknown release job: $1" ;;
  esac
}

expected_pr_condition() {
  local plan="github.event_name == 'pull_request' && contains(fromJSON(inputs.plan_jobs || '[]'), '$1')"
  case "$1" in
    changes)
      printf '${{ %s }}\n' "${plan}"
      ;;
    verify-apk-floors)
      printf '${{ %s && needs.changes.outputs.apkfloors == '\''true'\'' }}\n' "${plan}"
      ;;
    verify-scanner-digest-pins)
      printf '${{ %s && needs.changes.outputs.scannerpins == '\''true'\'' }}\n' "${plan}"
      ;;
    verify-satellite-gates)
      printf '${{ %s && needs.changes.outputs.satellites == '\''true'\'' }}\n' "${plan}"
      ;;
    build-image | verify-reproducibility)
      printf '${{ %s && needs.changes.outputs.image == '\''true'\'' }}\n' "${plan}"
      ;;
    build-mock-images)
      printf '${{ %s && needs.changes.outputs.mocks == '\''true'\'' }}\n' "${plan}"
      ;;
    build-console-image)
      printf '${{ %s && needs.changes.outputs.console == '\''true'\'' }}\n' "${plan}"
      ;;
    *) fail "unknown PR job: $1" ;;
  esac
}

# ── Part 1: Publish workflow (docker-publish.yml) ─────────────────────────────
mode_default="$(yq -r '(.on // .true) | .workflow_dispatch.inputs.mode.default // ""' "${workflow}")" ||
  fail 'workflow dispatch inputs cannot be read from the workflow'
[[ "${mode_default}" == "release" ]] ||
  fail "workflow_dispatch mode default is '${mode_default}', expected 'release'"

on_blocks="$(yq ea -o=json -I=0 '[to_entries | .[] | select(.key == "on" or .key == true)] | length' "${workflow}")" ||
  fail 'workflow triggers cannot be read from the workflow'
[[ "${on_blocks}" == "1" ]] || fail 'top-level on: trigger block is missing or duplicated'
dispatch_count="$(yq ea -o=json -I=0 '[(.on // .true) | to_entries | .[] | select(.key == "workflow_dispatch")] | length' "${workflow}")" ||
  fail 'workflow triggers cannot be read from the workflow'
[[ "${dispatch_count}" == "1" ]] || fail 'duplicate workflow_dispatch trigger'
mode_input_count="$(yq ea -o=json -I=0 '[(.on // .true) | .workflow_dispatch.inputs | to_entries | .[] | select(.key == "mode")] | length' "${workflow}")" ||
  fail 'workflow triggers cannot be read from the workflow'
[[ "${mode_input_count}" == "1" ]] || fail 'duplicate mode input'
mode_default_count="$(yq ea -o=json -I=0 '[(.on // .true) | .workflow_dispatch.inputs.mode | to_entries | .[] | select(.key == "default")] | length' "${workflow}")" ||
  fail 'workflow triggers cannot be read from the workflow'
[[ "${mode_default_count}" == "1" ]] || fail 'duplicate mode default'

# Publish workflow holds write scopes and must never be callable or triggered by pull_request (#12576).
expected_on_keys='["push","workflow_dispatch"]'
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

# Top-level permissions, env, and defaults merge into every job.
top_perm_count="$(yq ea -o=json -I=0 '[to_entries | .[] | select(.key == "permissions")] | length' "${workflow}")" ||
  fail 'top-level permissions cannot be read from the workflow'
[[ "${top_perm_count}" == "1" ]] || fail 'top-level permissions block is missing or duplicated'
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
[[ "${top_defaults}" == "0" ]] ||
  fail 'top-level defaults: change how mirror-job run: steps execute'
for mirror_job in publish-ci-service-mirrors verify-public-ci-service-mirrors; do
  mirror_defaults="$(yq -r ".jobs[\"${mirror_job}\"] | has(\"defaults\")" "${workflow}")" ||
    fail "${mirror_job} job cannot be read from the workflow"
  [[ "${mirror_defaults}" == "false" ]] ||
    fail "${mirror_job} carries a defaults: block"
done

# Release-plus-mirror job partition (PR-only jobs live in docker-publish-pr.yml).
expected_jobs=(changes release-approval build-and-push-image build-and-push-mock-images
  build-and-push-console-image promote-moving-tags verify-reproducibility
  verify-satellite-gates attach-release-sbom publish-ci-service-mirrors
  verify-public-ci-service-mirrors)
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

for job in changes release-approval build-and-push-image build-and-push-mock-images \
  build-and-push-console-image promote-moving-tags verify-reproducibility \
  verify-satellite-gates attach-release-sbom; do
  condition="$(job_condition "${workflow}" "${job}")"
  [[ "${condition}" == "$(expected_release_condition "${job}")" ]] ||
    fail "${job} release condition differs from its guarded exact shape"
done
sbom_condition="$(job_condition "${workflow}" attach-release-sbom)"
[[ "${sbom_condition}" == *"needs.changes.outputs.image == 'true' && needs.build-and-push-image.result == 'success' && github.ref_type == 'tag'"* ]] ||
  fail 'release SBOM job no longer requires a successful image tag release'
# #12181: the approval gate is only real when it requests the
# release-publish environment as a plain scalar; without it no human
# approval is required and the gate is a false green.
approval_env="$(yq -r '.jobs["release-approval"] | .environment | select(style == "")' "${workflow}")" ||
  fail 'release-approval environment cannot be read from the workflow'
[[ "${approval_env}" == "release-publish" ]] ||
  fail 'release-approval environment is not the pinned release-publish gate'

for spec in 'publish-ci-service-mirrors:ci-mirrors-publish' \
  'verify-public-ci-service-mirrors:ci-mirrors-verify-public'; do
  job="${spec%%:*}"
  mode="${spec#*:}"
  condition="$(job_condition "${workflow}" "${job}")"
  expected_condition="github.event_name == 'workflow_dispatch' && inputs.mode == '${mode}' && github.repository == 'eshu-hq/eshu' && github.ref == 'refs/heads/main'"
  [[ "${condition}" == "${expected_condition}" ]] ||
    fail "${job} is not limited to its exact mode on eshu-hq/eshu main"
done

# Parsed-YAML semantic checks and whole-job fixture pin for both mirror jobs
# (#12576): binds to the parsed job AST, never a text slice, so a `name: |`
# block scalar holding a decoy job header cannot mask a mutated mirror job.
jobs_json="$(yq -o=json -I=0 'explode(.) | .jobs' "${workflow}")" ||
  fail 'workflow jobs cannot be parsed'
mirror_violations="$(jq -r -f "${repo_root}/scripts/lib/docker-publish-mirror-job-check.jq" <<< "${jobs_json}")" ||
  fail 'mirror-job semantic check failed'
[[ -z "${mirror_violations}" ]] ||
  fail "${mirror_violations//$'\n'/; }"

for spec in 'publish-ci-service-mirrors:ci-image-mirror-publish-job.txt' \
  'verify-public-ci-service-mirrors:ci-image-mirror-verify-public-job.txt'; do
  job="${spec%%:*}"
  fixture="${repo_root}/scripts/dev/fixtures/${spec#*:}"
  [[ -f "${fixture}" ]] || fail "${job} pinned step-list fixture is missing"
  dup_keys="$(yq ea -o=json -I=0 \
    "[.jobs[\"${job}\"] | .. | select(tag == \"!!map\") | [to_entries | .[].key] | select(length != (unique | length))] | length" \
    "${workflow}")" || fail "${job} duplicate-key scan failed"
  [[ "${dup_keys}" == "0" ]] ||
    fail "${job} contains duplicate YAML keys"
  actual_job="$(jq -c -S --arg j "${job}" '.[$j]' <<< "${jobs_json}")"
  expected_job="$(yq -o=json -I=0 "explode(.) | .\"${job}\"" "${fixture}" | jq -c -S .)" ||
    fail "${job} pinned fixture cannot be parsed"
  [[ "${actual_job}" == "${expected_job}" ]] ||
    fail "${job} differs from its pinned step list in scripts/dev/fixtures/${spec#*:}; a changed or added step, env key, or permission needs a reviewed fixture update"
done

# Exact permissions per job AND write-scoped job invariants (#12576):
# every write-scoped job excludes pull_request at job level, and every
# actions/checkout step in a write-scoped job sets persist-credentials: false.
release_build_perms='[{"attestations":"write","contents":"read","id-token":"write","packages":"write"}]'
read_only_perms='[{"contents":"read"}]'
for job in "${expected_jobs[@]}"; do
  case "${job}" in
    changes) expected_perms='[]' ;;
    build-and-push-image | build-and-push-mock-images | build-and-push-console-image)
      expected_perms="${release_build_perms}"
      ;;
    promote-moving-tags | publish-ci-service-mirrors)
      expected_perms='[{"contents":"read","packages":"write"}]'
      ;;
    attach-release-sbom) expected_perms='[{"actions":"read","contents":"write"}]' ;;
    verify-satellite-gates | verify-reproducibility | verify-public-ci-service-mirrors | release-approval)
      expected_perms="${read_only_perms}"
      ;;
    *) fail "no pinned permissions for job: ${job}" ;;
  esac
  actual_perms="$(yq ea -o=json -I=0 \
    "[.jobs[\"${job}\"] | to_entries | .[] | select(.key == \"permissions\") | .value]" \
    "${workflow}" | jq -c -S .)" || fail "${job} permissions cannot be read from the workflow"
  [[ "${actual_perms}" == "${expected_perms}" ]] ||
    fail "${job} permissions differ from the pinned grant: ${actual_perms}"
  has_write="$(jq -r 'any(.[]; if type == "string" then . == "write-all" else any(.[]; . == "write") end)' <<< "${actual_perms}")"
  if [[ "${has_write}" == "true" ]]; then
    cond="$(job_condition "${workflow}" "${job}")"
    if [[ "${cond}" != *"github.event_name != 'pull_request'"* && "${cond}" != *"github.event_name == 'workflow_dispatch'"* ]]; then
      fail "${job} holds write permissions without a job-level if: excluding pull_request"
    fi
    bad_checkout="$(jq -r --arg j "${job}" '
      .[$j].steps // [] | map(select((.uses // "") | ascii_downcase | startswith("actions/checkout@")))
      | map(select(((.with // {})["persist-credentials"]) != false)) | length
    ' <<< "${jobs_json}")"
    [[ "${bad_checkout}" == "0" ]] ||
      fail "${job} holds write permissions and has an actions/checkout step without persist-credentials: false"
  fi
done

# ── Part 2: Read-only PR workflow (docker-publish-pr.yml) ────────────────────
pr_on_blocks="$(yq ea -o=json -I=0 '[to_entries | .[] | select(.key == "on" or .key == true)] | length' "${pr_workflow}")" ||
  fail 'PR workflow triggers cannot be read'
[[ "${pr_on_blocks}" == "1" ]] || fail 'PR workflow top-level on: block is missing or duplicated'
pr_on_keys="$(yq ea -o=json -I=0 '[to_entries | .[] | select(.key == "on" or .key == true) | (.value | to_entries | .[].key)] | sort' "${pr_workflow}")" ||
  fail 'PR workflow triggers cannot be read'
[[ "$(jq -c . <<< "${pr_on_keys}")" == '["workflow_call"]' ]] ||
  fail "PR workflow triggers must be workflow_call only, got ${pr_on_keys}"
expected_call='{"inputs":{"plan_gates":{"required":true,"type":"string"},"plan_jobs":{"required":true,"type":"string"},"plan_mode":{"required":true,"type":"string"}}}'
pr_call_shape="$(yq ea -o=json -I=0 '(.on // .true) | .workflow_call' "${pr_workflow}" | jq -c -S .)" ||
  fail 'PR workflow_call contract cannot be read'
[[ "${pr_call_shape}" == "${expected_call}" ]] ||
  fail 'PR workflow_call inputs differ from the pinned plan contract'

pr_top_perm_count="$(yq ea -o=json -I=0 '[to_entries | .[] | select(.key == "permissions")] | length' "${pr_workflow}")" ||
  fail 'PR workflow top-level permissions cannot be read'
[[ "${pr_top_perm_count}" == "1" ]] || fail 'PR workflow top-level permissions block is missing or duplicated'
pr_top_perm="$(yq ea -o=json -I=0 '[to_entries | .[] | select(.key == "permissions") | .value] | .[0]' "${pr_workflow}" | jq -c -S .)" ||
  fail 'PR workflow top-level permissions cannot be read'
[[ "${pr_top_perm}" == '{"contents":"read"}' ]] ||
  fail "PR workflow top-level permissions must stay read-only contents: read, got ${pr_top_perm}"

pr_env_blocks="$(yq ea -o=json -I=0 '[to_entries | .[] | select(.key == "env")] | length' "${pr_workflow}")" ||
  fail 'PR workflow top-level env cannot be read'
[[ "${pr_env_blocks}" == "1" ]] || fail 'PR workflow top-level env block is missing or duplicated'
pr_env_keys="$(yq ea -o=json -I=0 '[to_entries | .[] | select(.key == "env") | (.value | select(tag == "!!map") | to_entries | .[].key)] | sort' "${pr_workflow}")" ||
  fail 'PR workflow top-level env cannot be read'
pr_env_keys_pin="$(jq -r --argjson expected "${expected_env_keys}" \
  'if . == $expected then "ok" else "keys \(tojson)" end' <<< "${pr_env_keys}")"
[[ "${pr_env_keys_pin}" == ok ]] ||
  fail "PR workflow top-level env keys differ from the pinned set: ${pr_env_keys_pin}"
pr_env_value="$(yq ea -o=json -I=0 '[to_entries | .[] | select(.key == "env") | .value] | .[0]' "${pr_workflow}" | jq -c -S .)" ||
  fail 'PR workflow top-level env cannot be read'
expected_pr_env="$(jq -c -S '.IMAGE_PLATFORMS = "linux/amd64"' <<< "${top_env_value}")"
[[ "${pr_env_value}" == "${expected_pr_env}" ]] ||
  fail 'PR workflow top-level env mirror/image digests or values differ from docker-publish.yml'

expected_pr_jobs=(changes verify-apk-floors verify-scanner-digest-pins
  verify-satellite-gates build-image build-mock-images build-console-image
  verify-reproducibility)
actual_pr_jobs="$(yq ea -o=json -I=0 \
  '[to_entries | .[] | select(.key == "jobs") | .value | keys | .[]]' \
  "${pr_workflow}")" || fail 'PR workflow YAML cannot be parsed'
pr_partition="$(jq -r '. as $actual | $ARGS.positional as $expected
  | if ($actual | sort) == ($expected | sort) then "ok"
    else "unexpected \($actual - $expected | tojson), missing \($expected - $actual | tojson), " +
      "duplicated \($actual | group_by(.) | map(select(length > 1) | .[0]) | tojson)"
    end' --args "${expected_pr_jobs[@]}" <<< "${actual_pr_jobs}")"
[[ "${pr_partition}" == ok ]] ||
  fail "PR workflow jobs differ from the read-only partition: ${pr_partition}"

pr_jobs_json="$(yq -o=json -I=0 'explode(.) | .jobs' "${pr_workflow}")" ||
  fail 'PR workflow jobs cannot be parsed'
for job in "${expected_pr_jobs[@]}"; do
  has_uses="$(yq -r ".jobs[\"${job}\"] | has(\"uses\")" "${pr_workflow}")" ||
    fail "PR ${job} cannot be read"
  [[ "${has_uses}" == "false" ]] ||
    fail "PR ${job} calls a reusable workflow instead of running read-only steps"
  condition="$(job_condition "${pr_workflow}" "${job}")"
  [[ "${condition}" == "$(expected_pr_condition "${job}")" ]] ||
    fail "PR ${job} condition differs from its guarded exact shape"
  case "${job}" in
    verify-scanner-digest-pins) expected_perms='[{"attestations":"read","contents":"read"}]' ;;
    *) expected_perms='[{"contents":"read"}]' ;;
  esac
  actual_perms="$(yq ea -o=json -I=0 \
    "[.jobs[\"${job}\"] | to_entries | .[] | select(.key == \"permissions\") | .value]" \
    "${pr_workflow}" | jq -c -S .)" || fail "PR ${job} permissions cannot be read"
  [[ "${actual_perms}" == "${expected_perms}" ]] ||
    fail "PR ${job} permissions must stay read-only (${expected_perms}), got ${actual_perms}"
  bad_checkout="$(jq -r --arg j "${job}" '
    .[$j].steps // [] | map(select((.uses // "") | ascii_downcase | startswith("actions/checkout@")))
    | map(select(((.with // {})["persist-credentials"]) != false)) | length
  ' <<< "${pr_jobs_json}")"
  [[ "${bad_checkout}" == "0" ]] ||
    fail "PR ${job} has an actions/checkout step without persist-credentials: false"
done

pr_readonly_violations="$(jq -rs -f "${repo_root}/scripts/lib/docker-publish-pr-readonly.jq" <<< "${pr_jobs_json}")" ||
  fail 'PR workflow read-only check failed'
[[ -z "${pr_readonly_violations}" ]] ||
  fail "PR workflow read-only invariant violated: ${pr_readonly_violations//$'\n'/; }"

# ── Part 3: Central caller (test.yml) partition, permissions, and secrets ────
caller_top_perm_count="$(yq ea -o=json -I=0 '[to_entries | .[] | select(.key == "permissions")] | length' "${caller_workflow}")" ||
  fail 'caller workflow top-level permissions cannot be read'
[[ "${caller_top_perm_count}" == "1" ]] ||
  fail 'caller workflow top-level permissions block is missing or duplicated'
caller_top_perm="$(yq ea -o=json -I=0 '[to_entries | .[] | select(.key == "permissions") | .value] | .[0]' "${caller_workflow}" | jq -c -S .)" ||
  fail 'caller workflow top-level permissions cannot be read'
[[ "${caller_top_perm}" == '{"contents":"read"}' ]] ||
  fail "caller workflow top-level permissions must stay read-only contents: read, got ${caller_top_perm}"

caller_jobs_blocks="$(yq ea -o=json -I=0 '[to_entries | .[] | select(.key == "jobs")] | length' "${caller_workflow}")" ||
  fail 'caller workflow jobs cannot be read'
[[ "${caller_jobs_blocks}" == "1" ]] ||
  fail 'caller workflow top-level jobs block is missing or duplicated'

caller_uses_json="$(yq ea -o=json -I=0 \
  '[to_entries | .[] | select(.key == "jobs") | .value | to_entries | .[] | {"key": .key, "uses": (.value.uses // "")}]' \
  "${caller_workflow}")" || fail 'caller workflow cannot be parsed'

publish_callers="$(jq -c '[.[] | select(.uses | ascii_downcase | test("docker-publish\\.yml($|@)")) | .key]' <<< "${caller_uses_json}")"
[[ "$(jq -r 'length' <<< "${publish_callers}")" == "0" ]] ||
  fail "caller workflow must not call write-scoped docker-publish.yml on pull_request: ${publish_callers}"

docker_publish_callers="$(jq -c -S '[.[] | select(.uses | ascii_downcase | test("docker-publish"))]' <<< "${caller_uses_json}")"
[[ "${docker_publish_callers}" == '[{"key":"call-docker-publish-pr","uses":"./.github/workflows/docker-publish-pr.yml"}]' ]] ||
  fail "caller workflow must have exactly one docker-publish* caller (call-docker-publish-pr -> ./.github/workflows/docker-publish-pr.yml), got ${docker_publish_callers}"

pr_caller_perms="$(yq ea -o=json -I=0 \
  '[.jobs["call-docker-publish-pr"] | to_entries | .[] | select(.key == "permissions") | .value]' \
  "${caller_workflow}" | jq -c -S .)" || fail 'caller workflow call-docker-publish-pr permissions cannot be read'
[[ "${pr_caller_perms}" == '[{"attestations":"read","contents":"read"}]' ]] ||
  fail "caller workflow call-docker-publish-pr must grant no write scope (expected attestations:read, contents:read), got ${pr_caller_perms}"

pr_caller_secrets="$(yq ea -o=json -I=0 \
  '[.jobs["call-docker-publish-pr"] | to_entries | .[] | select(.key == "secrets")] | length' \
  "${caller_workflow}")" || fail 'caller workflow call-docker-publish-pr secrets cannot be read'
[[ "${pr_caller_secrets}" == "0" ]] ||
  fail 'caller workflow call-docker-publish-pr must not declare secrets'

caller_jobs_audit="$(yq ea -o=json -I=0 \
  '[to_entries | .[] | select(.key == "jobs") | .value | to_entries | .[] | {"job": .key, "uses": [.value | to_entries | .[] | select(.key == "uses") | .value], "perms": [.value | to_entries | .[] | select(.key == "permissions") | .value], "secrets": [.value | to_entries | .[] | select(.key == "secrets") | .value]}]' \
  "${caller_workflow}" | jq -r '
  { "call-build": ["contents"], "call-security-scan": ["security-events"] } as $write_allow
  | {
      "call-build": "./.github/workflows/build.yml",
      "call-security-scan": "./.github/workflows/security-scan.yml",
      "call-static-contract-gates": "./.github/workflows/static-contract-gates.yml"
    } as $callee_pin
  | .[]
  | .job as $j
  | ($write_allow[$j] // []) as $allowed
  | (if (.uses | length) > 1 then "\($j): duplicate uses block" else empty end),
    (if ($callee_pin | has($j)) and (.uses != [$callee_pin[$j]])
     then "\($j): allowlisted callee uses must be \($callee_pin[$j] | tojson), got \(.uses | tojson)"
     else empty end),
    (if (.perms | length) > 1 then "\($j): duplicate permissions block" else empty end),
    (.perms[] |
      if type != "object" then "\($j): non-map permissions \(tojson) is forbidden"
      else
        ([to_entries[] | select(.value != "read" and .value != "none") | .key] | sort) as $nonread
        | ([to_entries[] | select(.value != "read" and .value != "none" and .value != "write") | .key] | sort) as $invalid
        | if ($invalid | length) > 0 then "\($j): invalid permission values for \($invalid | tojson)"
          elif (($nonread - $allowed) | length) > 0 then "\($j): un-allowlisted write scopes \($nonread - $allowed | tojson) (allowed \($allowed | tojson))"
          else empty end
      end),
    (if $j != "call-static-contract-gates" and any(.secrets[]; . == "inherit")
     then "\($j): un-allowlisted secrets: inherit"
     elif $j != "call-static-contract-gates" and (.secrets | length) > 0
     then "\($j): un-allowlisted secrets declaration \(.secrets | tojson)"
     else empty end)
')" || fail 'caller workflow job permissions audit failed'
[[ -z "${caller_jobs_audit}" ]] ||
  fail "caller workflow violates permission/secrets partition: ${caller_jobs_audit//$'\n'/; }"

if [[ "$#" -eq 0 ]]; then
  source "${repo_root}/scripts/dev/test-docker-publish-ci-mirror-mode-cases.sh"
  run_mirror_mode_selftests
  source "${repo_root}/scripts/dev/test-docker-publish-partition-cases.sh"
  run_partition_selftests
fi

printf 'PASS: mirror jobs preserve parsed pin, SHA fence, and read-only PR permission partition\n'
