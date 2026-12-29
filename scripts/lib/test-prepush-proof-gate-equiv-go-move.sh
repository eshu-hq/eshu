#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
#
# Go package-move equivalence cases (vacated-import rewrite and doc-only
# namespace), split out of test-prepush-proof-gate-equiv.sh for the
# scripts file cap. Sourced by scripts/test-prepush-proof-gate.sh after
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
