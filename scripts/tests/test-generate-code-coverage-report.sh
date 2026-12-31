#!/usr/bin/env bash
# Static and fixture-backed mirror for the public Go code-coverage report.
# Fast, credential-free, Docker-free: it proves the generator contract, workflow
# wiring, README badge/link, docs nav entry, and fixture rendering shape.
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
generator="${repo_root}/scripts/generate/code-coverage-report.sh"
workflow="${repo_root}/.github/workflows/maintenance-scheduled.yml"
report="${repo_root}/docs/public/reference/code-coverage.md"
shield="${repo_root}/docs/public/reference/code-coverage-shield.json"
registry="${repo_root}/specs/ci-gates.v1.yaml"

tmp_root="$(mktemp -d)"
trap 'rm -rf "${tmp_root}"' EXIT
. "${repo_root}/scripts/lib/common/ci-gates-resolved-fixtures.sh"
registry="${tmp_root}/ci-gates.flat.yaml"
ci_gates_flat_view "${repo_root}/specs/ci-gates.v1.yaml" "${registry}" "${repo_root}"

PASS=0
FAIL=0

record_pass() { PASS=$((PASS + 1)); printf 'ok - %s\n' "$1"; }
record_fail() { FAIL=$((FAIL + 1)); printf 'not ok - %s\n' "$1" >&2; }

require() {
	local label="$1" needle="$2" file="$3"
	if rg --fixed-strings --quiet -- "${needle}" "${file}"; then
		record_pass "${label}"
	else
		record_fail "missing ${label}: ${needle}"
	fi
}

require_jq() {
	if ! command -v jq >/dev/null 2>&1; then
		printf 'skip - jq is not installed; cannot validate generated shield JSON\n' >&2
		exit 0
	fi
}

require_jq

if [[ -f "${generator}" && -x "${generator}" ]]; then
	record_pass "generator exists and is executable"
else
	record_fail "generator must exist and be executable"
fi
bash -n "${generator}" 2>/dev/null && record_pass "generator has valid shell syntax" || record_fail "generator shell syntax is invalid"

fixture_profile="${tmp_root}/coverage.out"
cat >"${fixture_profile}" <<'PROFILE'
mode: count
go/internal/covered/covered.go:1.1,2.1 2 1
go/internal/uncovered/uncovered.go:1.1,2.1 4 0
go/internal/generated/service.pb.go:1.1,2.1 8 0
go/internal/fixtures/testdata/sample.go:1.1,2.1 8 0
PROFILE

out_report="${tmp_root}/code-coverage.md"
out_shield="${tmp_root}/code-coverage-shield.json"
if ESHU_CODE_COVERAGE_RUN_TESTS=0 \
	ESHU_CODE_COVERAGE_PROFILE_IN="${fixture_profile}" \
	ESHU_CODE_COVERAGE_REPORT_OUT="${out_report}" \
	ESHU_CODE_COVERAGE_SHIELD_OUT="${out_shield}" \
	"${generator}" >/dev/null 2>"${tmp_root}/generator.err"; then
	record_pass "generator renders from a fixture coverage profile"
else
	record_fail "generator failed on fixture coverage profile"
	sed -n '1,80p' "${tmp_root}/generator.err" >&2 || true
fi

# A SIGTERM mid-run must name the last completed package instead of exiting
# silently with 143 (#9767). A stub `go` plus the ESHU_CODE_COVERAGE_REPO_ROOT
# override keeps this hermetic: no real test run happens.
stalled_root="${tmp_root}/stalled-repo"
mkdir -p "${stalled_root}/go" "${tmp_root}/stalled-bin"
cat >"${tmp_root}/stalled-bin/go" <<'STUB'
#!/usr/bin/env bash
if [[ "${1:-}" == "list" ]]; then
	printf 'example.com/go/internal/parser/shared\n'
	printf 'example.com/go/internal/parser/shared/toml/nesting\n'
	printf 'example.com/go/internal/parser/sql\n'
	exit 0
fi
printf 'ok  \texample.com/go/internal/parser/shared\t0.149s\tcoverage: 75.5%% of statements\n'
printf -- '--- FAIL: TestParse/Child (0.01s)\n'
printf '\texample.com/go/pkg/hang/hang.go:42 +0x1\n'
kill -TERM $$
STUB
chmod +x "${tmp_root}/stalled-bin/go"
stalled_log="${tmp_root}/stalled-generator.log"
stalled_status=0
PATH="${tmp_root}/stalled-bin:${PATH}" \
	ESHU_CODE_COVERAGE_REPO_ROOT="${stalled_root}" \
	ESHU_CODE_COVERAGE_PROFILE_OUT="${tmp_root}/stalled.out" \
	ESHU_CODE_COVERAGE_REPORT_OUT="${tmp_root}/stalled.md" \
	ESHU_CODE_COVERAGE_SHIELD_OUT="${tmp_root}/stalled.json" \
	"${generator}" >"${stalled_log}" 2>&1 || stalled_status=$?
if [[ "${stalled_status}" -eq 143 ]]; then
	record_pass "generator preserves the SIGTERM exit code"
else
	record_fail "generator exit code ${stalled_status}, want 143 after SIGTERM"
fi
if rg --fixed-strings --quiet -- "last completed package: example.com/go/internal/parser/shared" "${stalled_log}"; then
	record_pass "generator names the last completed package after SIGTERM"
else
	record_fail "generator must name the last completed package after SIGTERM"
fi
if rg --fixed-strings --quiet -- "suspect: example.com/go/internal/parser/sql" "${stalled_log}"; then
	record_pass "generator prefixes every suspect line after SIGTERM"
else
	record_fail "generator must prefix every suspect line after SIGTERM"
fi

# A failure before the test run starts must keep its own message: with
# RUN_TESTS=0 and no profile, the config error stands alone.
norun_log="${tmp_root}/norun-generator.log"
norun_status=0
ESHU_CODE_COVERAGE_REPO_ROOT="${stalled_root}" \
	ESHU_CODE_COVERAGE_RUN_TESTS=0 \
	ESHU_CODE_COVERAGE_PROFILE_OUT="${tmp_root}/norun.out" \
	ESHU_CODE_COVERAGE_REPORT_OUT="${tmp_root}/norun.md" \
	ESHU_CODE_COVERAGE_SHIELD_OUT="${tmp_root}/norun.json" \
	"${generator}" >"${norun_log}" 2>&1 || norun_status=$?
if [[ "${norun_status}" -eq 2 ]]; then
	record_pass "generator keeps the config error exit code"
else
	record_fail "generator exit code ${norun_status}, want 2 for missing profile"
fi
if rg --fixed-strings --quiet -- "ESHU_CODE_COVERAGE_PROFILE_IN is required" "${norun_log}"; then
	record_pass "generator prints its config error without a test run"
else
	record_fail "generator must print its config error without a test run"
fi
if rg --fixed-strings --quiet -- "test run failed" "${norun_log}"; then
	record_fail "generator must not blame a test run that never started"
else
	record_pass "generator adds no stalled-package addendum before tests start"
fi

# A failure after the tests pass must also keep its own message: a stub
# `go` that succeeds leaves no profile, so rendering fails with no
# stalled-package addendum.
ok_root="${tmp_root}/ok-repo"
mkdir -p "${ok_root}/go" "${tmp_root}/ok-bin"
cat >"${tmp_root}/ok-bin/go" <<'STUB'
#!/usr/bin/env bash
if [[ "${1:-}" == "list" ]]; then
	printf 'example.com/go/internal/parser/shared\n'
	exit 0
fi
printf 'ok  \texample.com/go/internal/parser/shared\t0.149s\tcoverage: 75.5%% of statements\n'
exit 0
STUB
chmod +x "${tmp_root}/ok-bin/go"
ok_log="${tmp_root}/ok-generator.log"
ok_status=0
PATH="${tmp_root}/ok-bin:${PATH}" \
	ESHU_CODE_COVERAGE_REPO_ROOT="${ok_root}" \
	ESHU_CODE_COVERAGE_PROFILE_OUT="${tmp_root}/ok-missing.out" \
	ESHU_CODE_COVERAGE_REPORT_OUT="${tmp_root}/ok.md" \
	ESHU_CODE_COVERAGE_SHIELD_OUT="${tmp_root}/ok.json" \
	"${generator}" >"${ok_log}" 2>&1 || ok_status=$?
if [[ "${ok_status}" -ne 0 ]]; then
	record_pass "generator fails when rendering without a profile"
else
	record_fail "generator must fail when rendering without a profile"
fi
if rg --fixed-strings --quiet -- "last completed package" "${ok_log}"; then
	record_fail "generator must not name a stalled package after tests passed"
else
	record_pass "generator adds no stalled-package addendum after tests pass"
fi

# TERM to the generator itself must still name the package (#9767 P1):
# runner shutdown kills the parent script, where no EXIT trap fires.
# A slow stub `go` plus TERM to the generator PID reproduces it.
slow_root="${tmp_root}/slow-repo"
mkdir -p "${slow_root}/go" "${tmp_root}/slow-bin"
cat >"${tmp_root}/slow-bin/go" <<'STUB'
#!/usr/bin/env bash
if [[ "${1:-}" == "list" ]]; then
	printf 'example.com/go/internal/parser/shared\n'
	printf 'example.com/go/internal/parser/shared/toml/nesting\n'
	exit 0
fi
printf 'ok  \texample.com/go/internal/parser/shared\t0.149s\tcoverage: 75.5%% of statements\n'
sleep 10
STUB
chmod +x "${tmp_root}/slow-bin/go"
slow_log="${tmp_root}/slow-generator.log"
slow_status=0
PATH="${tmp_root}/slow-bin:${PATH}" \
	ESHU_CODE_COVERAGE_REPO_ROOT="${slow_root}" \
	ESHU_CODE_COVERAGE_PROFILE_OUT="${tmp_root}/slow.out" \
	ESHU_CODE_COVERAGE_REPORT_OUT="${tmp_root}/slow.md" \
	ESHU_CODE_COVERAGE_SHIELD_OUT="${tmp_root}/slow.json" \
	"${generator}" >"${slow_log}" 2>&1 &
slow_pid=$!
for i in $(seq 1 100); do
	if rg --fixed-strings --quiet -- "example.com/go/internal/parser/shared" "${slow_log}" 2>/dev/null; then
		break
	fi
	if ! kill -0 "${slow_pid}" 2>/dev/null; then
		break
	fi
	sleep 0.1
done
kill -TERM "${slow_pid}" 2>/dev/null || true
wait "${slow_pid}" || slow_status=$?
pkill -f "${tmp_root}/slow-bin/go" 2>/dev/null || true
if [[ "${slow_status}" -eq 143 ]]; then
	record_pass "generator preserves 143 when TERM kills it mid-run"
else
	record_fail "generator exit code ${slow_status}, want 143 when TERM kills it mid-run"
fi
if rg --fixed-strings --quiet -- "last completed package: example.com/go/internal/parser/shared" "${slow_log}"; then
	record_pass "generator names the last package when TERM kills it mid-run"
else
	record_fail "generator must name the last package when TERM kills it mid-run"
fi

# A redelivered SIGTERM during a stalled suspects lookup must still print
# exactly one package block and stay inside the lookup bound (#9939).
# run_term_probe starts the generator on the case stub, TERMs it once the
# package line streams out, then (when $2 is given) TERMs again once the
# package block streams out, and reaps into probe_log/probe_status/probe_elapsed.
run_term_probe() {
	local id="$1" poll_budget="${2:-}" needle="${3:-example.com/go/internal/parser/shared}" pid i; probe_synced=0
	probe_log="${tmp_root}/${id}-generator.log"
	SECONDS=0
	PATH="${tmp_root}/${id}-bin:${PATH}" \
		ESHU_CODE_COVERAGE_REPO_ROOT="${tmp_root}/${id}-repo" \
		ESHU_CODE_COVERAGE_PROFILE_OUT="${tmp_root}/${id}.out" \
		ESHU_CODE_COVERAGE_REPORT_OUT="${tmp_root}/${id}.md" \
		ESHU_CODE_COVERAGE_SHIELD_OUT="${tmp_root}/${id}.json" \
		"${generator}" >"${probe_log}" 2>&1 & pid=$!
	for i in $(seq 1 100); do
		if rg --fixed-strings --quiet -- "${needle}" "${probe_log}" 2>/dev/null; then
			break
		fi
		sleep 0.1
	done
	kill -TERM "${pid}" 2>/dev/null || true
	if [[ -n "${poll_budget}" ]]; then
		for i in $(seq 1 $((poll_budget * 10 + 50))); do if rg --fixed-strings --quiet -- "last completed package:" "${probe_log}" 2>/dev/null; then probe_synced=1; break; fi; sleep 0.1; done
		if [[ "${probe_synced}" -eq 0 ]]; then record_fail "redelivery probe never synchronised: package line not observed within poll budget"; fi; kill -TERM "${pid}" 2>/dev/null || true
	fi
	for i in $(seq 1 600); do
		if ! kill -0 "${pid}" 2>/dev/null; then
			break
		fi
		sleep 0.1
	done
	probe_status=0
	wait "${pid}" || probe_status=$?
	probe_elapsed="${SECONDS}"
	pkill -f "${tmp_root}/${id}-bin/go" 2>/dev/null || true
}
mkdir -p "${tmp_root}/stalledterm-repo/go" "${tmp_root}/stalledterm-bin"
cat >"${tmp_root}/stalledterm-bin/go" <<'STUB'
#!/usr/bin/env bash
if [[ "${1:-}" == "list" ]]; then
	sleep 60
	printf 'example.com/go/internal/parser/shared\n'
	exit 0
fi
printf 'ok  \texample.com/go/internal/parser/shared\t0.149s\tcoverage: 75.5%% of statements\n'
sleep 2
exit 0
STUB
chmod +x "${tmp_root}/stalledterm-bin/go"
run_term_probe stalledterm 4
if [[ "${probe_status}" -eq 143 ]]; then
	record_pass "generator preserves 143 across redelivered SIGTERM on a stalled lookup"
else
	record_fail "generator exit code ${probe_status}, want 143 across redelivered SIGTERM on a stalled lookup"
fi
require "generator names the last package across redelivered SIGTERM" \
	"last completed package: example.com/go/internal/parser/shared" "${probe_log}"
probe_blocks="$(rg --count --fixed-strings -- "last completed package:" "${probe_log}" || echo 0)"
if [[ "${probe_blocks}" -eq 1 ]]; then
	record_pass "redelivered SIGTERM prints exactly one package block"
else
	record_fail "redelivered SIGTERM printed ${probe_blocks} package blocks, want exactly 1"
fi
require "generator notes the skipped suspects lookup after its timeout" \
	"suspect lookup timed out" "${probe_log}"
if [[ "${probe_elapsed}" -lt 40 ]]; then
	record_pass "generator tears down within the lookup bound (${probe_elapsed}s)"
else
	record_fail "generator teardown took ${probe_elapsed}s, want under 40s"
fi
# #9939 round 1: an EXIT-path report interrupted by TERM still dies 143 with one block, and a missing timeout skips the lookup with its own not-on-PATH note.
mkdir -p "${tmp_root}/exitterm-repo/go" "${tmp_root}/exitterm-bin" "${tmp_root}/notimeout-repo/go" "${tmp_root}/notimeout-bin"
printf '%s\n' '#!/usr/bin/env bash' '[[ "${1:-}" == list ]] && sleep 60' "printf 'ok  \\texample.com/go/internal/parser/shared\\t0.149s\\n'" 'exit "${STUB_TEST_EXIT:-1}"' >"${tmp_root}/exitterm-bin/go"; chmod +x "${tmp_root}/exitterm-bin/go"; ln -s "${tmp_root}/exitterm-bin/go" "${tmp_root}/notimeout-bin/go"; for t in bash mktemp awk tee rm sleep; do ln -sf "$(command -v "$t")" "${tmp_root}/notimeout-bin/$t"; done  # packed for the 500-line cap
run_term_probe exitterm "" "last completed package:"
if [[ "${probe_status}" -eq 143 && "$(rg --count --fixed-strings -- "last completed package:" "${probe_log}" 2>/dev/null | head -n 1)" -eq 1 ]]; then record_pass "TERM during EXIT-path lookup dies 143 with exactly one block"; else record_fail "TERM during EXIT-path lookup: status ${probe_status}"; fi
notimeout_status=0; SECONDS=0; PATH="${tmp_root}/notimeout-bin" STUB_TEST_EXIT=143 ESHU_CODE_COVERAGE_REPO_ROOT="${tmp_root}/notimeout-repo" ESHU_CODE_COVERAGE_PROFILE_OUT="${tmp_root}/notimeout.out" ESHU_CODE_COVERAGE_REPORT_OUT="${tmp_root}/notimeout.md" ESHU_CODE_COVERAGE_SHIELD_OUT="${tmp_root}/notimeout.json" "${generator}" >"${tmp_root}/notimeout-generator.log" 2>&1 || notimeout_status=$?; notimeout_elapsed=$SECONDS  # packed for the 500-line cap
if [[ "${notimeout_status}" -eq 143 && "${notimeout_elapsed}" -lt 40 ]]; then record_pass "timeout-not-on-PATH lookup dies 143 within the bound"; else record_fail "timeout-not-on-PATH lookup: status ${notimeout_status} after ${notimeout_elapsed}s"; fi
if rg --fixed-strings --quiet -- "last completed package: example.com/go/internal/parser/shared" "${tmp_root}/notimeout-generator.log" && rg --fixed-strings --quiet -- "suspect lookup skipped: timeout not on PATH" "${tmp_root}/notimeout-generator.log" && ! rg --fixed-strings --quiet -- "suspect lookup timed out after" "${tmp_root}/notimeout-generator.log"; then record_pass "timeout-not-on-PATH lookup keeps the package line and the distinct skipped note"; else record_fail "timeout-not-on-PATH lookup must print the package line and the distinct skipped note"; fi

canonical_profile_a="${tmp_root}/canonical-a.out"
canonical_profile_b="${tmp_root}/canonical-b.out"
cat >"${canonical_profile_a}" <<'PROFILE'
mode: count
go/internal/concurrent/concurrent.go:1.1,2.1 3333 1
go/internal/concurrent/concurrent.go:3.1,4.1 6667 0
PROFILE
cat >"${canonical_profile_b}" <<'PROFILE'
mode: count
go/internal/concurrent/concurrent.go:1.1,2.1 3334 1
go/internal/concurrent/concurrent.go:3.1,4.1 6666 0
PROFILE
canonical_report_a="${tmp_root}/canonical-a.md"
canonical_report_b="${tmp_root}/canonical-b.md"
canonical_shield_a="${tmp_root}/canonical-a.json"
canonical_shield_b="${tmp_root}/canonical-b.json"
ESHU_CODE_COVERAGE_RUN_TESTS=0 \
	ESHU_CODE_COVERAGE_PROFILE_IN="${canonical_profile_a}" \
	ESHU_CODE_COVERAGE_REPORT_OUT="${canonical_report_a}" \
	ESHU_CODE_COVERAGE_SHIELD_OUT="${canonical_shield_a}" \
	"${generator}" >/dev/null
ESHU_CODE_COVERAGE_RUN_TESTS=0 \
	ESHU_CODE_COVERAGE_PROFILE_IN="${canonical_profile_b}" \
	ESHU_CODE_COVERAGE_REPORT_OUT="${canonical_report_b}" \
	ESHU_CODE_COVERAGE_SHIELD_OUT="${canonical_shield_b}" \
	"${generator}" >/dev/null
if cmp -s "${canonical_report_a}" "${canonical_report_b}" && cmp -s "${canonical_shield_a}" "${canonical_shield_b}"; then
	record_pass "equivalent rounded coverage renders byte-identically"
else
	record_fail "equivalent rounded coverage must not churn checked-in artifacts"
fi

boundary_profile_a="${tmp_root}/boundary-a.out"
boundary_profile_b="${tmp_root}/boundary-b.out"
cat >"${boundary_profile_a}" <<'PROFILE'
mode: count
go/internal/concurrent/concurrent.go:1.1,2.1 7574 1
go/internal/concurrent/concurrent.go:3.1,4.1 2426 0
PROFILE
cat >"${boundary_profile_b}" <<'PROFILE'
mode: count
go/internal/concurrent/concurrent.go:1.1,2.1 7576 1
go/internal/concurrent/concurrent.go:3.1,4.1 2424 0
PROFILE
boundary_report_a="${tmp_root}/boundary-a.md"
boundary_report_b="${tmp_root}/boundary-b.md"
boundary_shield_a="${tmp_root}/boundary-a.json"
boundary_shield_b="${tmp_root}/boundary-b.json"
ESHU_CODE_COVERAGE_RUN_TESTS=0 \
	ESHU_CODE_COVERAGE_PROFILE_IN="${boundary_profile_a}" \
	ESHU_CODE_COVERAGE_REPORT_OUT="${boundary_report_a}" \
	ESHU_CODE_COVERAGE_SHIELD_OUT="${boundary_shield_a}" \
	"${generator}" >/dev/null
ESHU_CODE_COVERAGE_RUN_TESTS=0 \
	ESHU_CODE_COVERAGE_PROFILE_IN="${boundary_profile_b}" \
	ESHU_CODE_COVERAGE_REPORT_OUT="${boundary_report_b}" \
	ESHU_CODE_COVERAGE_SHIELD_OUT="${boundary_shield_b}" \
	"${generator}" >/dev/null
if cmp -s "${boundary_report_a}" "${boundary_report_b}" && cmp -s "${boundary_shield_a}" "${boundary_shield_b}"; then
	record_pass "scheduler-equivalent profiles across a tenth boundary render byte-identically"
else
	record_fail "scheduler-equivalent profiles across a tenth boundary must not churn checked-in artifacts"
fi

# The checked-in summary carries no per-run file counts. Two runs on one commit
# in one worktree, with no edits between them, put 4859 in the report and then
# 4894, so a committed count is not reproducible and contradicts the report's
# own stated policy that volatile per-run counts stay out of it.
#
# This case renders a profile whose included-file count (23), excluded-file
# count (17) and excluded-statement total (91) are numbers the report cannot
# produce any other way -- coverage here is 50%, and no literal in the template
# collides with a word-boundary match on those three numbers. So the check does not depend on how a
# reintroduced count is worded: any phrasing that puts a per-run count back in
# the report puts one of those numbers in the output with it.
volatile_profile="${tmp_root}/volatile-counts.out"
{
	printf 'mode: count\n'
	# 23 included files, each half covered, so the report reads 50%.
	for ((i = 1; i <= 23; i++)); do
		printf 'go/internal/volatile%02d/file.go:1.1,2.1 1 1\n' "${i}"
		printf 'go/internal/volatile%02d/file.go:3.1,4.1 1 0\n' "${i}"
	done
	# 17 excluded files holding 91 statements between them (16 x 5, then 11).
	for ((i = 1; i <= 16; i++)); do
		printf 'go/internal/volatile/testdata/excluded%02d.go:1.1,2.1 5 0\n' "${i}"
	done
	printf 'go/internal/volatile/testdata/excluded17.go:1.1,2.1 11 0\n'
} >"${volatile_profile}"

volatile_report="${tmp_root}/volatile-counts.md"
volatile_shield="${tmp_root}/volatile-counts.json"
ESHU_CODE_COVERAGE_RUN_TESTS=0 \
	ESHU_CODE_COVERAGE_PROFILE_IN="${volatile_profile}" \
	ESHU_CODE_COVERAGE_REPORT_OUT="${volatile_report}" \
	ESHU_CODE_COVERAGE_SHIELD_OUT="${volatile_shield}" \
	"${generator}" >/dev/null

# Positive checks first, so a failed or empty render cannot pass the negative
# check below by rendering nothing at all.
require "volatile-count fixture renders its coverage percentage" \
	"Total Go code coverage: **50%**" "${volatile_report}"
require "volatile-count fixture keeps the exclusions section" \
	"## Exclusions" "${volatile_report}"
if rg --quiet -e '\b23\b' -e '\b17\b' -e '\b91\b' "${volatile_report}"; then
	record_fail "report must not carry per-run file counts: $(rg --no-line-number -e '\b23\b' -e '\b17\b' -e '\b91\b' "${volatile_report}" | head -1)"
else
	record_pass "report carries no per-run file or statement counts"
fi
if rg --fixed-strings --quiet -- "In this run" "${report}"; then
	record_fail "committed report must not carry a per-run count sentence"
else
	record_pass "committed report carries no per-run count sentence"
fi

require "fixture total coverage" "Total Go code coverage: **33%**" "${out_report}"
require "fixture package drilldown boundary" "raw Go coverage profile" "${out_report}"
require "fixture generated exclusion" "Generated Go files" "${out_report}"
if [[ "$(wc -l <"${out_report}")" -lt 500 ]]; then
	record_pass "fixture report stays under the file cap"
else
	record_fail "fixture report exceeds the file cap"
fi
if jq -e '.schemaVersion == 1 and .label == "go coverage" and .message == "33%"' "${out_shield}" >/dev/null; then
	record_pass "fixture shield JSON has the expected endpoint shape"
else
	record_fail "fixture shield JSON shape mismatch"
fi

[[ -f "${report}" ]] && record_pass "committed report exists" || record_fail "committed report is missing"
if [[ "$(wc -l <"${report}")" -lt 500 ]]; then
	record_pass "committed report stays under the file cap"
else
	record_fail "committed report exceeds the file cap"
fi
require "report generated marker" "GENERATED by generate-code-coverage-report" "${report}"
require "report separates proof types" "not a replacement for replay, golden-corpus, or full-corpus proof" "${report}"
require "docs nav entry" "reference/code-coverage.md" "${repo_root}/docs/mkdocs.yml"
require "README coverage badge" "code-coverage-shield.json" "${repo_root}/README.md"
require "README proof caveat" "one signal, not a replacement" "${repo_root}/README.md"

[[ -f "${workflow}" ]] && record_pass "coverage workflow exists" || record_fail "coverage workflow is missing"
require "workflow runs test mirror" "scripts/tests/test-generate-code-coverage-report.sh" "${workflow}"
require "workflow runs generator" "scripts/generate/code-coverage-report.sh" "${workflow}"
require "workflow writes coverage profile at workspace root" 'ESHU_CODE_COVERAGE_PROFILE_OUT: ${{ github.workspace }}/go-code-coverage.out' "${workflow}"
require "workflow uploads report artifact" "code-coverage-report" "${workflow}"
require "workflow safe for forks" "permissions:" "${workflow}"
# The generator step's eshu-deploy checkout and env (#10903) are checked from
# parsed YAML by TestWorkflowDeployCheckoutsMatchPin in go/tools/internal/cigates.

require "ci gate registry workflow ref" "id: code-coverage-report-run" "${repo_root}/specs/ci/gates.d/gates-17.yaml"
require "ci gate registry workflow file" "workflow: maintenance-scheduled.yml" "${repo_root}/specs/ci/gates.d/gates-17.yaml"

# Coverage ratchet (#10983, part of #9315): per-package no-regression floors
# on the PR path, a rising whole-module floor in the scheduled report, and a
# published package ranking.
floors_verifier="${repo_root}/scripts/verify/coverage-floors.sh"
floors_selftest="${repo_root}/scripts/tests/test-verify-coverage-floors.sh"
floors_glue="${repo_root}/scripts/ci/check-changed-coverage-floors.sh"
floors_glue_selftest="${repo_root}/scripts/tests/test-check-changed-coverage-floors.sh"
floors_data="${repo_root}/specs/coverage-floors.v1.yaml"
[[ -f "${floors_verifier}" && -x "${floors_verifier}" ]] && record_pass "floors verifier exists and is executable" || record_fail "floors verifier must exist and be executable"
bash -n "${floors_verifier}" 2>/dev/null && record_pass "floors verifier has valid shell syntax" || record_fail "floors verifier shell syntax is invalid"
[[ -f "${floors_glue}" && -x "${floors_glue}" ]] || record_fail "floors PR glue must exist and be executable"
if ! rg -q '^[[:space:]]*package-floors:' "${workflow}"; then
	record_pass "scheduled coverage workflow has no unreachable PR package-floors job"
else
	record_fail "scheduled coverage workflow must not keep unreachable package-floors job"
fi
require "scheduled job checks the whole-module floor" "scripts/verify/coverage-floors.sh" "${workflow}"
require "scheduled job publishes the package ranking" "coverage-ranking.tsv" "${workflow}"
require "floors data file" "whole_module_floor:" "${floors_data}"
if [[ ! -f "${repo_root}/specs/ci/pr-workflows.d/code-coverage-report.yml" && ! -f "${repo_root}/specs/ci/pr-workflows.d/maintenance-scheduled.yml" ]]; then
	record_pass "code-coverage-report is scheduled/manual only (no PR fragment)"
else
	record_fail "code-coverage-report must not have a PR fragment"
fi
# The new self-tests must stay green: they are the hermetic proof the floors
# gate's local command runs.
if bash "${floors_selftest}" >/dev/null 2>&1; then
	record_pass "floors verifier self-test passes"
else
	record_fail "floors verifier self-test must pass"
fi
if bash "${floors_glue_selftest}" >/dev/null 2>&1; then
	record_pass "floors PR glue self-test passes"
else
	record_fail "floors PR glue self-test must pass"
fi

if [[ "${FAIL}" -ne 0 ]]; then
	printf 'generate-code-coverage-report tests FAILED: %d/%d\n' "${FAIL}" "$((PASS + FAIL))" >&2
	exit 1
fi

printf 'generate-code-coverage-report tests passed: %d/%d\n' "${PASS}" "$((PASS + FAIL))"
