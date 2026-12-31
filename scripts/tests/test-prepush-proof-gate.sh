#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
#
# Hermetic RED/GREEN self-test for scripts/dev/prepush-proof-gate.{sh,py}.
# Uses temporary git repos under mktemp -d with no network and no DB.
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
gate_sh="${repo_root}/scripts/dev/prepush-proof-gate.sh"
gate_py="${repo_root}/scripts/dev/prepush-proof-gate.py"
equiv_tests="${repo_root}/scripts/tests/test-prepush-proof-gate-equiv.sh"
equiv_go_move_tests="${repo_root}/scripts/tests/test-prepush-proof-gate-equiv-go-move.sh"
readiness_tests="${repo_root}/scripts/tests/test-prepush-proof-gate-readiness.sh"
cte_tests="${repo_root}/scripts/tests/test-prepush-proof-gate-cte.sh"
if [[ ! -x "${gate_sh}" || ! -f "${gate_py}" ]]; then
  echo "test-prepush-proof-gate: missing gate scripts under ${repo_root}/scripts/dev" >&2
  exit 1
fi
# shellcheck source=scripts/tests/test-prepush-proof-gate-equiv.sh
source "${equiv_tests}"
# shellcheck source=scripts/tests/test-prepush-proof-gate-equiv-go-move.sh
source "${equiv_go_move_tests}"
# shellcheck source=scripts/tests/test-prepush-proof-gate-readiness.sh
source "${readiness_tests}"
# shellcheck source=scripts/tests/test-prepush-proof-gate-cte.sh
source "${cte_tests}"

tmp_root="$(mktemp -d)"
export GIT_TRACE2_EVENT=0 GIT_TRACE2_PERF=0
trap 'rm -rf "${tmp_root}"' EXIT

git_in() {
  local dir="$1"
  shift
  env -u GIT_DIR -u GIT_WORK_TREE -u GIT_INDEX_FILE -u GIT_COMMON_DIR git -C "${dir}" "$@"
}

init_fixture_repo() {
  local target="$1" dir="${tmp_root}/_tpl_repo"
  if [[ ! -d "${dir}" ]]; then
  mkdir -p \
    "${dir}/scripts/dev" "${dir}/scripts/lib/postgres_scheduled_inventory.d" \
    "${dir}/specs/ci/pr-workflows.d" "${dir}/go/internal/storage/postgres" \
    "${dir}/go/internal/query" "${dir}/go/cmd/ingester" "${dir}/apps/console/src"
  cp "${gate_sh}" "${dir}/scripts/dev/prepush-proof-gate.sh"
  cp "${gate_py}" "${dir}/scripts/dev/prepush-proof-gate.py"
  for lib_f in prepush_proof_gate.py prepush_proof_gate_cte.py prepush_proof_gate_grandfather.py prepush_proof_gate_js.py prepush_proof_gate_scripts.py; do
    [[ -f "${repo_root}/scripts/lib/${lib_f}" ]] && cp "${repo_root}/scripts/lib/${lib_f}" "${dir}/scripts/lib/${lib_f}"
  done
  chmod +x "${dir}/scripts/dev/prepush-proof-gate.sh" "${dir}/scripts/dev/prepush-proof-gate.py"

  cat >"${dir}/scripts/lib/postgres_scheduled_contract.py" <<'PY'
DSNS = {"readiness_a": "ESHU_REDUCER_FAIRNESS_PROOF_DSN", "ack_family": "ESHU_POSTGRES_TEST_DSN", "search": "ESHU_POSTGRES_DSN"}
ADMIN_ENVS = {"disposable_query": ("ESHU_TEST_CONTENT_INDEX_POSTGRES",)}
PY
  cat >"${dir}/scripts/lib/postgres_scheduled_inventory.d/readiness_a.json" <<'JSON'
{
  "go/internal/storage/postgres/enrolled_live_test.go": {"group": "readiness_a", "tests": ["TestEnrolledLive"]},
  "go/internal/storage/postgres/inv_only_live_test.go": {"group": "readiness_a", "tests": ["TestInvOnlyLive"]}
}
JSON
  cat >"${dir}/scripts/lib/postgres_scheduled_inventory.d/readiness_b.json" <<'JSON'
{
  "go/internal/storage/postgres/enrolled_b_live_test.go": {"group": "readiness_b", "tests": ["TestEnrolledBLive"]}
}
JSON
  cat >"${dir}/specs/ci/pr-workflows.d/postgres-and-concurrency.yml" <<'YAML'
schema_version: 1
workflows:
- file: postgres-and-concurrency.yml
  paths:
  - go/internal/storage/postgres/enrolled_live_test.go
  - go/internal/storage/postgres/enrolled_b_live_test.go
  - go/internal/storage/postgres/wf_only_live_test.go
YAML
  cat >"${dir}/go/internal/storage/postgres/query.go" <<'GO'
package postgres
const sampleQuery = `
WITH active_claims AS (
  SELECT id FROM claims
)
SELECT id FROM active_claims
`
GO
  printf 'package postgres\nimport "testing"\nfunc TestSampleQueryMentionsActiveClaims(t *testing.T) { _ = "active_claims" }\n' \
    >"${dir}/go/internal/storage/postgres/query_cte_test.go"

  git_in "${dir}" init -q -b main
  git_in "${dir}" config user.email "test@example.invalid"
  git_in "${dir}" config user.name "Eshu Test"
  git_in "${dir}" config core.hooksPath /dev/null
  git_in "${dir}" add .
  git_in "${dir}" commit -q -m "initial"
  git_in "${dir}" update-ref refs/remotes/origin/main HEAD
  git_in "${dir}" switch -q -c feature
  fi
  rm -rf "${target}"
  cp -R "${dir}" "${target}"
}
commit_all() {
  local dir="$1" msg="$2"
  git_in "${dir}" add .
  git_in "${dir}" commit -q -m "${msg}"
}
run_gate() {
  local dir="$1" out_file="$2"
  (
    cd "${dir}"
    env -u GIT_DIR -u GIT_WORK_TREE -u GIT_INDEX_FILE -u GIT_COMMON_DIR \
      scripts/dev/prepush-proof-gate.sh
  ) >"${out_file}" 2>&1
}
assert_contains() {
  local needle="$1" file="$2"
  if ! rg -q --fixed-strings "${needle}" "${file}"; then
    echo "test-prepush-proof-gate: expected ${file} to contain: ${needle}" >&2
    sed -n '1,120p' "${file}" >&2
    exit 1
  fi
}
expect_fail() {
  local dir="$1" out="$2" label="$3"
  shift 3
  if run_gate "${dir}" "${out}"; then
    echo "test-prepush-proof-gate: expected ${label} to fail" >&2
    exit 1
  fi
  local needle
  for needle in "$@"; do
    assert_contains "${needle}" "${out}"
  done
}

# RED 1: unenrolled DSN-gated *_live_test.go fails with filename + enrollment pointers.
test_red_unenrolled_live_test() {
  local dir="${tmp_root}/red-unenrolled-live" out="${tmp_root}/red-unenrolled-live.out"
  init_fixture_repo "${dir}"
  printf 'package postgres\nimport ("os"; "testing")\nfunc TestNewUnenrolledLive(t *testing.T) { if os.Getenv("ESHU_POSTGRES_DSN") == "" { t.Skip("no dsn") } }\n' \
    >"${dir}/go/internal/storage/postgres/new_unenrolled_live_test.go"
  commit_all "${dir}" "add unenrolled live test"
  expect_fail "${dir}" "${out}" "unenrolled *_live_test.go" \
    "[FAIL] pr-live-enrollment (requirement: live-postgres)" \
    "go/internal/storage/postgres/new_unenrolled_live_test.go" \
    "scripts/lib/postgres_scheduled_inventory.d/readiness_a.json" \
    "specs/ci/pr-workflows.d/postgres-and-concurrency.yml"
}

# RED 2: live test gated on os.Getenv("ESHU_POSTGRES_TEST_DSN") fails enrollment.
test_red_unenrolled_test_dsn() {
  local dir="${tmp_root}/red-test-dsn" out="${tmp_root}/red-test-dsn.out"
  init_fixture_repo "${dir}"
  printf 'package query\nimport ("os"; "testing")\nfunc TestDSNGated(t *testing.T) { if os.Getenv("ESHU_POSTGRES_TEST_DSN") == "" { t.Skip("no dsn") } }\n' \
    >"${dir}/go/internal/query/dsn_gated_test.go"
  commit_all "${dir}" "add unenrolled ESHU_POSTGRES_TEST_DSN test"
  expect_fail "${dir}" "${out}" "ESHU_POSTGRES_TEST_DSN test" \
    "[FAIL] pr-live-enrollment (requirement: live-postgres)" \
    "go/internal/query/dsn_gated_test.go"
}

# RED 3 (kills M2): workflow-listed only (missing from inventory JSON) fails with 'not enrolled'.
test_red_workflow_only_missing_inventory() {
  local dir="${tmp_root}/red-wf-only" out="${tmp_root}/red-wf-only.out"
  init_fixture_repo "${dir}"
  printf 'package postgres\nimport ("os"; "testing")\nfunc TestWFOnlyLive(t *testing.T) { if os.Getenv("ESHU_POSTGRES_DSN") == "" { t.Skip("no dsn") } }\n' \
    >"${dir}/go/internal/storage/postgres/wf_only_live_test.go"
  commit_all "${dir}" "workflow listed only"
  expect_fail "${dir}" "${out}" "workflow-only live test" \
    "not enrolled in scripts/lib/postgres_scheduled_inventory.d/*.json"
}

# RED 4 (kills M5): inventory-enrolled only (missing from workflow YAML) fails with 'not listed'.
test_red_inventory_only_missing_workflow() {
  local dir="${tmp_root}/red-inv-only" out="${tmp_root}/red-inv-only.out"
  init_fixture_repo "${dir}"
  printf 'package postgres\nimport ("os"; "testing")\nfunc TestInvOnlyLive(t *testing.T) { if os.Getenv("ESHU_POSTGRES_DSN") == "" { t.Skip("no dsn") } }\n' \
    >"${dir}/go/internal/storage/postgres/inv_only_live_test.go"
  commit_all "${dir}" "inventory enrolled only"
  expect_fail "${dir}" "${out}" "inventory-only live test" \
    "not listed in specs/ci/pr-workflows.d/postgres-and-concurrency.yml"
}

# RED 5 (kills M4): postgres *_live_test.go with NO DSN env text still requires enrollment.
test_red_pg_live_path_without_env_text() {
  local dir="${tmp_root}/red-pg-live-no-env" out="${tmp_root}/red-pg-live-no-env.out"
  init_fixture_repo "${dir}"
  printf 'package postgres\nimport "testing"\nfunc TestPlainLiveHelperDelegated(t *testing.T) {}\n' \
    >"${dir}/go/internal/storage/postgres/plain_live_test.go"
  commit_all "${dir}" "add postgres live test with no env literal"
  expect_fail "${dir}" "${out}" "postgres *_live_test.go without env text" \
    "go/internal/storage/postgres/plain_live_test.go" \
    "not enrolled in scripts/lib/postgres_scheduled_inventory.d/*.json"
}

# RED 7 (kills M3): removed SQL CTE still referenced in untouched *_test.go fails.
test_red_removed_sql_cte_ref() {
  local dir="${tmp_root}/red-removed-cte" out="${tmp_root}/red-removed-cte.out"
  init_fixture_repo "${dir}"
  cat >"${dir}/go/internal/storage/postgres/query.go" <<'GO'
package postgres
const sampleQuery = `
SELECT id FROM claims
`
GO
  printf 'package postgres\nimport "testing"\nfunc TestOther(t *testing.T) {}\n' \
    >"${dir}/go/internal/storage/postgres/other_test.go"
  commit_all "${dir}" "remove active_claims CTE without updating query_cte_test.go"
  expect_fail "${dir}" "${out}" "removed SQL CTE reference" \
    "[FAIL] removed-sql-refs (requirement: live-postgres)" \
    "active_claims" \
    "go/internal/storage/postgres/query_cte_test.go"
}

# RED 7b: removing a CTE from a MODIFIED file still fails closed across packages.
test_red_modified_file_cte_blocks_other_package_test() {
  local dir="${tmp_root}/red-mod-cte-cross-pkg" out="${tmp_root}/red-mod-cte-cross-pkg.out"
  init_fixture_repo "${dir}"
  cte_fixture_base_file "${dir}" "go/cmd/ingester/cross_pkg_cte_test.go" \
    $'package main\nimport "testing"\nfunc TestCrossPkgActiveClaims(t *testing.T) { _ = "active_claims" }'
  cte_fixture_remove_from_query "${dir}"
  expect_fail "${dir}" "${out}" "modified-file removed CTE in other package" \
    "[FAIL] removed-sql-refs (requirement: live-postgres)" "go/cmd/ingester/cross_pkg_cte_test.go" "active_claims"
}

# RED 8: production .go change with zero test files fails with committed doc pointers.
test_red_prod_without_tests() {
  local dir="${tmp_root}/red-no-tests" out="${tmp_root}/red-no-tests.out"
  init_fixture_repo "${dir}"
  printf 'package query\nfunc Answer() int { return 42 }\n' >"${dir}/go/internal/query/service.go"
  commit_all "${dir}" "prod change without tests"
  expect_fail "${dir}" "${out}" "production change without tests" \
    "[FAIL] focused-tests (requirement: focused-tests)" \
    "go/internal/query/service.go" \
    "docs/public/reference/local-testing.md"
}

# RED 9: production .go change + unrelated test in another tree MUST FAIL.
test_red_prod_with_unrelated_test() {
  local dir="${tmp_root}/red-unrelated-test" out="${tmp_root}/red-unrelated-test.out"
  init_fixture_repo "${dir}"
  printf 'package query\nfunc Answer() int { return 42 }\n' >"${dir}/go/internal/query/service.go"
  printf 'test("unrelated", () => {});\n' >"${dir}/apps/console/src/unrelated.spec.ts"
  commit_all "${dir}" "prod go change with unrelated console spec"
  expect_fail "${dir}" "${out}" "unrelated test in another tree" \
    "[FAIL] focused-tests (requirement: focused-tests)" "go/internal/query/service.go"
}
# GREEN 1: unit test that merely compares key == "ESHU_POSTGRES_DSN" is NOT live-gated.
test_green_unit_test_mentioning_dsn_literal() {
  local dir="${tmp_root}/green-unit-dsn-literal" out="${tmp_root}/green-unit-dsn-literal.out"
  init_fixture_repo "${dir}"
  printf 'package main\nimport "testing"\nfunc TestRedactsDSNKey(t *testing.T) { key := "ESHU_POSTGRES_DSN"; if key == "ESHU_POSTGRES_DSN" { return }; t.Fatal("x") }\n' \
    >"${dir}/go/cmd/ingester/bounded_postgres_test.go"
  commit_all "${dir}" "unit test mentioning ESHU_POSTGRES_DSN literal"
  run_gate "${dir}" "${out}"
  assert_contains "prepush-proof-gate: PASS" "${out}"
}
# GREEN 2: properly enrolled live test passes.
test_green_enrolled_live_test() {
  local dir="${tmp_root}/green-enrolled" out="${tmp_root}/green-enrolled.out"
  init_fixture_repo "${dir}"
  printf 'package postgres\nimport ("os"; "testing")\nfunc TestEnrolledLive(t *testing.T) { if os.Getenv("ESHU_POSTGRES_DSN") == "" { t.Skip("no dsn") } }\n' \
    >"${dir}/go/internal/storage/postgres/enrolled_live_test.go"
  commit_all "${dir}" "enrolled live test"
  run_gate "${dir}" "${out}"
  assert_contains "prepush-proof-gate: PASS" "${out}"
  assert_contains "live-postgres" "${out}"
}

# GREEN 3: production .go + same-package *_test.go passes under 1000ms.
test_green_prod_with_test_and_timing() {
  local dir="${tmp_root}/green-prod-test" out="${tmp_root}/green-prod-test.out"
  init_fixture_repo "${dir}"
  printf 'package query\nfunc Answer() int { return 42 }\n' >"${dir}/go/internal/query/service.go"
  printf 'package query\nimport "testing"\nfunc TestAnswer(t *testing.T) { if Answer() != 42 { t.Fatal("bad") } }\n' \
    >"${dir}/go/internal/query/service_test.go"
  commit_all "${dir}" "prod change with unit test"
  local elapsed_ms
  elapsed_ms="$(python3 -c '
import subprocess, sys, time
t0 = time.monotonic()
rc = subprocess.run([sys.argv[1]], cwd=sys.argv[2], stdout=open(sys.argv[3], "w"), stderr=subprocess.STDOUT).returncode
print(int((time.monotonic() - t0) * 1000))
sys.exit(rc)
' "${dir}/scripts/dev/prepush-proof-gate.sh" "${dir}" "${out}")"
  assert_contains "prepush-proof-gate: PASS" "${out}"
  assert_contains "focused-tests" "${out}"
  if [[ "${elapsed_ms}" -ge 1000 ]]; then
    echo "test-prepush-proof-gate: gate exceeded 1000ms budget (${elapsed_ms}ms)" >&2
    exit 1
  fi
  echo "test-prepush-proof-gate: single-run timing ${elapsed_ms}ms (<1000ms)"
}

# GREEN 4: doc-only diff passes cleanly.
test_green_doc_only() {
  local dir="${tmp_root}/green-docs" out="${tmp_root}/green-docs.out"
  init_fixture_repo "${dir}"
  printf '# Notes\n' >"${dir}/README.md"
  commit_all "${dir}" "docs only"
  run_gate "${dir}" "${out}"
  assert_contains "prepush-proof-gate: PASS" "${out}"
  assert_contains "proofreq: none" "${out}"
}

# GREEN 5: every re-read pointer declared in prepush-proof-gate.py exists at repo_root.
test_green_reread_pointers_exist() {
  python3 - "${repo_root}" "${gate_py}" <<'PY'
import importlib.util, os, sys
root, path = sys.argv[1], sys.argv[2]
spec = importlib.util.spec_from_file_location("g", path)
m = importlib.util.module_from_spec(spec); spec.loader.exec_module(m)
assert m.PERF_MEASUREMENTS_DOC == "docs/internal/gates/scale-and-performance-measurements.md"
miss = [p for p in m.REREAD_DOCS if not os.path.isfile(os.path.join(root, p))]
assert not miss, miss
PY
}

# GREEN 6: live test enrolled in reducer_contention_inventory.json passes without double-enrollment.
test_green_reducer_contention_enrolled_live_test() {
  local dir="${tmp_root}/green-contention-live" out="${tmp_root}/green-contention-live.out"
  init_fixture_repo "${dir}"
  cat >"${dir}/scripts/lib/reducer_contention_inventory.json" <<'JSON'
{
  "go/internal/storage/postgres/contention_enrolled_live_test.go": {
    "package": "github.com/eshu-hq/eshu/go/internal/storage/postgres",
    "tests": ["TestContentionEnrolledLive"]
  }
}
JSON
  git_in "${dir}" add scripts/lib/reducer_contention_inventory.json
  git_in "${dir}" commit -q -m "add contention inventory"
  git_in "${dir}" update-ref refs/remotes/origin/main HEAD
  cat >"${dir}/go/internal/storage/postgres/contention_enrolled_live_test.go" <<'GO'
package postgres
import "testing"
func TestContentionEnrolledLive(t *testing.T) {}
GO
  commit_all "${dir}" "modify reducer-contention enrolled live test"
  run_gate "${dir}" "${out}"
  assert_contains "prepush-proof-gate: PASS" "${out}"
  assert_contains "live-postgres" "${out}"
}
# GREEN 7: live tests enrolled in both base live-tests-readiness.generated.yaml and -part2 pass.
test_green_live_postgres_readiness_enrolled_live_test() {
  local dir="${tmp_root}/green-readiness-runner-live" out="${tmp_root}/green-readiness-runner-live.out"
  init_fixture_repo "${dir}"
  mkdir -p "${dir}/specs/ci/live-tests.d" "${dir}/go/cmd/reducer"
  cat >"${dir}/specs/ci/live-tests.d/live-tests-readiness.generated.yaml" <<'YAML'
tests:
  - file: go/cmd/reducer/base_shard_live_test.go
    tag: ~
    class: postgres_ci
    runner: live-postgres-readiness
YAML
  cat >"${dir}/specs/ci/live-tests.d/live-tests-readiness-part2.generated.yaml" <<'YAML'
tests:
  - file: go/internal/storage/postgres/readiness_runner_live_test.go
    tag: ~
    class: postgres_ci
    runner: live-postgres-readiness
YAML
  git_in "${dir}" add specs/ci/live-tests.d/live-tests-readiness.generated.yaml specs/ci/live-tests.d/live-tests-readiness-part2.generated.yaml
  git_in "${dir}" commit -q -m "add readiness ledgers"
  git_in "${dir}" update-ref refs/remotes/origin/main HEAD
  cat >"${dir}/go/cmd/reducer/base_shard_live_test.go" <<'GO'
package main
import ("os"; "testing")
func TestBaseShardLive(t *testing.T) { _ = os.Getenv("ESHU_POSTGRES_DSN") }
GO
  cat >"${dir}/go/internal/storage/postgres/readiness_runner_live_test.go" <<'GO'
package postgres
import "testing"
func TestReadinessRunnerLive(t *testing.T) {}
GO
  commit_all "${dir}" "modify base and part2 live-postgres-readiness enrolled live tests"
  run_gate "${dir}" "${out}"
  assert_contains "prepush-proof-gate: PASS" "${out}"
  assert_contains "live-postgres" "${out}"
}
# RED 10: malformed reducer_contention_inventory.json fails closed with invalid JSON.
test_red_invalid_contention_inventory_json() {
  local dir="${tmp_root}/red-bad-contention-json" out="${tmp_root}/red-bad-contention-json.out"
  init_fixture_repo "${dir}"
  printf '{not valid json\n' >"${dir}/scripts/lib/reducer_contention_inventory.json"
  git_in "${dir}" add scripts/lib/reducer_contention_inventory.json
  git_in "${dir}" commit -q -m "add invalid contention inventory"
  git_in "${dir}" update-ref refs/remotes/origin/main HEAD
  printf 'package postgres\nimport "testing"\nfunc TestEnrolledLive(t *testing.T) {}\n' \
    >"${dir}/go/internal/storage/postgres/enrolled_live_test.go"
  commit_all "${dir}" "modify enrolled live test with invalid contention json"
  expect_fail "${dir}" "${out}" "invalid contention inventory json" \
    "[FAIL] pr-live-enrollment (requirement: live-postgres)" "invalid JSON"
}
# RED 11: readiness shard row with wrong runner is not exempted and still fails closed.
test_red_readiness_shard_wrong_runner_not_exempt() {
  local dir="${tmp_root}/red-wrong-runner" out="${tmp_root}/red-wrong-runner.out"
  init_fixture_repo "${dir}"
  mkdir -p "${dir}/specs/ci/live-tests.d"
  cat >"${dir}/specs/ci/live-tests.d/live-tests-readiness.generated.yaml" <<'YAML'
tests:
  - file: go/internal/storage/postgres/wrong_runner_live_test.go
    tag: ~
    class: postgres_ci
    runner: manual-only
YAML
  git_in "${dir}" add specs/ci/live-tests.d/live-tests-readiness.generated.yaml
  git_in "${dir}" commit -q -m "add wrong runner readiness ledger"
  git_in "${dir}" update-ref refs/remotes/origin/main HEAD
  printf 'package postgres\nimport "testing"\nfunc TestWrongRunnerLive(t *testing.T) {}\n' \
    >"${dir}/go/internal/storage/postgres/wrong_runner_live_test.go"
  commit_all "${dir}" "modify live test with non-readiness runner"
  expect_fail "${dir}" "${out}" "wrong runner in readiness shard" \
    "[FAIL] pr-live-enrollment (requirement: live-postgres)" "wrong_runner_live_test.go"
}
# GREEN 8: generated live-postgres-readiness outputs under scripts/lib/ pass focused-tests without a companion test.
test_green_generated_readiness_inventory_lib_exempt() {
  local dir="${tmp_root}/green-gen-readiness-lib" out="${tmp_root}/green-gen-readiness-lib.out"
  init_fixture_repo "${dir}"
  printf 'TABLE = {"./internal/query/supply/chain/impact": {}}\n' \
    >"${dir}/scripts/lib/live_postgres_readiness_inventory_gen_internal_query_supply_chain_impact.py"
  printf 'PACKAGES = {}\n' >"${dir}/scripts/lib/live_postgres_readiness_inventory_generated.py"
  printf 'HELPER_PROOFS = {}\n' >"${dir}/scripts/lib/live_postgres_readiness_inventory_helpers.py"
  mkdir -p "${dir}/scripts/lib/common" && printf 'READINESS_DSN_VARS=()\n' >"${dir}/scripts/lib/common/live-postgres-readiness-env.sh"
  commit_all "${dir}" "regenerate readiness inventory outputs"
  run_gate "${dir}" "${out}"
  assert_contains "prepush-proof-gate: PASS" "${out}"
}

# RED 13: non-generated scripts/lib/ modules (and nested paths) still fail focused-tests.
test_red_nongenerated_scripts_lib_requires_test() {
  local dir="${tmp_root}/red-scripts-lib" out="${tmp_root}/red-scripts-lib.out"
  init_fixture_repo "${dir}"
  mkdir -p "${dir}/scripts/lib/live_postgres_readiness_inventory_gen_sub"
  printf 'DSNS = {"readiness_a": "ESHU_POSTGRES_DSN"}\n' >"${dir}/scripts/lib/postgres_scheduled_contract.py"
  printf 'def scan(): return {}\n' >"${dir}/scripts/lib/live_postgres_readiness_gen_scan.py"
  printf 'BAD = True\n' >"${dir}/scripts/lib/live_postgres_readiness_inventory_gen_.py"
  printf 'BAD = True\n' >"${dir}/scripts/lib/live_postgres_readiness_inventory_gen_sub/evil.py"
  commit_all "${dir}" "modify non-generated scripts/lib python modules without tests"
  expect_fail "${dir}" "${out}" "non-generated scripts/lib python modules" \
    "[FAIL] focused-tests (requirement: focused-tests)" \
    "scripts/lib/postgres_scheduled_contract.py" "scripts/lib/live_postgres_readiness_gen_scan.py" \
    "scripts/lib/live_postgres_readiness_inventory_gen_.py" "scripts/lib/live_postgres_readiness_inventory_gen_sub/evil.py"
}

# GREEN 9: RE_GEN_READINESS_LIB matches the exact generator-owned scripts/lib outputs (no drift).
test_green_readiness_exemption_matches_generator_plan() {
  python3 -c '
import importlib.util as u, pathlib, subprocess, sys
r, gp = pathlib.Path(sys.argv[1]), pathlib.Path(sys.argv[2])
ld = lambda n, p: (s := u.spec_from_file_location(n, p), m := u.module_from_spec(s), s.loader.exec_module(m), m)[3]
gen, gate = ld("gen_readiness", r / "scripts/generate/live-postgres-readiness.py"), ld("prepush_gate", gp)
planned = {p for p, _ in gen.plan(r) if p.startswith("scripts/lib/")}
matched = {p for p in subprocess.check_output(["git", "-C", str(r), "ls-files", "scripts/lib/"], text=True).splitlines() if gate.RE_GEN_READINESS_LIB.fullmatch(p)}
assert planned and planned == matched, f"drift: missing={sorted(planned - matched)} extra={sorted(matched - planned)}"
' "${repo_root}" "${gate_py}"
}

test_red_unenrolled_live_test
test_red_unenrolled_test_dsn
test_red_workflow_only_missing_inventory
test_red_inventory_only_missing_workflow
test_red_pg_live_path_without_env_text
test_red_readiness_disposable_trap
test_red_readiness_b_disposable_trap
test_red_removed_sql_cte_ref
test_red_modified_file_cte_blocks_other_package_test
run_cte_still_defined_suite
test_red_prod_without_tests
test_red_prod_with_unrelated_test
test_green_unit_test_mentioning_dsn_literal
test_green_enrolled_live_test
test_green_prod_with_test_and_timing
test_green_doc_only
test_green_reread_pointers_exist
test_green_reducer_contention_enrolled_live_test
test_green_live_postgres_readiness_enrolled_live_test
test_red_invalid_contention_inventory_json
test_red_readiness_shard_wrong_runner_not_exempt
test_red_doubly_enrolled_readiness_disposable_trap
test_green_generated_readiness_inventory_lib_exempt
test_red_nongenerated_scripts_lib_requires_test
test_green_readiness_exemption_matches_generator_plan
test_green_grandfathered_live_test_maintenance_edit
test_grandfathered_live_test_rename
test_red_existing_unit_converted_to_live_gated
test_red_unenrolling_existing_live_test_blocks
test_red_partially_enrolled_preexisting_live_test_blocks
test_red_inventory_only_preexisting_live_test_blocks
test_green_short_single_word_cte_ignores_go_vars_and_literals
test_red_short_single_word_cte_explicit_as_clause_blocks
test_red_short_single_word_cte_from_and_contains_block
test_red_short_single_word_cte_lowercase_comma_and_testify_block
test_red_short_cte_multiline_and_edge_shapes
test_green_short_cte_sql_comments_and_case_pin
run_equiv_test_suite
test_ifa_family_registry_row_companion_test
test_ifa_family_registry_pin_companion_test
test_lockstep_generated_path_points_to_dorny
test_agents_audit_and_ifa_companion_tests
echo "test-prepush-proof-gate: all RED/GREEN tests passed"
