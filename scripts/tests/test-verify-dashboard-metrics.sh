#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
#
# test-verify-dashboard-metrics.sh — hermetic self-test for
# scripts/verify-dashboard-metrics.sh. Proves:
#   1. Valid dashboard passes (counters, gauges, unit-suffixed histograms,
#      runtime metrics, standard go_*/process_*/up, datasource vars skipped).
#   2. Orphan / unregistered eshu_* metric fails in panel expr and label_values.
#   3. Comment-only (// and /* */) and *_test.go Go registrations fail.
#   4. Bare histogram name fails in PromQL expr and in label_values().
#   5. Real repository tree passes.
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
verifier="${repo_root}/scripts/verify-dashboard-metrics.sh"

tmp_root="$(mktemp -d)"
trap 'rm -rf "${tmp_root}"' EXIT

PASS=0
FAIL=0

record_pass() { PASS=$((PASS + 1)); printf 'ok - %s\n' "$1"; }
record_fail() { FAIL=$((FAIL + 1)); printf 'not ok - %s\n' "$1" >&2; }

make_fixture() {
  local dir="$1"
  mkdir -p "${dir}/go/internal/telemetry" "${dir}/go/internal/runtime" "${dir}/docs/dashboards"
  printf '%s\n' \
    'package telemetry' \
    'func register(m meter) {' \
    '  _, _ = m.Int64Counter("eshu_dp_items_processed_total")' \
    '  _, _ = m.Int64Counter("eshu_dp_events_sent")' \
    '  _, _ = m.Int64Gauge("eshu_dp_queue_depth")' \
    '  _, _ = m.Float64Histogram("eshu_dp_query_duration", WithUnit("s"))' \
    '  _, _ = m.Int64Histogram("eshu_dp_payload_size", WithUnit("By"))' \
    '  // _, _ = m.Int64Counter("eshu_dp_line_comment_only_total")' \
    '  /* _, _ = m.Int64Gauge("eshu_dp_block_comment_only") */' \
    '}' \
    > "${dir}/go/internal/telemetry/instruments.go"
  printf '%s\n' \
    'package telemetry' \
    'func registerTest(m meter) { _, _ = m.Int64Counter("eshu_dp_test_only_total") }' \
    > "${dir}/go/internal/telemetry/instruments_test.go"
  printf '%s\n' \
    'package runtime' \
    'func render() { writeGauge("eshu_runtime_health_state", nil, "1") }' \
    > "${dir}/go/internal/runtime/metrics.go"
}

run_case() {
  local dir="$1"
  local out_file="$2"
  ESHU_DASHBOARD_METRICS_REPO_ROOT="${dir}" bash "${verifier}" >"${out_file}" 2>&1
}

# Case 1: clean pass on valid dashboard.
case1="${tmp_root}/case1"
make_fixture "${case1}"
printf '%s\n' \
  '{"title":"Valid","panels":[' \
  '  {"id":1,"title":"Counters & Gauges","targets":[' \
  '    {"expr":"rate(eshu_dp_items_processed_total[5m]) + rate(eshu_dp_events_sent_total[5m])"},' \
  '    {"expr":"eshu_dp_queue_depth + eshu_runtime_health_state + go_goroutines + process_resident_memory_bytes + up"}' \
  '  ]},' \
  '  {"id":2,"title":"Histograms","targets":[' \
  '    {"expr":"histogram_quantile(0.95, rate(eshu_dp_query_duration_seconds_bucket[5m]))"},' \
  '    {"expr":"rate(eshu_dp_query_duration_seconds_sum[5m]) / rate(eshu_dp_query_duration_seconds_count[5m])"},' \
  '    {"expr":"histogram_quantile(0.5, rate(eshu_dp_payload_size_bytes_bucket[5m]))"}' \
  '  ]}' \
  '],"templating":{"list":[' \
  '  {"name":"ds","type":"datasource","query":"prometheus"},' \
  '  {"name":"svc","type":"query","query":{"query":"label_values(eshu_dp_query_duration_seconds_count, service_name)"}}' \
  ']}}' \
  > "${case1}/docs/dashboards/valid.json"
if run_case "${case1}" "${tmp_root}/case1.out"; then
  record_pass "valid dashboard passes"
else
  cat "${tmp_root}/case1.out" >&2
  record_fail "valid dashboard should pass"
fi

# Case 2: fail on orphan / unregistered metric in panel expr.
case2="${tmp_root}/case2"
make_fixture "${case2}"
printf '%s\n' \
  '{"title":"Orphan","panels":[{"id":1,"title":"Bad","targets":[{"expr":"rate(eshu_dp_does_not_exist_total[5m])"}]}]}' \
  > "${case2}/docs/dashboards/orphan.json"
if ! run_case "${case2}" "${tmp_root}/case2.out" \
   && rg -q "unregistered metric 'eshu_dp_does_not_exist_total'" "${tmp_root}/case2.out"; then
  record_pass "orphan metric in panel expr fails"
else
  cat "${tmp_root}/case2.out" >&2
  record_fail "orphan metric in panel expr should fail"
fi

# Case 3a: fail on line-comment-only Go registration.
case3a="${tmp_root}/case3a"
make_fixture "${case3a}"
printf '%s\n' \
  '{"title":"CommentLine","panels":[{"id":1,"title":"Bad","targets":[{"expr":"rate(eshu_dp_line_comment_only_total[5m])"}]}]}' \
  > "${case3a}/docs/dashboards/comment-line.json"
if ! run_case "${case3a}" "${tmp_root}/case3a.out" \
   && rg -q "unregistered metric 'eshu_dp_line_comment_only_total'" "${tmp_root}/case3a.out"; then
  record_pass "line-comment-only Go registration fails"
else
  cat "${tmp_root}/case3a.out" >&2
  record_fail "line-comment-only Go registration should fail"
fi

# Case 3b: fail on block-comment-only Go registration.
case3b="${tmp_root}/case3b"
make_fixture "${case3b}"
printf '%s\n' \
  '{"title":"CommentBlock","panels":[{"id":1,"title":"Bad","targets":[{"expr":"eshu_dp_block_comment_only"}]}]}' \
  > "${case3b}/docs/dashboards/comment-block.json"
if ! run_case "${case3b}" "${tmp_root}/case3b.out" \
   && rg -q "unregistered metric 'eshu_dp_block_comment_only'" "${tmp_root}/case3b.out"; then
  record_pass "block-comment-only Go registration fails"
else
  cat "${tmp_root}/case3b.out" >&2
  record_fail "block-comment-only Go registration should fail"
fi

# Case 3c: fail on *_test.go-only registration.
case3c="${tmp_root}/case3c"
make_fixture "${case3c}"
printf '%s\n' \
  '{"title":"TestOnly","panels":[{"id":1,"title":"Bad","targets":[{"expr":"rate(eshu_dp_test_only_total[5m])"}]}]}' \
  > "${case3c}/docs/dashboards/test-only.json"
if ! run_case "${case3c}" "${tmp_root}/case3c.out" \
   && rg -q "unregistered metric 'eshu_dp_test_only_total'" "${tmp_root}/case3c.out"; then
  record_pass "test-file-only Go registration fails"
else
  cat "${tmp_root}/case3c.out" >&2
  record_fail "test-file-only Go registration should fail"
fi

# Case 4a: fail on bare histogram name in PromQL expr.
case4a="${tmp_root}/case4a"
make_fixture "${case4a}"
printf '%s\n' \
  '{"title":"BareHistExpr","panels":[{"id":1,"title":"Bad","targets":[{"expr":"rate(eshu_dp_query_duration_seconds[5m])"}]}]}' \
  > "${case4a}/docs/dashboards/bare-hist-expr.json"
if ! run_case "${case4a}" "${tmp_root}/case4a.out" \
   && rg -q "bare histogram metric 'eshu_dp_query_duration_seconds'" "${tmp_root}/case4a.out"; then
  record_pass "bare histogram name in PromQL expr fails"
else
  cat "${tmp_root}/case4a.out" >&2
  record_fail "bare histogram name in PromQL expr should fail"
fi

# Case 4b: fail on bare histogram name in label_values().
case4b="${tmp_root}/case4b"
make_fixture "${case4b}"
printf '%s\n' \
  '{"title":"BareHistVar","panels":[],"templating":{"list":[{"name":"svc","type":"query","query":"label_values(eshu_dp_query_duration_seconds, service_name)"}]}}' \
  > "${case4b}/docs/dashboards/bare-hist-var.json"
if ! run_case "${case4b}" "${tmp_root}/case4b.out" \
   && rg -q "bare histogram metric 'eshu_dp_query_duration_seconds'" "${tmp_root}/case4b.out"; then
  record_pass "bare histogram name in label_values() fails"
else
  cat "${tmp_root}/case4b.out" >&2
  record_fail "bare histogram name in label_values() should fail"
fi

# Case 5: real repository passes.
if bash "${verifier}" >"${tmp_root}/case5.out" 2>&1; then
  record_pass "committed repository dashboards pass"
else
  cat "${tmp_root}/case5.out" >&2
  record_fail "committed repository dashboards should pass"
fi

if [ "${FAIL}" -ne 0 ]; then
  printf 'verify-dashboard-metrics tests FAILED: %d/%d\n' "${FAIL}" "$((PASS + FAIL))" >&2
  exit 1
fi

printf 'verify-dashboard-metrics tests passed: %d/%d\n' "${PASS}" "$((PASS + FAIL))"
