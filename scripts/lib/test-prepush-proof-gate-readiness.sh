#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
#
# Readiness-inventory ESHU_POSTGRES_DISPOSABLE trap cases sourced by
# scripts/test-prepush-proof-gate.sh. Both readiness halves (#12599) are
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
