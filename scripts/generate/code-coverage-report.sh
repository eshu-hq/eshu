#!/usr/bin/env bash
# Generate the public Go code-coverage report and shields endpoint JSON.
# This is ordinary code test coverage, not replay, golden-corpus, or full-corpus
# proof. By default it runs `go test ./...` with a coverage profile; tests may
# pass ESHU_CODE_COVERAGE_RUN_TESTS=0 plus ESHU_CODE_COVERAGE_PROFILE_IN to
# render from a fixture profile.
set -euo pipefail

repo_root="${ESHU_CODE_COVERAGE_REPO_ROOT:-}"
if [[ -z "${repo_root}" ]]; then
	repo_root="$(git -C "$(dirname "$0")" rev-parse --show-toplevel 2>/dev/null \
		|| (cd "$(dirname "$0")/../.." && pwd))"
fi

profile_in="${ESHU_CODE_COVERAGE_PROFILE_IN:-}"
profile_out="${ESHU_CODE_COVERAGE_PROFILE_OUT:-${repo_root}/go-code-coverage.out}"
report_out="${ESHU_CODE_COVERAGE_REPORT_OUT:-${repo_root}/docs/public/reference/code-coverage.md}"
shield_out="${ESHU_CODE_COVERAGE_SHIELD_OUT:-${repo_root}/docs/public/reference/code-coverage-shield.json}"
run_tests="${ESHU_CODE_COVERAGE_RUN_TESTS:-1}"

tmp_root="$(mktemp -d)"

test_log="${tmp_root}/go-test.log"
test_started="${tmp_root}/test-started"
test_ok="${tmp_root}/test-ok"

# #9767: when the test run dies -- runner SIGTERM (exit 143), OOM, or a
# hung package -- say where it stopped instead of exiting silently. The
# last package with a result line completed; the packages after it in
# `go list` order were the ones still running when the run died.
# #9939: runner shutdown can redeliver SIGTERM while a trap below is still
# inside the suspects `go list`. Bash runs the pending trap after that
# foreground command. The flag below keeps one death to one package block,
# and the origin records which trap is reporting: a TERM landing during a
# TERM-path report stays a no-op, while a TERM during an EXIT-path report
# arms the pending flag so the EXIT string re-raises it -- cancellation
# still ends the run 143 without a second block.
report_stalled_package_reported=0
report_origin=""
report_term_pending=0
report_stalled_package() {
	# The status rides along because a TERM trap must name it: bash does
	# not run the EXIT trap when an untrapped fatal signal kills the
	# script itself, so the TERM trap below passes 143 explicitly and the
	# EXIT trap passes its own "$?" (safer than reading $? inside, where
	# any earlier statement would overwrite it). The origin rides along so
	# the TERM trap can tell an EXIT-path report -- where a nested TERM
	# must still kill the run -- from a TERM-path one.
	local status=${1:-$?}
	local origin=${2:-exit}
	# The reported flag is checked before any output so a redelivered
	# SIGTERM re-entering this function prints no second block.
	if [[ "${report_stalled_package_reported:-0}" -eq 1 ]]; then
		return 0
	fi
	report_stalled_package_reported=1
	report_origin="${origin}"
	# Only test-stage failures get this report. A failure before the
	# test run started (bad config) or after it passed (render error)
	# keeps its own message without a stalled-package addendum.
	local report=1
	if [[ ! -e "${test_started}" || -e "${test_ok}" ]]; then
		report=0
	fi
	if [[ "${report}" -eq 0 || "${status}" -eq 0 ]]; then
		return 0
	fi
	if [[ ! -s "${test_log}" ]]; then
		printf 'generate-code-coverage-report: test run failed (exit %d) before any package completed\n' "${status}" >&2
		return 0
	fi
	local last_pkg suspects suspect
	# Only package-result lines count: a trailing subtest `--- FAIL:`
	# line or a panic stack frame also contains slashes but is not a
	# completed package.
	last_pkg="$(awk '/^(ok|FAIL|\?)[ \t]+/ { last = $2 } END { print last }' "${test_log}")" || last_pkg=""
	if [[ -z "${last_pkg}" ]]; then
		printf 'generate-code-coverage-report: test run failed (exit %d); no package result in the log\n' "${status}" >&2
		return 0
	fi
	printf 'generate-code-coverage-report: test run failed (exit %d); last completed package: %s\n' "${status}" "${last_pkg}" >&2
	# #9939: the suspects lookup must stay inside teardown. A cold module
	# cache or a hung `go list` used to outlive the runner's kill grace,
	# so bound it: on expiry the package line above stands as the report
	# with a skipped note. `timeout` exits 124 on expiry; any other
	# failure keeps the old silent behavior (no suspects section). Without
	# `timeout` on PATH there is no bound to enforce, so skip the lookup
	# with its own not-on-PATH note instead of running `go list`
	# unbounded. The wording stays distinct from the real-timeout note
	# below so a test for one branch cannot pass on the other's text.
	local suspect_timeout_secs=10
	local list_out="${tmp_root}/go-list.out"
	local list_status=0
	: >"${list_out}"
	if ! command -v timeout >/dev/null 2>&1; then
		printf 'generate-code-coverage-report: suspect lookup skipped: timeout not on PATH\n' >&2
		return 0
	fi
	(cd "${repo_root}/go" && timeout "${suspect_timeout_secs}s" go list ./...) 2>/dev/null >"${list_out}" || list_status=$?
	if [[ "${list_status}" -eq 124 ]]; then
		printf 'generate-code-coverage-report: suspect lookup timed out after %ds; skipped\n' "${suspect_timeout_secs}" >&2
		return 0
	fi
	if [[ "${list_status}" -ne 0 || ! -s "${list_out}" ]]; then
		return 0
	fi
	suspects="$(awk -v last="${last_pkg}" 'seen && n < 5 { print; n++ } $0 == last { seen = 1 }' "${list_out}")" || suspects=""
	if [[ -n "${suspects}" ]]; then
		printf 'generate-code-coverage-report: still running when the run died (next in go list order):\n' >&2
		while IFS= read -r suspect; do
			[[ -n "${suspect}" ]] || continue
			printf 'generate-code-coverage-report: suspect: %s\n' "${suspect}" >&2
		done <<<"${suspects}"
		printf 'generate-code-coverage-report: rerun one suspect alone, e.g. cd go && go test -count=1 %s\n' "$(printf '%s\n' "${suspects}" | head -n 1)" >&2
	fi
	return 0
}
trap 'report_stalled_package "$?" exit; rm -rf "${tmp_root}"; if [[ "${report_term_pending:-0}" -eq 1 ]]; then report_term_pending=0; trap - TERM EXIT; kill -TERM $$; fi' EXIT
# Runner shutdown and job timeouts deliver SIGTERM to this script itself,
# where the EXIT trap above never fires. Report first, then re-raise with
# a cleared trap so the 143 exit is preserved without a second report.
# A TERM landing inside a TERM-path report stays a no-op and the first
# report runs to its own re-raise (one block, 143). A TERM landing inside
# an EXIT-path report arms the pending flag instead, and the EXIT string
# above re-raises after teardown: the in-flight block still prints whole,
# then cancellation wins and the run dies 143 with exactly one block.
trap 'if [[ "${report_stalled_package_reported:-0}" -eq 0 ]]; then report_stalled_package 143 term; rm -rf "${tmp_root}"; trap - TERM; kill -TERM $$; elif [[ "${report_origin:-}" == "exit" ]]; then report_term_pending=1; fi' TERM

profile="${profile_in:-${profile_out}}"
if [[ "${run_tests}" != "0" ]]; then
	# Tee keeps the per-package stream for report_stalled_package while
	# pipefail still propagates the go test exit code. The markers tell
	# the EXIT reporter whether the test stage ran and passed, so only
	# test-stage failures get the stalled-package report.
	: >"${test_started}"
	(cd "${repo_root}/go" && go test ./... -covermode=count -coverprofile="${profile}" 2>&1 | tee "${test_log}")
	# go/tools is a nested module invisible to `go test ./...` from go/;
	# run it separately and append its blocks (skipping its mode line) so
	# the report covers both modules.
	if [[ -f "${repo_root}/go/tools/go.mod" ]]; then
		tools_profile="${tmp_root}/go-tools-coverage.out"
		(cd "${repo_root}/go/tools" && go test ./... -covermode=count -coverprofile="${tools_profile}" 2>&1 | tee -a "${test_log}")
		tail -n +2 "${tools_profile}" >>"${profile}"
	fi
	: >"${test_ok}"
elif [[ -z "${profile_in}" ]]; then
	printf 'generate-code-coverage-report: ESHU_CODE_COVERAGE_PROFILE_IN is required when ESHU_CODE_COVERAGE_RUN_TESTS=0\n' >&2
	exit 2
fi

summary_tsv="${tmp_root}/summary.tsv"

LC_ALL=C awk '
function excluded(path) {
	return path ~ /\/testdata\// ||
		path ~ /\/fixtures?\// ||
		path ~ /\/mocks?\// ||
		path ~ /\/vendor\// ||
		path ~ /\/docs\/site\// ||
		path ~ /\.pb\.go$/ ||
		path ~ /\.gen\.go$/ ||
		path ~ /zz_generated/
}
NR == 1 { next }
{
	colon = index($0, ":")
	if (colon == 0) {
		next
	}
	file = substr($0, 1, colon - 1)
	rest = substr($0, colon + 1)
	split(rest, fields, " ")
	statements = fields[2] + 0
	count = fields[3] + 0
	if (statements <= 0) {
		next
	}
	if (excluded(file)) {
		next
	}
	pkg = file
	sub("/[^/]+$", "", pkg)
	total[pkg] += statements
	if (count > 0) {
		covered[pkg] += statements
	}
}
END {
	for (pkg in total) {
		pct = total[pkg] == 0 ? 0 : (covered[pkg] * 100 / total[pkg])
		printf "%s\t%d\t%d\t%.1f\n", pkg, total[pkg], covered[pkg], pct
		all_total += total[pkg]
		all_covered += covered[pkg]
	}
	all_pct = all_total == 0 ? 0 : (all_covered * 100 / all_total)
	printf "total\t%d\t%d\t%.1f\n", all_total, all_covered, all_pct > "/dev/stderr"
}' "${profile}" >/dev/null 2>"${summary_tsv}"

read -r _ _total_statements _covered_statements total_pct <"${summary_tsv}"

canonical_pct="$(LC_ALL=C awk -v covered="${_covered_statements}" -v total="${_total_statements}" '
BEGIN {
	if (total <= 0) {
		print 0
		exit
	}
	printf "%d", covered * 100 / total
}
')"

color="red"
if awk "BEGIN { exit !(${canonical_pct} >= 70) }"; then
	color="yellow"
fi
if awk "BEGIN { exit !(${canonical_pct} >= 80) }"; then
	color="green"
fi

mkdir -p "$(dirname "${report_out}")" "$(dirname "${shield_out}")"
cat >"${shield_out}" <<EOF
{"schemaVersion":1,"label":"go coverage","message":"${canonical_pct}%","color":"${color}"}
EOF

{
	printf '# Code Coverage\n\n'
	printf '<!-- GENERATED by generate-code-coverage-report; do not edit by hand. -->\n\n'
	printf 'Total Go code coverage: **%s%%**.\n\n' "${canonical_pct}"
	printf 'This report is ordinary executable Go test coverage. It is one signal, not a replacement for replay, golden-corpus, or full-corpus proof.\n\n'
	printf '## Source Of Truth\n\n'
	printf '%s\n' '- Scope: Go package coverage from `go test ./... -covermode=count`.'
	printf '%s\n' '- Reproducibility: the checked-in summary conservatively floors the repository percentage to a whole percent. Exact covered-statement counts remain available in the uploaded raw profile, and the workflow log retains the one-decimal percentage, because equivalent passing concurrency tests can execute different scheduler branches.'
	printf '%s\n' '- Frontend/TypeScript coverage: not included yet; Vitest exists, and this baseline covers Go packages only.'
	printf '%s\n' '- Policy: advisory baseline. The report exposes gaps without failing unrelated PRs solely because historical coverage is low.'
	printf '%s\n\n' '- Follow-up: make package-level no-regression checks blocking after the baseline is trustworthy.'
	printf '## Exclusions\n\n'
	# No per-run file or statement counts here. The report's own policy keeps
	# volatile per-run figures out of the checked-in summary, and the counts do
	# not reproduce: two runs on one commit, one worktree, no edits between
	# them, rendered 4859 and then 4894 included files.
	# scripts/tests/test-generate-code-coverage-report.sh fails if a count returns.
	printf '%s\n\n' 'The generator excludes Generated Go files (`*.pb.go`, `*.gen.go`, `zz_generated*`), vendored code, fixture corpora, `testdata`, mocks, and docs-site output. This summary does not record how many files a run included or excluded: repeated runs on the same commit produced different counts, so the number would not reproduce. The uploaded raw profile carries the per-file records for the run that produced it.'
	printf '## Package Drilldown\n\n'
	printf 'The coverage workflow uploads the raw Go coverage profile for exact statement- and package-level drilldown. Those volatile counts are intentionally not copied into this checked-in summary: equivalent passing concurrency tests can execute different scheduler branches while preserving the same rounded repository-level signal.\n\n'
	printf '## Report Boundaries\n\n'
	printf 'The checked-in report stays canonical at conservative whole-percent repository precision. Use the workflow artifact and log for the one-decimal percentage, exact package rankings, and source-line detail.\n'
} >"${report_out}"

printf 'generate-code-coverage-report: Go coverage %s%% exact, %s%% canonical; report=%s shield=%s profile=%s\n' \
	"${total_pct}" "${canonical_pct}" "${report_out}" "${shield_out}" "${profile}"
