#!/usr/bin/env bash
# Focused contract test for scripts/run/live-postgres-readiness-tests.sh.
# The retired --calibration flag must fail closed as an unknown argument
# before any go test starts.
set -euo pipefail

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
repo_root="$(cd "${script_dir}/../../.." && pwd)"
runner="${repo_root}/scripts/run/live-postgres-readiness-tests.sh"

fail() {
  printf 'test-live-postgres-readiness-tests: FAIL: %s\n' "$*" >&2
  exit 1
}

out="$(bash "${runner}" --calibration --shard 1/8 --report /tmp/retired-calibration.json --head a000000000000000000000000000000000000000 2>&1)" &&
  fail "retired --calibration flag was accepted"
[[ "${out}" == *"unknown argument: --calibration"* ]] ||
  fail "retired --calibration not named: ${out}"

printf 'test-live-postgres-readiness-tests: PASS\n'
