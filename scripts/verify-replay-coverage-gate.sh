#!/usr/bin/env bash
# C-1/C-8/C-9/C-10/C-13 replay coverage manifest + lockstep gate (#4173, #4187, #4188, #4189, #4366, epic #4172).
# Enumerates every surface Eshu claims to support from the source-of-truth
# registries and reports any required surface/scenario_type pair lacking a green
# replay scenario.
#
# This gate is static: registries + the curated coverage manifest + on-disk
# artifact existence + the committed B-12 snapshot. It is credential-free,
# Docker-free, and needs no running service — unlike the golden-corpus-gate it
# composes with, which actually replays the scenarios this gate counts.
#
# Local runs default to advisory so a developer can see coverage results
# without failing the command. The advisory report is a temp file removed on
# exit — set RCOV_REPORT_OUT=/path/to/report.json to retain it. CI passes
# --blocking now that C-2..C-10 burned the gaps down, so any uncovered,
# unresolved, or stale surface fails the workflow.
#
# Usage:
#   scripts/verify-replay-coverage-gate.sh [--blocking]
# Env:
#   RCOV_REPORT_OUT  report artifact path. Absolute paths are honoured as-is.
#                    When unset, blocking runs refresh the committed
#                    specs/replay-coverage-report.json, while
#                    advisory runs write a temp file so they cannot rewrite
#                    the committed report's "blocking": true back to false.
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "${repo_root}"

blocking=""
for arg in "$@"; do
	case "${arg}" in
	--blocking) blocking="-blocking" ;;
	*)
		printf 'verify-replay-coverage-gate: unknown argument %s\n' "${arg}" >&2
		exit 2
		;;
	esac
done

# An explicit RCOV_REPORT_OUT always wins (CI points it at the committed
# path for the artifact upload). Otherwise only blocking runs may refresh the
# committed report; advisory runs go to a temp file, mirroring how advisory
# runs already skip the committed dashboard below.
# Only the advisory temp path is recorded for cleanup: the explicit
# RCOV_REPORT_OUT belongs to the operator and the blocking refresh is the
# committed artifact CI uploads, so those branches stay untrapped.
tmp_report=""
if [[ -n "${RCOV_REPORT_OUT:-}" ]]; then
	report_out="${RCOV_REPORT_OUT}"
elif [[ -n "${blocking}" ]]; then
	report_out="specs/replay-coverage-report.json"
else
	report_out="$(mktemp "${TMPDIR:-/tmp}/replay-coverage-report.XXXXXX")"
	tmp_report="${report_out}"
fi
case "${report_out}" in
/*) report_abs="${report_out}" ;;
*) report_abs="${repo_root}/${report_out}" ;;
esac

# Advisory scratch hygiene: the temp report is removed on exit. The PASS line
# below still names it as the report location — printed before this trap
# runs, while the file exists — so local runs leave no
# replay-coverage-report.* behind.
if [[ -n "${tmp_report}" ]]; then
	trap 'rm -f "${tmp_report}"' EXIT
fi

# Unit proof for the gate logic before running it, so a logic regression fails
# here rather than producing a wrong coverage report.
(cd go && go test ./internal/replaycoverage/ ./cmd/replay-coverage-gate/ -count=1)

# shellcheck source=scripts/lib/go-test-run-guard.sh
. "${repo_root}/scripts/lib/go-test-run-guard.sh"

# Proof for C-10 authorization-catalog scoped-token entries. The coverage gate
# resolves authz_scoped_route entries against specs/authorization-replay-coverage
# while this focused query test proves in-grant and out-of-grant scoped behavior,
# including the broadened-scope regression. go_test_run_guard (#6055) asserts
# the pattern still matches all 6 named tests before running them, so a
# rename or a move that drops the match count to zero fails loudly instead of
# the bare `go test -run` exiting 0 on nothing.
(cd go && go_test_run_guard 6 'Test(AuthorizationReplayCoverageContract|SecretsIAMPostureSummaryScopedGrant|AuthMiddlewareWithScopedTokensAllowsSecretsIAMRoutes)' -- ./internal/query -count=1)

# The committed C-7 artifacts: dashboard (docs-discoverable %-covered + gap
# list) and JSON report (specs/replay-coverage-report.json). The unit proof above
# runs TestCommittedDashboardIsCurrent and TestCommittedReportIsCurrent, which
# render both in memory in blocking mode and compare against the committed
# bytes, so a stale artifact fails before this point — the in-place refresh
# below can never mask drift. Blocking runs refresh both in place (a no-op
# when current); local advisory runs write neither, so they cannot dirty the
# committed artifacts back to advisory mode. Regenerate a stale one with:
#   cd go && go test ./cmd/replay-coverage-gate/ -update-dashboard
#   cd go && go test ./cmd/replay-coverage-gate/ -update-report
dashboard_abs="${repo_root}/docs/public/reference/generated/replay-coverage.md"
gate_args=(
	-specs-dir "${repo_root}/specs"
	-snapshot "${repo_root}/testdata/golden/e2e-20repo-snapshot.json"
	-repo-root "${repo_root}"
	-report-out "${report_abs}"
)
if [[ -n "${blocking}" ]]; then
	gate_args+=(-dashboard-out "${dashboard_abs}" "${blocking}")
fi

# Run the gate over the real registries with absolute paths (robust regardless of
# the working directory go run resolves refs from).
(cd go && go run ./cmd/replay-coverage-gate "${gate_args[@]}")

printf '\nPASS: C-1/C-8/C-9/C-10/C-13 replay coverage gate (%s); report at %s\n' "${blocking:-advisory}" "${report_abs}"
if [[ -n "${tmp_report}" ]]; then
	printf 'advisory temp report removed on exit; set RCOV_REPORT_OUT=/path/to/report.json to retain it\n'
fi
