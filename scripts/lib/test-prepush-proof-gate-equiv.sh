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

# Helper for multi-file batched FAIL equivalence checks (max 10 files per batch).
assert_batch_fail() {
  local label="$1" link_ts="$2" slug dir out
  shift 2
  slug="${label//[^a-zA-Z0-9_-]/_}"
  dir="${tmp_root}/batch-${slug}" out="${tmp_root}/batch-${slug}.out"
  init_fixture_repo "${dir}"
  local rels=() item rel old_b new_b
  for item in "$@"; do
    rel="${item%%:::*}"; item="${item#*:::}"
    old_b="${item%%:::*}"; new_b="${item#*:::}"
    mkdir -p "${dir}/$(dirname "${rel}")"
    printf '%s\n' "${old_b}" >"${dir}/${rel}"
    rels+=("${rel}")
  done
  git_in "${dir}" add .
  git_in "${dir}" commit -q -m "base ${label}"
  git_in "${dir}" update-ref refs/remotes/origin/main HEAD
  if [[ "${link_ts}" -eq 1 && -n "${EQ_TS_MOD_DIR}" ]]; then
    mkdir -p "${dir}/node_modules"
    ln -s "${EQ_TS_MOD_DIR}" "${dir}/node_modules/typescript"
  fi
  for item in "$@"; do
    rel="${item%%:::*}"; item="${item#*:::}"
    new_b="${item#*:::}"
    printf '%s\n' "${new_b}" >"${dir}/${rel}"
  done
  commit_all "${dir}" "mod ${label}"
  expect_fail "${dir}" "${out}" "${label}" "[FAIL] focused-tests" "${rels[@]}"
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

  dir="${tmp_root}/lockstep-deleted-manifest" out="${tmp_root}/lockstep-deleted-manifest.out"
  init_fixture_repo "${dir}"
  mkdir -p "${dir}/go/internal/cigates" "${dir}/specs"
  printf 'package cigates\nvar lockstepDocsPaths = []string{"a"}\n' >"${dir}/go/internal/cigates/lockstep_manifest_generated.go"
  printf 'a\n' >"${dir}/specs/ci-docs-lockstep-paths.txt"
  git_in "${dir}" add go/internal/cigates/lockstep_manifest_generated.go specs/ci-docs-lockstep-paths.txt
  git_in "${dir}" commit -q -m "base lockstep"
  git_in "${dir}" update-ref refs/remotes/origin/main HEAD
  git_in "${dir}" rm -q specs/ci-docs-lockstep-paths.txt
  printf 'package cigates\nvar lockstepDocsPaths = []string{"b"}\n' >"${dir}/go/internal/cigates/lockstep_manifest_generated.go"
  commit_all "${dir}" "delete lockstep manifest while editing generated go"
  expect_fail "${dir}" "${out}" "deleted lockstep manifest does not exempt generated go" \
    "[FAIL] focused-tests" "go/internal/cigates/lockstep_manifest_generated.go"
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
  assert_mod_equiv pass "go-nolint-space-list-explain" "go/internal/query/c.go" \
    $'package query\nfunc F() {\n\t_ = 1 //nolint: errcheck, gosec\n\t_ = 2 //nolint:gosec -- legacy reason\n}' \
    $'package query\nfunc F() {\n\t_ = 1 //nolint: errcheck, gosec // new reason\n\t_ = 2 //nolint:gosec // new reason\n}'
  assert_batch_fail "go-f1-nolint-nosec-bypasses" 0 \
    $'go/internal/query/f1_space_nolint.go:::package query\nfunc F1() { _ = 1 }:::package query\n// nolint:errcheck\nfunc F1() { _ = 1 }' \
    $'go/internal/query/f1_colon_space_all.go:::package query\nfunc F2() { _ = 1 //nolint: errcheck\n}:::package query\nfunc F2() { _ = 1 //nolint: all\n}' \
    $'go/internal/query/f1_comma_space_all.go:::package query\nfunc F3() { _ = 1 //nolint:errcheck, gosec\n}:::package query\nfunc F3() { _ = 1 //nolint:errcheck, all\n}' \
    $'go/internal/query/f1_nosec_mixed.go:::package query\nfunc F4() { _ = 1 // #nosec G304 G101,G204\n}:::package query\nfunc F4() { _ = 1 // #nosec G304 G101,G999\n}' \
    $'go/internal/query/f1_ambig_tail.go:::package query\nfunc F5() { _ = 1 //nolint:errcheck\n}:::package query\nfunc F5() { _ = 1 //nolint:errcheck unknown\n}'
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
  assert_batch_fail "${mode}-f2-asi-ctx" "${link_ts}" \
    $'apps/console/src/f2_async_fn.ts:::async\nfunction f() {}:::async function f() {}' \
    $'apps/console/src/f2_async_arrow.ts:::export const f = async\n(x: any) => x;:::export const f = async (x: any) => x;' \
    $'apps/console/src/f2_type_postfix.ts:::let type = 1, x = 1; type\n++x;:::let type = 1, x = 1; type++\nx;' \
    $'apps/console/src/f2_as_nl.ts:::export const v = y\nas (T);:::export const v = y as (T);' \
    $'apps/console/src/f2_satisfies_nl.ts:::export const v = y\nsatisfies (T);:::export const v = y satisfies (T);' \
    $'apps/console/src/f2_type_nl.ts:::type\nFoo = 1;:::type Foo = 1;' \
    $'apps/console/src/f2_abstract_nl.ts:::abstract\nclass C {}:::abstract class C {}' \
    $'apps/console/src/f2_declare_nl.ts:::declare\nvar x: number;:::declare var x: number;'
  assert_batch_fail "${mode}-f2-jsx-comma-type" "${link_ts}" \
    'apps/console/src/f2_jsx_raw.tsx:::export const C = () => <p title="a\nb" />;:::export const C = () => <p title={"a\nb"} />;' \
    'apps/console/src/f2_jsx_bs_q.tsx:::export const C = () => <p title="a\" />;:::export const C = () => <p title="a\\" />;' \
    'apps/console/src/f2_rest_comma.ts:::export function f(...a: number[]) {}:::export function f(...a: number[],) {}' \
    'apps/console/src/f2_catch_comma.ts:::export function f() { try {} catch (e) {} }:::export function f() { try {} catch (e,) {} }' \
    $'apps/console/src/f2_type_nl_pipe.ts:::type T = { a: number }\ny = 1;:::type T = { a: number }\ny = | 1;'
  assert_batch_fail "${mode}-f3-pragmas" "${link_ts}" \
    $'apps/console/src/f3_eslint_cfg.ts:::export const x = 1;:::/* eslint no-undef: "off" */\nexport const x = 1;' \
    $'apps/console/src/f3_global.ts:::export const x = 1;:::/* global foo */\nexport const x = 1;' \
    $'apps/console/src/f3_vitest.ts:::export const x = 1;:::/* @vitest-environment jsdom */\nexport const x = 1;' \
    $'apps/console/src/f3_jsx_src.tsx:::export const x = 1;:::/** @jsxImportSource preact */\nexport const x = 1;' \
    $'apps/console/src/f3_node_cov.ts:::export const x = 1;:::/* node:coverage disable */\nexport const x = 1;'
  assert_batch_fail "${mode}-f4-optchain-module" "${link_ts}" \
    'apps/console/src/f4_opt_prop.ts:::export const v = (a?.b).c;:::export const v = a?.b.c;' \
    'apps/console/src/f4_opt_call.ts:::export const v = (a?.b)();:::export const v = a?.b();' \
    'apps/console/src/f4_opt_elem.ts:::export const v = (a?.b)[0];:::export const v = a?.b[0];' \
    'apps/console/src/f4_opt_tpl.ts:::export const v = (a?.b)`x`;:::export const v = a?.b`x`;' \
    'apps/console/src/f4_decl_global.ts:::declare global { interface W { x: number } }:::declare module global { interface W { x: number } }' \
    'apps/console/src/f4_namespace.ts:::namespace A { export const x = 1; }:::module A { export const x = 1; }'
  assert_batch_fail "${mode}-r1-ctx-comma" "${link_ts}" \
    $'apps/console/src/r1_using_nl.ts:::using\nx = f();:::using x = f();' \
    $'apps/console/src/r1_readonly_nl.ts:::export class C { readonly\nx = 1; }:::export class C { readonly x = 1; }' \
    $'apps/console/src/r1_override_nl.ts:::export class C extends B { override\nf() {} }:::export class C extends B { override f() {} }' \
    $'apps/console/src/r1_accessor_nl.ts:::export class C { accessor\nx = 1; }:::export class C { accessor x = 1; }' \
    $'apps/console/src/r1_public_nl.ts:::export class C { public\nx = 1; }:::export class C { public x = 1; }' \
    'apps/console/src/r1_ternary_comma.ts:::const x = c ? (a) : b;:::const x = c ? (a,) : b;' \
    $'apps/console/src/r1_stmt_asi_let.ts:::let a = 1\nlet b = a;:::let a = 1 let b = a;' \
    $'apps/console/src/r1_stmt_asi_const.ts:::const a = 1\nconst b = 2;:::const a = 1 const b = 2;'
}

test_equiv_js_cases() {
  export PREPUSH_PROOF_GATE_TIER2_RAN=0
  run_js_equiv_suite "tier1" 0
  assert_mod_equiv fail "tier1-jsx-attr-quote-raw" "apps/console/src/f2_jsx_q.tsx" \
    'export const C = () => <p title="a\nb" />;' "export const C = () => <p title='a\nb' />;" 0
  EQ_TS_MOD_DIR="${ESHU_TEST_TS_DIR:-${repo_root}/node_modules/typescript}"
  if [[ ! -d "${EQ_TS_MOD_DIR}" ]]; then
    if [[ "${ESHU_REQUIRE_TS_TIER2:-0}" == "1" ]]; then
      echo "test-prepush-proof-gate: Tier 2 required (ESHU_REQUIRE_TS_TIER2=1) but typescript module not found at ${EQ_TS_MOD_DIR}" >&2
      exit 1
    fi
    return 0
  fi
  run_js_equiv_suite "tier2" 1
  assert_mod_equiv pass "tier2-jsx-ternary-parens" "apps/console/src/C.tsx" \
    $'export const C = (a: boolean) => (\n  a ? (<b>x</b>) : (<b>y</b>)\n);' \
    'export const C = (a: boolean) => a ? <b>x</b> : <b>y</b>;' 1
  assert_mod_equiv pass "tier2-jsx-ternary-optchain-prop" "apps/console/src/C.tsx" \
    $'export const C = (a: boolean, x: any) => (\n  a ? (<B p={x?.y} />) : null\n);' \
    'export const C = (a: boolean, x: any) => a ? <B p={x?.y} /> : null;' 1
  assert_mod_equiv pass "tier2-jsx-text-ts-ignore" "apps/console/src/C.tsx" \
    $'export const C = () => <p>// @ts-ignore\n  hello</p>;' \
    'export const C = () => <p>// @ts-ignore hello</p>;' 1
  assert_mod_equiv fail "tier2-jsx-expr-directive" "apps/console/src/C.tsx" \
    'export const C = () => <div>{1}</div>;' \
    'export const C = () => <div>{/* eslint-disable-next-line */}{1}</div>;' 1
  assert_mod_equiv fail "tier2-for-slots" "apps/console/src/mod.ts" \
    'export function f(x: any) { for (; x; ) {} }' \
    'export function f(x: any) { for (; ; x) {} }' 1

  # F7: missing node binary fails closed cleanly with zero Python traceback.
  local dir="${tmp_root}/tier2-missing-node" out="${tmp_root}/tier2-missing-node.out" no_node="${tmp_root}/no-node-bin" cmd rc
  init_fixture_repo "${dir}"
  printf 'export const v = (a: boolean) => (a ? (1) : 2);\n' >"${dir}/apps/console/src/m.ts"
  git_in "${dir}" add apps/console/src/m.ts
  git_in "${dir}" commit -q -m "base no-node"
  git_in "${dir}" update-ref refs/remotes/origin/main HEAD
  mkdir -p "${dir}/node_modules" "${no_node}"
  ln -s "${EQ_TS_MOD_DIR}" "${dir}/node_modules/typescript"
  printf 'export const v = (a: boolean) => (a ? 1 : 2);\n' >"${dir}/apps/console/src/m.ts"
  commit_all "${dir}" "parens without node binary"
  for cmd in python3 git bash env dirname; do
    ln -sf "$(command -v "${cmd}")" "${no_node}/${cmd}"
  done
  rc=0
  (cd "${dir}" && PATH="${no_node}" env -u GIT_DIR -u GIT_WORK_TREE -u GIT_INDEX_FILE -u GIT_COMMON_DIR \
    bash scripts/dev/prepush-proof-gate.sh) >"${out}" 2>&1 || rc=$?
  if [[ "${rc}" -eq 0 ]] || rg -q "Traceback" "${out}"; then
    echo "test-prepush-proof-gate: expected clean fail-closed without Traceback when node is absent (rc=${rc})" >&2
    sed -n '1,80p' "${out}" >&2
    exit 1
  fi
  assert_contains "[FAIL] focused-tests" "${out}"
  assert_contains "apps/console/src/m.ts" "${out}"
  export PREPUSH_PROOF_GATE_TIER2_RAN=1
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

  dir="${tmp_root}/sql-noprefix-space" out="${tmp_root}/sql-noprefix-space.out"
  init_fixture_repo "${dir}"
  git_in "${dir}" config diff.noprefix true
  printf 'WITH spaced_removed_cte AS (SELECT 1) SELECT * FROM spaced_removed_cte;\n' \
    >"${dir}/go/internal/storage/postgres/my query.sql"
  printf 'package postgres\nimport "testing"\nfunc TestSpaceCTE(t *testing.T) { _ = "spaced_removed_cte" }\n' \
    >"${dir}/go/internal/storage/postgres/space_ref_test.go"
  git_in "${dir}" add .
  git_in "${dir}" commit -q -m "base noprefix space sql"
  git_in "${dir}" update-ref refs/remotes/origin/main HEAD
  printf 'SELECT 1;\n' >"${dir}/go/internal/storage/postgres/my query.sql"
  printf 'package postgres\nimport "testing"\nfunc TestTouchSpace(t *testing.T) {}\n' \
    >"${dir}/go/internal/storage/postgres/touch_space_test.go"
  commit_all "${dir}" "remove spaced_removed_cte with diff.noprefix true"
  expect_fail "${dir}" "${out}" "removed-sql-refs with diff.noprefix true and space path" \
    "[FAIL] removed-sql-refs" "spaced_removed_cte" "space_ref_test.go"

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
