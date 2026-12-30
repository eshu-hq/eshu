#!/usr/bin/env bash
set -euo pipefail

repo_root="$(git rev-parse --show-toplevel)"
workflow="${repo_root}/.github/workflows/contracts.yml"
caller="${repo_root}/.github/workflows/test.yml"
fragment="${repo_root}/specs/ci/pr-workflows.d/contracts.yml"

failures=0

record_pass() {
  printf 'ok - %s\n' "$1"
}

record_fail() {
  printf 'not ok - %s\n' "$1" >&2
  failures=$((failures + 1))
}

require_regex() {
  local description="$1"
  local pattern="$2"

  if rg -q "${pattern}" "${workflow}"; then
    record_pass "${description}"
  else
    record_fail "${description}"
  fi
}

# Job-scoped checks (#13612): contracts.yml hosts several folded gates
# beside product-claims, so assertions about the product-claim job must
# read only its block. A whole-file check false-fires on the sibling
# capability-verify job, which legitimately runs `-mode docs`.
require_job_literal() {
  local description="$1"
  local literal="$2"

  if printf '%s\n' "${product_claims_job}" | rg -q -F "${literal}"; then
    record_pass "${description}"
  else
    record_fail "${description}"
  fi
}

refuse_job_literal() {
  local description="$1"
  local literal="$2"

  if printf '%s\n' "${product_claims_job}" | rg -q -F "${literal}"; then
    record_fail "${description}"
  else
    record_pass "${description}"
  fi
}

if [[ -f "${workflow}" ]]; then
  record_pass "product claim ledger workflow exists"
else
  record_fail "product claim ledger workflow exists"
  exit 1
fi

# The product-claims job block: from its two-space job key until the next
# two-space key or section comment. Job content is indented deeper, and an
# empty extraction fails the scoped checks below closed.
product_claims_job="$(awk '
  /^  product-claims:/ { in_job = 1; print; next }
  in_job && /^  [^[:space:]]/ { exit }
  in_job { print }
' "${workflow}")"

if rg -q '^  workflow_call:$' "${workflow}" &&
  rg -q '^  synchronize: true$' "${fragment}" &&
  rg -q '^  - product-claims$' "${fragment}" &&
  rg -q 'call-contracts:.*uses: ./\.github/workflows/contracts.yml' "${caller}" &&
  rg -q "if: .*contains\(fromJSON\(needs.pr-plan.outputs.workflows || '\[\]'\), 'contracts.yml'\)" "${caller}" &&
  rg -q "if: .*contains\(fromJSON\(inputs.plan_jobs || '\[\]'\), 'product-claims'\)" "${workflow}"; then
  record_pass "planned pull requests route to the selected product claim job"
else
  record_fail "planned pull requests route to the selected product claim job"
fi
require_regex "workflow runs on main pushes" '^  push:$'
require_regex "workflow supports manual dispatch" '^  workflow_dispatch:$'
require_regex "workflow has scheduled verification" '^  schedule:$'
require_job_literal "workflow grants read-only issue access" '  issues: read'
require_job_literal "workflow enables live issue verification" 'ESHU_VERIFY_PRODUCT_CLAIM_ISSUES_LIVE: "1"'
require_job_literal "workflow verifies product claims through the narrower product-claims mode" 'go run ./cmd/capability-inventory -mode product-claims'
require_job_literal "workflow uploads failure logs" 'name: product-claim-ledger-report'

# #4073: the product-claims job must not repeat the full docs-tree scan
# that this workflow's capability-verify job already runs on every PR via
# `-mode docs`. It uses the narrower `-mode product-claims` guard instead,
# checked above. Scoped to the job block (#13612): the docs-mode command
# is expected elsewhere in contracts.yml, just not in this job.
refuse_job_literal "workflow does not repeat the full docs-mode scan" 'go run ./cmd/capability-inventory -mode docs'

# #4073: one product-claim verify step now covers every trigger event
# (pull_request, push, schedule, workflow_dispatch), so the Actions token is
# passed exactly once instead of split across a PR-only and a trusted-event
# step.
token_count="$(printf '%s\n' "${product_claims_job}" | rg -n -F 'GITHUB_TOKEN: ${{ github.token }}' | wc -l | tr -d ' ')"
if [[ "${token_count}" -eq 1 ]]; then
  record_pass "live issue verification passes the Actions token exactly once for every triggering event"
else
  record_fail "live issue verification passes the Actions token exactly once for every triggering event"
fi

if [[ "${failures}" -ne 0 ]]; then
  printf 'product claim ledger workflow contract failed with %d finding(s)\n' "${failures}" >&2
  exit 1
fi

printf 'product claim ledger workflow contract passed\n'
