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

# GREEN 10: maintenance edit to a pre-existing grandfathered live test passes without forcing enrollment.
test_green_grandfathered_live_test_maintenance_edit() {
  local dir="${tmp_root}/green-grandfathered" out="${tmp_root}/green-grandfathered.out"
  init_fixture_repo "${dir}"
  mkdir -p "${dir}/go/internal/reducer/advisory/group"
  cat >"${dir}/go/internal/reducer/advisory/group/parity_live_test.go" <<'GO'
package group
import ("os"; "testing")
func TestParityLive(t *testing.T) {
  if os.Getenv("ESHU_POSTGRES_TEST_DSN") == "" { t.Skip("dsn") }
}
GO
  git_in "${dir}" add go/internal/reducer/advisory/group/parity_live_test.go
  git_in "${dir}" commit -q -m "seed grandfathered dual-backend live test"
  git_in "${dir}" update-ref refs/remotes/origin/main HEAD
  printf '\n// maintenance edit\n' >>"${dir}/go/internal/reducer/advisory/group/parity_live_test.go"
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

# RED 14: removing an already-enrolled live test from postgres-scheduled-live.yml while editing it still blocks.
test_red_unenrolling_existing_live_test_blocks() {
  local dir="${tmp_root}/red-unenroll" out="${tmp_root}/red-unenroll.out"
  init_fixture_repo "${dir}"
  printf '\n// edit enrolled test\n' >>"${dir}/go/internal/storage/postgres/enrolled_live_test.go"
  cat >"${dir}/specs/ci-pr-workflows.d/postgres-scheduled-live.yml" <<'YAML'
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
