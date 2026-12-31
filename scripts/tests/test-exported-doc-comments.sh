#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
#
# Seeded RED/GREEN proof for scripts/verify/exported-doc-comments.sh (#12129).
# Each case plants Go source in a scratch git repository (module
# example.test/seed) on top of a base commit that already holds one
# undocumented exported function, so the real tree is never written and the
# "old debt is not new code" half is proven too. Needs golangci-lint and go.
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
verifier="${repo_root}/scripts/verify/exported-doc-comments.sh"
# Not resolved with pwd -P on purpose: on macOS $TMPDIR sits under the /var
# symlink, the shape that makes golangci-lint drop every finding unless the
# verifier resolves the path itself (the RED cases below fail without that).
tmp_root="$(mktemp -d)"
trap 'rm -rf "${tmp_root}" 2>/dev/null || true' EXIT
# One lint cache per run: a package cached under another run's scratch path
# replays findings with a path that no longer exists.
export GOLANGCI_LINT_CACHE="${tmp_root}/lint-cache"
export GIT_TRACE2_EVENT=0 GIT_TRACE2_PERF=0 GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1
export GIT_AUTHOR_NAME=t GIT_AUTHOR_EMAIL=t@example.invalid
export GIT_COMMITTER_NAME=t GIT_COMMITTER_EMAIL=t@example.invalid
unset GIT_DIR GIT_WORK_TREE GIT_INDEX_FILE ESHU_EXPORTED_DOCS_BASE GITHUB_BASE_REF GITHUB_EVENT_NAME

# The work-marker word is assembled here so the repo scan for stray markers
# in test scripts does not flag the seeded fixtures.
marker="TO""DO"

command -v golangci-lint >/dev/null 2>&1 || {
  printf 'test-exported-doc-comments: golangci-lint not found\n' >&2
  exit 2
}

scratch="${tmp_root}/repo"
mkdir -p "${scratch}/go"
git -C "${scratch}" init -q -b main
printf 'module example.test/seed\n\ngo 1.22\n' >"${scratch}/go/go.mod"
printf 'package seed\n\nfunc Legacy() {}\n' >"${scratch}/go/legacy.go"
git -C "${scratch}" add -A
git -C "${scratch}" commit -qm base
base="$(git -C "${scratch}" rev-parse HEAD)"

pass=0
fail=0
out="${tmp_root}/out.txt"

# case_source <name> <file> <body>: reset to the base commit, write one file,
# commit it (so the branch holds the change), and leave the base pinned.
case_source() {
  git -C "${scratch}" reset -q --hard "${base}"
  git -C "${scratch}" clean -fdq
  mkdir -p "$(dirname "${scratch}/go/$2")"
  printf '%s\n' "$3" >"${scratch}/go/$2"
  git -C "${scratch}" add -A
  git -C "${scratch}" commit -qm "case $1"
}

# run_case <want-exit> <name> [pattern]: run the verifier against the base.
run_case() {
  local want="$1" name="$2" pattern="${3:-}" rc=0 ok=1
  ESHU_EXPORTED_DOCS_REPO_ROOT="${scratch}" ESHU_EXPORTED_DOCS_BASE="${base}" \
    bash "${verifier}" >"${out}" 2>&1 || rc=$?
  [ "${rc}" -eq "${want}" ] || ok=0
  if [ -n "${pattern}" ] && ! rg -q -e "${pattern}" "${out}"; then ok=0; fi
  if [ "${ok}" -eq 1 ]; then
    printf 'ok - %s\n' "${name}"
    pass=$((pass + 1))
  else
    printf 'not ok - %s (exit %s, want %s, pattern %q)\n' "${name}" "${rc}" "${want}" "${pattern}" >&2
    sed 's/^/    | /' "${out}" >&2
    fail=$((fail + 1))
  fi
}

# --- RED: each must fail, naming its cause ----------------------------------
case_source missing fresh.go 'package seed

func Fresh() {}'
run_case 1 "RED: new exported func with no doc comment" 'Fresh'

case_source wrongform fresh.go 'package seed

// This does a thing.
func Fresh() {}'
run_case 1 "RED: doc comment that does not start with the name" 'Fresh'

case_source ellipsis fresh.go 'package seed

// Fresh ...
func Fresh() {}'
run_case 1 "RED: filler doc comment 'Fresh ...'" 'fresh.go:4: exported Fresh has a filler doc comment'

case_source marker fresh.go "package seed

// ${marker}
func Fresh() {}"
run_case 1 "RED: filler doc comment that is only the work marker" 'fresh.go:4: exported Fresh has a filler doc comment'

case_source nameonly fresh.go 'package seed

// Fresh
type Fresh struct{}'
run_case 1 "RED: doc comment that is only the identifier" 'fresh.go:4: exported Fresh has a filler doc comment'

case_source touched legacy.go 'package seed

func Legacy(x int) {}'
run_case 1 "RED: touching a declaration makes its missing comment count" 'Legacy'

# --- GREEN: each must pass ---------------------------------------------------
case_source documented fresh.go 'package seed

// Fresh returns the number of fresh items.
func Fresh() int { return 1 }'
run_case 0 "GREEN: documented new exported func; the old undocumented Legacy is not blamed" 'PASS'

case_source unexported fresh.go 'package seed

func fresh() {}'
run_case 0 "GREEN: unexported func needs no doc comment" 'PASS'

case_source testfile fresh_test.go 'package seed

func TestFresh() {}'
run_case 0 "GREEN: exported Test function in a _test.go file is exempt" 'PASS'

case_source mention fresh.go "package seed

// Fresh reports the ${marker} count and a trailing ... mark for a repository.
func Fresh() int { return 0 }"
run_case 0 "GREEN: a real sentence that mentions the marker and an ellipsis passes" 'PASS'

# --- no base: fail closed ----------------------------------------------------
lone="${tmp_root}/lone"
mkdir -p "${lone}/go"
git -C "${lone}" init -q -b main
printf 'module example.test/seed\n\ngo 1.22\n' >"${lone}/go/go.mod"
git -C "${lone}" add -A
git -C "${lone}" commit -qm only
rc=0
ESHU_EXPORTED_DOCS_REPO_ROOT="${lone}" bash "${verifier}" >"${out}" 2>&1 || rc=$?
if [ "${rc}" -eq 2 ] && rg -q 'failing closed' "${out}"; then
  printf 'ok - RED: no base commit fails closed (exit 2)\n'
  pass=$((pass + 1))
else
  printf 'not ok - no base commit: exit %s\n' "${rc}" >&2
  sed 's/^/    | /' "${out}" >&2
  fail=$((fail + 1))
fi

printf '%d passed, %d failed\n' "${pass}" "${fail}"
[ "${fail}" -eq 0 ]
