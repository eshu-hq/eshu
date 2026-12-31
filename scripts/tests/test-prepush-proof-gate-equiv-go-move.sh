#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
#
# Go package-move equivalence cases (vacated-import rewrite and doc-only
# namespace), split out of test-prepush-proof-gate-equiv.sh for the
# scripts file cap. Sourced by scripts/tests/test-prepush-proof-gate.sh after
# the equiv helpers; run_equiv_test_suite calls these functions.

test_equiv_go_vacated_import_rewrite() {
  local dir out
  # 1. Pure import-path rewrite of vacated internal pkg -> moved destination passes.
  dir="${tmp_root}/go-vacated-pass" out="${tmp_root}/go-vacated-pass.out"
  init_fixture_repo "${dir}"
  mkdir -p "${dir}/go/internal/oldpkg" "${dir}/go/internal/caller"
  printf 'package oldpkg\nfunc Val() int { return 1 }\n' >"${dir}/go/internal/oldpkg/val.go"
  printf 'package caller\nimport "github.com/eshu-hq/eshu/go/internal/oldpkg"\nfunc F() int { return oldpkg.Val() }\n' >"${dir}/go/internal/caller/use.go"
  git_in "${dir}" add . && git_in "${dir}" commit -q -m "base" && git_in "${dir}" update-ref refs/remotes/origin/main HEAD
  mkdir -p "${dir}/go/internal/contract/newpkg"
  git_in "${dir}" mv "go/internal/oldpkg/val.go" "go/internal/contract/newpkg/val.go"
  printf 'package newpkg\nfunc Val() int { return 1 }\n' >"${dir}/go/internal/contract/newpkg/val.go"
  printf 'package newpkg\nimport "testing"\nfunc TestVal(t *testing.T) {}\n' >"${dir}/go/internal/contract/newpkg/val_test.go"
  printf 'package caller\nimport oldpkg "github.com/eshu-hq/eshu/go/internal/contract/newpkg"\nfunc F() int { return oldpkg.Val() }\n' >"${dir}/go/internal/caller/use.go"
  commit_all "${dir}" "move oldpkg"
  expect_pass "${dir}" "${out}" "go vacated import rewrite"

  # 2. Swapping live pkg (not vacated) MUST fail closed.
  dir="${tmp_root}/go-live-swap-fail" out="${tmp_root}/go-live-swap-fail.out"
  init_fixture_repo "${dir}"
  mkdir -p "${dir}/go/internal/oldpkg" "${dir}/go/internal/otherpkg" "${dir}/go/internal/caller"
  printf 'package oldpkg\nfunc Val() int { return 1 }\n' >"${dir}/go/internal/oldpkg/val.go"
  printf 'package otherpkg\nfunc Val() int { return 2 }\n' >"${dir}/go/internal/otherpkg/val.go"
  printf 'package caller\nimport "github.com/eshu-hq/eshu/go/internal/oldpkg"\nfunc F() int { return oldpkg.Val() }\n' >"${dir}/go/internal/caller/use.go"
  git_in "${dir}" add . && git_in "${dir}" commit -q -m "base" && git_in "${dir}" update-ref refs/remotes/origin/main HEAD
  printf 'package caller\nimport oldpkg "github.com/eshu-hq/eshu/go/internal/otherpkg"\nfunc F() int { return oldpkg.Val() }\n' >"${dir}/go/internal/caller/use.go"
  commit_all "${dir}" "swap live import"
  expect_fail "${dir}" "${out}" "go live import swap" "[FAIL] focused-tests" "go/internal/caller/use.go"

  # 3. Vacated pkg swapped to untouched pre-existing pkg OR external pkg MUST fail closed.
  dir="${tmp_root}/go-vacated-untouched-fail" out="${tmp_root}/go-vacated-untouched-fail.out"
  init_fixture_repo "${dir}"
  mkdir -p "${dir}/go/internal/oldpkg" "${dir}/go/internal/otherpkg" "${dir}/go/internal/caller"
  printf 'package oldpkg\nfunc Val() int { return 1 }\n' >"${dir}/go/internal/oldpkg/val.go"
  printf 'package otherpkg\nfunc Val() int { return 2 }\n' >"${dir}/go/internal/otherpkg/val.go"
  printf 'package caller\nimport "github.com/eshu-hq/eshu/go/internal/oldpkg"\nfunc F() int { return oldpkg.Val() }\n' >"${dir}/go/internal/caller/use.go"
  git_in "${dir}" add . && git_in "${dir}" commit -q -m "base" && git_in "${dir}" update-ref refs/remotes/origin/main HEAD
  git_in "${dir}" rm -q "go/internal/oldpkg/val.go"
  printf 'package caller\nimport oldpkg "github.com/eshu-hq/eshu/go/internal/otherpkg"\nfunc F() int { return oldpkg.Val() }\n' >"${dir}/go/internal/caller/use.go"
  commit_all "${dir}" "vacate oldpkg and repoint to untouched otherpkg"
  expect_fail "${dir}" "${out}" "go vacated to untouched otherpkg" "[FAIL] focused-tests" "go/internal/caller/use.go"

  dir="${tmp_root}/go-vacated-external-fail" out="${tmp_root}/go-vacated-external-fail.out"
  init_fixture_repo "${dir}" && mkdir -p "${dir}/go/internal/oldpkg" "${dir}/go/internal/caller"
  printf 'package oldpkg\nfunc Val() int { return 1 }\n' >"${dir}/go/internal/oldpkg/val.go"
  printf 'package caller\nimport "github.com/eshu-hq/eshu/go/internal/oldpkg"\nfunc F() int { return oldpkg.Val() }\n' >"${dir}/go/internal/caller/use.go"
  git_in "${dir}" add . && git_in "${dir}" commit -q -m "base" && git_in "${dir}" update-ref refs/remotes/origin/main HEAD
  git_in "${dir}" rm -q "go/internal/oldpkg/val.go"
  printf 'package caller\nimport oldpkg "example.com/evil/other"\nfunc F() int { return oldpkg.Val() }\n' >"${dir}/go/internal/caller/use.go"
  commit_all "${dir}" "vacate oldpkg and repoint to external"
  expect_fail "${dir}" "${out}" "go vacated to external pkg" "[FAIL] focused-tests" "go/internal/caller/use.go"

  dir="${tmp_root}/go-vacated-sdk-mismatch-fail" out="${tmp_root}/go-vacated-sdk-mismatch-fail.out"
  init_fixture_repo "${dir}" && mkdir -p "${dir}/go/internal/oldpkg" "${dir}/go/internal/caller"
  printf 'package oldpkg\nfunc Val() int { return 1 }\n' >"${dir}/go/internal/oldpkg/val.go"
  printf 'package caller\nimport "github.com/eshu-hq/eshu/go/internal/oldpkg"\nfunc F() int { return oldpkg.Val() }\n' >"${dir}/go/internal/caller/use.go"
  git_in "${dir}" add . && git_in "${dir}" commit -q -m "base" && git_in "${dir}" update-ref refs/remotes/origin/main HEAD
  git_in "${dir}" rm -q "go/internal/oldpkg/val.go"
  printf 'package caller\nimport oldpkg "github.com/eshu-hq/eshu-sdk/runtimecontract/otherpkg"\nfunc F() int { return oldpkg.Val() }\n' >"${dir}/go/internal/caller/use.go"
  commit_all "${dir}" "vacate oldpkg and repoint to mismatched sdk pkg"
  expect_fail "${dir}" "${out}" "go vacated to mismatched sdk pkg" "[FAIL] focused-tests" "go/internal/caller/use.go"

  # 4. Vacated rewrite + body edit OR blank side-effect import MUST fail closed.
  dir="${tmp_root}/go-vacated-body-fail" out="${tmp_root}/go-vacated-body-fail.out"
  init_fixture_repo "${dir}"
  mkdir -p "${dir}/go/internal/oldpkg" "${dir}/go/internal/caller"
  printf 'package oldpkg\nfunc Val() int { return 1 }\n' >"${dir}/go/internal/oldpkg/val.go"
  printf 'package caller\nimport "github.com/eshu-hq/eshu/go/internal/oldpkg"\nfunc F() int { return oldpkg.Val() }\n' >"${dir}/go/internal/caller/use.go"
  git_in "${dir}" add . && git_in "${dir}" commit -q -m "base" && git_in "${dir}" update-ref refs/remotes/origin/main HEAD
  mkdir -p "${dir}/go/internal/contract/newpkg"
  git_in "${dir}" mv "go/internal/oldpkg/val.go" "go/internal/contract/newpkg/val.go"
  printf 'package newpkg\nfunc Val() int { return 1 }\n' >"${dir}/go/internal/contract/newpkg/val.go"
  printf 'package newpkg\nimport "testing"\nfunc TestVal(t *testing.T) {}\n' >"${dir}/go/internal/contract/newpkg/val_test.go"
  printf 'package caller\nimport oldpkg "github.com/eshu-hq/eshu/go/internal/contract/newpkg"\nfunc F() int { return oldpkg.Val() + 1 }\n' >"${dir}/go/internal/caller/use.go"
  commit_all "${dir}" "move oldpkg and edit body"
  expect_fail "${dir}" "${out}" "go vacated import with body edit" "[FAIL] focused-tests" "go/internal/caller/use.go"

  dir="${tmp_root}/go-vacated-blank-fail" out="${tmp_root}/go-vacated-blank-fail.out"
  init_fixture_repo "${dir}"
  mkdir -p "${dir}/go/internal/oldpkg" "${dir}/go/internal/caller"
  printf 'package oldpkg\nfunc init() {}\n' >"${dir}/go/internal/oldpkg/val.go"
  printf 'package caller\nimport _ "github.com/eshu-hq/eshu/go/internal/oldpkg"\nfunc F() int { return 1 }\n' >"${dir}/go/internal/caller/use.go"
  git_in "${dir}" add . && git_in "${dir}" commit -q -m "base" && git_in "${dir}" update-ref refs/remotes/origin/main HEAD
  mkdir -p "${dir}/go/internal/contract/newpkg"
  git_in "${dir}" mv "go/internal/oldpkg/val.go" "go/internal/contract/newpkg/val.go"
  printf 'package newpkg\nfunc init() {}\n' >"${dir}/go/internal/contract/newpkg/val.go"
  printf 'package newpkg\nimport "testing"\nfunc TestVal(t *testing.T) {}\n' >"${dir}/go/internal/contract/newpkg/val_test.go"
  printf 'package caller\nimport _ "github.com/eshu-hq/eshu/go/internal/contract/newpkg"\nfunc F() int { return 1 }\n' >"${dir}/go/internal/caller/use.go"
  commit_all "${dir}" "move blank import"
  expect_fail "${dir}" "${out}" "go vacated blank import" "[FAIL] focused-tests" "go/internal/caller/use.go"

  # 5. Renamed selector head: single rename, mixed identity+rename, and simultaneous swap PASS.
  dir="${tmp_root}/go-sel-rename-pass" out="${tmp_root}/go-sel-rename-pass.out"
  init_fixture_repo "${dir}"
  mkdir -p "${dir}/go/internal/oldpkg" "${dir}/go/internal/caller"
  printf 'package oldpkg\nfunc Val() int { return 1 }\n' >"${dir}/go/internal/oldpkg/val.go"
  printf 'package caller\nimport "github.com/eshu-hq/eshu/go/internal/oldpkg"\nfunc F() int { return oldpkg.Val() }\n' >"${dir}/go/internal/caller/use.go"
  git_in "${dir}" add . && git_in "${dir}" commit -q -m "base" && git_in "${dir}" update-ref refs/remotes/origin/main HEAD
  mkdir -p "${dir}/go/internal/fam/newpkg"
  git_in "${dir}" mv "go/internal/oldpkg/val.go" "go/internal/fam/newpkg/val.go"
  printf 'package newpkg\nfunc Val() int { return 1 }\n' >"${dir}/go/internal/fam/newpkg/val.go"
  printf 'package newpkg\nimport "testing"\nfunc TestVal(t *testing.T) {}\n' >"${dir}/go/internal/fam/newpkg/val_test.go"
  printf 'package caller\nimport "github.com/eshu-hq/eshu/go/internal/fam/newpkg"\nfunc F() int { return newpkg.Val() }\n' >"${dir}/go/internal/caller/use.go"
  commit_all "${dir}" "rename selector"
  expect_pass "${dir}" "${out}" "go vacated selector rename"

  dir="${tmp_root}/go-sel-mixed-pass" out="${tmp_root}/go-sel-mixed-pass.out"
  init_fixture_repo "${dir}"
  mkdir -p "${dir}/go/internal/old1" "${dir}/go/internal/old2" "${dir}/go/internal/caller"
  printf 'package old1\nfunc A() int { return 1 }\n' >"${dir}/go/internal/old1/a.go"
  printf 'package old2\nfunc B() int { return 2 }\n' >"${dir}/go/internal/old2/b.go"
  printf 'package caller\nimport (\n\t"github.com/eshu-hq/eshu/go/internal/old1"\n\t"github.com/eshu-hq/eshu/go/internal/old2"\n)\nfunc F() int { return old1.A() + old2.B() }\n' >"${dir}/go/internal/caller/use.go"
  git_in "${dir}" add . && git_in "${dir}" commit -q -m "base" && git_in "${dir}" update-ref refs/remotes/origin/main HEAD
  mkdir -p "${dir}/go/internal/fam/new1" "${dir}/go/internal/fam/new2"
  git_in "${dir}" mv "go/internal/old1/a.go" "go/internal/fam/new1/a.go"
  git_in "${dir}" mv "go/internal/old2/b.go" "go/internal/fam/new2/b.go"
  printf 'package new1\nfunc A() int { return 1 }\n' >"${dir}/go/internal/fam/new1/a.go"
  printf 'package new1\nimport "testing"\nfunc TestA(t *testing.T) {}\n' >"${dir}/go/internal/fam/new1/a_test.go"
  printf 'package new2\nfunc B() int { return 2 }\n' >"${dir}/go/internal/fam/new2/b.go"
  printf 'package new2\nimport "testing"\nfunc TestB(t *testing.T) {}\n' >"${dir}/go/internal/fam/new2/b_test.go"
  printf 'package caller\nimport (\n\told1 "github.com/eshu-hq/eshu/go/internal/fam/new1"\n\t"github.com/eshu-hq/eshu/go/internal/fam/new2"\n)\nfunc F() int { return old1.A() + new2.B() }\n' >"${dir}/go/internal/caller/use.go"
  commit_all "${dir}" "mixed identity and rename"
  expect_pass "${dir}" "${out}" "go vacated mixed identity+rename"

  dir="${tmp_root}/go-sel-swap-pass" out="${tmp_root}/go-sel-swap-pass.out"
  init_fixture_repo "${dir}"
  mkdir -p "${dir}/go/internal/pa" "${dir}/go/internal/pb" "${dir}/go/internal/caller"
  printf 'package pa\nfunc A() int { return 1 }\n' >"${dir}/go/internal/pa/a.go"
  printf 'package pb\nfunc B() int { return 2 }\n' >"${dir}/go/internal/pb/b.go"
  printf 'package caller\nimport (\n\t"github.com/eshu-hq/eshu/go/internal/pa"\n\t"github.com/eshu-hq/eshu/go/internal/pb"\n)\nfunc F() int { return pa.A() + pb.B() }\n' >"${dir}/go/internal/caller/use.go"
  git_in "${dir}" add . && git_in "${dir}" commit -q -m "base" && git_in "${dir}" update-ref refs/remotes/origin/main HEAD
  mkdir -p "${dir}/go/internal/fam/pb" "${dir}/go/internal/fam/pc"
  git_in "${dir}" mv "go/internal/pa/a.go" "go/internal/fam/pb/a.go"
  git_in "${dir}" mv "go/internal/pb/b.go" "go/internal/fam/pc/b.go"
  printf 'package pb\nfunc A() int { return 1 }\n' >"${dir}/go/internal/fam/pb/a.go"
  printf 'package pb\nimport "testing"\nfunc TestA(t *testing.T) {}\n' >"${dir}/go/internal/fam/pb/a_test.go"
  printf 'package pc\nfunc B() int { return 2 }\n' >"${dir}/go/internal/fam/pc/b.go"
  printf 'package pc\nimport "testing"\nfunc TestB(t *testing.T) {}\n' >"${dir}/go/internal/fam/pc/b_test.go"
  printf 'package caller\nimport (\n\t"github.com/eshu-hq/eshu/go/internal/fam/pb"\n\t"github.com/eshu-hq/eshu/go/internal/fam/pc"\n)\nfunc F() int { return pb.A() + pc.B() }\n' >"${dir}/go/internal/caller/use.go"
  commit_all "${dir}" "chained rename pa->pb, pb->pc"
  expect_pass "${dir}" "${out}" "go vacated chained selector rename"

  # 6. Selector-rename RED guards: field access, bare ident, shadowed local, pre-existing newpkg,
  #    body edit, partial rewrite, unchanged-import collision, SDK rename MUST fail closed.
  _sel_red_case() {
    local name="$1" base_body="$2" head_body="$3" extra_imp="${4:-}"
    local d="${tmp_root}/${name}" o="${tmp_root}/${name}.out"
    init_fixture_repo "${d}"
    mkdir -p "${d}/go/internal/oldpkg" "${d}/go/internal/caller"
    printf 'package oldpkg\nfunc Val() int { return 1 }\n' >"${d}/go/internal/oldpkg/val.go"
    printf 'package caller\nimport (\n\t"github.com/eshu-hq/eshu/go/internal/oldpkg"\n%s)\n%s\n' "${extra_imp}" "${base_body}" >"${d}/go/internal/caller/use.go"
    git_in "${d}" add . && git_in "${d}" commit -q -m "base" && git_in "${d}" update-ref refs/remotes/origin/main HEAD
    mkdir -p "${d}/go/internal/fam/newpkg"
    git_in "${d}" mv "go/internal/oldpkg/val.go" "go/internal/fam/newpkg/val.go"
    printf 'package newpkg\nfunc Val() int { return 1 }\n' >"${d}/go/internal/fam/newpkg/val.go"
    printf 'package newpkg\nimport "testing"\nfunc TestVal(t *testing.T) {}\n' >"${d}/go/internal/fam/newpkg/val_test.go"
    printf 'package caller\nimport (\n\t"github.com/eshu-hq/eshu/go/internal/fam/newpkg"\n%s)\n%s\n' "${extra_imp}" "${head_body}" >"${d}/go/internal/caller/use.go"
    commit_all "${d}" "${name}"
    expect_fail "${d}" "${o}" "${name}" "[FAIL] focused-tests" "go/internal/caller/use.go"
  }
  _sel_red_case "go-sel-field-fail" 'type X struct{ oldpkg struct{ Y int } }; func F(x X) int { return x.oldpkg.Y + oldpkg.Val() }' 'type X struct{ newpkg struct{ Y int } }; func F(x X) int { return x.newpkg.Y + newpkg.Val() }'
  _sel_red_case "go-sel-bare-fail" 'type S struct{ oldpkg int }; func F() int { _ = S{oldpkg: 1}; return oldpkg.Val() }' 'type S struct{ newpkg int }; func F() int { _ = S{newpkg: 1}; return newpkg.Val() }'
  _sel_red_case "go-sel-shadow-fail" 'func F(oldpkg struct{ Val int }) int { return oldpkg.Val }' 'func F(newpkg struct{ Val int }) int { return newpkg.Val }'
  _sel_red_case "go-sel-preexist-new-fail" 'func F(newpkg int) int { return newpkg + oldpkg.Val() }' 'func F(newpkg int) int { return newpkg + newpkg.Val() }'
  _sel_red_case "go-sel-body-edit-fail" 'func F() int { return oldpkg.Val() }' 'func F() int { return newpkg.Val() + 1 }'
  _sel_red_case "go-sel-partial-fail" 'func F() int { return oldpkg.Val() + oldpkg.Val() }' 'func F() int { return newpkg.Val() + oldpkg.Val() }'
  _sel_red_case "go-sel-unchanged-coll-fail" 'func F() int { return oldpkg.Val() }' 'func F() int { return newpkg.Val() }' $'\tnewpkg "fmt"\n'

  dir="${tmp_root}/go-sel-sdk-rename-fail" out="${tmp_root}/go-sel-sdk-rename-fail.out"
  init_fixture_repo "${dir}" && mkdir -p "${dir}/go/internal/oldpkg" "${dir}/go/internal/caller"
  printf 'package oldpkg\nfunc Val() int { return 1 }\n' >"${dir}/go/internal/oldpkg/val.go"
  printf 'package caller\nimport "github.com/eshu-hq/eshu/go/internal/oldpkg"\nfunc F() int { return oldpkg.Val() }\n' >"${dir}/go/internal/caller/use.go"
  git_in "${dir}" add . && git_in "${dir}" commit -q -m "base" && git_in "${dir}" update-ref refs/remotes/origin/main HEAD
  git_in "${dir}" rm -q "go/internal/oldpkg/val.go"
  printf 'package caller\nimport "github.com/eshu-hq/eshu-sdk/runtimecontract/newpkg"\nfunc F() int { return newpkg.Val() }\n' >"${dir}/go/internal/caller/use.go"
  commit_all "${dir}" "sdk rename"
  expect_fail "${dir}" "${out}" "go sdk selector rename" "[FAIL] focused-tests" "go/internal/caller/use.go"

  # 7. Renamed grandfathered live test: vacated self-import rewrite PASS, live-import swap / body edit FAIL.
  local live_body='func TestDrainLive(t *testing.T) {
	dsn := os.Getenv("ESHU_POSTGRES_TEST_DSN")
	if dsn == "" {
		t.Skip("postgres dsn unset")
	}
	t.Log("verifying advisory group live drain path", dsn)
	grp.Run()
	if t.Failed() {
		t.Fatal("unexpected drain failure")
	}
}'
  dir="${tmp_root}/live-rename-self-imp-pass" out="${tmp_root}/live-rename-self-imp-pass.out"
  init_fixture_repo "${dir}"
  mkdir -p "${dir}/go/internal/oldgrp"
  printf 'package oldgrp\nfunc Run() {}\n' >"${dir}/go/internal/oldgrp/run.go"
  printf 'package oldgrp_test\nimport (\n\t"os"\n\t"testing"\n\tgrp "github.com/eshu-hq/eshu/go/internal/oldgrp"\n)\n%s\n' "${live_body}" >"${dir}/go/internal/oldgrp/drain_live_test.go"
  git_in "${dir}" add . && git_in "${dir}" commit -q -m "base" && git_in "${dir}" update-ref refs/remotes/origin/main HEAD
  mkdir -p "${dir}/go/internal/fam/oldgrp"
  git_in "${dir}" mv "go/internal/oldgrp/run.go" "go/internal/fam/oldgrp/run.go"
  git_in "${dir}" mv "go/internal/oldgrp/drain_live_test.go" "go/internal/fam/oldgrp/drain_live_test.go"
  printf 'package oldgrp_test\nimport (\n\t"os"\n\t"testing"\n\tgrp "github.com/eshu-hq/eshu/go/internal/fam/oldgrp"\n)\n%s\n' "${live_body}" >"${dir}/go/internal/fam/oldgrp/drain_live_test.go"
  commit_all "${dir}" "move oldgrp with live test"
  expect_pass "${dir}" "${out}" "renamed grandfathered live test with vacated self-import"

  dir="${tmp_root}/live-rename-body-fail" out="${tmp_root}/live-rename-body-fail.out"
  init_fixture_repo "${dir}"
  mkdir -p "${dir}/go/internal/oldgrp"
  printf 'package oldgrp\nfunc Run() {}\n' >"${dir}/go/internal/oldgrp/run.go"
  printf 'package oldgrp_test\nimport (\n\t"os"\n\t"testing"\n\tgrp "github.com/eshu-hq/eshu/go/internal/oldgrp"\n)\n%s\n' "${live_body}" >"${dir}/go/internal/oldgrp/drain_live_test.go"
  git_in "${dir}" add . && git_in "${dir}" commit -q -m "base" && git_in "${dir}" update-ref refs/remotes/origin/main HEAD
  mkdir -p "${dir}/go/internal/fam/oldgrp"
  git_in "${dir}" mv "go/internal/oldgrp/run.go" "go/internal/fam/oldgrp/run.go"
  git_in "${dir}" mv "go/internal/oldgrp/drain_live_test.go" "go/internal/fam/oldgrp/drain_live_test.go"
  printf 'package oldgrp_test\nimport (\n\t"os"\n\t"testing"\n\tgrp "github.com/eshu-hq/eshu/go/internal/fam/oldgrp"\n)\n%s\nfunc extra() {}\n' "${live_body}" >"${dir}/go/internal/fam/oldgrp/drain_live_test.go"
  commit_all "${dir}" "move oldgrp and edit live test body"
  expect_fail "${dir}" "${out}" "renamed live test with body edit" "[FAIL] pr-live-enrollment" "drain_live_test.go"

  dir="${tmp_root}/live-rename-nonvac-fail" out="${tmp_root}/live-rename-nonvac-fail.out"
  init_fixture_repo "${dir}"
  mkdir -p "${dir}/go/internal/oldgrp"
  printf 'package oldgrp\nfunc Run() {}\n' >"${dir}/go/internal/oldgrp/run.go"
  printf 'package oldgrp\nfunc Keep() {}\n' >"${dir}/go/internal/oldgrp/keep.go"
  printf 'package oldgrp_test\nimport (\n\t"os"\n\t"testing"\n\tgrp "github.com/eshu-hq/eshu/go/internal/oldgrp"\n)\n%s\n' "${live_body}" >"${dir}/go/internal/oldgrp/drain_live_test.go"
  git_in "${dir}" add . && git_in "${dir}" commit -q -m "base" && git_in "${dir}" update-ref refs/remotes/origin/main HEAD
  mkdir -p "${dir}/go/internal/fam/oldgrp"
  git_in "${dir}" mv "go/internal/oldgrp/run.go" "go/internal/fam/oldgrp/run.go"
  git_in "${dir}" mv "go/internal/oldgrp/drain_live_test.go" "go/internal/fam/oldgrp/drain_live_test.go"
  printf 'package oldgrp_test\nimport (\n\t"os"\n\t"testing"\n\tgrp "github.com/eshu-hq/eshu/go/internal/fam/oldgrp"\n)\n%s\n' "${live_body}" >"${dir}/go/internal/fam/oldgrp/drain_live_test.go"
  commit_all "${dir}" "move live test while old package still has keep.go"
  expect_fail "${dir}" "${out}" "renamed live test with non-vacated import" "[FAIL] pr-live-enrollment" "drain_live_test.go"

  dir="${tmp_root}/live-grandfather-corrupt-inv-fail" out="${tmp_root}/live-grandfather-corrupt-inv-fail.out"
  init_fixture_repo "${dir}"
  mkdir -p "${dir}/go/internal/oldgrp"
  printf 'package oldgrp\nfunc Run() {}\n' >"${dir}/go/internal/oldgrp/run.go"
  printf 'package oldgrp_test\nimport (\n\t"os"\n\t"testing"\n\tgrp "github.com/eshu-hq/eshu/go/internal/oldgrp"\n)\n%s\n' "${live_body}" >"${dir}/go/internal/oldgrp/drain_live_test.go"
  printf '{corrupt json\n' >"${dir}/scripts/lib/postgres_scheduled_inventory.d/readiness_a.json"
  git_in "${dir}" add . && git_in "${dir}" commit -q -m "base with corrupt inventory" && git_in "${dir}" update-ref refs/remotes/origin/main HEAD
  mkdir -p "${dir}/go/internal/fam/oldgrp"
  git_in "${dir}" mv "go/internal/oldgrp/run.go" "go/internal/fam/oldgrp/run.go"
  git_in "${dir}" mv "go/internal/oldgrp/drain_live_test.go" "go/internal/fam/oldgrp/drain_live_test.go"
  printf 'package oldgrp_test\nimport (\n\t"os"\n\t"testing"\n\tgrp "github.com/eshu-hq/eshu/go/internal/fam/oldgrp"\n)\n%s\n' "${live_body}" >"${dir}/go/internal/fam/oldgrp/drain_live_test.go"
  commit_all "${dir}" "move live test under corrupt base inventory"
  expect_fail "${dir}" "${out}" "grandfathered live test fails closed on corrupt base inventory JSON" "[FAIL] pr-live-enrollment" "drain_live_test.go"

  dir="${tmp_root}/live-grandfather-corrupt-wf-fail" out="${tmp_root}/live-grandfather-corrupt-wf-fail.out"
  init_fixture_repo "${dir}"
  mkdir -p "${dir}/go/internal/oldgrp"
  printf 'package oldgrp\nfunc Run() {}\n' >"${dir}/go/internal/oldgrp/run.go"
  printf 'package oldgrp_test\nimport (\n\t"os"\n\t"testing"\n\tgrp "github.com/eshu-hq/eshu/go/internal/oldgrp"\n)\n%s\n' "${live_body}" >"${dir}/go/internal/oldgrp/drain_live_test.go"
  printf 'not_a_workflow: [unparseable\n' >"${dir}/specs/ci/pr-workflows.d/postgres-and-concurrency.yml"
  git_in "${dir}" add . && git_in "${dir}" commit -q -m "base with corrupt workflow spec" && git_in "${dir}" update-ref refs/remotes/origin/main HEAD
  mkdir -p "${dir}/go/internal/fam/oldgrp"
  git_in "${dir}" mv "go/internal/oldgrp/run.go" "go/internal/fam/oldgrp/run.go"
  git_in "${dir}" mv "go/internal/oldgrp/drain_live_test.go" "go/internal/fam/oldgrp/drain_live_test.go"
  printf 'package oldgrp_test\nimport (\n\t"os"\n\t"testing"\n\tgrp "github.com/eshu-hq/eshu/go/internal/fam/oldgrp"\n)\n%s\n' "${live_body}" >"${dir}/go/internal/fam/oldgrp/drain_live_test.go"
  commit_all "${dir}" "move live test under corrupt workflow spec"
  expect_fail "${dir}" "${out}" "grandfathered live test fails closed on empty workflow parse" "[FAIL] pr-live-enrollment" "drain_live_test.go"
}

test_agents_audit_and_ifa_companion_tests() {
  # Companion tests: agents_audit paired with test-audit-agents-invariants.py PASS; unpaired FAIL;
  # ifa rows/pins paired ONLY with test-ifa-fault-injection-path-select-cases.sh FAIL.
  local dir="${tmp_root}/agents-audit-pass" out="${tmp_root}/agents-audit-pass.out"
  init_fixture_repo "${dir}"
  mkdir -p "${dir}/scripts/lib/agents_audit" "${dir}/scripts/tests"
  printf 'X = 1\n' >"${dir}/scripts/lib/agents_audit/shared.py"
  printf 'assert True\n' >"${dir}/scripts/tests/test-audit-agents-invariants.py"
  commit_all "${dir}" "update agents_audit with companion test"
  expect_pass "${dir}" "${out}" "agents_audit with test-audit-agents-invariants.py"

  dir="${tmp_root}/agents-audit-fail" out="${tmp_root}/agents-audit-fail.out"
  init_fixture_repo "${dir}"
  mkdir -p "${dir}/scripts/lib/agents_audit" "${dir}/scripts/tests"
  printf 'X = 1\n' >"${dir}/scripts/lib/agents_audit/shared.py"
  commit_all "${dir}" "update agents_audit without companion test"
  expect_fail "${dir}" "${out}" "agents_audit without companion test" "[FAIL] focused-tests" "scripts/lib/agents_audit/shared.py"

  dir="${tmp_root}/ifa-rows-wrong-test-fail" out="${tmp_root}/ifa-rows-wrong-test-fail.out"
  init_fixture_repo "${dir}"
  mkdir -p "${dir}/scripts/lib/ifa_family_registry/rows" "${dir}/scripts/tests"
  printf 'echo row\n' >"${dir}/scripts/lib/ifa_family_registry/rows/01_demo.sh"
  printf 'echo path\n' >"${dir}/scripts/tests/test-ifa-fault-injection-path-select-cases.sh"
  commit_all "${dir}" "update ifa row with unrelated path-select test"
  expect_fail "${dir}" "${out}" "ifa rows paired only with path-select test" "[FAIL] focused-tests" "scripts/lib/ifa_family_registry/rows/01_demo.sh"

  test_scripts_tests_reachability
}

test_scripts_tests_reachability() {
  # GREEN 1: scripts/lib helper sourced directly by a changed test in scripts/tests/.
  local dir="${tmp_root}/scripts-ref-direct-pass" out="${tmp_root}/scripts-ref-direct-pass.out"
  init_fixture_repo "${dir}"
  mkdir -p "${dir}/scripts/lib" "${dir}/scripts/tests"
  printf 'helper_fn() { echo ok; }\n' >"${dir}/scripts/lib/demo-helper.sh"
  printf 'source "${repo}/scripts/lib/demo-helper.sh"\n' >"${dir}/scripts/tests/test-demo-feature.sh"
  commit_all "${dir}" "update helper and referencing test"
  expect_pass "${dir}" "${out}" "direct source ref from scripts/tests"

  # GREEN 2: transitive 2-hop source chain from scripts/tests -> mid helper -> leaf helper.
  dir="${tmp_root}/scripts-ref-2hop-pass" out="${tmp_root}/scripts-ref-2hop-pass.out"
  init_fixture_repo "${dir}"
  mkdir -p "${dir}/scripts/lib" "${dir}/scripts/tests"
  printf 'leaf_fn() { echo ok; }\n' >"${dir}/scripts/lib/leaf-cases.sh"
  printf 'source "${lib}/leaf-cases.sh"\n' >"${dir}/scripts/lib/mid-helper.sh"
  printf 'source "${lib}/mid-helper.sh"\n' >"${dir}/scripts/tests/test-chain.sh"
  commit_all "${dir}" "update 2-hop helper chain and test"
  expect_pass "${dir}" "${out}" "2-hop source ref from scripts/tests"

  # GREEN 3: Python scripts/lib module imported by changed scripts/tests/*.py.
  dir="${tmp_root}/scripts-ref-py-pass" out="${tmp_root}/scripts-ref-py-pass.out"
  init_fixture_repo "${dir}"
  mkdir -p "${dir}/scripts/lib" "${dir}/scripts/tests"
  printf 'VAL = 1\n' >"${dir}/scripts/lib/demo_py_mod.py"
  printf 'import demo_py_mod\nassert demo_py_mod.VAL == 1\n' >"${dir}/scripts/tests/test-py-consumer.py"
  commit_all "${dir}" "update python lib module and importing test"
  expect_pass "${dir}" "${out}" "python import ref from scripts/tests"

  # GREEN 4: relative ../lib path resolved from scripts/tests/.
  dir="${tmp_root}/scripts-ref-rel-pass" out="${tmp_root}/scripts-ref-rel-pass.out"
  init_fixture_repo "${dir}"
  mkdir -p "${dir}/scripts/lib" "${dir}/scripts/tests"
  printf 'helper_fn() { echo ok; }\n' >"${dir}/scripts/lib/demo-helper.sh"
  printf 'printf \x27: <<\\x27EOF\\x27\\nEOF\\n\x27 >/dev/null\nsource "${script_dir}/../lib/demo-helper.sh"\n' >"${dir}/scripts/tests/test-rel-consumer.sh"
  commit_all "${dir}" "update helper and relative-path test"
  expect_pass "${dir}" "${out}" "relative ../lib source ref after escaped heredoc string"

  # RED 1: unrelated test in scripts/tests/ does not cover helper.
  dir="${tmp_root}/scripts-ref-unrelated-fail" out="${tmp_root}/scripts-ref-unrelated-fail.out"
  init_fixture_repo "${dir}"
  mkdir -p "${dir}/scripts/lib" "${dir}/scripts/tests"
  printf 'helper_fn() { echo ok; }\n' >"${dir}/scripts/lib/demo-helper.sh"
  printf 'echo unrelated\n' >"${dir}/scripts/tests/test-unrelated.sh"
  commit_all "${dir}" "update helper with unrelated test"
  expect_fail "${dir}" "${out}" "unrelated scripts/tests file fails closed" "[FAIL] focused-tests" "scripts/lib/demo-helper.sh"

  # RED 2: comment-only reference in shell test does not satisfy coverage.
  dir="${tmp_root}/scripts-ref-sh-comment-fail" out="${tmp_root}/scripts-ref-sh-comment-fail.out"
  init_fixture_repo "${dir}"
  mkdir -p "${dir}/scripts/lib" "${dir}/scripts/tests"
  printf 'helper_fn() { echo ok; }\n' >"${dir}/scripts/lib/demo-helper.sh"
  printf '# source scripts/lib/demo-helper.sh\necho noop\n' >"${dir}/scripts/tests/test-comment-spoof.sh"
  commit_all "${dir}" "comment-only ref spoof"
  expect_fail "${dir}" "${out}" "shell comment-only ref fails closed" "[FAIL] focused-tests" "scripts/lib/demo-helper.sh"

  # RED 3: docstring-only or standalone-string reference in python test fails closed.
  dir="${tmp_root}/scripts-ref-py-doc-fail" out="${tmp_root}/scripts-ref-py-doc-fail.out"
  init_fixture_repo "${dir}"
  mkdir -p "${dir}/scripts/lib" "${dir}/scripts/tests"
  printf 'VAL = 1\n' >"${dir}/scripts/lib/demo_py_mod.py"
  printf '"""scripts/lib/demo_py_mod.py"""\nimport os\n"scripts/lib/demo_py_mod.py"\nassert os.name\n' >"${dir}/scripts/tests/test-doc-spoof.py"
  commit_all "${dir}" "docstring and bare string ref spoof"
  expect_fail "${dir}" "${out}" "python docstring/bare-string ref fails closed" "[FAIL] focused-tests" "scripts/lib/demo_py_mod.py"

  # RED 4: mismatched directory prefix on unique basename fails closed.
  dir="${tmp_root}/scripts-ref-wrong-dir-fail" out="${tmp_root}/scripts-ref-wrong-dir-fail.out"
  init_fixture_repo "${dir}"
  mkdir -p "${dir}/scripts/lib" "${dir}/scripts/tests"
  printf 'helper_fn() { echo ok; }\n' >"${dir}/scripts/lib/demo-helper.sh"
  printf 'bash other/dir/demo-helper.sh\n' >"${dir}/scripts/tests/test-wrong-dir.sh"
  commit_all "${dir}" "wrong directory prefix ref"
  expect_fail "${dir}" "${out}" "mismatched directory prefix fails closed" "[FAIL] focused-tests" "scripts/lib/demo-helper.sh"

  # RED 5: cross-test bleed via exec/printf to another test file fails closed.
  dir="${tmp_root}/scripts-ref-cross-test-fail" out="${tmp_root}/scripts-ref-cross-test-fail.out"
  init_fixture_repo "${dir}"
  mkdir -p "${dir}/scripts/lib" "${dir}/scripts/tests"
  printf 'helper_fn() { echo ok; }\n' >"${dir}/scripts/lib/demo-helper.sh"
  printf 'source "${repo}/scripts/lib/demo-helper.sh"\n' >"${dir}/scripts/tests/test-real-owner.sh"
  git_in "${dir}" add . && git_in "${dir}" commit -q -m "base" && git_in "${dir}" update-ref refs/remotes/origin/main HEAD
  printf 'helper_fn() { echo changed; }\n' >"${dir}/scripts/lib/demo-helper.sh"
  printf 'bash scripts/tests/test-real-owner.sh\nprintf "ok" >"${tmp}/scripts/tests/test-real-owner.sh"\n' >"${dir}/scripts/tests/test-unrelated-caller.sh"
  commit_all "${dir}" "cross-test bleed spoof"
  expect_fail "${dir}" "${out}" "cross-test bleed fails closed" "[FAIL] focused-tests" "scripts/lib/demo-helper.sh"

  # RED 6: shell echo/fail/printf diagnostic text and heredoc mentions fail closed.
  dir="${tmp_root}/scripts-ref-sh-diag-fail" out="${tmp_root}/scripts-ref-sh-diag-fail.out"
  init_fixture_repo "${dir}"
  mkdir -p "${dir}/scripts/lib" "${dir}/scripts/tests"
  printf 'helper_fn() { echo ok; }\n' >"${dir}/scripts/lib/demo-helper.sh"
  cat >"${dir}/scripts/tests/test-diag-spoof.sh" <<'EOF'
echo "see scripts/lib/demo-helper.sh"
printf 'scripts/lib/demo-helper.sh\n'
fail "broken demo-helper.sh"
cat <<'INNER'
source scripts/lib/demo-helper.sh
INNER
EOF
  commit_all "${dir}" "shell diagnostic and heredoc spoof"
  expect_fail "${dir}" "${out}" "shell diagnostic/heredoc mention fails closed" "[FAIL] focused-tests" "scripts/lib/demo-helper.sh"

  # RED 7: non-standalone Python string constants (assign/assert/print) fail closed.
  dir="${tmp_root}/scripts-ref-py-str-fail" out="${tmp_root}/scripts-ref-py-str-fail.out"
  init_fixture_repo "${dir}"
  mkdir -p "${dir}/scripts/lib" "${dir}/scripts/tests"
  printf 'VAL = 1\n' >"${dir}/scripts/lib/demo_py_mod.py"
  cat >"${dir}/scripts/tests/test-py-str-spoof.py" <<'EOF'
def check():
    msg = "see scripts/lib/demo_py_mod.py"
    print("scripts/lib/demo_py_mod.py")
    assert "demo_py_mod.py" in msg
EOF
  commit_all "${dir}" "python non-standalone string spoof"
  expect_fail "${dir}" "${out}" "python non-standalone string fails closed" "[FAIL] focused-tests" "scripts/lib/demo_py_mod.py"

  # RED 8: non-executed shell path assignment (rg/sed/trigger string) fails closed.
  dir="${tmp_root}/scripts-ref-assign-only-fail" out="${tmp_root}/scripts-ref-assign-only-fail.out"
  init_fixture_repo "${dir}"
  mkdir -p "${dir}/scripts/lib" "${dir}/scripts/tests"
  printf 'helper_fn() { echo ok; }\n' >"${dir}/scripts/lib/demo-helper.sh"
  cat >"${dir}/scripts/tests/test-assign-only.sh" <<'EOF'
target="${repo_root}/scripts/lib/demo-helper.sh"
[[ -f "${target}" ]] && rg -q "helper_fn" "${target}"
EOF
  commit_all "${dir}" "non-executed path assignment spoof"
  expect_fail "${dir}" "${out}" "non-executed path assignment fails closed" "[FAIL] focused-tests" "scripts/lib/demo-helper.sh"

  # RED 9: quoted script path on backslash-continuation argument line fails closed.
  dir="${tmp_root}/scripts-ref-cont-arg-fail" out="${tmp_root}/scripts-ref-cont-arg-fail.out"
  init_fixture_repo "${dir}"
  mkdir -p "${dir}/scripts/lib" "${dir}/scripts/tests"
  printf 'helper_fn() { echo ok; }\n' >"${dir}/scripts/lib/demo-helper.sh"
  cat >"${dir}/scripts/tests/test-cont-arg.sh" <<'EOF'
expect_fail "${dir}" "${out}" \
  "scripts/lib/demo-helper.sh"
EOF
  commit_all "${dir}" "backslash continuation arg spoof"
  expect_fail "${dir}" "${out}" "continuation-line script arg fails closed" "[FAIL] focused-tests" "scripts/lib/demo-helper.sh"

  # RED 10: quoted separator inside echo diagnostic text fails closed.
  dir="${tmp_root}/scripts-ref-quoted-sep-fail" out="${tmp_root}/scripts-ref-quoted-sep-fail.out"
  init_fixture_repo "${dir}" && mkdir -p "${dir}/scripts/lib" "${dir}/scripts/tests"
  printf 'helper_fn() { echo ok; }\n' >"${dir}/scripts/lib/demo-helper.sh"
  printf 'echo "see; bash scripts/lib/demo-helper.sh "\n' >"${dir}/scripts/tests/test-quoted-sep.sh"
  commit_all "${dir}" "quoted separator inside echo spoof"
  expect_fail "${dir}" "${out}" "quoted separator in echo fails closed" "[FAIL] focused-tests" "scripts/lib/demo-helper.sh"

  # RED 11: later unexecuted reassignment does not cover reassigned target or drop earlier executed one.
  dir="${tmp_root}/scripts-ref-reassign-fail" out="${tmp_root}/scripts-ref-reassign-fail.out"
  init_fixture_repo "${dir}" && mkdir -p "${dir}/scripts/lib" "${dir}/scripts/tests"
  printf 'echo a\n' >"${dir}/scripts/lib/exec-a.sh" && printf 'echo b\n' >"${dir}/scripts/lib/unexec-b.sh"
  printf 'target="${repo_root}/scripts/lib/exec-a.sh"\nbash "${target}"\ntarget="${repo_root}/scripts/lib/unexec-b.sh"\n' >"${dir}/scripts/tests/test-reassign.sh"
  commit_all "${dir}" "unexecuted variable reassignment spoof"
  expect_fail "${dir}" "${out}" "unexecuted reassignment fails closed" "[FAIL] focused-tests" "scripts/lib/unexec-b.sh"
  ! rg -q --fixed-strings "scripts/lib/exec-a.sh" "${out}" || fail "earlier executed target should stay covered"

  # RED 12: sourced companion helper inherits source-site binding, not later reassignment.
  dir="${tmp_root}/scripts-ref-src-snap-fail" out="${tmp_root}/scripts-ref-src-snap-fail.out"
  init_fixture_repo "${dir}" && mkdir -p "${dir}/scripts/lib" "${dir}/scripts/tests"
  printf 'echo a\n' >"${dir}/scripts/lib/exec-a.sh" && printf 'echo b\n' >"${dir}/scripts/lib/unexec-b.sh"
  printf 'bash "${target}"\n' >"${dir}/scripts/tests/helper-cases.sh"
  printf 'target="${repo_root}/scripts/lib/exec-a.sh"\nsource "${script_dir}/helper-cases.sh"\ntarget="${repo_root}/scripts/lib/unexec-b.sh"\n' >"${dir}/scripts/tests/test-main.sh"
  commit_all "${dir}" "reassignment after sourcing helper"
  expect_fail "${dir}" "${out}" "reassignment after sourcing helper fails closed" "[FAIL] focused-tests" "scripts/lib/unexec-b.sh"
  ! rg -q --fixed-strings "scripts/lib/exec-a.sh" "${out}" || fail "helper-executed target should stay covered"

  # RED 13: uncalled function / use-before-assignment does not credit later assignment.
  dir="${tmp_root}/scripts-ref-uncalled-fail" out="${tmp_root}/scripts-ref-uncalled-fail.out"
  init_fixture_repo "${dir}" && mkdir -p "${dir}/scripts/lib" "${dir}/scripts/tests"
  printf 'echo b\n' >"${dir}/scripts/lib/unexec-b.sh"
  printf 'f() {\n  bash "${target}"\n}\ntarget="${repo_root}/scripts/lib/unexec-b.sh"\n' >"${dir}/scripts/tests/test-uncalled.sh"
  commit_all "${dir}" "uncalled function var ref"
  expect_fail "${dir}" "${out}" "uncalled function var ref fails closed" "[FAIL] focused-tests" "scripts/lib/unexec-b.sh"

  # GREEN 5: no-space env -uFOO_1 with underscores/digits resolves executed script.
  dir="${tmp_root}/scripts-ref-envu-pass" out="${tmp_root}/scripts-ref-envu-pass.out"
  init_fixture_repo "${dir}" && mkdir -p "${dir}/scripts/lib" "${dir}/scripts/tests"
  printf 'echo ok\n' >"${dir}/scripts/lib/envu-ok.sh"
  printf 'env -uFOO_1 bash "${repo_root}/scripts/lib/envu-ok.sh"\n' >"${dir}/scripts/tests/test-envu.sh"
  commit_all "${dir}" "env -uFOO_1 exec"
  expect_pass "${dir}" "${out}" "no-space env -uFOO_1 exec ref"
}

test_equiv_go_doc_only_namespace() {
  local dir="${tmp_root}/go-doc-only-pass" out="${tmp_root}/go-doc-only-pass.out"
  init_fixture_repo "${dir}"
  mkdir -p "${dir}/go/internal/ns"
  printf '// Package ns is a documentation-only namespace.\npackage ns\n' >"${dir}/go/internal/ns/doc.go"
  commit_all "${dir}" "add doc-only namespace package"
  expect_pass "${dir}" "${out}" "added doc-only doc.go"

  dir="${tmp_root}/go-doc-with-code-fail" out="${tmp_root}/go-doc-with-code-fail.out"
  init_fixture_repo "${dir}"
  mkdir -p "${dir}/go/internal/ns"
  printf '// Package ns defines a constant.\npackage ns\nconst X = 1\n' >"${dir}/go/internal/ns/doc.go"
  commit_all "${dir}" "add doc.go with declaration"
  expect_fail "${dir}" "${out}" "added doc.go with declaration" "[FAIL] focused-tests" "go/internal/ns/doc.go"
}
