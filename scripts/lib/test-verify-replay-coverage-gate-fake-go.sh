#!/usr/bin/env bash
# Fake `go` for scripts/test-verify-replay-coverage-gate.sh (#12283). It
# models the verifier's two go invocations. Copied to <scratch>/bin/go so
# the test script itself holds no over-budget heredoc (#12285).
# Stub for the verifier's two go invocations. `go test` (unit proof and the
# go_test_run_guard -list pre-check + -run) exits 0 with a full 6-test
# listing; `go run ./cmd/replay-coverage-gate` writes a blocking-flagged
# marker to whatever -report-out and -dashboard-out paths the verifier's
# routing selected, and appends the routing triple to ROUTING_CAPTURE, so
# the test below observes the routing decision as file effects.
set -euo pipefail
if [[ "${1:-}" == "test" ]]; then
	shift
	for arg in "$@"; do
		if [[ "${arg}" == "-list" ]]; then
			printf 'TestAuthorizationReplayCoverageContract\n'
			printf 'TestSecretsIAMPostureSummaryScopedGrant\n'
			printf 'TestAuthMiddlewareWithScopedTokensAllowsSecretsIAMRoutes\n'
			printf 'TestRoutingProofExtraOne\n'
			printf 'TestRoutingProofExtraTwo\n'
			printf 'TestRoutingProofExtraThree\n'
			printf 'ok  \tquery\t0.1s\n'
			exit 0
		fi
	done
	exit 0
fi
if [[ "${1:-}" == "run" ]]; then
	shift
	report_out=""
	dashboard_out=""
	saw_blocking=0
	prev=""
	for arg in "$@"; do
		if [[ "${prev}" == "-report-out" ]]; then
			report_out="${arg}"
		fi
		if [[ "${prev}" == "-dashboard-out" ]]; then
			dashboard_out="${arg}"
		fi
		if [[ "${arg}" == "-blocking" ]]; then
			saw_blocking=1
		fi
		prev="${arg}"
	done
	if [[ -n "${report_out}" ]]; then
		if [[ "${saw_blocking}" == "1" ]]; then
			printf '{"blocking": true, "stub": true}\n' >"${report_out}"
		else
			printf '{"blocking": false, "stub": true}\n' >"${report_out}"
		fi
	fi
	if [[ -n "${dashboard_out}" ]]; then
		if [[ "${saw_blocking}" == "1" ]]; then
			printf '<!-- stub dashboard blocking=true -->\n' >"${dashboard_out}"
		else
			printf '<!-- stub dashboard blocking=false -->\n' >"${dashboard_out}"
		fi
	fi
	if [[ -n "${ROUTING_CAPTURE:-}" ]]; then
		printf 'saw_blocking=%s\nreport_out=%s\ndashboard_out=%s\n' \
			"${saw_blocking}" "${report_out}" "${dashboard_out}" >>"${ROUTING_CAPTURE}"
	fi
	exit 0
fi
printf 'routing-proof go stub: unexpected invocation: %s\n' "$*" >&2
exit 1
