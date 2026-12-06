#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
#
# Seeded RED/GREEN equivalence & exemption cases sourced by
# scripts/test-prepush-proof-gate.sh.

expect_pass() {
  local dir="$1" out="$2" label="$3"
  shift 3
  if ! run_gate "${dir}" "${out}"; then
    echo "test-prepush-proof-gate: expected ${label} to pass" >&2
    sed -n '1,80p' "${out}" >&2
    exit 1
  fi
  assert_contains "prepush-proof-gate: PASS" "${out}"
  local needle
  for needle in "$@"; do
    assert_contains "${needle}" "${out}"
  done
}

# Helper for single-file modified equivalence RED/GREEN assertions.
assert_mod_equiv() {
  local expect="$1" label="$2" rel="$3" old_body="$4" new_body="$5" link_ts="${6:-0}"
  local slug="${label//[^a-zA-Z0-9_-]/_}"
  local dir="${tmp_root}/eq-${slug}" out="${tmp_root}/eq-${slug}.out"
  init_fixture_repo "${dir}"
  mkdir -p "${dir}/$(dirname "${rel}")"
  printf '%s\n' "${old_body}" >"${dir}/${rel}"
  git_in "${dir}" add "${rel}"
  git_in "${dir}" commit -q -m "base ${label}"
  git_in "${dir}" update-ref refs/remotes/origin/main HEAD
  if [[ "${link_ts}" -eq 1 && -n "${EQ_TS_MOD_DIR}" ]]; then
    mkdir -p "${dir}/node_modules"
    ln -s "${EQ_TS_MOD_DIR}" "${dir}/node_modules/typescript"
  fi
  printf '%s\n' "${new_body}" >"${dir}/${rel}"
  commit_all "${dir}" "mod ${label}"
  if [[ "${expect}" == "pass" ]]; then
    expect_pass "${dir}" "${out}" "${label}"
  else
    expect_fail "${dir}" "${out}" "${label}" "[FAIL] focused-tests" "${rel}"
  fi
}

test_equiv_root_js_config() {
  local dir="${tmp_root}/root-js-alone" out="${tmp_root}/root-js-alone.out"
  init_fixture_repo "${dir}"
  printf 'export default [];\n' >"${dir}/eslint.config.js"
  commit_all "${dir}" "eslint config alone"
  expect_fail "${dir}" "${out}" "eslint.config.js alone" "[FAIL] focused-tests" "eslint.config.js"

  dir="${tmp_root}/root-js-fixture" out="${tmp_root}/root-js-fixture.out"
  init_fixture_repo "${dir}"
  mkdir -p "${dir}/tests/lint-fixture"
  printf 'export default [];\n' >"${dir}/eslint.config.js"
  printf 'export const clean = 1;\n' >"${dir}/tests/lint-fixture/clean.ts"
  commit_all "${dir}" "eslint config with fixture only"
  expect_fail "${dir}" "${out}" "eslint.config.js with fixture only" "[FAIL] focused-tests" "eslint.config.js"

  dir="${tmp_root}/root-js-badname" out="${tmp_root}/root-js-badname.out"
  init_fixture_repo "${dir}"
  printf 'export default [];\n' >"${dir}/eslint.config.js"
  printf '#!/usr/bin/env bash\nexit 0\n' >"${dir}/scripts/test-eslint.sh"
  commit_all "${dir}" "eslint config with non-matching test script"
  expect_fail "${dir}" "${out}" "eslint.config.js with test-eslint.sh" "[FAIL] focused-tests" "eslint.config.js"

  dir="${tmp_root}/root-js-pass" out="${tmp_root}/root-js-pass.out"
  init_fixture_repo "${dir}"
  printf 'export default [];\n' >"${dir}/eslint.config.js"
  printf '#!/usr/bin/env bash\nexit 0\n' >"${dir}/scripts/test-eslint-config.sh"
  commit_all "${dir}" "eslint config with scripts/test-eslint-config.sh"
  expect_pass "${dir}" "${out}" "eslint.config.js with scripts/test-eslint-config.sh"
}

test_equiv_js_test_support_dir() {
  local dir="${tmp_root}/js-test-dir" out="${tmp_root}/js-test-dir.out"
  init_fixture_repo "${dir}"
  mkdir -p "${dir}/apps/console/src/test"
  printf 'export const helper = 1;\n' >"${dir}/apps/console/src/test/helper.ts"
  commit_all "${dir}" "js test support helper"
  expect_pass "${dir}" "${out}" "apps/console/src/test/helper.ts"

  dir="${tmp_root}/js-test-no-cover" out="${tmp_root}/js-test-no-cover.out"
  init_fixture_repo "${dir}"
  mkdir -p "${dir}/apps/console/src/test" "${dir}/apps/console/src/api"
  printf 'export const helper = 1;\n' >"${dir}/apps/console/src/test/helper.ts"
  printf 'export const prod = 1;\n' >"${dir}/apps/console/src/api/prod.ts"
  commit_all "${dir}" "src/test does not cover src/api"
  expect_fail "${dir}" "${out}" "src/test does not cover src/api" "[FAIL] focused-tests" "apps/console/src/api/prod.ts"

  dir="${tmp_root}/go-test-dir-fail" out="${tmp_root}/go-test-dir-fail.out"
  init_fixture_repo "${dir}"
  mkdir -p "${dir}/go/internal/foo/test"
  printf 'package test\nfunc Prod() int { return 1 }\n' >"${dir}/go/internal/foo/test/prod.go"
  commit_all "${dir}" "go under test/ still requires test"
  expect_fail "${dir}" "${out}" "go under test/ fails" "[FAIL] focused-tests" "go/internal/foo/test/prod.go"

  dir="${tmp_root}/py-test-dir-fail" out="${tmp_root}/py-test-dir-fail.out"
  init_fixture_repo "${dir}"
  mkdir -p "${dir}/test"
  printf 'def prod(): return 1\n' >"${dir}/test/helper.py"
  commit_all "${dir}" "py under test/ still requires test"
  expect_fail "${dir}" "${out}" "py under test/ fails" "[FAIL] focused-tests" "test/helper.py"
}

test_equiv_lockstep_manifest() {
  local dir="${tmp_root}/lockstep-alone" out="${tmp_root}/lockstep-alone.out"
  init_fixture_repo "${dir}"
  mkdir -p "${dir}/go/internal/cigates"
  printf 'package cigates\nvar lockstepDocsPaths = []string{"a"}\n' >"${dir}/go/internal/cigates/lockstep_manifest_generated.go"
  commit_all "${dir}" "hand-edit lockstep generated go alone"
  expect_fail "${dir}" "${out}" "lockstep_manifest_generated.go alone" "[FAIL] focused-tests" "lockstep_manifest_generated.go"

  dir="${tmp_root}/lockstep-paired" out="${tmp_root}/lockstep-paired.out"
  init_fixture_repo "${dir}"
  mkdir -p "${dir}/go/internal/cigates" "${dir}/specs"
  printf 'package cigates\nvar lockstepDocsPaths = []string{"a"}\n' >"${dir}/go/internal/cigates/lockstep_manifest_generated.go"
  printf 'a\n' >"${dir}/specs/ci-docs-lockstep-paths.txt"
  commit_all "${dir}" "paired lockstep manifest"
  expect_pass "${dir}" "${out}" "paired lockstep_manifest_generated.go"

  dir="${tmp_root}/lockstep-gen-untested" out="${tmp_root}/lockstep-gen-untested.out"
  init_fixture_repo "${dir}"
  mkdir -p "${dir}/go/internal/cigates" "${dir}/specs"
  printf 'package cigates\nvar lockstepDocsPaths = []string{"a"}\n' >"${dir}/go/internal/cigates/lockstep_manifest_generated.go"
  printf 'a\n' >"${dir}/specs/ci-docs-lockstep-paths.txt"
  printf '#!/usr/bin/env bash\nexit 0\n' >"${dir}/scripts/generate-ci-lockstep.sh"
  commit_all "${dir}" "untested generate-ci-lockstep.sh"
  expect_fail "${dir}" "${out}" "untested generate-ci-lockstep.sh" "[FAIL] focused-tests" "scripts/generate-ci-lockstep.sh"
}

test_equiv_go_cases() {
  local go_base
  go_base=$(printf '%s\n' \
    '//go:build linux' \
    'package query' \
    '// Doc prose old.' \
    'func F(p string) int {' \
    '	_ = p // #nosec G304 -- op //nolint:gosec' \
    '	//nolint:ineffassign' \
    '	x := "lit"' \
    '	_ = x //nolint:errcheck' \
    '	return 1' \
    '}')
  local go_doc_ok
  go_doc_ok=$(printf '%s\n' \
    '//go:build linux' \
    'package query' \
    '// Doc prose updated (issue #999).' \
    'func F(p string) int {' \
    '	_ = p // #nosec G304 -- op //nolint:gosec // operator path' \
    '	//nolint:ineffassign // drop ref' \
    '	x := "lit"' \
    '	_ = x //nolint:errcheck // intentional' \
    '	return 1' \
    '}')
  assert_mod_equiv pass "go-comments-and-nolint-explain" "go/internal/query/c.go" "${go_base}" "${go_doc_ok}"
  assert_mod_equiv fail "go-add-nolint" "go/internal/query/c.go" \
    $'package query\nfunc F() { _ = 1 }' $'package query\nfunc F() { _ = 1 //nolint:errcheck\n}'
  assert_mod_equiv fail "go-change-nolint-list" "go/internal/query/c.go" \
    $'package query\nfunc F() { _ = 1 //nolint:errcheck\n}' $'package query\nfunc F() { _ = 1 //nolint:gosec\n}'
  assert_mod_equiv fail "go-remove-build-tag" "go/internal/query/c.go" \
    $'//go:build linux\npackage query\nfunc F() {}' $'package query\nfunc F() {}'
  assert_mod_equiv fail "go-add-nosec" "go/internal/query/c.go" \
    $'package query\nfunc F() { _ = 1 }' $'package query\nfunc F() { _ = 1 // #nosec G304\n}'
  assert_mod_equiv fail "go-asi-return" "go/internal/query/c.go" \
    $'package query\nfunc F() int {\nreturn\n1\n}' $'package query\nfunc F() int {\nreturn 1\n}'
  assert_mod_equiv fail "go-string-literal" "go/internal/query/c.go" \
    $'package query\nvar S = "old"' $'package query\nvar S = "new"'
  assert_mod_equiv fail "go-unterminated-str" "go/internal/query/c.go" \
    $'package query\nvar S = "ok"' $'package query\nvar S = "bad'

  # Added or Renamed .go files must NEVER be exempted via equivalence.
  local dir="${tmp_root}/go-added-only" out="${tmp_root}/go-added-only.out"
  init_fixture_repo "${dir}"
  printf 'package query\n// only comment\n' >"${dir}/go/internal/query/newfile.go"
  commit_all "${dir}" "added go file"
  expect_fail "${dir}" "${out}" "added go file" "[FAIL] focused-tests" "go/internal/query/newfile.go"

  dir="${tmp_root}/go-renamed" out="${tmp_root}/go-renamed.out"
  init_fixture_repo "${dir}"
  printf 'package query\nfunc Keep() int { return 1 }\n' >"${dir}/go/internal/query/a.go"
  git_in "${dir}" add go/internal/query/a.go
  git_in "${dir}" commit -q -m "base rename"
  git_in "${dir}" update-ref refs/remotes/origin/main HEAD
  git_in "${dir}" mv go/internal/query/a.go go/internal/query/b.go
  commit_all "${dir}" "rename go file"
  expect_fail "${dir}" "${out}" "renamed go file" "[FAIL] focused-tests" "go/internal/query/b.go"
}

test_equiv_python_cases() {
  assert_mod_equiv pass "py-format-only" "scripts/mod.py" \
    $'# old\ndef f(x):\n    return (x + 1)\n' $'# new\ndef f( x ):\n    return x + 1\n'
  assert_mod_equiv fail "py-behavior" "scripts/mod.py" \
    $'def f():\n    return 1\n' $'def f():\n    return 2\n'
  assert_mod_equiv fail "py-syntax-error" "scripts/mod.py" \
    $'def f():\n    return 1\n' $'def f(:\n    return 1\n'
}

run_js_equiv_suite() {
  local mode="$1" link_ts="$2"
  assert_mod_equiv pass "${mode}-prettier-ts" "apps/console/src/mod.ts" \
    $'// note\ntype T = "a" | "b";\nexport const a = {x: 1};\n' \
    $'// edited\ntype T =\n  | "a"\n  | "b";\nexport const a = {\n  x: 1,\n};\n' "${link_ts}"
  assert_mod_equiv pass "${mode}-jsx-space" "apps/console/src/C.tsx" \
    $'export const C = () => <a>x <b>y</b></a>;' \
    $'export const C = () => <a>x{" "}\n  <b>y</b></a>;' "${link_ts}"
  assert_mod_equiv fail "${mode}-jsx-lost-space" "apps/console/src/C.tsx" \
    $'export const C = () => <a>x <b>y</b></a>;' \
    $'export const C = () => <a>x<b>y</b></a>;' "${link_ts}"
  assert_mod_equiv fail "${mode}-precedence" "apps/console/src/mod.ts" \
    'export const v = (a + b) * c;' 'export const v = a + b * c;' "${link_ts}"
  assert_mod_equiv fail "${mode}-asi-return" "apps/console/src/mod.ts" \
    $'export function f() { return\nfoo(); }' 'export function f() { return foo(); }' "${link_ts}"
  assert_mod_equiv fail "${mode}-let-const" "apps/console/src/mod.ts" \
    'export function f() { let x = 1; return x; }' 'export function f() { const x = 1; return x; }' "${link_ts}"
  assert_mod_equiv fail "${mode}-unary" "apps/console/src/mod.ts" \
    'export const f = (x: number) => !x;' 'export const f = (x: number) => +x;' "${link_ts}"
  assert_mod_equiv fail "${mode}-postfix" "apps/console/src/mod.ts" \
    'export function f(y: number) { return y++; }' 'export function f(y: number) { return y--; }' "${link_ts}"
  assert_mod_equiv fail "${mode}-eslint-disable" "apps/console/src/mod.ts" \
    'export const x = 1;' $'// eslint-disable-next-line no-console\nexport const x = 1;' "${link_ts}"
  assert_mod_equiv fail "${mode}-ts-ignore" "apps/console/src/mod.ts" \
    'export const x = 1;' $'// @ts-ignore\nexport const x = 1;' "${link_ts}"
  assert_mod_equiv fail "${mode}-void-block" "apps/console/src/C.tsx" \
    'export const C = () => <B onAsk={(q: string) => nav(q)} />;' \
    'export const C = () => <B onAsk={(q: string) => { void nav(q); }} />;' "${link_ts}"
  assert_mod_equiv fail "${mode}-arrow-obj-vs-block" "apps/console/src/mod.ts" \
    'export const f = () => ({a: 1});' 'export const f = () => {a: 1};' "${link_ts}"
  assert_mod_equiv fail "${mode}-sparse-array" "apps/console/src/mod.ts" \
    'export const a = [1, , 2];' 'export const a = [1, 2];' "${link_ts}"
  assert_mod_equiv fail "${mode}-sparse-trail" "apps/console/src/mod.ts" \
    'export const a = [1, ,];' 'export const a = [1,];' "${link_ts}"
  assert_mod_equiv fail "${mode}-syntax-err" "apps/console/src/mod.ts" \
    'export const x = 1;' 'export const x = ;' "${link_ts}"
  assert_mod_equiv fail "${mode}-import-type" "apps/console/src/mod.ts" \
    'import { Foo } from "./x"; export { Foo };' 'import type { Foo } from "./x"; export { Foo };' "${link_ts}"
}

test_equiv_js_cases() {
  run_js_equiv_suite "tier1" 0
  EQ_TS_MOD_DIR="${ESHU_TEST_TS_DIR:-${repo_root}/node_modules/typescript}"
  if [[ -d "${EQ_TS_MOD_DIR}" ]]; then
    run_js_equiv_suite "tier2" 1
    assert_mod_equiv pass "tier2-jsx-ternary-parens" "apps/console/src/C.tsx" \
      $'export const C = (a: boolean) => (\n  a ? (<b>x</b>) : (<b>y</b>)\n);' \
      'export const C = (a: boolean) => a ? <b>x</b> : <b>y</b>;' 1
    assert_mod_equiv pass "tier2-jsx-text-ts-ignore" "apps/console/src/C.tsx" \
      $'export const C = () => <p>// @ts-ignore\n  hello</p>;' \
      'export const C = () => <p>// @ts-ignore hello</p>;' 1
    assert_mod_equiv fail "tier2-jsx-expr-directive" "apps/console/src/C.tsx" \
      'export const C = () => <div>{1}</div>;' \
      'export const C = () => <div>{/* eslint-disable-next-line */}{1}</div>;' 1
    assert_mod_equiv fail "tier2-for-slots" "apps/console/src/mod.ts" \
      'export function f(x: any) { for (; x; ) {} }' \
      'export function f(x: any) { for (; ; x) {} }' 1
  fi
}

test_equiv_batched_sql_and_timing() {
  local dir="${tmp_root}/batch-sql" out="${tmp_root}/batch-sql.out" i
  init_fixture_repo "${dir}"
  printf 'package postgres\nconst q1 = `WITH multi_removed_cte AS (SELECT 1) SELECT * FROM multi_removed_cte`\n' \
    >"${dir}/go/internal/storage/postgres/m1.go"
  printf 'package postgres\nimport "testing"\nfunc TestRefMulti(t *testing.T) { _ = "multi_removed_cte" }\n' \
    >"${dir}/go/internal/storage/postgres/m1_ref_test.go"
  for i in 2 3 4 5; do
    printf 'package postgres\nfunc H%d() int { return %d }\n' "${i}" "${i}" >"${dir}/go/internal/storage/postgres/h${i}.go"
  done
  git_in "${dir}" add .
  git_in "${dir}" commit -q -m "base multi sql"
  git_in "${dir}" update-ref refs/remotes/origin/main HEAD
  printf 'package postgres\nconst q1 = `SELECT 1`\n' >"${dir}/go/internal/storage/postgres/m1.go"
  for i in 2 3 4 5; do
    printf 'package postgres\n// doc %d\nfunc H%d() int { return %d }\n' "${i}" "${i}" "${i}" >"${dir}/go/internal/storage/postgres/h${i}.go"
  done
  printf 'package postgres\nimport "testing"\nfunc TestTouch(t *testing.T) {}\n' >"${dir}/go/internal/storage/postgres/touch_test.go"
  commit_all "${dir}" "remove multi_removed_cte across multi-file diff"
  expect_fail "${dir}" "${out}" "batched removed-sql-refs" "[FAIL] removed-sql-refs" "multi_removed_cte" "m1_ref_test.go"

  dir="${tmp_root}/batch-go-timing" out="${tmp_root}/batch-go-timing.out"
  init_fixture_repo "${dir}"
  for i in $(seq 1 15); do
    printf 'package query\nfunc G%d() int { return %d }\n' "${i}" "${i}" >"${dir}/go/internal/query/g${i}.go"
  done
  git_in "${dir}" add .
  git_in "${dir}" commit -q -m "base 15 go"
  git_in "${dir}" update-ref refs/remotes/origin/main HEAD
  for i in $(seq 1 15); do
    printf 'package query\n// updated comment %d\nfunc G%d() int { return %d }\n' "${i}" "${i}" "${i}" >"${dir}/go/internal/query/g${i}.go"
  done
  commit_all "${dir}" "15 go comment-only edits"
  local elapsed_ms
  elapsed_ms="$(python3 -c '
import subprocess, sys, time
t0 = time.monotonic()
rc = subprocess.run([sys.argv[1]], cwd=sys.argv[2], stdout=open(sys.argv[3], "w"), stderr=subprocess.STDOUT).returncode
print(int((time.monotonic() - t0) * 1000))
sys.exit(rc)
' "${dir}/scripts/dev/prepush-proof-gate.sh" "${dir}" "${out}")"
  assert_contains "prepush-proof-gate: PASS" "${out}"
  if [[ "${elapsed_ms}" -ge 1000 ]]; then
    echo "test-prepush-proof-gate: 15-file Go equiv exceeded 1000ms (${elapsed_ms}ms)" >&2
    exit 1
  fi
  echo "test-prepush-proof-gate: 15-file Go equiv timing ${elapsed_ms}ms (<1000ms)"
}

run_equiv_test_suite() {
  test_equiv_root_js_config
  test_equiv_js_test_support_dir
  test_equiv_lockstep_manifest
  test_equiv_go_cases
  test_equiv_python_cases
  test_equiv_js_cases
  test_equiv_batched_sql_and_timing
}
