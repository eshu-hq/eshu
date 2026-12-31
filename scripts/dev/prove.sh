#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
#
# prove: the credential-free local entry point mirroring the Conformance Suite
# and E2E corpus contract gates. Run before opening or updating a PR that
# touches the reducer, projector, storage, or conformance packages:
#
#   bash scripts/dev/prove.sh        # or: make prove
#
# Two layers:
#   1. Credential-free common path (ALWAYS runs, independent of changed paths):
#      - Go unit tests for the conformance runner & replay packages
#      - Offline schema/fixturepack/catalog replay (`eshu-conformance replay`)
#      - Scale-lab load & permit-pool saturation (`eshu-conformance load`)
#      - Curated E2E corpus digest verification (`eshu-e2e -verify-corpus-only`)
#   2. Docker determinism matrix (Layer 2), path-selected via `ci-gates select`
#      against `specs/ci-gates.v1.yaml`. Invokes Go-native
#      `eshu-conformance determinism -workers 1,2,4 -dead-letters` when changed
#      paths select `ifa-determinism` and Docker is available; defers loudly
#      (never silently passes) when Docker is absent.
#
# Flake policy — NO retry-to-green, ever. Every step executes exactly once.
set -uo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
go_dir="${repo_root}/go"
# shellcheck source=../lib/common/cgo-cflags.sh
source "${repo_root}/scripts/lib/common/cgo-cflags.sh"
eshu_export_cgo_cflags
registry="${repo_root}/specs/ci-gates.v1.yaml"
envelope_doc="${repo_root}/docs/public/reference/local-performance-envelope.md"

log() { printf '\n\033[1m==> %s\033[0m\n' "$*"; }

base="origin/main"
git -C "${repo_root}" fetch --no-tags origin main >/dev/null 2>&1 || true
git -C "${repo_root}" rev-parse --verify "${base}" >/dev/null 2>&1 || base="HEAD~1"

overall=0
step_labels=()
step_statuses=()
record_status() { step_labels+=("$1"); step_statuses+=("$2"); }

run_common_step() {
	local label="$1"
	shift
	log "${label}"
	if "$@"; then
		record_status "${label}" "PASS"
	else
		record_status "${label}" "FAIL"
		overall=1
	fi
}

step_conformance_tests() {
	(cd "${go_dir}/tools" && go test ./cmd/eshu-conformance/... ./internal/conformance/... -count=1)
}
step_replay() {
	(cd "${go_dir}/tools" && go run ./cmd/eshu-conformance replay)
}
step_load() {
	(cd "${go_dir}/tools" && go run ./cmd/eshu-conformance load -slots smoke,small)
}
step_corpus_verify() {
	(cd "${go_dir}/tools" && go run ./cmd/eshu-e2e -verify-corpus-only)
}

common_path_start=${SECONDS}
run_common_step "conformance runner unit tests" step_conformance_tests
run_common_step "offline conformance replay" step_replay
run_common_step "scale-lab load & saturation" step_load
run_common_step "E2E fixture manifest verification" step_corpus_verify
common_path_wall=$((SECONDS - common_path_start))

select_ok=1
if ! explain="$(go -C "${go_dir}/tools" run ./internal/devcmd/ci-gates select \
	--registry "${registry}" --base "${base}" --tier pre-pr --category exactness --explain 2>&1)"; then
	printf '\nprove: `ci-gates select` FAILED — cannot determine Layer 2 gate selection.\n' >&2
	printf '%s\n' "${explain}" >&2
	select_ok=0
	explain=""
fi

gate_selected() {
	# Read rg's own exit code from PIPESTATUS so a SIGPIPE on printf under
	# pipefail never turns a genuinely SELECTED gate into a false skip.
	printf '%s\n' "${explain}" | rg --quiet --pcre2 "^SELECTED\s+${1}\b"
	local rg_status=${PIPESTATUS[1]}
	return "${rg_status}"
}

run_layer2_determinism() {
	local label="docker matrix: determinism (N=1,2,4 + dead-letters)"
	if ! gate_selected "ifa-determinism"; then
		record_status "${label}" "SKIP (not selected for changed paths)"
		return
	fi
	if ! command -v docker >/dev/null 2>&1; then
		printf 'prove: docker not found — deferring %s.\n' "${label}"
		printf 'prove: install Docker (https://docs.docker.com/get-docker/) and re-run, or run directly:\n'
		printf 'prove:   (cd go/tools && go run ./cmd/eshu-conformance determinism -workers 1,2,4 -dead-letters)\n'
		printf 'prove: CI runs the authoritative Docker matrix; this defer is informational, not a pass.\n'
		record_status "${label}" "DEFER (docker unavailable)"
		return
	fi
	log "${label}"
	if (cd "${go_dir}/tools" && go run ./cmd/eshu-conformance determinism -workers 1,2,4 -dead-letters); then
		record_status "${label}" "PASS"
	else
		record_status "${label}" "FAIL"
		overall=1
	fi
}

if [[ "${select_ok}" -eq 1 ]]; then
	run_layer2_determinism
else
	record_status "docker matrix: determinism (N=1,2,4 + dead-letters)" "FAIL (ci-gates select errored)"
	overall=1
fi

printf '\n==== PROVE REPORT (deterministic) ====\n'
for i in "${!step_labels[@]}"; do
	printf '%-52s %s\n' "${step_labels[${i}]}" "${step_statuses[${i}]}"
done
printf '==== END PROVE REPORT ====\n'

prove_budget_seconds="$(rg -o --pcre2 '(?<=common path stays under `)\d+(?=s`)' "${envelope_doc}" 2>/dev/null | head -1 || true)"

printf '\n==== PROVE TIMING (informational; not part of the deterministic report) ====\n'
printf 'common path wall time: %ss\n' "${common_path_wall}"
if [[ -n "${prove_budget_seconds}" && "${common_path_wall}" -gt "${prove_budget_seconds}" ]]; then
	printf 'WARNING: common path (%ss) exceeded local performance envelope budget (%ss).\n' \
		"${common_path_wall}" "${prove_budget_seconds}" >&2
fi

exit "${overall}"
