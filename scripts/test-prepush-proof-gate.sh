#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
#
# Hermetic RED/GREEN self-test for scripts/dev/prepush-proof-gate.{sh,py}.
# Uses temporary git repos under mktemp -d with no network and no DB.
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
gate_sh="${repo_root}/scripts/dev/prepush-proof-gate.sh"
gate_py="${repo_root}/scripts/dev/prepush-proof-gate.py"

if [[ ! -x "${gate_sh}" || ! -f "${gate_py}" ]]; then
  echo "test-prepush-proof-gate: missing gate scripts under ${repo_root}/scripts/dev" >&2
  exit 1
fi

tmp_root="$(mktemp -d)"
export GIT_TRACE2_EVENT=0 GIT_TRACE2_PERF=0
trap 'rm -rf "${tmp_root}"' EXIT

git_in() {
  local dir="$1"
  shift
  env -u GIT_DIR -u GIT_WORK_TREE -u GIT_INDEX_FILE -u GIT_COMMON_DIR git -C "${dir}" "$@"
}

init_fixture_repo() {
  local dir="$1"
  mkdir -p \
    "${dir}/scripts/dev" \
    "${dir}/scripts/lib/postgres_scheduled_inventory.d" \
    "${dir}/specs/ci-pr-workflows.d" \
    "${dir}/go/internal/storage/postgres" \
    "${dir}/go/internal/query"
  cp "${gate_sh}" "${dir}/scripts/dev/prepush-proof-gate.sh"
  cp "${gate_py}" "${dir}/scripts/dev/prepush-proof-gate.py"
  chmod +x "${dir}/scripts/dev/prepush-proof-gate.sh" "${dir}/scripts/dev/prepush-proof-gate.py"

  cat >"${dir}/scripts/lib/postgres_scheduled_inventory.d/readiness.json" <<'JSON'
{
  "go/internal/storage/postgres/enrolled_live_test.go": {
    "group": "readiness",
    "package": "github.com/eshu-hq/eshu/go/internal/storage/postgres",
    "tests": ["TestEnrolledLive"]
  }
}
JSON

  cat >"${dir}/specs/ci-pr-workflows.d/postgres-scheduled-live.yml" <<'YAML'
schema_version: 1
workflows:
- file: postgres-scheduled-live.yml
  name: Scheduled PostgreSQL Live Proofs
  paths:
  - go/internal/storage/postgres/enrolled_live_test.go
YAML

  cat >"${dir}/go/internal/storage/postgres/query.go" <<'GO'
package postgres

const sampleQuery = `
WITH active_claims AS (
  SELECT id FROM claims
)
SELECT id FROM active_claims
`
GO

  cat >"${dir}/go/internal/storage/postgres/query_cte_test.go" <<'GO'
package postgres

import "testing"

func TestSampleQueryMentionsActiveClaims(t *testing.T) {
	_ = "active_claims"
}
GO

  git_in "${dir}" init -q -b main
  git_in "${dir}" config user.email "test@example.invalid"
  git_in "${dir}" config user.name "Eshu Test"
  git_in "${dir}" config core.hooksPath /dev/null
  git_in "${dir}" add .
  git_in "${dir}" commit -q -m "initial"
  git_in "${dir}" update-ref refs/remotes/origin/main HEAD
  git_in "${dir}" switch -q -c feature
}

run_gate() {
  local dir="$1"
  local out_file="$2"
  shift 2
  (
    cd "${dir}"
    env -u GIT_DIR -u GIT_WORK_TREE -u GIT_INDEX_FILE -u GIT_COMMON_DIR \
      -u ESHU_PREPUSH_ALLOW_NO_TEST_DIFF -u ESHU_PREPUSH_PROOF_GATE_OFF \
      "$@" scripts/dev/prepush-proof-gate.sh
  ) >"${out_file}" 2>&1
}

assert_contains() {
  local needle="$1"
  local file="$2"
  if ! rg -q --fixed-strings "${needle}" "${file}"; then
    echo "test-prepush-proof-gate: expected ${file} to contain: ${needle}" >&2
    sed -n '1,120p' "${file}" >&2
    exit 1
  fi
}

# RED 1: unenrolled DSN-gated *_live_test.go fails with filename + enrollment pointers.
test_red_unenrolled_live_test() {
  local dir="${tmp_root}/red-unenrolled-live"
  local out="${tmp_root}/red-unenrolled-live.out"
  init_fixture_repo "${dir}"
  cat >"${dir}/go/internal/storage/postgres/new_unenrolled_live_test.go" <<'GO'
package postgres

import (
	"os"
	"testing"
)

func TestNewUnenrolledLive(t *testing.T) {
	if os.Getenv("ESHU_POSTGRES_DSN") == "" {
		t.Skip("no dsn")
	}
}
GO
  git_in "${dir}" add .
  git_in "${dir}" commit -q -m "add unenrolled live test"
  if run_gate "${dir}" "${out}"; then
    echo "test-prepush-proof-gate: expected unenrolled *_live_test.go to fail" >&2
    exit 1
  fi
  assert_contains "[FAIL] pr-live-enrollment (requirement: live-postgres)" "${out}"
  assert_contains "go/internal/storage/postgres/new_unenrolled_live_test.go" "${out}"
  assert_contains "scripts/lib/postgres_scheduled_inventory.d/readiness.json" "${out}"
  assert_contains "specs/ci-pr-workflows.d/postgres-scheduled-live.yml" "${out}"
}

# RED 2: unenrolled DSN-gated *_test.go (without _live_ suffix) also fails.
test_red_unenrolled_dsn_test() {
  local dir="${tmp_root}/red-unenrolled-dsn"
  local out="${tmp_root}/red-unenrolled-dsn.out"
  init_fixture_repo "${dir}"
  cat >"${dir}/go/internal/query/dsn_gated_test.go" <<'GO'
package query

import "testing"

func TestDSNGated(t *testing.T) {
	requireLivePostgres(t)
}
GO
  git_in "${dir}" add .
  git_in "${dir}" commit -q -m "add unenrolled dsn-gated test"
  if run_gate "${dir}" "${out}"; then
    echo "test-prepush-proof-gate: expected unenrolled DSN-gated *_test.go to fail" >&2
    exit 1
  fi
  assert_contains "[FAIL] pr-live-enrollment (requirement: live-postgres)" "${out}"
  assert_contains "go/internal/query/dsn_gated_test.go" "${out}"
  assert_contains "scripts/lib/postgres_scheduled_inventory.d/readiness.json" "${out}"
  assert_contains "specs/ci-pr-workflows.d/postgres-scheduled-live.yml" "${out}"
}

# RED 3: readiness.json-enrolled test hitting ESHU_POSTGRES_DISPOSABLE trap fails.
test_red_readiness_disposable_trap() {
  local dir="${tmp_root}/red-disposable-trap"
  local out="${tmp_root}/red-disposable-trap.out"
  init_fixture_repo "${dir}"
  cat >"${dir}/go/internal/storage/postgres/enrolled_live_test.go" <<'GO'
package postgres

import (
	"os"
	"testing"
)

func TestEnrolledLive(t *testing.T) {
	if os.Getenv("ESHU_POSTGRES_DISPOSABLE") == "" {
		t.Skip("disposable required")
	}
}
GO
  git_in "${dir}" add .
  git_in "${dir}" commit -q -m "readiness test reads disposable env directly"
  if run_gate "${dir}" "${out}"; then
    echo "test-prepush-proof-gate: expected readiness disposable trap to fail" >&2
    exit 1
  fi
  assert_contains "[FAIL] pr-live-enrollment (requirement: live-postgres)" "${out}"
  assert_contains "go/internal/storage/postgres/enrolled_live_test.go" "${out}"
  assert_contains "ESHU_POSTGRES_DISPOSABLE" "${out}"
}

# RED 4: removed SQL CTE still referenced in untouched *_test.go fails.
test_red_removed_sql_cte_ref() {
  local dir="${tmp_root}/red-removed-cte"
  local out="${tmp_root}/red-removed-cte.out"
  init_fixture_repo "${dir}"
  cat >"${dir}/go/internal/storage/postgres/query.go" <<'GO'
package postgres

const sampleQuery = `
SELECT id FROM claims
`
GO
  cat >"${dir}/go/internal/storage/postgres/other_test.go" <<'GO'
package postgres

import "testing"

func TestOther(t *testing.T) {}
GO
  git_in "${dir}" add .
  git_in "${dir}" commit -q -m "remove active_claims CTE without updating query_cte_test.go"
  if run_gate "${dir}" "${out}"; then
    echo "test-prepush-proof-gate: expected removed SQL CTE reference to fail" >&2
    exit 1
  fi
  assert_contains "[FAIL] removed-sql-refs (requirement: live-postgres)" "${out}"
  assert_contains "active_claims" "${out}"
  assert_contains "go/internal/storage/postgres/query_cte_test.go" "${out}"
}

# RED 5: production .go change with zero test files fails with proof-matrix pointer.
test_red_prod_without_tests() {
  local dir="${tmp_root}/red-no-tests"
  local out="${tmp_root}/red-no-tests.out"
  init_fixture_repo "${dir}"
  cat >"${dir}/go/internal/query/service.go" <<'GO'
package query

func Answer() int { return 42 }
GO
  git_in "${dir}" add .
  git_in "${dir}" commit -q -m "prod change without tests"
  if run_gate "${dir}" "${out}"; then
    echo "test-prepush-proof-gate: expected production change without tests to fail" >&2
    exit 1
  fi
  assert_contains "[FAIL] focused-tests (requirement: focused-tests)" "${out}"
  assert_contains "go/internal/query/service.go" "${out}"
  assert_contains ".agents/skills/code-review/references/proof-matrix.md" "${out}"
  assert_contains "ESHU_PREPUSH_ALLOW_NO_TEST_DIFF=1" "${out}"
}

# GREEN 1: properly enrolled live test passes.
test_green_enrolled_live_test() {
  local dir="${tmp_root}/green-enrolled"
  local out="${tmp_root}/green-enrolled.out"
  init_fixture_repo "${dir}"
  cat >"${dir}/go/internal/storage/postgres/enrolled_live_test.go" <<'GO'
package postgres

import (
	"os"
	"testing"
)

func TestEnrolledLive(t *testing.T) {
	if os.Getenv("ESHU_POSTGRES_DSN") == "" {
		t.Skip("no dsn")
	}
}
GO
  git_in "${dir}" add .
  git_in "${dir}" commit -q -m "enrolled live test"
  run_gate "${dir}" "${out}"
  assert_contains "prepush-proof-gate: PASS" "${out}"
  assert_contains "live-postgres" "${out}"
}

# GREEN 2: production .go + *_test.go passes and completes under 1000ms.
test_green_prod_with_test_and_timing() {
  local dir="${tmp_root}/green-prod-test"
  local out="${tmp_root}/green-prod-test.out"
  init_fixture_repo "${dir}"
  cat >"${dir}/go/internal/query/service.go" <<'GO'
package query

func Answer() int { return 42 }
GO
  cat >"${dir}/go/internal/query/service_test.go" <<'GO'
package query

import "testing"

func TestAnswer(t *testing.T) {
	if Answer() != 42 {
		t.Fatal("wrong answer")
	}
}
GO
  git_in "${dir}" add .
  git_in "${dir}" commit -q -m "prod change with unit test"
  local elapsed_ms
  elapsed_ms="$(python3 -c '
import subprocess, sys, time
t0 = time.monotonic()
rc = subprocess.run([sys.argv[1]], cwd=sys.argv[2], stdout=open(sys.argv[3], "w"), stderr=subprocess.STDOUT).returncode
ms = int((time.monotonic() - t0) * 1000)
print(ms)
sys.exit(rc)
' "${dir}/scripts/dev/prepush-proof-gate.sh" "${dir}" "${out}")"
  assert_contains "prepush-proof-gate: PASS" "${out}"
  assert_contains "focused-tests" "${out}"
  if [[ "${elapsed_ms}" -ge 1000 ]]; then
    echo "test-prepush-proof-gate: gate exceeded 1000ms budget (${elapsed_ms}ms)" >&2
    exit 1
  fi
  echo "test-prepush-proof-gate: single-run timing ${elapsed_ms}ms (<1000ms)"
}

# GREEN 3: doc-only diff passes cleanly.
test_green_doc_only() {
  local dir="${tmp_root}/green-docs"
  local out="${tmp_root}/green-docs.out"
  init_fixture_repo "${dir}"
  printf '# Notes\n' >"${dir}/README.md"
  git_in "${dir}" add README.md
  git_in "${dir}" commit -q -m "docs only"
  run_gate "${dir}" "${out}"
  assert_contains "prepush-proof-gate: PASS" "${out}"
  assert_contains "proofreq: none" "${out}"
}

# GREEN 4: ESHU_PREPUSH_ALLOW_NO_TEST_DIFF=1 overrides focused-tests check.
test_green_allow_no_test_diff() {
  local dir="${tmp_root}/green-allow-override"
  local out="${tmp_root}/green-allow-override.out"
  init_fixture_repo "${dir}"
  cat >"${dir}/go/internal/query/service.go" <<'GO'
package query

func Answer() int { return 42 }
GO
  git_in "${dir}" add .
  git_in "${dir}" commit -q -m "prod change with override"
  run_gate "${dir}" "${out}" env ESHU_PREPUSH_ALLOW_NO_TEST_DIFF=1
  assert_contains "prepush-proof-gate: PASS" "${out}"
}

test_red_unenrolled_live_test
test_red_unenrolled_dsn_test
test_red_readiness_disposable_trap
test_red_removed_sql_cte_ref
test_red_prod_without_tests
test_green_enrolled_live_test
test_green_prod_with_test_and_timing
test_green_doc_only
test_green_allow_no_test_diff

echo "test-prepush-proof-gate: all 9 RED/GREEN tests passed"
