#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
#
# Readiness-inventory ESHU_POSTGRES_DISPOSABLE trap cases sourced by
# scripts/tests/test-prepush-proof-gate.sh. Both readiness halves (#12599) are
# readiness inventories, so each half's enrolled tests must trip the trap.

# RED 6 (kills M1): readiness_a.json-enrolled test hitting ESHU_POSTGRES_DISPOSABLE trap fails.
test_red_readiness_disposable_trap() {
  local dir="${tmp_root}/red-disposable-trap" out="${tmp_root}/red-disposable-trap.out"
  init_fixture_repo "${dir}"
  printf 'package postgres\nimport ("os"; "testing")\nfunc TestEnrolledLive(t *testing.T) { if os.Getenv("ESHU_POSTGRES_DISPOSABLE") == "" { t.Skip("disposable") } }\n' \
    >"${dir}/go/internal/storage/postgres/enrolled_live_test.go"
  commit_all "${dir}" "readiness test reads disposable env directly"
  expect_fail "${dir}" "${out}" "readiness disposable trap" \
    "[FAIL] pr-live-enrollment (requirement: live-postgres)" \
    "go/internal/storage/postgres/enrolled_live_test.go" \
    "ESHU_POSTGRES_DISPOSABLE"
}

# RED 6b (kills dropping readiness_b.json from READINESS_INVENTORIES, #12599):
# the second readiness half is still a readiness inventory, so its enrolled
# test hitting the ESHU_POSTGRES_DISPOSABLE trap fails the same way.
test_red_readiness_b_disposable_trap() {
  local dir="${tmp_root}/red-disposable-trap-b" out="${tmp_root}/red-disposable-trap-b.out"
  init_fixture_repo "${dir}"
  printf 'package postgres\nimport ("os"; "testing")\nfunc TestEnrolledBLive(t *testing.T) { if os.Getenv("ESHU_POSTGRES_DISPOSABLE") == "" { t.Skip("disposable") } }\n' \
    >"${dir}/go/internal/storage/postgres/enrolled_b_live_test.go"
  commit_all "${dir}" "readiness B test reads disposable env directly"
  expect_fail "${dir}" "${out}" "readiness B disposable trap" \
    "[FAIL] pr-live-enrollment (requirement: live-postgres)" \
    "go/internal/storage/postgres/enrolled_b_live_test.go" \
    "ESHU_POSTGRES_DISPOSABLE"
}

# RED 12: doubly-enrolled test in readiness_a.json + reducer_contention_inventory.json still trips ESHU_POSTGRES_DISPOSABLE trap.
test_red_doubly_enrolled_readiness_disposable_trap() {
  local dir="${tmp_root}/red-double-disposable" out="${tmp_root}/red-double-disposable.out"
  init_fixture_repo "${dir}"
  cat >"${dir}/scripts/lib/reducer_contention_inventory.json" <<'JSON'
{
  "go/internal/storage/postgres/enrolled_live_test.go": {
    "package": "github.com/eshu-hq/eshu/go/internal/storage/postgres",
    "tests": ["TestEnrolledLive"]
  }
}
JSON
  git_in "${dir}" add scripts/lib/reducer_contention_inventory.json
  git_in "${dir}" commit -q -m "add doubly-enrolled contention inventory"
  git_in "${dir}" update-ref refs/remotes/origin/main HEAD
  cat >"${dir}/go/internal/storage/postgres/enrolled_live_test.go" <<'GO'
package postgres
import ("os"; "testing")
func TestEnrolledLive(t *testing.T) { _ = os.Getenv("ESHU_POSTGRES_DISPOSABLE") }
GO
  commit_all "${dir}" "doubly-enrolled readiness test reads disposable env directly"
  expect_fail "${dir}" "${out}" "doubly-enrolled readiness disposable trap" \
    "[FAIL] pr-live-enrollment (requirement: live-postgres)" \
    "ESHU_POSTGRES_DISPOSABLE"
}

# GREEN 10: maintenance edit to a pre-existing grandfathered live test passes without forcing enrollment.
test_green_grandfathered_live_test_maintenance_edit() {
  local dir="${tmp_root}/green-grandfathered" out="${tmp_root}/green-grandfathered.out"
  init_fixture_repo "${dir}"
  mkdir -p "${dir}/go/internal/reducer/supplychain/advisory/group"
  cat >"${dir}/go/internal/reducer/supplychain/advisory/group/parity_live_test.go" <<'GO'
package group
import ("os"; "testing")
func TestParityLive(t *testing.T) {
  if os.Getenv("ESHU_POSTGRES_TEST_DSN") == "" { t.Skip("dsn") }
}
GO
  git_in "${dir}" add go/internal/reducer/supplychain/advisory/group/parity_live_test.go
  git_in "${dir}" commit -q -m "seed grandfathered dual-backend live test"
  git_in "${dir}" update-ref refs/remotes/origin/main HEAD
  printf '\n// maintenance edit\n' >>"${dir}/go/internal/reducer/supplychain/advisory/group/parity_live_test.go"
  commit_all "${dir}" "touch grandfathered live test"
  if ! (cd "${dir}" && bash scripts/dev/prepush-proof-gate.sh >"${out}" 2>&1); then
    echo "test-prepush-proof-gate: expected grandfathered maintenance edit to pass" >&2
    cat "${out}" >&2
    exit 1
  fi
  assert_contains "prepush-proof-gate: PASS" "${out}"
}

# RED 13: converting an existing non-live unit test into a live-gated test still requires enrollment.
test_red_existing_unit_converted_to_live_gated() {
  local dir="${tmp_root}/red-converted-live" out="${tmp_root}/red-converted-live.out"
  init_fixture_repo "${dir}"
  printf 'package postgres\nimport "testing"\nfunc TestPlain(t *testing.T) {}\n' \
    >"${dir}/go/internal/storage/postgres/plain_unit_test.go"
  git_in "${dir}" add go/internal/storage/postgres/plain_unit_test.go
  git_in "${dir}" commit -q -m "seed plain unit test"
  git_in "${dir}" update-ref refs/remotes/origin/main HEAD
  printf 'package postgres\nimport ("os"; "testing")\nfunc TestPlain(t *testing.T) { _ = os.Getenv("ESHU_POSTGRES_DSN") }\n' \
    >"${dir}/go/internal/storage/postgres/plain_unit_test.go"
  commit_all "${dir}" "convert plain unit test to live-gated"
  expect_fail "${dir}" "${out}" "unit test converted to live-gated" \
    "[FAIL] pr-live-enrollment (requirement: live-postgres)" \
    "go/internal/storage/postgres/plain_unit_test.go"
}

# RED 14: removing an already-enrolled live test from live-postgres.yml while editing it still blocks.
test_red_unenrolling_existing_live_test_blocks() {
  local dir="${tmp_root}/red-unenroll" out="${tmp_root}/red-unenroll.out"
  init_fixture_repo "${dir}"
  printf '\n// edit enrolled test\n' >>"${dir}/go/internal/storage/postgres/enrolled_live_test.go"
  cat >"${dir}/specs/ci/pr-workflows.d/postgres-and-concurrency.yml" <<'YAML'
on:
  pull_request:
    paths:
      - go/internal/storage/postgres/enrolled_b_live_test.go
YAML
  commit_all "${dir}" "drop enrolled live test from workflow"
  expect_fail "${dir}" "${out}" "unenrolling previously enrolled live test" \
    "[FAIL] pr-live-enrollment (requirement: live-postgres)" \
    "go/internal/storage/postgres/enrolled_live_test.go"
}

# RED 15 (#12932 P2): partially-enrolled pre-existing live test (workflow-only, missing inventory) is NOT grandfathered.
test_red_partially_enrolled_preexisting_live_test_blocks() {
  local dir="${tmp_root}/red-partial-gf" out="${tmp_root}/red-partial-gf.out"
  init_fixture_repo "${dir}"
  cat >"${dir}/specs/ci/pr-workflows.d/postgres-and-concurrency.yml" <<'YAML'
on:
  pull_request:
    paths:
      - go/internal/storage/postgres/enrolled_live_test.go
      - go/internal/storage/postgres/enrolled_b_live_test.go
      - go/internal/storage/postgres/workflow_only_live_test.go
YAML
  cat >"${dir}/go/internal/storage/postgres/workflow_only_live_test.go" <<'GO'
package postgres
import ("os"; "testing")
func TestWorkflowOnlyLive(t *testing.T) {
  if os.Getenv("ESHU_POSTGRES_DSN") == "" { t.Skip("dsn") }
}
GO
  git_in "${dir}" add specs/ci/pr-workflows.d/postgres-and-concurrency.yml go/internal/storage/postgres/workflow_only_live_test.go
  git_in "${dir}" commit -q -m "seed workflow-only live test"
  git_in "${dir}" update-ref refs/remotes/origin/main HEAD
  printf '\n// touch partial\n' >>"${dir}/go/internal/storage/postgres/workflow_only_live_test.go"
  commit_all "${dir}" "touch partially-enrolled live test"
  expect_fail "${dir}" "${out}" "partially-enrolled pre-existing live test" \
    "[FAIL] pr-live-enrollment (requirement: live-postgres)" \
    "not enrolled in scripts/lib/postgres_scheduled_inventory.d/*.json"
}

# RED 15b: mirror direction — inventory-only pre-existing live test (in inventory JSON, absent from workflow) is NOT grandfathered.
test_red_inventory_only_preexisting_live_test_blocks() {
  local dir="${tmp_root}/red-partial-inv-gf" out="${tmp_root}/red-partial-inv-gf.out"
  init_fixture_repo "${dir}"
  cat >"${dir}/go/internal/storage/postgres/inv_only_live_test.go" <<'GO'
package postgres
import ("os"; "testing")
func TestInvOnlyLive(t *testing.T) {
  if os.Getenv("ESHU_POSTGRES_DSN") == "" { t.Skip("dsn") }
}
GO
  git_in "${dir}" add go/internal/storage/postgres/inv_only_live_test.go
  git_in "${dir}" commit -q -m "seed inventory-only live test"
  git_in "${dir}" update-ref refs/remotes/origin/main HEAD
  printf '\n// touch inv-only partial\n' >>"${dir}/go/internal/storage/postgres/inv_only_live_test.go"
  commit_all "${dir}" "touch inventory-only pre-existing live test"
  expect_fail "${dir}" "${out}" "inventory-only pre-existing live test" \
    "[FAIL] pr-live-enrollment (requirement: live-postgres)" \
    "not listed in specs/ci/pr-workflows.d/postgres-and-concurrency.yml"
}

# GREEN 11: removing short/single-word CTEs (hb, leased) does not false-positive on Go vars, comments, or string literals.
test_green_short_single_word_cte_ignores_go_vars_and_literals() {
  local dir="${tmp_root}/green-short-cte" out="${tmp_root}/green-short-cte.out"
  init_fixture_repo "${dir}"
  cat >"${dir}/go/internal/storage/postgres/lease_query.go" <<'GO'
package postgres
const leaseQuery = `WITH hb AS (SELECT 1), leased AS (SELECT 2) SELECT * FROM hb, leased`
GO
  cat >"${dir}/go/internal/storage/postgres/unrelated_test.go" <<'GO'
package postgres
import "testing"
// leased items stay active while hb runs; delete from leased
func TestUnrelatedVars(t *testing.T) {
  hb := "heartbeat"
  leased := "SELECT * FROM items WHERE state = 'leased'"
  vals := "SELECT * FROM (VALUES ('pending'), ('leased')) AS v(g)"
  if hb == "" || leased == "" || vals == "" { t.Fail() }
}
GO
  git_in "${dir}" add go/internal/storage/postgres/lease_query.go go/internal/storage/postgres/unrelated_test.go
  git_in "${dir}" commit -q -m "seed short CTEs and unrelated Go vars"
  git_in "${dir}" update-ref refs/remotes/origin/main HEAD
  printf 'package postgres\nconst leaseQuery = `SELECT 1`\n' >"${dir}/go/internal/storage/postgres/lease_query.go"
  printf 'package postgres\nimport "testing"\nfunc TestLeaseQuery(t *testing.T) {}\n' >"${dir}/go/internal/storage/postgres/lease_query_test.go"
  commit_all "${dir}" "retire hb and leased CTEs"
  if ! (cd "${dir}" && bash scripts/dev/prepush-proof-gate.sh >"${out}" 2>&1); then
    echo "test-prepush-proof-gate: expected short CTE removal not to match Go vars/literals" >&2
    cat "${out}" >&2
    exit 1
  fi
  assert_contains "prepush-proof-gate: PASS" "${out}"
}

# RED 16: removing a single-word CTE still blocks when an untouched test explicitly asserts `<ident> AS (`.
test_red_short_single_word_cte_explicit_as_clause_blocks() {
  local dir="${tmp_root}/red-short-cte-as" out="${tmp_root}/red-short-cte-as.out"
  init_fixture_repo "${dir}"
  cat >"${dir}/go/internal/storage/postgres/lease_query.go" <<'GO'
package postgres
const leaseQuery = `WITH leased AS (SELECT 1) SELECT * FROM leased`
GO
  cat >"${dir}/go/internal/storage/postgres/lease_shape_test.go" <<'GO'
package postgres
import ("strings"; "testing")
func TestLeaseShape(t *testing.T) {
  if !strings.Contains(leaseQuery, "leased AS (") { t.Fail() }
}
GO
  git_in "${dir}" add go/internal/storage/postgres/lease_query.go go/internal/storage/postgres/lease_shape_test.go
  git_in "${dir}" commit -q -m "seed short CTE and explicit AS assertion"
  git_in "${dir}" update-ref refs/remotes/origin/main HEAD
  printf 'package postgres\nconst leaseQuery = `SELECT 1`\n' >"${dir}/go/internal/storage/postgres/lease_query.go"
  printf 'package postgres\nimport "testing"\nfunc TestLeaseQuery(t *testing.T) {}\n' >"${dir}/go/internal/storage/postgres/lease_query_test.go"
  commit_all "${dir}" "retire leased CTE without updating explicit AS test"
  expect_fail "${dir}" "${out}" "single-word CTE explicit AS assertion" \
    "[FAIL] removed-sql-refs (requirement: live-postgres)" \
    "leased" \
    "go/internal/storage/postgres/lease_shape_test.go"
}

# RED 17: removing single-word CTEs still blocks untouched tests with `SELECT * FROM <ident>` or `Contains(q, "<ident>")`.
test_red_short_single_word_cte_from_and_contains_block() {
  local dir="${tmp_root}/red-short-cte-from" out="${tmp_root}/red-short-cte-from.out"
  init_fixture_repo "${dir}"
  cat >"${dir}/go/internal/storage/postgres/lease_query.go" <<'GO'
package postgres
const leaseQuery = `WITH hb AS (SELECT 1), leased AS (SELECT 2) SELECT * FROM hb, leased`
GO
  cat >"${dir}/go/internal/storage/postgres/hb_from_test.go" <<'GO'
package postgres
import "testing"
func TestHBFrom(t *testing.T) { _ = `SELECT * FROM hb` }
GO
  cat >"${dir}/go/internal/storage/postgres/leased_contains_test.go" <<'GO'
package postgres
import ("strings"; "testing")
func TestLeasedContains(t *testing.T) {
  if !strings.Contains(leaseQuery, "leased") { t.Fail() }
}
GO
  git_in "${dir}" add go/internal/storage/postgres/lease_query.go go/internal/storage/postgres/hb_from_test.go go/internal/storage/postgres/leased_contains_test.go
  git_in "${dir}" commit -q -m "seed short CTEs with FROM and Contains tests"
  git_in "${dir}" update-ref refs/remotes/origin/main HEAD
  printf 'package postgres\nconst leaseQuery = `SELECT 1`\n' >"${dir}/go/internal/storage/postgres/lease_query.go"
  printf 'package postgres\nimport "testing"\nfunc TestLeaseQuery(t *testing.T) {}\n' >"${dir}/go/internal/storage/postgres/lease_query_test.go"
  commit_all "${dir}" "retire hb and leased without updating FROM or Contains tests"
  expect_fail "${dir}" "${out}" "single-word CTE FROM and Contains assertions" \
    "[FAIL] removed-sql-refs (requirement: live-postgres)" \
    "go/internal/storage/postgres/hb_from_test.go" \
    "go/internal/storage/postgres/leased_contains_test.go"
}

# RED 18: comma-separated FROM list, lowercase SQL relation keywords, and 3/4-arg testify Contains all block.
test_red_short_single_word_cte_lowercase_comma_and_testify_block() {
  local expr label slug dir out
  for spec in \
    'comma-from|`SELECT * FROM hb, leased`|leased' \
    'lower-join|`select * from items join hb on true`|hb' \
    'lower-delete|`delete from leased`|leased' \
    'lone-from|`from leased`|leased' \
    'testify-3arg|assert.Contains(t, leaseQuery, "leased")|leased' \
    'testify-4arg|require.Contains(t, leaseQuery, "leased", "want cte")|leased'; do
    IFS='|' read -r slug expr label <<<"${spec}"
    dir="${tmp_root}/red-scte-${slug}"
    out="${tmp_root}/red-scte-${slug}.out"
    init_fixture_repo "${dir}"
    printf 'package postgres\nconst leaseQuery = `WITH hb AS (SELECT 1), leased AS (SELECT 2) SELECT * FROM hb, leased`\n' \
      >"${dir}/go/internal/storage/postgres/lease_query.go"
    printf 'package postgres\nimport "testing"\nfunc TestShape(t *testing.T) { _ = %s }\n' "${expr}" \
      >"${dir}/go/internal/storage/postgres/shape_${slug}_test.go"
    git_in "${dir}" add go/internal/storage/postgres/lease_query.go "go/internal/storage/postgres/shape_${slug}_test.go"
    git_in "${dir}" commit -q -m "seed ${slug}"
    git_in "${dir}" update-ref refs/remotes/origin/main HEAD
    printf 'package postgres\nconst leaseQuery = `SELECT 1`\n' >"${dir}/go/internal/storage/postgres/lease_query.go"
    printf 'package postgres\nimport "testing"\nfunc TestLeaseQuery(t *testing.T) {}\n' >"${dir}/go/internal/storage/postgres/lease_query_test.go"
    commit_all "${dir}" "retire hb/leased without updating ${slug}"
    expect_fail "${dir}" "${out}" "single-word CTE ${slug}" \
      "[FAIL] removed-sql-refs (requirement: live-postgres)" \
      "${label}" \
      "go/internal/storage/postgres/shape_${slug}_test.go"
  done
}

# RED 19: multi-line wrapped Contains, split FROM list, leading block-comment + code,
# ONLY/LATERAL/USING introducers, quoted CTE def, and comment-mention on + line all block.
test_red_short_cte_multiline_and_edge_shapes() {
  local dir out
  dir="${tmp_root}/red-scte-ml"
  out="${tmp_root}/red-scte-ml.out"
  init_fixture_repo "${dir}"
  cat >"${dir}/go/internal/storage/postgres/lease_query.go" <<'GO'
package postgres
const leaseQuery = `WITH "leased" AS (SELECT 1), hb AS (SELECT 2) SELECT * FROM hb, leased`
GO
  cat >"${dir}/go/internal/storage/postgres/wrapped_contains_test.go" <<'GO'
package postgres
import ("strings"; "testing")
func TestWrappedContains(t *testing.T) {
  _ = strings.Contains(
    leaseQuery,
    "leased",
  )
}
GO
  cat >"${dir}/go/internal/storage/postgres/split_from_test.go" <<'GO'
package postgres
import "testing"
func TestSplitFrom(t *testing.T) {
  _ = `SELECT *
    FROM hb, -- split list with inline SQL comment
      leased`
}
GO
  cat >"${dir}/go/internal/storage/postgres/edge_introducers_test.go" <<'GO'
package postgres
import "testing"
func TestEdgeIntroducers(t *testing.T) {
  /* check */ _ = `SELECT * FROM hb`
  _ = `SELECT * FROM ONLY leased`
  _ = `UPDATE ONLY leased SET x = 1`
  _ = `SELECT * FROM t JOIN LATERAL hb ON true`
  _ = `DELETE FROM t USING leased`
  _ = "SELECT * FROM " + "leased"
}
GO
  cat >"${dir}/go/internal/storage/postgres/lower_multiline_from_test.go" <<'GO'
package postgres
import "testing"
func TestLowerMultilineFrom(t *testing.T) {
  _ = `select
  a,
  b,
  c,
  d
from leased`
}
GO
  git_in "${dir}" add go/internal/storage/postgres/lease_query.go \
    go/internal/storage/postgres/wrapped_contains_test.go \
    go/internal/storage/postgres/split_from_test.go \
    go/internal/storage/postgres/edge_introducers_test.go \
    go/internal/storage/postgres/lower_multiline_from_test.go
  git_in "${dir}" commit -q -m "seed multiline and edge CTE shapes"
  git_in "${dir}" update-ref refs/remotes/origin/main HEAD
  cat >"${dir}/go/internal/storage/postgres/lease_query.go" <<'GO'
package postgres
// leased and hb were retired
/*
const oldLeaseQuery = `WITH leased AS (SELECT 1) SELECT * FROM leased`
*/
const leaseQuery = `SELECT subhb AS x` // keep hb as backup
GO
  printf 'package postgres\nimport "testing"\nfunc TestLeaseQuery(t *testing.T) {}\n' >"${dir}/go/internal/storage/postgres/lease_query_test.go"
  commit_all "${dir}" "retire quoted leased and hb CTEs with comment mentioning them"
  expect_fail "${dir}" "${out}" "multiline wrapped Contains, split FROM, leading /* */, ONLY/LATERAL/USING, quoted CTE, + comment" \
    "[FAIL] removed-sql-refs (requirement: live-postgres)" \
    "go/internal/storage/postgres/wrapped_contains_test.go" \
    "go/internal/storage/postgres/split_from_test.go" \
    "go/internal/storage/postgres/edge_introducers_test.go" \
    "go/internal/storage/postgres/lower_multiline_from_test.go"
}

# GREEN 12: SQL/Go comments, cross-statement neighbors, fmt.Sprintf, and uppercase HB do not false-positive.
test_green_short_cte_sql_comments_and_case_pin() {
  local dir="${tmp_root}/green-scte-comments" out="${tmp_root}/green-scte-comments.out"
  init_fixture_repo "${dir}"
  printf 'package postgres\nconst leaseQuery = `WITH hb AS (SELECT 1), leased AS (SELECT 2) SELECT * FROM hb, leased`\n' \
    >"${dir}/go/internal/storage/postgres/lease_query.go"
  cat >"${dir}/go/internal/storage/postgres/comments_case_test.go" <<'GO'
package postgres
import ("fmt"; "testing")
func TestCommentsAndCase(t *testing.T) {
  _ = `SELECT 1 -- FROM leased`
  _ = "SELECT 1 /* FROM leased */"
  _ = `SELECT * FROM HB`
  leased := "ok" // previously FROM leased
  _ = fmt.Sprintf("SELECT * FROM other", leased)
  _ = `SELECT * FROM other`
  _ = "foo, leased"
  require.Contains(t, "other", "other")
  _ = fmt.Sprintf("%s, %q", leased, "leased")
}
GO
  cat >"${dir}/go/internal/storage/postgres/prose_join_test.go" <<'GO'
package postgres
import ("path/filepath"; "testing")
func TestProseAndJoin(t *testing.T) {
  leased := "ok"
  _ = filepath.Join("internal", "graph", "leased.go")
  t.Errorf("live row missing from leased rows: %q", leased)
  _ = map[string]string{"k": "read path: forwards fact id scanned from leased evidence rows, mints nothing"}
}
GO
  git_in "${dir}" add go/internal/storage/postgres/lease_query.go go/internal/storage/postgres/comments_case_test.go go/internal/storage/postgres/prose_join_test.go
  git_in "${dir}" commit -q -m "seed SQL comments and uppercase HB"
  git_in "${dir}" update-ref refs/remotes/origin/main HEAD
  printf 'package postgres\nconst leaseQuery = `SELECT 1`\n' >"${dir}/go/internal/storage/postgres/lease_query.go"
  printf 'package postgres\nimport "testing"\nfunc TestLeaseQuery(t *testing.T) {}\n' >"${dir}/go/internal/storage/postgres/lease_query_test.go"
  commit_all "${dir}" "retire hb/leased CTEs"
  if ! (cd "${dir}" && bash scripts/dev/prepush-proof-gate.sh >"${out}" 2>&1); then
    echo "test-prepush-proof-gate: expected SQL comments and case-mismatched HB to pass" >&2
    cat "${out}" >&2
    exit 1
  fi
  assert_contains "prepush-proof-gate: PASS" "${out}"
  python3 -B -c 'import sys; sys.path.insert(0, "scripts/lib"); import prepush_proof_gate as m; assert m.match_removed_cte_hit("/x", "p", "bad", "leased", "    \"leased\",", {}, lambda r, p: "x") is False'
}

test_grandfathered_live_test_rename() {
  local dir="${tmp_root}/gf-rename-pass" out="${tmp_root}/gf-rename-pass.out"
  init_fixture_repo "${dir}"
  mkdir -p "${dir}/go/internal/oldpkg" "${dir}/go/internal/newpkg"
  cat >"${dir}/go/internal/oldpkg/proof_live_test.go" <<'GO'
package oldpkg
import ("os"; "testing")
func TestGrandfatheredRename(t *testing.T) {
	if os.Getenv("ESHU_POSTGRES_DSN") == "" { t.Skip("dsn") }
}
GO
  git_in "${dir}" add . && git_in "${dir}" commit -q -m "seed grandfathered" && git_in "${dir}" update-ref refs/remotes/origin/main HEAD
  git_in "${dir}" mv "go/internal/oldpkg/proof_live_test.go" "go/internal/newpkg/proof_live_test.go"
  python3 -c 'import pathlib, sys; p = pathlib.Path(sys.argv[1]); p.write_text(p.read_text().replace("package oldpkg", "package newpkg", 1))' "${dir}/go/internal/newpkg/proof_live_test.go"
  commit_all "${dir}" "rename grandfathered live test"
  if ! (cd "${dir}" && bash scripts/dev/prepush-proof-gate.sh >"${out}" 2>&1); then
    echo "test-prepush-proof-gate: expected renamed grandfathered live test to pass" >&2
    cat "${out}" >&2
    exit 1
  fi
  assert_contains "prepush-proof-gate: PASS" "${out}"

  # Renaming a previously ENROLLED live test without updating enrollment MUST still fail closed.
  dir="${tmp_root}/gf-rename-enrolled-fail" out="${tmp_root}/gf-rename-enrolled-fail.out"
  init_fixture_repo "${dir}"
  mkdir -p "${dir}/go/internal/newpkg"
  cat >"${dir}/go/internal/storage/postgres/enrolled_live_test.go" <<'GO'
package postgres
import ("os"; "testing")
func TestEnrolledLive(t *testing.T) {
	if os.Getenv("ESHU_POSTGRES_DSN") == "" { t.Skip("dsn") }
}
GO
  git_in "${dir}" add . && git_in "${dir}" commit -q -m "seed enrolled" && git_in "${dir}" update-ref refs/remotes/origin/main HEAD
  git_in "${dir}" mv "go/internal/storage/postgres/enrolled_live_test.go" "go/internal/newpkg/enrolled_live_test.go"
  python3 -c 'import pathlib, sys; p = pathlib.Path(sys.argv[1]); p.write_text(p.read_text().replace("package postgres", "package newpkg", 1))' "${dir}/go/internal/newpkg/enrolled_live_test.go"
  commit_all "${dir}" "rename enrolled live test without updating enrollment"
  expect_fail "${dir}" "${out}" "renamed enrolled live test without enrollment update" "[FAIL] pr-live-enrollment" "go/internal/newpkg/enrolled_live_test.go"

  # Renaming + appending a new live test MUST fail closed: grandfathering
  # must not carry a body-changed rename.
  dir="${tmp_root}/gf-rename-append-fail" out="${tmp_root}/gf-rename-append-fail.out"
  init_fixture_repo "${dir}"
  mkdir -p "${dir}/go/internal/oldpkg" "${dir}/go/internal/newpkg"
  { echo 'package oldpkg'; echo 'import ("os"; "testing")'; echo 'func TestGrandfatheredRename(t *testing.T) {'; echo '	if os.Getenv("ESHU_POSTGRES_DSN") == "" { t.Skip("dsn") }'; for i in $(seq 1 40); do echo "	_ = ${i}"; done; echo '}'; } >"${dir}/go/internal/oldpkg/proof_live_test.go"
  git_in "${dir}" add . && git_in "${dir}" commit -q -m "seed grandfathered append" && git_in "${dir}" update-ref refs/remotes/origin/main HEAD
  git_in "${dir}" mv "go/internal/oldpkg/proof_live_test.go" "go/internal/newpkg/proof_live_test.go"
  python3 -c 'import pathlib, sys; p = pathlib.Path(sys.argv[1]); p.write_text(p.read_text().replace("package oldpkg", "package newpkg", 1))' "${dir}/go/internal/newpkg/proof_live_test.go"
  cat >>"${dir}/go/internal/newpkg/proof_live_test.go" <<'GO'
func TestExtraLive(t *testing.T) {
	if os.Getenv("ESHU_POSTGRES_DSN") == "" { t.Skip("dsn") }
}
GO
  commit_all "${dir}" "rename and append live test"
  expect_fail "${dir}" "${out}" "renamed grandfathered live test with appended live test" "[FAIL] pr-live-enrollment (requirement: live-postgres)" "go/internal/newpkg/proof_live_test.go"
}
