#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
# shellcheck disable=SC2154 # the parent defines setup_repo, record_pass and record_fail.
#
# Git-diff-branch cases for scripts/test-verify-route-coverage.sh. Sourced, not
# run: the parent defines the fixture helpers and calls each case.

# Test 13 — red: a handler relocated with `git mv` must stay visible on the
# GIT-DIFF branch. git reports a move as R, and the selection filter used to be
# --diff-filter=AM, which drops R, so the relocated file never entered the walk
# and the gate printed "0 routes checked, 0 uncovered" and exited 0 on exactly
# the change its header says must fail loudly (#6060).
#
# Tests 5 and 6 above do not reach this. They write the moved handler as a NEW
# uncommitted file and set no ESHU_ROUTE_COVERAGE_BASE, so they take the
# no-base-ref fallback, whose recursive `rg --files` walk sees every file
# regardless of git status. The defect exists only on the git-diff branch, which
# is the branch CI takes -- the same fallback-masking this file's header warns
# about for the testdata case.
#
# So this fixture commits the handler, moves it with `git mv`, commits that, and
# pins the base to the baseline commit. The test is deliberately left BEHIND at
# the old path, so the relocated handler genuinely has no co-located test and a
# gate that can see it must go RED. Under --diff-filter=AM this test fails by
# PASSING silently, which is the shape of the bug.
test_red_git_mv_moved_handler_is_not_invisible_on_the_git_diff_branch() {
  local dir base
  dir="$(setup_repo "red-git-mv-moved-handler")"

  cat > "${dir}/go/internal/query/renamed_handler.go" << 'GO'
package query

import "net/http"

type RenamedHandler struct{}

func (h *RenamedHandler) Mount(mux *http.ServeMux) {
  mux.HandleFunc("GET /api/v0/renamed/thing", h.getRenamedThing)
}

func (h *RenamedHandler) getRenamedThing(w http.ResponseWriter, r *http.Request) {}
GO

  cat > "${dir}/go/internal/query/renamed_handler_test.go" << 'GO'
package query

import "testing"

func TestGetRenamedThingReturnsData(t *testing.T) {}
GO

  git -C "$dir" add -A
  git -C "$dir" -c user.email=eshu-test@invalid -c user.name='eshu test' \
    commit -qm 'handler and its test at the original path'
  base="$(git -C "$dir" rev-parse HEAD)"

  # Relocate ONLY the handler, so the new directory has no test of its own.
  mkdir -p "${dir}/go/internal/query/renamedpkg"
  git -C "$dir" mv go/internal/query/renamed_handler.go \
    go/internal/query/renamedpkg/renamed_handler.go
  # Keep the file compiling as its own package, the way a real family move does.
  sed -i.bak 's/^package query$/package renamedpkg/' \
    "${dir}/go/internal/query/renamedpkg/renamed_handler.go"
  rm -f "${dir}/go/internal/query/renamedpkg/renamed_handler.go.bak"
  git -C "$dir" add -A
  git -C "$dir" -c user.email=eshu-test@invalid -c user.name='eshu test' \
    commit -qm 'move the handler, leaving its test behind'

  # Confirm the fixture actually produces a RENAME, not an add+delete pair.
  # If git stops pairing these the test would pass for the wrong reason.
  if ! git -C "$dir" diff --name-status "$base" HEAD -- go/internal/query \
       | rg --quiet '^R[0-9]*[[:space:]]+go/internal/query/renamed_handler\.go'; then
    record_fail "red: fixture did not produce a git rename, so it cannot pin the AMR behaviour"
    return
  fi

  export ESHU_ROUTE_COVERAGE_REPO_ROOT="$dir"
  export ESHU_ROUTE_COVERAGE_BASE="$base"
  if "${dir}/scripts/verify-route-coverage.sh" >/tmp/eshu-route-coverage.out 2>/tmp/eshu-route-coverage.err; then
    if rg --fixed-strings --quiet '0 routes checked' /tmp/eshu-route-coverage.out; then
      record_fail "red: git-mv'd handler was INVISIBLE on the git-diff branch (0 routes checked) -- the --diff-filter must include R"
    else
      record_fail "red: git-mv'd handler with no co-located test should fail the gate but passed"
    fi
  else
    if rg --fixed-strings --quiet 'renamedpkg/renamed_handler.go' /tmp/eshu-route-coverage.out; then
      record_pass "red: git-mv'd handler stays visible on the git-diff branch and is reported uncovered"
    else
      record_fail "red: gate failed, but did not name the relocated handler as uncovered"
    fi
  fi
  unset ESHU_ROUTE_COVERAGE_BASE
}

# A route that pre-dates the base is not this PR's: editing its file for an
# unrelated reason must not fail the gate, while a route the PR adds to that
# same file is still checked (#12129 review).
test_pre_existing_route_in_edited_file() {
  local dir base
  dir="$(setup_repo "pre-existing-route")"
  cat > "${dir}/go/internal/query/legacy_handler.go" << 'GO'
package query

import "net/http"

type LegacyHandler struct{}

func (h *LegacyHandler) Mount(mux *http.ServeMux) {
  mux.HandleFunc("GET /api/v0/legacy/report", h.getLegacyReport)
}

func (h *LegacyHandler) getLegacyReport(w http.ResponseWriter, r *http.Request) {}
GO
  git -C "$dir" add -A
  git -C "$dir" -c user.email=eshu-test@invalid -c user.name='eshu test' \
    commit -qm 'untested-by-name route that pre-dates the base'
  base="$(git -C "$dir" rev-parse HEAD)"

  printf '\n// unrelated comment\n' >> "${dir}/go/internal/query/legacy_handler.go"
  git -C "$dir" -c user.email=eshu-test@invalid -c user.name='eshu test' \
    commit -qam 'comment-only edit'
  export ESHU_ROUTE_COVERAGE_REPO_ROOT="$dir"
  export ESHU_ROUTE_COVERAGE_BASE="$base"
  if "${dir}/scripts/verify-route-coverage.sh" >/tmp/eshu-route-coverage.out 2>/tmp/eshu-route-coverage.err; then
    record_pass "green: a comment-only edit does not flag a route that pre-dates the base"
  else
    record_fail "green: a comment-only edit flagged a route that pre-dates the base"
  fi

  sed -i.bak 's#^  mux.HandleFunc("GET /api/v0/legacy/report", h.getLegacyReport)$#&\
  mux.HandleFunc("GET /api/v0/legacy/fresh", h.getLegacyFresh)#' \
    "${dir}/go/internal/query/legacy_handler.go"
  rm -f "${dir}/go/internal/query/legacy_handler.go.bak"
  git -C "$dir" -c user.email=eshu-test@invalid -c user.name='eshu test' \
    commit -qam 'add an untested route beside the old one'
  if "${dir}/scripts/verify-route-coverage.sh" >/tmp/eshu-route-coverage.out 2>/tmp/eshu-route-coverage.err; then
    record_fail "red: a new untested route in an edited file passed"
  elif rg --fixed-strings --quiet '1 routes checked, 1 uncovered' /tmp/eshu-route-coverage.out \
    && rg --fixed-strings --quiet 'getLegacyFresh' /tmp/eshu-route-coverage.out; then
    record_pass "red: only the new untested route in an edited file is checked and flagged"
  else
    record_fail "red: the edited file's check did not report exactly the new route"
  fi
  unset ESHU_ROUTE_COVERAGE_BASE
}

# A base override that does not resolve means "no base": every route is checked,
# as get_changed_files already decides. It must never read as an empty diff and
# pass with 0 routes checked (#12129 review).
test_red_unresolvable_base_checks_every_route() {
  local dir
  dir="$(setup_repo "unresolvable-base")"
  cat > "${dir}/go/internal/query/orphan_handler.go" << 'GO'
package query

import "net/http"

type OrphanHandler struct{}

func (h *OrphanHandler) Mount(mux *http.ServeMux) {
  mux.HandleFunc("GET /api/v0/orphan/thing", h.getOrphanThing)
}

func (h *OrphanHandler) getOrphanThing(w http.ResponseWriter, r *http.Request) {}
GO
  git -C "$dir" add -A
  git -C "$dir" -c user.email=eshu-test@invalid -c user.name='eshu test' \
    commit -qm 'untested route'
  export ESHU_ROUTE_COVERAGE_REPO_ROOT="$dir"
  export ESHU_ROUTE_COVERAGE_BASE="no-such-ref-12129"
  if "${dir}/scripts/verify-route-coverage.sh" >/tmp/eshu-route-coverage.out 2>/tmp/eshu-route-coverage.err; then
    record_fail "red: an unresolvable base override passed (it must check every route)"
  elif rg --fixed-strings --quiet 'getOrphanThing' /tmp/eshu-route-coverage.out; then
    record_pass "red: an unresolvable base override checks every route and flags the untested one"
  else
    record_fail "red: an unresolvable base override failed without naming the untested route"
  fi
  unset ESHU_ROUTE_COVERAGE_BASE
}
