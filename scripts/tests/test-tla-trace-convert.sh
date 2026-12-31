#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
#
# test-tla-trace-convert.sh - hermetic unit test for
# scripts/lib/tla_trace_convert.py (#12387).
#
# No TLC, no network, no toolchain: the converter is pure
# NDJSON-to-TLA text splicing, so every case below runs python3 on tmp
# fixtures and asserts the exit code, the stderr pin, and (green path) the
# spliced TraceLog. The TLC-backed trace-validation half stays in
# scripts/tests/test-verify-formal-specs.sh, which calls this script first so a
# converter regression fails before any model runs.
#
#   GREEN  a valid 2-record TraceReducerLease trace exits 0, prints the
#          record count, and splices both records into the out.tla TraceLog.
#   RED    a float seq, a bool seq, a non-contiguous seq, an unsupported
#          module, and an environment action without worker "none" plus
#          accepted true are all refused with exit 1 (never coerced, never
#          0). Python treats true and 1.0 as 1, so bool/float seq needs the
#          explicit integer check; the environment pin lives in the
#          converter, next to the TLA TExpire/TReopen actions it mirrors.
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
converter="${repo_root}/scripts/lib/tla_trace_convert.py"

tmp_root="$(mktemp -d)"
trap 'rm -rf "${tmp_root}"' EXIT

PASS=0
FAIL=0
record_pass() {
	PASS=$((PASS + 1))
	printf 'ok - %s\n' "$1"
}
record_fail() {
	FAIL=$((FAIL + 1))
	printf 'not ok - %s\n' "$1" >&2
}

command -v python3 >/dev/null 2>&1 || {
	printf 'not ok - python3 is required\n' >&2
	exit 1
}
[[ -f "${converter}" ]] || {
	printf 'not ok - missing %s\n' "${converter}" >&2
	exit 1
}

# make_src <dir> writes a minimal TLA module carrying the single-line
# TraceLog definition the converter replaces.
make_src() {
	printf -- '---- MODULE Fixture ----\nVARIABLES x\nInit == x = 0\nTraceLog == <<>>\n====\n' >"$1/src.tla"
}

# run_converter <trace> <src> <out> runs the converter, capturing stdout,
# stderr, and the exit code without tripping set -e on expected failures.
run_converter() {
	conv_out=""
	conv_err=""
	conv_rc=0
	conv_out="$(python3 "${converter}" "TraceReducerLease" "$1" "$3" "$2" 2>"$1.stderr")" || conv_rc=$?
	conv_err="$(cat "$1.stderr")"
}

# --- GREEN: valid 2-record trace --------------------------------------------
green="${tmp_root}/green"
mkdir -p "${green}"
make_src "${green}"
printf '%s\n' \
	'{"spec":"TraceReducerLease","seq":1,"action":"claim","worker":"w1","row":"r1","status":"claimed","tok":1,"accepted":true}' \
	'{"spec":"TraceReducerLease","seq":2,"action":"ack","worker":"w1","row":"r1","status":"succeeded","tok":1,"accepted":true}' \
	>"${green}/trace.ndjson"
run_converter "${green}/trace.ndjson" "${green}/src.tla" "${green}/out.tla"
[[ "${conv_rc}" -eq 0 ]] && record_pass "valid 2-record trace exits 0" || record_fail "valid 2-record trace exits 0 (got ${conv_rc}: ${conv_err})"
[[ "${conv_out}" == "2" ]] && record_pass "valid trace prints the record count" || record_fail "valid trace prints the record count (got '${conv_out}')"
if rg -q '^TraceLog == <<\[action \|-> "claim".*\[action \|-> "ack".*>>$' "${green}/out.tla"; then
	record_pass "valid trace splices both records into out.tla TraceLog"
else
	record_fail "valid trace splices both records into out.tla TraceLog"
fi

# --- RED: seq must be an integer --------------------------------------------
for shape in float bool; do
	case_dir="${tmp_root}/badseq-${shape}"
	mkdir -p "${case_dir}"
	make_src "${case_dir}"
	if [[ "${shape}" == "float" ]]; then
		seq_token="1.0"
	else
		seq_token="true"
	fi
	printf '{"spec":"TraceReducerLease","seq":%s,"action":"claim","worker":"w1","row":"r1","status":"claimed","tok":1,"accepted":true}\n' \
		"${seq_token}" >"${case_dir}/trace.ndjson"
	run_converter "${case_dir}/trace.ndjson" "${case_dir}/src.tla" "${case_dir}/out.tla"
	[[ "${conv_rc}" -eq 1 ]] && record_pass "${shape} seq exits 1" || record_fail "${shape} seq exits 1 (got ${conv_rc})"
	case "${conv_err}" in
	*"seq must be an integer"*) record_pass "${shape} seq names the integer pin" ;;
	*) record_fail "${shape} seq names the integer pin (got: ${conv_err})" ;;
	esac
done

# --- RED: non-contiguous seq -------------------------------------------------
gap="${tmp_root}/gap"
mkdir -p "${gap}"
make_src "${gap}"
printf '%s\n' \
	'{"spec":"TraceReducerLease","seq":1,"action":"claim","worker":"w1","row":"r1","status":"claimed","tok":1,"accepted":true}' \
	'{"spec":"TraceReducerLease","seq":3,"action":"ack","worker":"w1","row":"r1","status":"succeeded","tok":1,"accepted":true}' \
	>"${gap}/trace.ndjson"
run_converter "${gap}/trace.ndjson" "${gap}/src.tla" "${gap}/out.tla"
[[ "${conv_rc}" -eq 1 ]] && record_pass "non-contiguous seq exits 1" || record_fail "non-contiguous seq exits 1 (got ${conv_rc})"

# --- RED: unsupported module -------------------------------------------------
unknown_out="$(python3 "${converter}" "NoSuchSpec" "${green}/trace.ndjson" "${tmp_root}/unknown-out.tla" "${green}/src.tla" 2>&1)" && unknown_rc=0 || unknown_rc=$?
[[ "${unknown_rc}" -eq 1 ]] && record_pass "unsupported module exits 1" || record_fail "unsupported module exits 1 (got ${unknown_rc})"
case "${unknown_out}" in
*"unsupported trace spec"*) record_pass "unsupported module names the spec pin" ;;
*) record_fail "unsupported module names the spec pin (got: ${unknown_out})" ;;
esac

# --- RED: environment action pin lives in the converter ----------------------
for shape in worker accepted; do
	case_dir="${tmp_root}/env-${shape}"
	mkdir -p "${case_dir}"
	make_src "${case_dir}"
	if [[ "${shape}" == "worker" ]]; then
		env_line='{"spec":"TraceReducerLease","seq":1,"action":"expire","worker":"w1","row":"r1","status":"claimed","tok":1,"accepted":true}'
	else
		env_line='{"spec":"TraceReducerLease","seq":1,"action":"expire","worker":"none","row":"r1","status":"claimed","tok":1,"accepted":false}'
	fi
	printf '%s\n' "${env_line}" >"${case_dir}/trace.ndjson"
	run_converter "${case_dir}/trace.ndjson" "${case_dir}/src.tla" "${case_dir}/out.tla"
	[[ "${conv_rc}" -eq 1 ]] && record_pass "env action with bad ${shape} exits 1" || record_fail "env action with bad ${shape} exits 1 (got ${conv_rc})"
	case "${conv_err}" in
	*"environment action"*) record_pass "env action with bad ${shape} names the environment pin" ;;
	*) record_fail "env action with bad ${shape} names the environment pin (got: ${conv_err})" ;;
	esac
done

printf 'test-tla-trace-convert: %s passed, %s failed\n' "${PASS}" "${FAIL}"
[[ "${FAIL}" -eq 0 ]]
