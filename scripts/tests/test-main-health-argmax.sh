#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
#
# test-main-health-argmax.sh -- the oversized run-listing cases of
# scripts/tests/test-main-health.sh (#7111). Split out to keep that mirror under the
# repo's 500-line file cap.
#
# Sourced by scripts/tests/test-main-health.sh; not meant to run standalone. Expects
# the fixture builders of test-main-health-fake.sh and the `check` / `ok`
# helpers of the mirror.
#
# Why. The watcher once merged each run listing into its accumulator by
# passing the page as a `jq --argjson` argument. One argv string is capped
# (Linux MAX_ARG_STRLEN, 128 KiB; macOS caps the whole argv+env at ARG_MAX,
# 1 MiB), and exec reports E2BIG, which bash surfaces as exit 126 with
# "Argument list too long". A commit that a re-triggered workflow buried in
# runs made the listing that large, and the watcher failed on every event.
# These cases feed a listing over BOTH limits (a run object carries a
# `pad` field, so the size does not depend on which fields the real API
# returns) and assert the behaviour: the watcher completes and classifies the
# large listing correctly.

# case_dir and last_rc are set by the sourcing mirror and its fixture library.
# shellcheck disable=SC2154

# big_listing <newest-conclusion>: 95 superseded `Build Test` push runs, each
# ~14 KiB, so one 100-run listing page is ~1.3 MiB, above the macOS ARG_MAX
# and ten times the Linux per-argument cap; then the newest `Build Test` run
# with the given conclusion, plus a green Static Contract Gates and Frontend.
big_listing() {
	{
		local i
		for ((i = 1; i <= 95; i++)); do
			run "$((1000 + i))" 'Build Test' completed failure "${i}" 1
		done
		run 1 'Build Test' completed "$1" 200 1
		run 2 'Static Contract Gates' completed success
		run 3 'Frontend' completed success
	} | jq -c 'if .id > 1000 then .pad = ("x" * 14000) else . end' |
		jq -s '{workflow_runs: .}' >"${case_dir}/runs.json"
}

new_case argmax-green "${TIP}"
big_listing success
# 1048576 is the macOS ARG_MAX; the Linux per-argument cap (131072) is lower.
check "argmax fixture: the run listing exceeds both argv limits" \
	"$([ "$(wc -c <"${case_dir}/runs.json" | tr -d ' ')" -gt 1048576 ] && echo 0 || echo 1)"
run_watcher
check "argmax: a listing over the argv limit completes (exit 0)" "${last_rc}"
check "argmax: no 'Argument list too long' from any command" "$([ ! -s "${case_dir}/err.txt" ] || ! rg -q 'Argument list too long' "${case_dir}/err.txt" && echo 0 || echo 1)"
check "argmax: the superseded failures do not make a green tip red" "$(ok out_has 'state=green')"
check "argmax: a full listing is not reported truncated" "$(ok out_has ' truncated=false ')"

new_case argmax-red "${TIP}"
big_listing failure
failing_job 1 501 'go-core' $'##[error]Process completed with exit code 1.'
run_watcher
check "argmax red: a listing over the argv limit completes (exit 0)" "${last_rc}"
check "argmax red: the newest failing run is judged red" "$(ok out_has 'state=red')"
check "argmax red: exactly one issue naming the failing workflow" \
	"$([ "$(count_calls "${ISSUES_POST}")" -eq 1 ] && called 'Build Test.*go-core' && echo 0 || echo 1)"

# Multi-cron schedule isolation (#13612): an unrelated passing cron on the same
# workflow and tip SHA must not clear an earlier blocking/pending/cancelled
# scheduled job, while a later passing run of that same job clears it and an
# advisory-only failure never masks pending or unknown states.
new_case multi-cron-keeps-blocking-red "${TIP}"
set_runs "$(run 1 'Build Test' completed success)" \
	"$(run 2 'Static Contract Gates' completed success)" \
	"$(run 3 'Frontend' completed success)" \
	"$(run 40 'Security Scan' completed failure 10 1 schedule)" \
	"$(run 41 'Security Scan' completed success 11 1 schedule)"
cat >"${case_dir}/jobs-40.json" <<'JSON'
{"jobs":[
  {"id":401,"name":"gosec (Go static analysis)","status":"completed","conclusion":"failure","steps":[{"name":"Run gosec","conclusion":"failure"}]},
  {"id":402,"name":"Trivy image scan","status":"completed","conclusion":"skipped","steps":[]}
]}
JSON
printf '%s\n' '--- FAIL: TestGosecRule' >"${case_dir}/log-401.txt"
cat >"${case_dir}/jobs-41.json" <<'JSON'
{"jobs":[
  {"id":411,"name":"gosec (Go static analysis)","status":"completed","conclusion":"skipped","steps":[]},
  {"id":412,"name":"Trivy image scan","status":"completed","conclusion":"success","steps":[]}
]}
JSON
run_watcher
check "multi-cron: later passing unrelated cron does not clear earlier registered blocking failure" "$(ok out_has 'state=red')"
check "multi-cron: issue cites the failing registered blocking job" "$(ok rg -qF 'gosec (Go static analysis)' "${case_dir}/last-body.txt")"

new_case multi-cron-clears-same-job-pass "${TIP}"
set_runs "$(run 1 'Build Test' completed success)" \
	"$(run 2 'Static Contract Gates' completed success)" \
	"$(run 3 'Frontend' completed success)" \
	"$(run 50 'Security Scan' completed failure 10 1 schedule)" \
	"$(run 51 'Security Scan' completed success 11 1 schedule)" \
	"$(run 52 'Security Scan' completed success 12 1 schedule)"
cat >"${case_dir}/jobs-50.json" <<'JSON'
{"jobs":[
  {"id":501,"name":"gosec (Go static analysis)","status":"completed","conclusion":"failure","steps":[]},
  {"id":502,"name":"Trivy image scan","status":"completed","conclusion":"skipped","steps":[]}
]}
JSON
cat >"${case_dir}/jobs-51.json" <<'JSON'
{"jobs":[
  {"id":511,"name":"gosec (Go static analysis)","status":"completed","conclusion":"skipped","steps":[]},
  {"id":512,"name":"Trivy image scan","status":"completed","conclusion":"success","steps":[]}
]}
JSON
cat >"${case_dir}/jobs-52.json" <<'JSON'
{"jobs":[
  {"id":521,"name":"gosec (Go static analysis)","status":"completed","conclusion":"success","steps":[]},
  {"id":522,"name":"Trivy image scan","status":"completed","conclusion":"skipped","steps":[]}
]}
JSON
run_watcher
check "multi-cron: subsequent passing run of the failed job clears red to green" "$(ok out_has 'state=green')"

new_case multi-cron-advisory-stays-green "${TIP}"
set_runs "$(run 1 'Build Test' completed success)" \
	"$(run 2 'Static Contract Gates' completed success)" \
	"$(run 3 'Frontend' completed success)" \
	"$(run 60 'Security Scan' completed failure 10 1 schedule)" \
	"$(run 61 'Security Scan' completed success 11 1 schedule)"
cat >"${case_dir}/jobs-60.json" <<'JSON'
{"jobs":[
  {"id":601,"name":"Trivy image scan","status":"completed","conclusion":"failure","steps":[]},
  {"id":602,"name":"gosec (Go static analysis)","status":"completed","conclusion":"skipped","steps":[]}
]}
JSON
cat >"${case_dir}/jobs-61.json" <<'JSON'
{"jobs":[
  {"id":611,"name":"Trivy image scan","status":"completed","conclusion":"skipped","steps":[]},
  {"id":612,"name":"gosec (Go static analysis)","status":"completed","conclusion":"success","steps":[]}
]}
JSON
run_watcher
check "multi-cron: advisory-only earlier schedule failure stays green" "$(ok out_has 'state=green')"

new_case multi-cron-advisory-then-pending "${TIP}"
set_runs "$(run 1 'Build Test' completed success)" \
	"$(run 2 'Static Contract Gates' completed success)" \
	"$(run 3 'Frontend' completed success)" \
	"$(run 70 'Security Scan' completed failure 10 1 schedule)" \
	"$(run 71 'Security Scan' in_progress '' 11 1 schedule)"
cat >"${case_dir}/jobs-70.json" <<'JSON'
{"jobs":[
  {"id":701,"name":"Trivy image scan","status":"completed","conclusion":"failure","steps":[]},
  {"id":702,"name":"gosec (Go static analysis)","status":"completed","conclusion":"skipped","steps":[]}
]}
JSON
cat >"${case_dir}/jobs-71.json" <<'JSON'
{"jobs":[
  {"id":711,"name":"Trivy image scan","status":"completed","conclusion":"skipped","steps":[]},
  {"id":712,"name":"gosec (Go static analysis)","status":"in_progress","conclusion":null,"steps":[]}
]}
JSON
run_watcher
check "multi-cron: advisory failure followed by in-progress blocking job stays pending" "$(ok out_has 'state=pending')"

new_case multi-cron-advisory-then-cancelled "${TIP}"
set_runs "$(run 1 'Build Test' completed success)" \
	"$(run 2 'Static Contract Gates' completed success)" \
	"$(run 3 'Frontend' completed success)" \
	"$(run 80 'Security Scan' completed failure 10 1 schedule)" \
	"$(run 81 'Security Scan' completed cancelled 11 1 schedule)"
cat >"${case_dir}/jobs-80.json" <<'JSON'
{"jobs":[
  {"id":801,"name":"Trivy image scan","status":"completed","conclusion":"failure","steps":[]},
  {"id":802,"name":"gosec (Go static analysis)","status":"completed","conclusion":"skipped","steps":[]}
]}
JSON
cat >"${case_dir}/jobs-81.json" <<'JSON'
{"jobs":[
  {"id":811,"name":"Trivy image scan","status":"completed","conclusion":"skipped","steps":[]},
  {"id":812,"name":"gosec (Go static analysis)","status":"completed","conclusion":"cancelled","steps":[]}
]}
JSON
run_watcher
check "multi-cron: advisory failure followed by cancelled blocking job stays unknown" "$(ok out_has 'state=unknown')"

new_case multi-cron-cancelled-then-passing "${TIP}"
set_runs "$(run 1 'Build Test' completed success)" \
	"$(run 2 'Static Contract Gates' completed success)" \
	"$(run 3 'Frontend' completed success)" \
	"$(run 90 'Security Scan' completed cancelled 10 1 schedule)" \
	"$(run 91 'Security Scan' completed success 11 1 schedule)"
cat >"${case_dir}/jobs-90.json" <<'JSON'
{"jobs":[
  {"id":901,"name":"gosec (Go static analysis)","status":"completed","conclusion":"cancelled","steps":[]},
  {"id":902,"name":"Trivy image scan","status":"completed","conclusion":"skipped","steps":[]}
]}
JSON
cat >"${case_dir}/jobs-91.json" <<'JSON'
{"jobs":[
  {"id":911,"name":"gosec (Go static analysis)","status":"completed","conclusion":"skipped","steps":[]},
  {"id":912,"name":"Trivy image scan","status":"completed","conclusion":"success","steps":[]}
]}
JSON
run_watcher
check "multi-cron: cancelled cron followed by unrelated passing cron stays unknown" "$(ok out_has 'state=unknown')"

# Dynamic matrix job-key prefix resolution (#13612): a blocking:false gate
# naming a matrix job key (whose YAML name has ` (${{`) claims every concrete
# shard display name (`<prefix> (k/N)`) as advisory rather than blocking red.
dyn_policy="${work}/dyn-matrix-policy"
cp -R "${policy_root}" "${dyn_policy}"
cat >>"${dyn_policy}/.github/workflows/security-scan.yml" <<'YAML'
jobs:
  dynamic-shards:
    name: dynamic-scan (postgres18) shard (${{ matrix.shard }}/${{ matrix.total }})
YAML
cat >>"${dyn_policy}/specs/ci-gates.v1.yaml" <<'YAML'
  - id: dynamic-shards-advisory
    name: Dynamic matrix advisory fixture
    category: exactness
    tier: ci-heavy
    blocking: false
    triggers: [go/**]
    ci: {workflow: security-scan.yml, job: "dynamic-scan aggregate", check_names: ["dynamic-scan aggregate", "dynamic-shards"]}
    ci_only_reason: "fixture runs on CI"
YAML
new_case dyn-matrix-advisory "${TIP}"
set_runs "$(run 1 'Build Test' completed success)" \
	"$(run 2 'Static Contract Gates' completed success)" \
	"$(run 3 'Frontend' completed success)" \
	"$(run 70 'Security Scan' completed failure 10 1 schedule)"
failing_job 70 701 'dynamic-scan (postgres18) shard (3/8)' '--- FAIL: TestShard'
policy_root="${dyn_policy}" run_watcher
policy_root="${work}/policy"
check "dynamic matrix: advisory job-key prefix claims concrete shard as green (advisory)" "$(ok out_has 'state=green')"
check "dynamic matrix: advisory shard opens no issue" "$(ok not_called "${ISSUES_POST}")"

# Multiple distinct blocking schedule failures on the same tip SHA (#13612):
# every distinct failing blocking run_id must be reported in the issue body,
# while red_set still lists the workflow once.
new_case multi-cron-multiple-blocking-runs "${TIP}"
set_runs "$(run 1 'Build Test' completed success)" \
	"$(run 2 'Static Contract Gates' completed success)" \
	"$(run 3 'Frontend' completed success)" \
	"$(run 100 'Security Scan' completed failure 10 1 schedule)" \
	"$(run 101 'Security Scan' completed failure 11 1 schedule)"
cat >"${case_dir}/jobs-100.json" <<'JSON'
{"jobs":[
  {"id":1001,"name":"gosec (Go static analysis)","status":"completed","conclusion":"failure","steps":[{"name":"Run gosec","conclusion":"failure"}]}
]}
JSON
printf '%s\n' '--- FAIL: TestGosecRun100' >"${case_dir}/log-1001.txt"
cat >"${case_dir}/jobs-101.json" <<'JSON'
{"jobs":[
  {"id":1011,"name":"go-deadcode","status":"completed","conclusion":"failure","steps":[{"name":"Run deadcode","conclusion":"failure"}]}
]}
JSON
printf '%s\n' '--- FAIL: TestDeadcodeRun101' >"${case_dir}/log-1011.txt"
run_watcher
check "multi-cron multi-run: stays red when two distinct blocking schedule runs fail" "$(ok out_has 'state=red')"
check "multi-cron multi-run: issue body reports first failing run" "$(ok rg -qF 'TestGosecRun100' "${case_dir}/last-body.txt")"
check "multi-cron multi-run: issue body reports second failing run" "$(ok rg -qF 'TestDeadcodeRun101' "${case_dir}/last-body.txt")"
check "multi-cron multi-run: red_set deduplicates workflow name" "$(ok rg -qF '<!-- main-health:red=["Security Scan"] -->' "${case_dir}/last-body.txt")"

# Dynamic matrix advisory prefix inside multi-cron reconciliation (#13612).
new_case multi-cron-dyn-matrix-advisory "${TIP}"
set_runs "$(run 1 'Build Test' completed success)" \
	"$(run 2 'Static Contract Gates' completed success)" \
	"$(run 3 'Frontend' completed success)" \
	"$(run 110 'Security Scan' completed failure 10 1 schedule)" \
	"$(run 111 'Security Scan' completed success 11 1 schedule)"
cat >"${case_dir}/jobs-110.json" <<'JSON'
{"jobs":[
  {"id":1101,"name":"dynamic-scan (postgres18) shard (2/8)","status":"completed","conclusion":"failure","steps":[]},
  {"id":1102,"name":"gosec (Go static analysis)","status":"completed","conclusion":"skipped","steps":[]}
]}
JSON
cat >"${case_dir}/jobs-111.json" <<'JSON'
{"jobs":[
  {"id":1111,"name":"dynamic-scan (postgres18) shard (2/8)","status":"completed","conclusion":"skipped","steps":[]},
  {"id":1112,"name":"gosec (Go static analysis)","status":"completed","conclusion":"success","steps":[]}
]}
JSON
policy_root="${dyn_policy}" run_watcher
policy_root="${work}/policy"
check "multi-cron dynamic matrix: advisory prefix stays green across cron ticks" "$(ok out_has 'state=green')"
