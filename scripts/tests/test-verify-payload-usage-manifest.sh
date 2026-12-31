#!/usr/bin/env bash
# Test mirror for scripts/verify/payload-usage-manifest.sh. Drives the real
# verify script and the real CLI (not a re-implementation of their logic)
# against the checked-in schema (temporarily mutated and restored), proving
# the issue #4573 fixture cases:
#   (a) forward-safe: the real repo state passes today -> pass
#   (b) failing-first: dropping a declared field a real handler still reads
#       -> fail, naming the handler file, fact kind, and field
#   (c) manifest generation is idempotent (re-running -> no diff)
#   (d) CI/workflow triggers watch every payload-usage surface
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
tmp_root="$(mktemp -d)"
trap 'rm -rf "$tmp_root"' EXIT

pass=0
fail=0

check() {
  local desc="$1"
  local status="$2"
  if [ "$status" -eq 0 ]; then
    printf 'PASS: %s\n' "$desc"
    pass=$((pass + 1))
  else
    printf 'FAIL: %s\n' "$desc"
    fail=$((fail + 1))
  fi
}

# run_gate runs the real verify script with stdin closed, capturing combined
# output to $1 and the exit code into the global rc variable, without ever
# combining a command substitution and a pipe/redirect in one compound
# expression (kept deliberately simple and sequential; a compound `cmd1 | rg
# -q ... && cmd2` chain was found to hang intermittently in this harness).
rc=0
run_gate() {
  local out_file="$1"
  rc=0
  ESHU_PAYLOAD_USAGE_MANIFEST_REPO_ROOT="$repo_root" \
    bash "$repo_root/scripts/verify/payload-usage-manifest.sh" </dev/null >"$out_file" 2>&1 || rc=$?
}

# --- (a) forward-safe: the real repository state passes the gate today ---
out_a_file="${tmp_root}/gate_output_a.txt"
run_gate "$out_a_file"
if [ "$rc" -eq 0 ]; then
  check "real repository state passes the gate (forward-safe case)" 0
else
  cat "$out_a_file" >&2
  check "real repository state passes the gate (forward-safe case)" 1
fi

# --- (b) failing-first: drop a declared field a real handler still reads ---
# aws_resource.v1.schema.json declares "resource_type" as required; every
# migrated aws_resource consumer reads resource.ResourceType (see
# go/internal/reducer/cloud/aws_resource_materialization.go's cloudResourceNodeRow
# and go/internal/reducer/cloud/aws_relationship_join.go's resource-uid helper).
# Copying the pinned eshu-sdk/factschema schema dir into a temp directory and
# dropping resource_type there must fail the CLI gate and name the field, the
# fact kind, and at least one real handler file — never mutating the read-only
# Go module cache.
factschema_mod_dir="$(cd "${repo_root}/go" && go list -mod=readonly -m -f '{{.Dir}}' github.com/eshu-hq/eshu-sdk/factschema)"
tmp_schema_dir="${tmp_root}/schema"
cp -R "${factschema_mod_dir}/schema" "$tmp_schema_dir"
chmod -R u+w "$tmp_schema_dir"
schema_path="${tmp_schema_dir}/aws_resource.v1.schema.json"
broken_schema="${tmp_root}/aws_resource.v1.schema.broken.json"
jq 'del(.properties.resource_type) | .required |= map(select(. != "resource_type"))' \
  <"$schema_path" >"$broken_schema"
mv "$broken_schema" "$schema_path"

out_b_file="${tmp_root}/gate_output_b.txt"
rc=0
(
  cd "${repo_root}/go/tools"
  go run ./cmd/payload-usage-manifest -repo-root "$repo_root" -mode gate -schema-dir "$tmp_schema_dir" </dev/null
) >"$out_b_file" 2>&1 || rc=$?

b_ok=1
if [ "$rc" -eq 0 ]; then
  b_ok=0
fi
if ! rg -q 'ResourceType' "$out_b_file"; then
  b_ok=0
fi
if ! rg -q 'FactKindAWSResource' "$out_b_file"; then
  b_ok=0
fi
if ! rg -q 'aws_resource_materialization\.go' "$out_b_file"; then
  b_ok=0
fi
if [ "$b_ok" -eq 1 ]; then
  check "dropping a field a real handler reads fails and names handler + kind + field" 0
else
  cat "$out_b_file" >&2
  check "dropping a field a real handler reads fails and names handler + kind + field" 1
fi

# --- (c) manifest generation is idempotent ---
gen_dir="${tmp_root}/gen"
mkdir -p "$gen_dir"
(
  cd "${repo_root}/go/tools"
  go run ./cmd/payload-usage-manifest -repo-root "$repo_root" -mode generate -out "${gen_dir}/manifest.json" </dev/null
)
cp "${gen_dir}/manifest.json" "${gen_dir}/manifest.json.bak"
(
  cd "${repo_root}/go/tools"
  go run ./cmd/payload-usage-manifest -repo-root "$repo_root" -mode generate -out "${gen_dir}/manifest.json" </dev/null
)
if cmp -s "${gen_dir}/manifest.json" "${gen_dir}/manifest.json.bak"; then
  check "generator is idempotent on a clean re-run" 0
else
  check "generator is idempotent on a clean re-run" 1
fi

# --- (d) trigger coverage: every checked source surface wakes the gate ---
workflow="${repo_root}/.github/workflows/ci.yml"
registry="${tmp_root}/ci-gates.flat.yaml"
. "${repo_root}/scripts/lib/common/ci-gates-resolved-fixtures.sh"
ci_gates_flat_view "${repo_root}/specs/ci-gates.v1.yaml" "${registry}" "${repo_root}"
triggers_ok=0
for watched_path in \
  'go/internal/reducer/**' \
  'go/internal/graph/**' \
  'go/internal/graph/edgetype/**' \
  'go/internal/correlation/pack/**' \
  'go/internal/correlation/pack/bundled/**' \
  'go/internal/projector/**' \
  'go/internal/storage/postgres/**' \
  'go/internal/relationships/**' \
  'go/internal/replay/**' \
  'go/go.mod' \
  'go/go.sum' \
  'go/tools/internal/payloadusage/**' \
  'go/tools/cmd/payload-usage-manifest/**' \
  'specs/schemas/correlation-pack.v1.schema.json'; do
  if ! rg -F -q -- "- '${watched_path}'" "$workflow"; then
    printf 'missing workflow payload filter: %s\n' "$watched_path" >&2
    triggers_ok=1
  fi
  if ! rg -F -q "\"${watched_path}\"" "$registry"; then
    printf 'missing registry trigger: %s\n' "$watched_path" >&2
    triggers_ok=1
  fi
done
if ! rg -q "if: .*contains\(fromJSON\(needs\.pr-plan\.outputs\.jobs \|\| '\{\}'\)\['ci\.yml'\], 'payload-test-mirror'\)" "$workflow"; then
  printf 'payload-usage planned PR route is incomplete\n' >&2
  triggers_ok=1
fi
check "workflow and ci-gate registry watch every payload-usage surface" "$triggers_ok"

# --- (e) correlation-pack/v1 payload field typo fails the CLI gate closed ---
tmp_packs_dir="${tmp_root}/packs"
mkdir -p "$tmp_packs_dir"
sed 's/fact\.attributes\.logging_target_bucket/fact.attributes.logging_target_bucket_typo/' \
  "${repo_root}/go/internal/correlation/pack/bundled/aws/s3_logs_to.yaml" \
  >"${tmp_packs_dir}/s3_logs_to.yaml"
out_e_file="${tmp_root}/gate_output_e.txt"
rc=0
(
  cd "${repo_root}/go/tools"
  go run ./cmd/payload-usage-manifest -repo-root "$repo_root" -mode gate -packs-dir "$tmp_packs_dir" </dev/null
) >"$out_e_file" 2>&1 || rc=$?
e_ok=1
if [ "$rc" -eq 0 ]; then
  e_ok=0
fi
if ! rg -q 'logging_target_bucket_typo' "$out_e_file"; then
  e_ok=0
fi
if [ "$e_ok" -eq 1 ]; then
  check "correlation-pack/v1 payload field typo fails the CLI gate closed" 0
else
  cat "$out_e_file" >&2
  check "correlation-pack/v1 payload field typo fails the CLI gate closed" 1
fi

printf '\n%d passed, %d failed\n' "$pass" "$fail"
[ "$fail" -eq 0 ]
