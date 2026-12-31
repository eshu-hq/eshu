#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
#
# removed-sql-refs "still defined at HEAD" cases sourced by
# scripts/tests/test-prepush-proof-gate.sh. A CTE name removed from one production
# file is only safe when HEAD still holds a real CTE definition of it
# (WITH/, <ident> AS [NOT] [MATERIALIZED] () in a non-test .go or .sql file.
# Comments, bare string literals, *_test.go files and uncommitted working-tree
# files must not rescue the name.

# cte_fixture_base_file adds a committed base-branch file to the fixture and
# moves origin/main to it, so the feature diff only removes active_claims.
cte_fixture_base_file() {
  local dir="$1" rel="$2" body="$3"
  printf '%s\n' "${body}" >"${dir}/${rel}"
  git_in "${dir}" add "${rel}"
  git_in "${dir}" commit -q -m "base: add ${rel}"
  git_in "${dir}" update-ref refs/remotes/origin/main HEAD
}

# cte_fixture_remove_from_query drops the active_claims CTE from query.go and
# commits, leaving query_cte_test.go untouched.
cte_fixture_remove_from_query() {
  local dir="$1"
  printf 'package postgres\nconst sampleQuery = `\nSELECT id FROM claims\n`\n' \
    >"${dir}/go/internal/storage/postgres/query.go"
  printf 'package postgres\nimport "testing"\nfunc TestOther(t *testing.T) {}\n' \
    >"${dir}/go/internal/storage/postgres/other_test.go"
  commit_all "${dir}" "remove active_claims CTE from query.go"
}

# GREEN CTE-1 (kills dropping the still-defined filter): the CTE removed from
# query.go is still defined (comma form, MATERIALIZED) in an untouched
# production file, so the untouched test asserting it is not a stale reference.
test_green_removed_cte_still_defined_elsewhere() {
  local dir="${tmp_root}/green-cte-still-defined" out="${tmp_root}/green-cte-still-defined.out"
  init_fixture_repo "${dir}"
  cte_fixture_base_file "${dir}" "go/internal/storage/postgres/keyed_query.go" \
    'package postgres
const keyedQuery = `
WITH seed AS (SELECT 1),
  active_claims AS MATERIALIZED (
    SELECT id FROM claims
  )
SELECT id FROM active_claims
`'
  cte_fixture_remove_from_query "${dir}"
  if ! run_gate "${dir}" "${out}"; then
    echo "test-prepush-proof-gate: expected removed CTE still defined elsewhere to pass" >&2
    sed -n '1,120p' "${out}" >&2
    exit 1
  fi
  assert_contains "prepush-proof-gate: PASS" "${out}"
}

# GREEN CTE-1b (kills dropping *.sql from the definition scan): the remaining
# definition lives in an untouched production .sql file.
test_green_removed_cte_still_defined_in_sql() {
  local dir="${tmp_root}/green-cte-still-defined-sql" out="${tmp_root}/green-cte-still-defined-sql.out"
  init_fixture_repo "${dir}"
  cte_fixture_base_file "${dir}" "go/internal/storage/postgres/claims_view.sql" \
    'with active_claims as not materialized (select id from claims) select id from active_claims;'
  cte_fixture_remove_from_query "${dir}"
  if ! run_gate "${dir}" "${out}"; then
    echo "test-prepush-proof-gate: expected removed CTE still defined in .sql to pass" >&2
    sed -n '1,120p' "${out}" >&2
    exit 1
  fi
  assert_contains "prepush-proof-gate: PASS" "${out}"
}

# GREEN CTE-1c (kills skipping changed files in the definition scan): the CTE
# moves out of query.go into a new production file in the same feature commit.
test_green_removed_cte_moved_into_changed_file() {
  local dir="${tmp_root}/green-cte-moved" out="${tmp_root}/green-cte-moved.out"
  init_fixture_repo "${dir}"
  printf 'package postgres\nconst movedQuery = `\nWITH active_claims AS (\n  SELECT id FROM claims\n)\nSELECT id FROM active_claims\n`\n' \
    >"${dir}/go/internal/storage/postgres/moved_query.go"
  cte_fixture_remove_from_query "${dir}"
  if ! run_gate "${dir}" "${out}"; then
    echo "test-prepush-proof-gate: expected removed CTE moved into a changed file to pass" >&2
    sed -n '1,120p' "${out}" >&2
    exit 1
  fi
  assert_contains "prepush-proof-gate: PASS" "${out}"
}

# RED CTE-2 (kills counting any mention as a definition): the name survives
# only in a production Go comment and a bare string literal.
test_red_removed_cte_only_in_comment_or_string() {
  local dir="${tmp_root}/red-cte-comment-string" out="${tmp_root}/red-cte-comment-string.out"
  init_fixture_repo "${dir}"
  cte_fixture_base_file "${dir}" "go/internal/storage/postgres/mentions.go" \
    'package postgres
// WITH active_claims AS (legacy shape, kept for the operator runbook)
const activeClaimsName = "active_claims"'
  cte_fixture_remove_from_query "${dir}"
  expect_fail "${dir}" "${out}" "removed CTE surviving only in comment/string" \
    "[FAIL] removed-sql-refs (requirement: live-postgres)" \
    "go/internal/storage/postgres/query_cte_test.go" "active_claims"
}

# RED CTE-3 (kills scanning *_test.go for definitions): the only remaining
# definition lives in a test file.
test_red_removed_cte_only_in_test_file() {
  local dir="${tmp_root}/red-cte-test-only" out="${tmp_root}/red-cte-test-only.out"
  init_fixture_repo "${dir}"
  cte_fixture_base_file "${dir}" "go/internal/storage/postgres/fixture_sql_test.go" \
    'package postgres
const fixtureSQL = `WITH active_claims AS (SELECT 1) SELECT * FROM active_claims`'
  cte_fixture_remove_from_query "${dir}"
  expect_fail "${dir}" "${out}" "removed CTE surviving only in *_test.go" \
    "[FAIL] removed-sql-refs (requirement: live-postgres)" \
    "go/internal/storage/postgres/query_cte_test.go" "active_claims"
}

# RED CTE-4 (kills reading the working tree instead of HEAD): the only
# remaining definition is an uncommitted production file.
test_red_removed_cte_only_in_worktree() {
  local dir="${tmp_root}/red-cte-worktree" out="${tmp_root}/red-cte-worktree.out"
  init_fixture_repo "${dir}"
  cte_fixture_remove_from_query "${dir}"
  printf 'package postgres\nconst dirty = `WITH active_claims AS (SELECT 1) SELECT 1`\n' \
    >"${dir}/go/internal/storage/postgres/dirty_query.go"
  git_in "${dir}" add go/internal/storage/postgres/dirty_query.go
  expect_fail "${dir}" "${out}" "removed CTE defined only in the working tree" \
    "[FAIL] removed-sql-refs (requirement: live-postgres)" \
    "go/internal/storage/postgres/query_cte_test.go" "active_claims"
}

# RED CTE-5 (fails closed on cat-file error): when git cat-file --batch fails
# during the HEAD CTE definition scan, the gate must report the scan error
# explicitly instead of silently swallowing it as an empty defined set.
test_red_head_cte_cat_file_failure_fails_closed() {
  local dir="${tmp_root}/red-cte-cat-fail" out="${tmp_root}/red-cte-cat-fail.out" shim="${tmp_root}/red-cte-cat-shim"
  init_fixture_repo "${dir}"
  cte_fixture_base_file "${dir}" "go/internal/storage/postgres/other_query.go" \
    'package postgres
const otherSQL = `WITH active_claims AS (SELECT 1) SELECT * FROM active_claims`'
  cte_fixture_remove_from_query "${dir}"
  mkdir -p "${shim}"
  local real_git
  real_git="$(command -v git)"
  cat >"${shim}/git" <<EOF
#!/usr/bin/env bash
for arg in "\$@"; do
  if [[ "\${arg}" == "cat-file" ]]; then
    echo "simulated cat-file failure" >&2
    exit 2
  fi
done
exec "${real_git}" "\$@"
EOF
  chmod +x "${shim}/git"
  if PATH="${shim}:${PATH}" run_gate "${dir}" "${out}"; then
    echo "test-prepush-proof-gate: expected cat-file failure in HEAD CTE scan to fail closed" >&2
    sed -n '1,120p' "${out}" >&2
    exit 1
  fi
  assert_contains "[FAIL] removed-sql-refs (requirement: live-postgres)" "${out}"
  assert_contains "HEAD CTE definition scan: git cat-file --batch: simulated cat-file failure" "${out}"

  # Fail-closed check for nonzero git diff batch exit in check_removed_sql_refs.
  local diff_shim="${tmp_root}/git-diff-fail-shim" diff_out="${tmp_root}/red-cte-diff-fail.out"
  mkdir -p "${diff_shim}"
  cat >"${diff_shim}/git" <<EOF
#!/usr/bin/env bash
has_diff=0
has_u1=0
for arg in "\$@"; do
  [[ "\${arg}" == "diff" ]] && has_diff=1
  [[ "\${arg}" == "-U1" ]] && has_u1=1
done
if (( has_diff && has_u1 )); then
  echo "simulated diff batch failure" >&2
  exit 2
fi
exec "${real_git}" "\$@"
EOF
  chmod +x "${diff_shim}/git"
  if PATH="${diff_shim}:${PATH}" run_gate "${dir}" "${diff_out}"; then
    echo "test-prepush-proof-gate: expected git diff failure in check_removed_sql_refs to fail closed" >&2
    sed -n '1,120p' "${diff_out}" >&2
    exit 1
  fi
  assert_contains "[FAIL] removed-sql-refs (requirement: live-postgres)" "${diff_out}"
  assert_contains "simulated diff batch failure" "${diff_out}"
}

# RED CTE-6: deleting a .go file containing CTE foo_rows while an untouched
# *_test.go in the SAME directory references foo_rows MUST STILL FAIL
# removed-sql-refs.
test_red_deleted_file_cte_same_dir_stale_test_blocks() {
  local dir="${tmp_root}/red-cte-deleted-same-dir" out="${tmp_root}/red-cte-deleted-same-dir.out"
  init_fixture_repo "${dir}"
  cte_fixture_base_file "${dir}" "go/internal/storage/postgres/deleted_query.go" \
    'package postgres
const deletedQuery = `
WITH foo_rows AS (
  SELECT id FROM claims
)
SELECT id FROM foo_rows
`'
  cte_fixture_base_file "${dir}" "go/internal/storage/postgres/deleted_query_test.go" \
    'package postgres
import "testing"
func TestDeletedQueryMentionsFooRows(t *testing.T) { _ = "foo_rows" }'
  rm -f "${dir}/go/internal/storage/postgres/deleted_query.go"
  git_in "${dir}" add -A
  git_in "${dir}" commit -q -m "delete deleted_query.go leaving stale same-dir test"
  expect_fail "${dir}" "${out}" "deleted file CTE still referenced by same-dir test" \
    "[FAIL] removed-sql-refs (requirement: live-postgres)" \
    "go/internal/storage/postgres/deleted_query_test.go" "foo_rows"
}

# GREEN CTE-7: wholly deleting a retired package directory (.go + its tests)
# containing CTE package_registry must NOT false-positive on an untouched
# *_test.go in a different package (sdk/go/factschema/schema_gen_test.go).
test_green_deleted_package_cte_does_not_flag_other_package_test() {
  local dir="${tmp_root}/green-cte-deleted-pkg" out="${tmp_root}/green-cte-deleted-pkg.out"
  init_fixture_repo "${dir}"
  mkdir -p "${dir}/go/internal/query/supply" "${dir}/sdk/go/factschema"
  cte_fixture_base_file "${dir}" "go/internal/query/supply/readiness_query.go" \
    'package supply
const readinessQuery = `
WITH package_registry AS (
  SELECT id FROM packages
)
SELECT id FROM package_registry
`'
  cte_fixture_base_file "${dir}" "go/internal/query/supply/readiness_query_test.go" \
    'package supply
import "testing"
func TestReadinessQuery(t *testing.T) { _ = "package_registry" }'
  cte_fixture_base_file "${dir}" "sdk/go/factschema/schema_gen_test.go" \
    'package factschema
import "testing"
func TestSchemaMentionsPackageRegistry(t *testing.T) { _ = "package_registry" }'
  rm -rf "${dir}/go/internal/query/supply"
  git_in "${dir}" add -A
  git_in "${dir}" commit -q -m "retire entire go/internal/query/supply package"
  if ! run_gate "${dir}" "${out}"; then
    echo "test-prepush-proof-gate: expected whole-package deletion not to flag unrelated package test" >&2
    sed -n '1,120p' "${out}" >&2
    exit 1
  fi
  assert_contains "prepush-proof-gate: PASS" "${out}"
}

run_cte_still_defined_suite() {
  test_green_removed_cte_still_defined_elsewhere
  test_green_removed_cte_still_defined_in_sql
  test_green_removed_cte_moved_into_changed_file
  test_red_removed_cte_only_in_comment_or_string
  test_red_removed_cte_only_in_test_file
  test_red_removed_cte_only_in_worktree
  test_red_head_cte_cat_file_failure_fails_closed
  test_red_deleted_file_cte_same_dir_stale_test_blocks
  test_green_deleted_package_cte_does_not_flag_other_package_test
}
