#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
#
# Focused contract test for verb-organized scripts without dedicated per-script
# unit suites: verifies executable files exist, pass shell/Python/Go syntax
# checks, and keep their executable non-comment library/script references
# resolvable on disk.
set -euo pipefail

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
repo_root="$(cd "${script_dir}/../.." && pwd)"

fail() {
  printf 'test-scripts-verbs-paths: FAIL: %s\n' "$*" >&2
  exit 1
}

# Assert that a non-comment line matches an exact regex and that the resolved
# repository-relative helper target exists on disk.
assert_exec_ref() {
  local script_rel="$1"
  local pattern="$2"
  local target_rel="$3"
  local script_abs="${repo_root}/${script_rel}"
  local target_abs="${repo_root}/${target_rel}"

  [[ -f "${target_abs}" ]] || fail "missing resolved target ${target_rel} for ${script_rel}"
  if ! awk '!/^[[:space:]]*#/' "${script_abs}" | rg --quiet -- "${pattern}"; then
    fail "${script_rel} missing executable reference matching ${pattern} (target ${target_rel})"
  fi
}

sh_targets=(
  scripts/ci/run-go-race-shard.sh
  scripts/dev/restore-eshu-backup.sh
  scripts/dev/trivy-fs-local.sh
  scripts/generate/postgres-v1-baseline.sh
  scripts/generate/refresh-eol-snapshot.sh
  scripts/lib/common/correlation-dsl-compose.sh
  scripts/lib/common/dogfood-real-repo.sh
  scripts/lib/common/relationship-platform-graph-checks.sh
  scripts/lib/common/trivy-skip-dirs.sh
  scripts/run/capture-cpu-profile.sh
  scripts/run/dogfood-dart.sh
  scripts/run/dogfood-java.sh
  scripts/run/dogfood-scala.sh
  scripts/run/dogfood-swift.sh
  scripts/run/measure-demo-ttfa.sh
  scripts/run/sync-local-compose-mcp.sh
  scripts/verify/accuracy-golden-gate.sh
  scripts/verify/check-docs-stale.sh
  scripts/verify/correlation-admission-audit.sh
  scripts/verify/correlation-dsl-compose.sh
  scripts/verify/graph-analysis-compose.sh
  scripts/verify/naming-glue-gate.sh
  scripts/verify/oci-scorecard-adapter.sh
  scripts/verify/pagerduty-marketplace-readiness.sh
  scripts/verify/product-truth-fixtures.sh
  scripts/verify/relationship-platform-compose.sh
)

py_targets=(
  scripts/generate/postgres-v1-baseline.py
  scripts/lib/live_postgres_readiness_calibration_provenance.py
  scripts/lib/live_postgres_readiness_refresh_v2.py
  scripts/lib/live_postgres_readiness_weights_refresh_fixture.py
)

go_targets=(
  scripts/lib/common/agent-hooks-fake-gate.go
)

for rel in "${sh_targets[@]}"; do
  path="${repo_root}/${rel}"
  [[ -f "${path}" ]] || fail "missing shell script: ${rel}"
  bash -n "${path}" || fail "bash -n failed: ${rel}"
done

for rel in "${py_targets[@]}"; do
  path="${repo_root}/${rel}"
  [[ -f "${path}" ]] || fail "missing python script: ${rel}"
  python3 -B -c 'import pathlib, sys; compile(pathlib.Path(sys.argv[1]).read_bytes(), sys.argv[1], "exec", dont_inherit=True)' "${path}" \
    || fail "python compile failed: ${rel}"
done

for rel in "${go_targets[@]}"; do
  path="${repo_root}/${rel}"
  [[ -f "${path}" ]] || fail "missing go helper: ${rel}"
  gofmt -e "${path}" >/dev/null || fail "gofmt syntax check failed: ${rel}"
done

# Verify moved verb scripts source their relocated common/lib helpers via real
# executable statements (never satisfied by shellcheck or prose comments).
for dogfood in dogfood-dart.sh dogfood-java.sh dogfood-scala.sh dogfood-swift.sh; do
  assert_exec_ref \
    "scripts/run/${dogfood}" \
    '^[[:space:]]*\.[[:space:]]+"\$\{script_dir\}/\.\./lib/common/dogfood-real-repo\.sh"$' \
    "scripts/lib/common/dogfood-real-repo.sh"
done

assert_exec_ref \
  "scripts/verify/correlation-dsl-compose.sh" \
  '^COMMON_LIB="\$REPO_ROOT/scripts/lib/common/correlation-dsl-compose\.sh"$' \
  "scripts/lib/common/correlation-dsl-compose.sh"
assert_exec_ref \
  "scripts/verify/correlation-dsl-compose.sh" \
  '^source "\$COMMON_LIB"$' \
  "scripts/lib/common/correlation-dsl-compose.sh"

assert_exec_ref \
  "scripts/verify/relationship-platform-compose.sh" \
  '^[[:space:]]*\.[[:space:]]+"\$\{REPO_ROOT\}/scripts/lib/common/relationship-platform-graph-checks\.sh"$' \
  "scripts/lib/common/relationship-platform-graph-checks.sh"

assert_exec_ref \
  "scripts/dev/trivy-fs-local.sh" \
  '^[[:space:]]*source[[:space:]]+"\$\{repo_root\}/scripts/lib/common/trivy-skip-dirs\.sh"$' \
  "scripts/lib/common/trivy-skip-dirs.sh"

# Hermetic library source checks: verify relocated libraries load cleanly.
(
  source "${repo_root}/scripts/lib/common/ai-attribution-pattern.sh"
  [[ -n "${AI_ATTRIBUTION_PATTERN}" ]]
) || fail "ai-attribution-pattern.sh failed to load AI_ATTRIBUTION_PATTERN"
(
  source "${repo_root}/scripts/lib/common/benchstat-clean.sh"
  declare -F benchstat_clean_filter >/dev/null
) || fail "benchstat-clean.sh failed to load benchstat_clean_filter"
(
  source "${repo_root}/scripts/lib/common/rootfs-resolve.sh"
  declare -F resolve_in_rootfs >/dev/null
) || fail "rootfs-resolve.sh failed to load resolve_in_rootfs"
(
  source "${repo_root}/scripts/lib/ifa/fault-injection-documentation-ack-setup.sh"
  declare -F ifa_documentation_validate_ack_identity >/dev/null
) || fail "fault-injection-documentation-ack-setup.sh failed to load"

# Hermetic CLI/startup probes for relocated verb scripts.
tmp_dir="$(mktemp -d)"
trap 'rm -rf "${tmp_dir}"' EXIT

mkdir -p "${tmp_dir}/scripts/generate" "${tmp_dir}/specs/baselines" "${tmp_dir}/go/tools/internal/cigates/dorny" "${tmp_dir}/compose"
: >"${tmp_dir}/compose/docker-compose.neo4j.yml"
cp "${repo_root}/scripts/generate/ci-lockstep.sh" "${tmp_dir}/scripts/generate/ci-lockstep.sh"
cp "${repo_root}/specs/baselines/ci-docs-lockstep-paths.txt" "${tmp_dir}/specs/baselines/ci-docs-lockstep-paths.txt"
bash "${tmp_dir}/scripts/generate/ci-lockstep.sh" >/dev/null \
  || fail "ci-lockstep.sh failed in isolated repo copy"
cmp -s "${tmp_dir}/go/tools/internal/cigates/dorny/manifest_generated.go" \
  "${repo_root}/go/tools/internal/cigates/dorny/manifest_generated.go" \
  || fail "ci-lockstep.sh generated output drifted from committed manifest_generated.go"

bash "${repo_root}/scripts/verify/vulnerability-parity-fixtures.sh" >/dev/null \
  || fail "vulnerability-parity-fixtures.sh failed"
bash "${repo_root}/scripts/verify/evidence-continuity.sh" >/dev/null \
  || fail "evidence-continuity.sh failed"

bash_44=""
for cand in "${BASH:-}" "$(command -v bash || true)" /opt/homebrew/bin/bash /usr/local/bin/bash; do
  if [[ -n "${cand}" && -x "${cand}" ]] && "${cand}" -c '(( BASH_VERSINFO[0] > 4 || (BASH_VERSINFO[0] == 4 && BASH_VERSINFO[1] >= 4) ))' 2>/dev/null; then
    bash_44="${cand}"
    break
  fi
done
if [[ -n "${bash_44}" ]]; then
  PATH="$(dirname "${bash_44}"):${PATH}" ESHU_DEPLOY_CHECKOUT="${tmp_dir}" bash "${repo_root}/scripts/verify/ifa-dead-letter-determinism.sh" --help >/dev/null \
    || fail "ifa-dead-letter-determinism.sh --help failed under ${bash_44}"
else
  rc=0
  dld_out="$(ESHU_DEPLOY_CHECKOUT="${tmp_dir}" bash "${repo_root}/scripts/verify/ifa-dead-letter-determinism.sh" --help 2>&1)" || rc=$?
  [[ "${rc}" -eq 3 && "${dld_out}" == *"requires bash >= 4.4"* ]] \
    || fail "ifa-dead-letter-determinism.sh expected bash>=4.4 guard (rc=${rc})"
fi

ESHU_DEPLOY_CHECKOUT="${tmp_dir}" bash "${repo_root}/scripts/verify/read-api-latency-gate.sh" --help >/dev/null \
  || fail "read-api-latency-gate.sh --help failed"
rc=0
help_out="$(bash "${repo_root}/scripts/dev/run-selected-gates.sh" --help 2>&1)" || rc=$?
[[ "${help_out}" == *"Usage"* || "${help_out}" == *"usage"* ]] \
  || fail "run-selected-gates.sh --help did not print usage (rc=${rc})"

rc=0
backend_out="$(ESHU_GRAPH_BACKEND=invalid bash "${repo_root}/scripts/verify/backend-conformance-live.sh" 2>&1)" || rc=$?
[[ "${rc}" -ne 0 && "${backend_out}" == *"Unsupported ESHU_GRAPH_BACKEND"* ]] \
  || fail "backend-conformance-live.sh should fail closed on invalid ESHU_GRAPH_BACKEND (rc=${rc})"

rc=0
curl_out="$(env -u ESHU_REMOTE_E2E_TEST_STATE bash "${repo_root}/scripts/lib/common/remote-e2e-target-story-fake-curl.sh" --probe 2>&1)" || rc=$?
[[ "${rc}" -ne 0 && "${curl_out}" == *"ESHU_REMOTE_E2E_TEST_STATE"* ]] \
  || fail "remote-e2e-target-story-fake-curl.sh should fail closed when ESHU_REMOTE_E2E_TEST_STATE is unset (rc=${rc})"

no_rg_bin="${tmp_dir}/no-rg-bin"
mkdir -p "${no_rg_bin}"
ln -s "$(command -v bash)" "${no_rg_bin}/bash"
ln -s "$(command -v dirname)" "${no_rg_bin}/dirname"
rc=0
bench_out="$(PATH="${no_rg_bin}" BENCH_BASELINE="${tmp_dir}/baseline.txt" bash "${repo_root}/scripts/generate/refresh-bench-baseline.sh" 2>&1)" || rc=$?
[[ "${rc}" -ne 0 && "${bench_out}" == *"missing rg"* ]] \
  || fail "refresh-bench-baseline.sh should fail closed when rg is absent (rc=${rc})"

rc=0
REDUCER_BUDGETS="${tmp_dir}/missing-budgets.txt" bash "${repo_root}/scripts/generate/refresh-reducer-handler-budgets.sh" >/dev/null 2>&1 || rc=$?
[[ "${rc}" -ne 0 ]] || fail "refresh-reducer-handler-budgets.sh should fail closed on missing budgets file"

if [[ ! -d /src-fixtures ]]; then
  rc=0
  sh "${repo_root}/scripts/run/demo-corpus-staging.sh" >/dev/null 2>&1 || rc=$?
  [[ "${rc}" -ne 0 ]] || fail "demo-corpus-staging.sh should fail closed when /src-fixtures is absent"
fi

python3 "${repo_root}/scripts/tests/test-scripts-verbs-py-paths.py" \
  || fail "test-scripts-verbs-py-paths.py failed"

printf 'test-scripts-verbs-paths: PASS (%d sh, %d py, %d go checked)\n' \
  "${#sh_targets[@]}" "${#py_targets[@]}" "${#go_targets[@]}"
