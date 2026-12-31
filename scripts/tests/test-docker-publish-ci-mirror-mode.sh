#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
#
# Static contract test for .github/workflows/docker-publish.yml and its central
# caller in .github/workflows/ci.yml: verifies workflow hygiene, event fences,
# release vs. mirror vs. read-only PR job partitions, least-privilege tokens,
# persist-credentials: false on checkouts, and zero write scopes / zero secrets
# on the PR caller job.
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
workflow="${1:-${repo_root}/.github/workflows/docker-publish.yml}"
caller_workflow="${2:-${repo_root}/.github/workflows/ci.yml}"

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
check_file_hygiene "${caller_workflow}" "caller workflow"

# ── Part 1: Triggers, permissions, env, and job partition ────────────────────
mode_default="$(yq -r '(.on // .true) | .workflow_dispatch.inputs.mode.default // ""' "${workflow}")" ||
  fail 'workflow dispatch inputs cannot be read'
[[ "${mode_default}" == "release" ]] ||
  fail "workflow_dispatch mode default is '${mode_default}', expected 'release'"

on_keys="$(yq ea -o=json -I=0 '[to_entries | .[] | select(.key == "on" or .key == true) | (.value | to_entries | .[].key)] | sort' "${workflow}")" ||
  fail 'workflow triggers cannot be read'
[[ "$(jq -c . <<< "${on_keys}")" == '["push","workflow_call","workflow_dispatch"]' ]] ||
  fail "workflow triggers differ from [push, workflow_call, workflow_dispatch]: ${on_keys}"

push_pin="$(yq ea -o=json -I=0 '(.on // .true) | .push' "${workflow}" |
  jq -r --argjson expected '{"tags":["v*"]}' 'if . == $expected then "ok" else "shape \(tojson)" end')" ||
  fail 'push trigger cannot be read'
[[ "${push_pin}" == ok ]] ||
  fail "push trigger differs from the pinned tag-only filter: ${push_pin}"

top_perm="$(yq ea -o=json -I=0 '[to_entries | .[] | select(.key == "permissions") | .value] | .[0]' "${workflow}" | jq -c -S .)" ||
  fail 'top-level permissions cannot be read'
[[ "${top_perm}" == '{"contents":"read"}' ]] ||
  fail "top-level permissions must stay read-only contents: read, got ${top_perm}"

expected_release_jobs=(changes release-approval build-and-push-image
  promote-moving-tags verify-reproducibility attach-release-sbom)
expected_mirror_jobs=(publish-ci-service-mirrors verify-public-ci-service-mirrors)
expected_pr_jobs=(pr-changes verify-apk-floors verify-scanner-digest-pins
  pr-build-image pr-verify-reproducibility)

actual_jobs="$(yq ea -o=json -I=0 '[to_entries | .[] | select(.key == "jobs") | .value | keys | .[]]' "${workflow}")" ||
  fail 'workflow jobs cannot be parsed'
partition="$(jq -r '. as $actual | $ARGS.positional as $expected
  | if ($actual | sort) == ($expected | sort) then "ok"
    else "unexpected \($actual - $expected | tojson), missing \($expected - $actual | tojson)"
    end' --args "${expected_release_jobs[@]}" "${expected_mirror_jobs[@]}" "${expected_pr_jobs[@]}" <<< "${actual_jobs}")"
[[ "${partition}" == ok ]] ||
  fail "workflow jobs differ from the pinned partition: ${partition}"

jobs_json="$(yq -o=json -I=0 'explode(.) | .jobs' "${workflow}")" ||
  fail 'workflow jobs cannot be parsed'

# Mirror jobs must keep their exact dispatch/repo/main guard and mirror invariants.
mirror_violations="$(jq -r -f "${repo_root}/scripts/lib/common/docker-publish-mirror-job-check.jq" <<< "${jobs_json}")" ||
  fail 'mirror job invariant check failed'
[[ -z "${mirror_violations}" ]] ||
  fail "mirror job invariant violated: ${mirror_violations//$'\n'/; }"

# Release jobs must exclude pull_request and keep persist-credentials: false on checkouts.
for job in "${expected_release_jobs[@]}"; do
  cond="$(yq -r ".jobs[\"${job}\"].if // \"\"" "${workflow}")"
  [[ "${cond}" == *"github.event_name != 'pull_request'"* ]] ||
    fail "release job ${job} must fence out pull_request, got: ${cond}"
  bad_checkout="$(jq -r --arg j "${job}" '
    .[$j].steps // [] | map(select((.uses // "") | ascii_downcase | startswith("actions/checkout@")))
    | map(select(((.with // {})["persist-credentials"]) != false)) | length
  ' <<< "${jobs_json}")"
  [[ "${bad_checkout}" == "0" ]] ||
    fail "release job ${job} has an actions/checkout step without persist-credentials: false"
done

# ── Part 2: Read-only PR job partition inside docker-publish.yml ─────────────
pr_jobs_json="$(yq -o=json -I=0 'explode(.) | .jobs | with_entries(select(.key | test("^(pr-|verify-apk-floors$|verify-scanner-digest-pins$)")))' "${workflow}")" ||
  fail 'PR jobs cannot be parsed'
for job in "${expected_pr_jobs[@]}"; do
  cond="$(yq -r ".jobs[\"${job}\"].if // \"\"" "${workflow}")"
  [[ "${cond}" == *"github.event_name == 'pull_request'"* ]] ||
    fail "PR job ${job} must be gated to pull_request, got: ${cond}"
  case "${job}" in
    verify-scanner-digest-pins) expected_perms='[{"attestations":"read","contents":"read"}]' ;;
    *) expected_perms='[{"contents":"read"}]' ;;
  esac
  actual_perms="$(yq ea -o=json -I=0 \
    "[.jobs[\"${job}\"] | to_entries | .[] | select(.key == \"permissions\") | .value]" \
    "${workflow}" | jq -c -S .)" || fail "PR ${job} permissions cannot be read"
  [[ "${actual_perms}" == "${expected_perms}" ]] ||
    fail "PR ${job} permissions must stay read-only (${expected_perms}), got ${actual_perms}"
  bad_checkout="$(jq -r --arg j "${job}" '
    .[$j].steps // [] | map(select((.uses // "") | ascii_downcase | startswith("actions/checkout@")))
    | map(select(((.with // {})["persist-credentials"]) != false)) | length
  ' <<< "${pr_jobs_json}")"
  [[ "${bad_checkout}" == "0" ]] ||
    fail "PR ${job} has an actions/checkout step without persist-credentials: false"
done

pr_readonly_violations="$(jq -rs -f "${repo_root}/scripts/lib/common/docker-publish-pr-readonly.jq" <<< "${pr_jobs_json}")" ||
  fail 'PR jobs read-only check failed'
[[ -z "${pr_readonly_violations}" ]] ||
  fail "PR jobs read-only invariant violated: ${pr_readonly_violations//$'\n'/; }"

# ── Part 3: Central caller (ci.yml) permissions and secrets ──────────────────
caller_top_perm="$(yq ea -o=json -I=0 '[to_entries | .[] | select(.key == "permissions") | .value] | .[0]' "${caller_workflow}" | jq -c -S .)" ||
  fail 'caller workflow top-level permissions cannot be read'
[[ "${caller_top_perm}" == '{"contents":"read"}' ]] ||
  fail "caller workflow top-level permissions must stay read-only contents: read, got ${caller_top_perm}"

caller_uses_json="$(yq ea -o=json -I=0 \
  '[to_entries | .[] | select(.key == "jobs") | .value | to_entries | .[] | {"key": .key, "uses": (.value.uses // "")}]' \
  "${caller_workflow}")" || fail 'caller workflow cannot be parsed'

docker_publish_callers="$(jq -c -S '[.[] | select(.uses | ascii_downcase | test("docker-publish"))]' <<< "${caller_uses_json}")"
[[ "${docker_publish_callers}" == '[{"key":"call-docker-publish","uses":"./.github/workflows/docker-publish.yml"}]' ]] ||
  fail "caller workflow must have exactly one docker-publish caller (call-docker-publish -> ./.github/workflows/docker-publish.yml), got ${docker_publish_callers}"

pr_caller_perms="$(yq ea -o=json -I=0 \
  '[.jobs["call-docker-publish"] | to_entries | .[] | select(.key == "permissions") | .value]' \
  "${caller_workflow}" | jq -c -S .)" || fail 'caller workflow call-docker-publish permissions cannot be read'
[[ "${pr_caller_perms}" == '[{"attestations":"read","contents":"read"}]' ]] ||
  fail "caller workflow call-docker-publish must grant no write scope (expected attestations:read, contents:read), got ${pr_caller_perms}"

pr_caller_secrets="$(yq ea -o=json -I=0 \
  '[.jobs["call-docker-publish"] | to_entries | .[] | select(.key == "secrets")] | length' \
  "${caller_workflow}")" || fail 'caller workflow call-docker-publish secrets cannot be read'
[[ "${pr_caller_secrets}" == "0" ]] ||
  fail 'caller workflow call-docker-publish must not declare secrets'

printf 'PASS: docker-publish workflow and ci.yml caller invariants hold\n'
