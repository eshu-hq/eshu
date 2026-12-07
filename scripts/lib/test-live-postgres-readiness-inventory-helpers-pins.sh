#!/usr/bin/env bash
# Pin-freshness guard for the live-postgres-readiness helper shas
# (scripts/lib/live_postgres_readiness_inventory_helpers.py): that file is
# generated output — the consumer/helper sha pins must match the current
# EXPLAIN fixtures and helper sources, or the readiness ledger and the
# scheduled proof gates verify stale bytes. This mirror proves the
# derivation without Postgres, Docker, network, or a Go build: only bash,
# python3, and git are used.
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
generator="${repo_root}/scripts/generate-live-postgres-readiness.py"

fail() { printf 'test-live-postgres-readiness-inventory-helpers-pins: %s\n' "$*" >&2; exit 1; }

command -v python3 >/dev/null 2>&1 || fail "python3 is required"
command -v git >/dev/null 2>&1 || fail "git is required"
[[ -f "${generator}" ]] || fail "generator missing: ${generator}"

# pins-current: the committed helper shas regenerate to themselves.
out="$(python3 "${generator}" --check 2>&1)" || fail "helper pins are stale: ${out}"
[[ "${out}" == *"registration current"* ]] || fail "clean tree acknowledgement missing: ${out}"

# The helper pins the live EXPLAIN fixtures this lane edits: the consumer
# sha for the runtime filter plan proof must track the committed test file.
helper="scripts/lib/live_postgres_readiness_inventory_helpers.py"
test_file="go/internal/query/supply/chain/runtime_filter_plan_live_test.go"
wanted="$(python3 -c "import hashlib,sys; print(hashlib.sha256(open(sys.argv[1],'rb').read()).hexdigest())" "${repo_root}/${test_file}")"
grep -q "\"consumer_sha256\": \"${wanted}\"" "${repo_root}/${helper}" \
  || fail "helper pins a stale consumer sha for ${test_file}"
