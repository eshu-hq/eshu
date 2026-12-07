#!/usr/bin/env bash
# test-retry-upload-artifact.sh - hermetic mirror for
# .github/actions/retry-upload-artifact/action.yml (#10569).
#
# Consumed by 8 workflows (build, delta-union-scheduled, formal-tlc, go-fuzz, golden-corpus-gate, live-backend-tests, live-postgres-readiness, replay-coverage-gate) + inlined copy in ci-verify-contracts; nothing pinned its
# internals: silently dropping the verify step or weakening the guard would go green locally. This mirror pins the contract instead:
#   - guard fails fast on a missing source with NO retry (attempt 1 runs
#     only on guard success), and only when if-no-files-found is error
#     (warn keeps the warn-through fallback); guard alone binds WRAPPER_*;
#   - exactly 3 upload attempts, chained failure-to-failure, each
#     continue-on-error, with every passthrough input threaded through;
#   - a fail-closed verify step binding ATTEMPT_1/2/3 + ARTIFACT_NAME that
#     exits nonzero unless some attempt succeeded;
#   - the ci-verify-contracts inlined copy keeps the same shape (guard + 3
#     attempts + fail-closed verify, error mode) with the validator constraint;
#   - ci-verify-contracts runs this mirror in CI.
#
# Pure bash + rg over the checked-in YAML, plus executing the guard/verify
# `run:` bodies extracted from the real file under controlled env vars; no
# network, no GitHub runner. Seeded mutations run against scratch copies --
# the real tree is only ever read.
#
# Matching discipline: matchers tolerate `${{ x }}`/`${{x}}` spacing, `run: |`/`|-`,
# quoted/bare `warn`, and sibling-key order -- all semantically identical YAML. What
# they never tolerate is the WRONG binding (guard outcome wired where an
# attempt outcome belongs, `inputs.name` where `inputs.path` belongs), a
# disabled or reordered verify step, a hardcoded passthrough, a dropped
# truth-table branch, a fail-open exit code, a removed continue-on-error,
# a swapped guard glob, a renamed step id, a version-prefix drift, a
# duplicated step/env/with key, a duplicated with subkey, or a duplicated input default
# (`@v40` is not `@v4`). Structural checks are scoped to the owning step
# block, never file-wide substrings, and never satisfied by YAML comments (except c_constraint_doc, which asserts the documenting comment itself):
# full-line comments are dropped and keys must match anchored on code lines.
set -euo pipefail
repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
mirror_run='run: scripts/test-retry-upload-artifact.sh'
tmp_root="$(mktemp -d)"
trap 'rm -rf "${tmp_root}"' EXIT
WRAPPER_REL=".github/actions/retry-upload-artifact/action.yml"
CONTRACTS_REL=".github/actions/ci-verify-contracts/action.yml"
fail=0
t() { # t <desc> <command...>: record PASS/FAIL, never abort the suite.
	local desc="$1"
	shift
	if "$@" >/dev/null 2>&1; then
		printf 'PASS: %s\n' "${desc}"
	else
		printf 'FAIL: %s\n' "${desc}"
		fail=$((fail + 1))
	fi
}
# --- structural predicates over a tree root (real repo or scratch copy) ---
# DERIVED (rounds 3/6): comments are not configuration. Every structural read
# canonicalizes keys first (canon_keys: quoted/spaced spellings -> `key:`), so
# step pins (`^    (- |  )key:`) and subkey pins see one spelling; uses: count == 3.
marker_line() { # <file> <marker>: first code-line number holding marker.
	rg -n -F -- "$2" "$1" | rg -v -- '^[0-9]+:\s*#' | head -n 1 | cut -d: -f1
}
canon_keys() { # '"k":'/"'k':"/'k :' -> 'k:' on the structural copy; values untouched.
	sed -E -e "s/^([[:space:]]*(-[[:space:]]+)?)[\"']([A-Za-z0-9_-]+)[\"'][[:space:]]*:/\1\3:/" -e 's/^([[:space:]]*(-[[:space:]]+)?[A-Za-z0-9_-]+)[[:space:]]+:/\1:/'; }
step_block() { # <file> <marker>: owning step's code lines (comments dropped).
	local file="$1" marker="$2" start top next
	start="$(marker_line "${file}" "${marker}")"; [ -n "${start}" ] || return 1
	top="$(awk -v s="${start}" 'NR<=s && /^    - /{t=NR} END{print t+0}' "${file}")"; [ "${top}" -gt 0 ] || return 1
	next="$(awk -v s="${top}" 'NR>s && /^    - /{print NR; exit}' "${file}")"
	if [ -n "${next}" ]; then sed -n "${top},$((next - 1))p" "${file}"; else sed -n "${top},\$p" "${file}"; fi | rg -v -- '^[[:space:]]*#' | canon_keys
}
input_block() { # <file>: owning input block; file is canonicalized first so quoted keys locate.
	canon_keys < "$1" | awk '/^  if-no-files-found[ \t]*:/{if(f)exit 1;f=1; print; next} f{ if ($0 ~ /^  [A-Za-z_-]+[ \t]*:/ || $0 ~ /^[^[:space:]]/) exit; print }' | rg -v -- '^[[:space:]]*#'
}
w_inputs_once() { local c code; code="$(rg -v -- '^[[:space:]]*#' "$1/${WRAPPER_REL}" | canon_keys)"; for c in name path if-no-files-found overwrite include-hidden-files retention-days; do [ "$(printf '%s\n' "${code}" | rg -c -- "^  ${c}[[:space:]]*:" || true)" -eq 1 ] || return 1; done; }
env_block() { awk '/^      env:[[:space:]]*(#.*)?$/{f=1;next} f&&/^      [A-Za-z-]+[[:space:]]*:/{exit} f' <<<"$1"; }
# no_coe <block>: reject any step-indent continue-on-error key (fail-open slip).
no_coe() { ! printf '%s\n' "$1" | rg -q -- '^    (- |  )continue-on-error[[:space:]]*:'; }
# uniq_keys <blk> <spec>...: each `key` occurs exactly once at step indent,
# each `key=0` never occurs. Block is already canon_keys-normalized, so
# quoted/spaced spellings count as the same key; a last-wins YAML duplicate
# can no longer hide behind an existence match.
uniq_keys() {
	local blk="$1" s k want n; shift
	for s in "$@"; do k="${s%%=*}" want=1; [ "${s}" = "${k}" ] || want="${s##*=}"
		n="$(printf '%s\n' "${blk}" | rg -c -- "^    (- |  )${k}[[:space:]]*:" || true)"
		[ "${n:-0}" -eq "${want}" ] || return 1
	done
}
w_guard_step() {
	local w="$1/${WRAPPER_REL}" blk; blk="$(step_block "${w}" 'Guard upload sources exist (fail fast, no retry)')" || return 1
	uniq_keys "${blk}" name id if shell run env continue-on-error=0 uses=0 with=0 || return 1
	printf '%s\n' "${blk}" | rg -q -- '^    (- |  )id[[:space:]]*:\s*guard\s*(#.*)?$' &&
		printf '%s\n' "${blk}" | rg -q -- '^    (- |  )if[[:space:]]*:\s*\$\{\{\s*always\(\)\s*\}\}\s*(#.*)?$' && no_coe "${blk}"
}
w_guard_env() {
	local w="$1/${WRAPPER_REL}" blk; blk="$(step_block "${w}" 'Guard upload sources exist (fail fast, no retry)')" || return 1
	[ "$(env_block "${blk}" | rg -c -- '^        [A-Za-z_0-9-]+[[:space:]]*:' || echo 0)" -eq 2 ] || return 1
	printf '%s\n' "${blk}" | rg -q -- '^        WRAPPER_PATH[[:space:]]*:\s*\$\{\{\s*inputs\.path\s*\}\}\s*(#.*)?$' &&
		printf '%s\n' "${blk}" | rg -q -- '^        WRAPPER_IF_NO_FILES_FOUND[[:space:]]*:\s*\$\{\{\s*inputs\.if-no-files-found\s*\}\}\s*(#.*)?$'
}
w_guard_error_only() {
	local w="$1/${WRAPPER_REL}" blk; blk="$(step_block "${w}" 'Guard upload sources exist (fail fast, no retry)')" || return 1
	printf '%s\n' "${blk}" | rg -qF '[ "${WRAPPER_IF_NO_FILES_FOUND}" = "error" ]' &&
		printf '%s\n' "${blk}" | rg -qF 'no files match the upload path, failing fast without retry'
}
w_no_retry() {
	local blk; blk="$(step_block "$1/${WRAPPER_REL}" 'Upload artifact (attempt 1 of 3)')" || return 1
	printf '%s\n' "${blk}" | rg -q -- '^    (- |  )if[[:space:]]*:\s*\$\{\{\s*always\(\)\s*&&\s*steps\.guard\.outcome\s*==\s*.success.\s*\}\}\s*(#.*)?$'
}
each_attempt() { # <file> <pattern>: pattern must hit a code line in EACH attempt block.
	local file="$1" pat="$2" blk m
	for m in 'attempt 1 of 3' 'attempt 2 of 3' 'attempt 3 of 3'; do
		blk="$(step_block "${file}" "${m}")" || return 1
		printf '%s\n' "${blk}" | rg -q -- "${pat}" || return 1
	done
}
with_one() { # <file> <key>: exactly one `key:` under with: in EACH attempt block.
	local file="$1" k="$2" blk m
	for m in 'attempt 1 of 3' 'attempt 2 of 3' 'attempt 3 of 3'; do
		blk="$(step_block "${file}" "${m}")" || return 1
		[ "$(printf '%s\n' "${blk}" | rg -c -- "^        ${k}[[:space:]]*:" || true)" -eq 1 ] || return 1
	done
}
ids_scoped() { # <file> <id-prefix>: each attempt id occurs exactly once, bound to its own block.
	local file="$1" pfx="$2" code n blk
	code="$(rg -v -- '^[[:space:]]*#' "${file}" | canon_keys)"
	for n in 1 2 3; do
		[ "$(printf '%s\n' "${code}" | rg -c -- "^    (- |  )id[[:space:]]*:\s*${pfx}-${n}\s*(#.*)?\$")" -eq 1 ] || return 1
		blk="$(step_block "${file}" "attempt ${n} of 3")" || return 1
		printf '%s\n' "${blk}" | rg -q -- "^    (- |  )id[[:space:]]*:\s*${pfx}-${n}\s*(#.*)?\$" || return 1
		uniq_keys "${blk}" name id if uses with continue-on-error env=0 shell=0 run=0 || return 1
	done
}
w_three_attempts() {
	[ "$(rg -v -- '^[[:space:]]*#' "$1/${WRAPPER_REL}" | canon_keys | rg -c -- '^\s*uses[[:space:]]*:\s*actions/upload-artifact')" -eq 3 ] &&
		each_attempt "$1/${WRAPPER_REL}" '^    (- |  )uses[[:space:]]*:\s*actions/upload-artifact@v4\s*(#.*)?$'
}
w_step_ids() {
	ids_scoped "$1/${WRAPPER_REL}" 'upload-attempt'
}
w_chain() {
	local root="$1" b2 b3
	b2="$(step_block "${root}/${WRAPPER_REL}" 'attempt 2 of 3')" || return 1
	b3="$(step_block "${root}/${WRAPPER_REL}" 'attempt 3 of 3')" || return 1
	printf '%s\n' "${b2}" | rg -q -- '^    (- |  )if[[:space:]]*:\s*\$\{\{\s*always\(\)\s*&&\s*steps\.upload-attempt-1\.outcome\s*==\s*.failure.\s*\}\}\s*(#.*)?$' &&
		printf '%s\n' "${b3}" | rg -q -- '^    (- |  )if[[:space:]]*:\s*\$\{\{\s*always\(\)\s*&&\s*steps\.upload-attempt-2\.outcome\s*==\s*.failure.\s*\}\}\s*(#.*)?$'
}
w_continue_on_error() {
	each_attempt "$1/${WRAPPER_REL}" '^    (- |  )continue-on-error[[:space:]]*:\s*true\s*(#.*)?$'
}
w_verify() {
	local w="$1/${WRAPPER_REL}" blk; blk="$(step_block "${w}" 'Verify artifact upload (fail-closed)')" || return 1
	[ "$(printf '%s\n' "${blk}" | rg -c -- '^        ATTEMPT_[123][[:space:]]*:')" -eq 3 ] || return 1
	uniq_keys "${blk}" name if shell run env continue-on-error=0 id=0 uses=0 with=0 || return 1
	[ "$(env_block "${blk}" | rg -c -- '^        [A-Za-z_0-9-]+[[:space:]]*:' || echo 0)" -eq 4 ] || return 1
	printf '%s\n' "${blk}" | rg -qF 'failing closed' &&
		printf '%s\n' "${blk}" | rg -q -- '^        ATTEMPT_1[[:space:]]*:\s*\$\{\{\s*steps\.upload-attempt-1\.outcome\s*\}\}\s*(#.*)?$' &&
		printf '%s\n' "${blk}" | rg -q -- '^        ATTEMPT_2[[:space:]]*:\s*\$\{\{\s*steps\.upload-attempt-2\.outcome\s*\}\}\s*(#.*)?$' &&
		printf '%s\n' "${blk}" | rg -q -- '^        ATTEMPT_3[[:space:]]*:\s*\$\{\{\s*steps\.upload-attempt-3\.outcome\s*\}\}\s*(#.*)?$' &&
		printf '%s\n' "${blk}" | rg -q -- '^        ARTIFACT_NAME[[:space:]]*:\s*\$\{\{\s*inputs\.name\s*\}\}\s*(#.*)?$' && no_coe "${blk}"
}
w_verify_always_ordered() {
	local w="$1/${WRAPPER_REL}" blk g a1 a2 a3 v; blk="$(step_block "${w}" 'Verify artifact upload (fail-closed)')" || return 1
	uniq_keys "${blk}" if env with=0 || return 1
	printf '%s\n' "${blk}" | rg -q -- '^    (- |  )if[[:space:]]*:\s*\$\{\{\s*always\(\)\s*\}\}\s*(#.*)?$' || return 1
	g="$(marker_line "${w}" 'Guard upload sources exist')"
	a1="$(marker_line "${w}" 'Upload artifact (attempt 1 of 3)')"
	a2="$(marker_line "${w}" 'attempt 2 of 3')"
	a3="$(marker_line "${w}" 'attempt 3 of 3')"
	v="$(marker_line "${w}" 'Verify artifact upload (fail-closed)')"
	[ -n "${g}" ] && [ -n "${a1}" ] && [ -n "${a2}" ] && [ -n "${a3}" ] && [ -n "${v}" ] &&
		[ "${g}" -lt "${a1}" ] && [ "${a1}" -lt "${a2}" ] && [ "${a2}" -lt "${a3}" ] && [ "${a3}" -lt "${v}" ]
}
w_verify_success_paths() {
	local blk; blk="$(step_block "$1/${WRAPPER_REL}" 'Verify artifact upload (fail-closed)')" || return 1
	[ "$(printf '%s\n' "${blk}" | rg -c -- '^\s*exit 0\s*(#.*)?$')" -eq 2 ]
}
w_passthrough() {
	local blk; blk="$(input_block "$1/${WRAPPER_REL}")"; [ -n "${blk}" ] || return 1; w_inputs_once "$1" || return 1
	[ "$(printf '%s\n' "${blk}" | rg -c -- '^    default[[:space:]]*:' || true)" -eq 1 ] || return 1
	each_attempt "$1/${WRAPPER_REL}" '^        if-no-files-found[[:space:]]*:\s*\$\{\{\s*inputs\.if-no-files-found\s*\}\}\s*(#.*)?$' &&
		printf '%s\n' "${blk}" | rg -q -- "^    default[[:space:]]*:\\s*['\"]?warn['\"]?\\s*(#.*)?\$"
}
w_passthrough_rest() {
	local w="$1/${WRAPPER_REL}"
	each_attempt "${w}" '^        overwrite[[:space:]]*:\s*\$\{\{\s*inputs\.overwrite\s*\}\}\s*(#.*)?$' &&
		each_attempt "${w}" '^        include-hidden-files[[:space:]]*:\s*\$\{\{\s*inputs\.include-hidden-files\s*\}\}\s*(#.*)?$' &&
		each_attempt "${w}" '^        retention-days[[:space:]]*:\s*\$\{\{\s*inputs\.retention-days\s*\}\}\s*(#.*)?$'
}
w_passthrough_name_path() {
	local w="$1/${WRAPPER_REL}" k
	for k in name path if-no-files-found overwrite include-hidden-files retention-days; do with_one "${w}" "${k}" || return 1; done
	each_attempt "${w}" '^        name[[:space:]]*:\s*\$\{\{\s*inputs\.name\s*\}\}\s*(#.*)?$' &&
		each_attempt "${w}" '^        path[[:space:]]*:\s*\$\{\{\s*inputs\.path\s*\}\}\s*(#.*)?$'
}
c_guard() {
	local c="$1/${CONTRACTS_REL}" blk ablk; blk="$(step_block "${c}" 'Guard query methodology evidence exists')" || return 1
	uniq_keys "${blk}" name id if shell run continue-on-error=0 uses=0 env=0 with=0 || return 1
	ablk="$(step_block "${c}" 'attempt 1 of 3')" || return 1
	printf '%s\n' "${blk}" | rg -q -- '^    (- |  )if[[:space:]]*:\s*\$\{\{\s*always\(\)\s*&&\s*inputs\.mode\s*!=\s*.smoke.\s*&&\s*inputs\.query_plan\s*==\s*.true.\s*\}\}\s*(#.*)?$' &&
	[ "$(env_block "${blk}" | rg -c -- '^        [A-Za-z_0-9-]+[[:space:]]*:' || echo 0)" -eq 0 ] || return 1
	printf '%s\n' "${blk}" | rg -qF 'qm-evidence-guard' &&
		printf '%s\n' "${blk}" | rg -qF 'failing fast without retry' &&
		printf '%s\n' "${blk}" | rg -qF "compgen -G '.proof-artifacts/query-methodology/*.json'" &&
		printf '%s\n' "${ablk}" | rg -q -- "steps\\.qm-evidence-guard\\.outcome\\s*==\\s*'success'" && no_coe "${blk}"
}
c_attempts() {
	local root="$1" c="${1}/${CONTRACTS_REL}" b1 b2 b3
	ids_scoped "${c}" 'qm-evidence-upload' || return 1
	b1="$(step_block "${c}" 'attempt 1 of 3')" || return 1
	b2="$(step_block "${c}" 'attempt 2 of 3')" || return 1
	b3="$(step_block "${c}" 'attempt 3 of 3')" || return 1
	printf '%s\n' "${b1}" | rg -q -- '^    (- |  )if[[:space:]]*:\s*\$\{\{\s*always\(\)\s*&&\s*inputs\.mode\s*!=\s*.smoke.\s*&&\s*inputs\.query_plan\s*==\s*.true.\s*&&\s*steps\.qm-evidence-guard\.outcome\s*==\s*.success.\s*\}\}\s*(#.*)?$' || return 1
	printf '%s\n' "${b2}" | rg -q -- '^    (- |  )if[[:space:]]*:\s*\$\{\{\s*always\(\)\s*&&\s*inputs\.mode\s*!=\s*.smoke.\s*&&\s*inputs\.query_plan\s*==\s*.true.\s*&&\s*steps\.qm-evidence-upload-1\.outcome\s*==\s*.failure.\s*\}\}\s*(#.*)?$' || return 1
	printf '%s\n' "${b3}" | rg -q -- '^    (- |  )if[[:space:]]*:\s*\$\{\{\s*always\(\)\s*&&\s*inputs\.mode\s*!=\s*.smoke.\s*&&\s*inputs\.query_plan\s*==\s*.true.\s*&&\s*steps\.qm-evidence-upload-2\.outcome\s*==\s*.failure.\s*\}\}\s*(#.*)?$' || return 1
	[ "$(rg -v -- '^[[:space:]]*#' "${c}" | canon_keys | rg -c -- '^\s*uses[[:space:]]*:\s*actions/upload-artifact')" -eq 3 ] &&
		each_attempt "${root}/${CONTRACTS_REL}" '^    (- |  )uses[[:space:]]*:\s*actions/upload-artifact@v4\s*(#.*)?$'
}
c_coe() { each_attempt "$1/${CONTRACTS_REL}" '^    (- |  )continue-on-error[[:space:]]*:\s*true\s*(#.*)?$'; }
c_verify() { # step-scoped: name + 'failing closed' in the verify block, error flag in each attempt block.
	local c="$1/${CONTRACTS_REL}" blk k; blk="$(step_block "${c}" 'Verify query methodology evidence archived (fail-closed)')" || return 1
	for k in name path if-no-files-found; do with_one "${c}" "${k}" || return 1; done
	printf '%s\n' "${blk}" | rg -qF 'failing closed' &&
		each_attempt "${c}" '^        if-no-files-found[[:space:]]*:\s*error\s*(#.*)?$'
}
c_verify_env() {
	local c="$1/${CONTRACTS_REL}" blk; blk="$(step_block "${c}" 'Verify query methodology evidence archived (fail-closed)')" || return 1
	uniq_keys "${blk}" name if shell run env continue-on-error=0 id=0 uses=0 with=0 || return 1
	[ "$(printf '%s\n' "${blk}" | rg -c -- '^        ATTEMPT_[123][[:space:]]*:')" -eq 3 ] || return 1
	[ "$(env_block "${blk}" | rg -c -- '^        [A-Za-z_0-9-]+[[:space:]]*:' || echo 0)" -eq 3 ] || return 1
	printf '%s\n' "${blk}" | rg -q -- '^        ATTEMPT_1[[:space:]]*:\s*\$\{\{\s*steps\.qm-evidence-upload-1\.outcome\s*\}\}\s*(#.*)?$' &&
		printf '%s\n' "${blk}" | rg -q -- '^        ATTEMPT_2[[:space:]]*:\s*\$\{\{\s*steps\.qm-evidence-upload-2\.outcome\s*\}\}\s*(#.*)?$' &&
		printf '%s\n' "${blk}" | rg -q -- '^        ATTEMPT_3[[:space:]]*:\s*\$\{\{\s*steps\.qm-evidence-upload-3\.outcome\s*\}\}\s*(#.*)?$' &&
		printf '%s\n' "${blk}" | rg -q -- '^\s*exit 1\s*$' && no_coe "${blk}"
}
c_verify_pinned_ordered() {
	local c="$1/${CONTRACTS_REL}" blk g a1 a2 a3 v; blk="$(step_block "${c}" 'Verify query methodology evidence archived (fail-closed)')" || return 1
	uniq_keys "${blk}" if env with=0 || return 1
	printf '%s\n' "${blk}" | rg -q -- '^    (- |  )if[[:space:]]*:\s*\$\{\{\s*always\(\)\s*&&\s*inputs\.mode\s*!=\s*.smoke.\s*&&\s*inputs\.query_plan\s*==\s*.true.\s*\}\}\s*(#.*)?$' || return 1
	g="$(marker_line "${c}" 'Guard query methodology evidence exists')"
	a1="$(marker_line "${c}" 'attempt 1 of 3')"
	a2="$(marker_line "${c}" 'attempt 2 of 3')"
	a3="$(marker_line "${c}" 'attempt 3 of 3')"
	v="$(marker_line "${c}" 'Verify query methodology evidence archived (fail-closed)')"
	[ -n "${g}" ] && [ -n "${a1}" ] && [ -n "${a2}" ] && [ -n "${a3}" ] && [ -n "${v}" ] &&
		[ "${g}" -lt "${a1}" ] && [ "${a1}" -lt "${a2}" ] && [ "${a2}" -lt "${a3}" ] && [ "${a3}" -lt "${v}" ]
}
c_constraint_doc() {
	rg -qF 'inlines the retry-upload-artifact shape' "$1/${CONTRACTS_REL}"
}
s_wiring() { # mirror step resolves by name; pins if/shell + anchored run:.
	local blk; blk="$(step_block "$1/${CONTRACTS_REL}" 'Verify retry-upload-artifact mirror')" || return 1
	uniq_keys "${blk}" name if shell run continue-on-error=0 id=0 uses=0 env=0 with=0 || return 1
	printf '%s\n' "${blk}" | rg -q -- '^    (- |  )if[[:space:]]*:\s*\$\{\{\s*inputs\.mode\s*!=\s*.smoke.\s*\}\}\s*(#.*)?$' &&
		printf '%s\n' "${blk}" | rg -q -- '^    (- |  )shell[[:space:]]*:\s*bash\s*(#.*)?$' &&
		printf '%s\n' "${blk}" | rg -q -- '^      run[[:space:]]*: scripts/test-retry-upload-artifact\.sh\s*(#.*)?$' && no_coe "${blk}"
}
# --- behavioral predicates: run the real `run:` bodies under env control ---
extract_run_body() { # <file> <step-marker> <out>: dedented body, anchor-checked.
	local file="$1" marker="$2" out="$3"
	awk -v m="$marker" '
		index($0, m) { in_step = 1; next }
		in_step && $0 ~ /^      run[ \t]*: \|[-+]?[ \t]*$/ { in_run = 1; next }
		in_run && /^    - / { exit }
		in_run { print substr($0, 9) }
	' "${file}" >"${out}"
	rg -qF 'set -euo pipefail' "${out}"
}
b_guard() { # <root> <mode> <have-file:0|1> <want-rc>
	local root="$1" mode="$2" have_file="$3" want_rc="$4"
	local dir body rc
	dir="$(mktemp -d "${tmp_root}/guard.XXXXXX")"
	body="${dir}/guard.sh"
	extract_run_body "${root}/${WRAPPER_REL}" 'Guard upload sources exist' "${body}" || return 1
	[ "${have_file}" -eq 1 ] && printf 'evidence\n' >"${dir}/evidence.json"
	rc=0
	(
		cd "${dir}" && WRAPPER_PATH="${dir}/evidence.json" \
			WRAPPER_IF_NO_FILES_FOUND="${mode}" bash "${body}"
	) || rc=$?
	[ "${rc}" -eq "${want_rc}" ]
}
b_guard_multiline() { # <root> <want-rc>: second path line is the live one.
	local root="$1" want_rc="$2"
	local dir body rc
	dir="$(mktemp -d "${tmp_root}/guard-ml.XXXXXX")"
	body="${dir}/guard.sh"
	extract_run_body "${root}/${WRAPPER_REL}" 'Guard upload sources exist' "${body}" || return 1
	printf 'evidence\n' >"${dir}/evidence.json"
	rc=0
	(
		cd "${dir}" && WRAPPER_PATH="${dir}/missing.json
${dir}/evidence.json" WRAPPER_IF_NO_FILES_FOUND="error" bash "${body}"
	) || rc=$?
	[ "${rc}" -eq "${want_rc}" ]
}
b_verify() { # <root> <a1> <a2> <a3> <want-rc>
	local root="$1" a1="$2" a2="$3" a3="$4" want_rc="$5"
	local dir body rc
	dir="$(mktemp -d "${tmp_root}/verify.XXXXXX")"
	body="${dir}/verify.sh"
	extract_run_body "${root}/${WRAPPER_REL}" 'Verify artifact upload (fail-closed)' "${body}" || return 1
	rc=0
	ATTEMPT_1="${a1}" ATTEMPT_2="${a2}" ATTEMPT_3="${a3}" \
		ARTIFACT_NAME="mirror-probe" bash "${body}" || rc=$?
	[ "${rc}" -eq "${want_rc}" ]
}
cb_guard() { # <root> <have-file:0|1> <want-rc>: inlined contracts guard.
	local root="$1" have_file="$2" want_rc="$3"
	local dir body rc
	dir="$(mktemp -d "${tmp_root}/cguard.XXXXXX")"
	body="${dir}/cguard.sh"
	extract_run_body "${root}/${CONTRACTS_REL}" 'Guard query methodology evidence exists' "${body}" || return 1
	[ "${have_file}" -eq 1 ] && { mkdir -p "${dir}/.proof-artifacts/query-methodology"; printf '{}\n' >"${dir}/.proof-artifacts/query-methodology/evidence.json"; }
	rc=0
	(cd "${dir}" && bash "${body}") || rc=$?
	[ "${rc}" -eq "${want_rc}" ]
}
cb_verify() { # <root> <a1> <a2> <a3> <want-rc>: inlined contracts verify.
	local root="$1" a1="$2" a2="$3" a3="$4" want_rc="$5"
	local dir body rc
	dir="$(mktemp -d "${tmp_root}/cverify.XXXXXX")"
	body="${dir}/cverify.sh"
	extract_run_body "${root}/${CONTRACTS_REL}" 'Verify query methodology evidence archived' "${body}" || return 1
	rc=0
	ATTEMPT_1="${a1}" ATTEMPT_2="${a2}" ATTEMPT_3="${a3}" bash "${body}" || rc=$?
	[ "${rc}" -eq "${want_rc}" ]
}
check_tree() { # check_tree <root>: every invariant; echoes PASS/FAIL, rc = failures.
	local root="$1" saved_fail="${fail}" rc
	fail=0
	t "wrapper: guard step fails fast with no retry" w_guard_step "${root}"
	t "wrapper: guard fails fast only when if-no-files-found is error" w_guard_error_only "${root}"
	t "wrapper: attempt 1 runs only on guard success (real errors never retried)" w_no_retry "${root}"
	t "wrapper: exactly 3 upload-artifact attempts" w_three_attempts "${root}"
	t "wrapper: attempts chain failure-to-failure" w_chain "${root}"
	t "wrapper: every attempt is continue-on-error" w_continue_on_error "${root}"
	t "wrapper: fail-closed verify binds ATTEMPT_* + ARTIFACT_NAME (never WRAPPER_*)" w_verify "${root}"
	t "wrapper: verify passes when attempt 1 or any retry succeeded" w_verify_success_paths "${root}"
	t "wrapper: if-no-files-found passed through on all 3 attempts (warn default)" w_passthrough "${root}"
	t "wrapper: overwrite/hidden-files/retention passed through on all 3 attempts" w_passthrough_rest "${root}"
	t "wrapper: guard env binds WRAPPER_PATH/WRAPPER_IF_NO_FILES_FOUND (never name)" w_guard_env "${root}"
	t "wrapper: verify always runs after all 3 attempts, in order" w_verify_always_ordered "${root}"
	t "wrapper: attempt step ids are stable for chaining" w_step_ids "${root}"
	t "wrapper: name/path passed through on all 3 attempts" w_passthrough_name_path "${root}"
	t "contracts: inlined guard fails fast with no retry" c_guard "${root}"
	t "contracts: inlined copy keeps 3 upload attempts chained failure-to-failure" c_attempts "${root}"
	t "contracts: inlined copy fails closed with error-mode uploads" c_verify "${root}"
	t "contracts: inlined copy documents the validator constraint" c_constraint_doc "${root}"
	t "contracts: verify-contracts runs this mirror in CI" s_wiring "${root}"
	t "contracts: inlined attempts stay continue-on-error" c_coe "${root}"
	t "contracts: inlined verify binds each attempt (no name binding) and fails closed" c_verify_env "${root}"
	t "contracts: inlined verify is pinned and ordered after all attempts" c_verify_pinned_ordered "${root}"
	t "behavior: guard exits 1 on missing source with if-no-files-found=error" b_guard "${root}" error 0 1
	t "behavior: guard exits 0 on missing source with warn (fallback, no fail)" b_guard "${root}" warn 0 0
	t "behavior: guard exits 0 when a source matches (error mode)" b_guard "${root}" error 1 0
	t "behavior: guard honors a live second path line (multiline input)" b_guard_multiline "${root}" 0
	t "behavior: verify exits 0 when attempt 1 succeeded" b_verify "${root}" success failure skipped 0
	t "behavior: verify exits 0 when only the second attempt succeeded" b_verify "${root}" failure success skipped 0
	t "behavior: verify exits 0 when a retry succeeded" b_verify "${root}" failure failure success 0
	t "behavior: verify exits 1 when all 3 attempts failed (fail-closed)" b_verify "${root}" failure failure failure 1
	t "behavior: verify exits 1 when attempts never ran (guard failed upstream)" b_verify "${root}" skipped skipped skipped 1
	t "behavior: contracts guard exits 1 with no evidence" cb_guard "${root}" 0 1
	t "behavior: contracts guard exits 0 with evidence present" cb_guard "${root}" 1 0
	t "behavior: contracts verify passes when a retry succeeded" cb_verify "${root}" failure success skipped 0
	t "behavior: contracts verify fails closed when all attempts failed" cb_verify "${root}" failure failure failure 1
	rc="${fail}"
	fail=$((saved_fail + rc))
	return "${rc}"
}
# --- seeded mutations: scratch copies only, the real tree is never touched ---
copy_actions() { # <dest>: scratch copy of both actions.
	local dest="$1"; mkdir -p "${dest}/.github/actions"
	cp -R "${repo_root}/.github/actions/retry-upload-artifact" "${repo_root}/.github/actions/ci-verify-contracts" "${dest}/.github/actions/"
}
drop_step_block() { # <file> <marker>: delete the step block holding marker.
	local file="$1" marker="$2" start top next
	start="$(marker_line "${file}" "${marker}")"
	[ -n "${start}" ] || { printf 'drop_step_block: marker not found: %s\n' "${marker}" >&2; return 1; }
	top="$(awk -v s="${start}" 'NR<=s && /^    - /{t=NR} END{print t+0}' "${file}")"
	[ "${top}" -gt 0 ] || { printf 'drop_step_block: step start not found: %s\n' "${marker}" >&2; return 1; }
	next="$(awk -v s="${top}" 'NR>s && /^    - /{print NR; exit}' "${file}")"
	if [ -n "${next}" ]; then sed -i "${top},$((next - 1))d" "${file}"; else sed -i "${top},\$d" "${file}"; fi
}
coe_into() { # <file> <marker>: slip continue-on-error:true into the owning step.
	local top; top="$(awk -v s="$(marker_line "$1" "$2")" 'NR<=s && /^    - /{t=NR} END{print t+0}' "$1")"; sed -i "${top}a\\      continue-on-error: true" "$1"
}
mut_drop_verify() { drop_step_block "$1/${WRAPPER_REL}" 'Verify artifact upload (fail-closed)'; }
mut_attempt_count() { sed -i '0,/uses: actions\/upload-artifact@v4/s//uses: actions\/upload-artifact@v3/' "$1/${WRAPPER_REL}"; }
mut_guard() { # delete attempt 1's live if: line; comment decoys never satisfy the seed.
	local f="$1/${WRAPPER_REL}" start top ifln
	start="$(marker_line "${f}" 'Upload artifact (attempt 1 of 3)')" || return 1
	top="$(awk -v s="${start}" 'NR<=s && /^    - /{t=NR} END{print t+0}' "${f}")"
	ifln="$(awk -v s="${top}" 'NR>s && /^[[:space:]]+if:/{print NR; exit}' "${f}")"; [ -n "${ifln}" ] || return 1
	sed -i "${ifln}d" "${f}"
}
mut_passthrough() { sed -i '0,/if-no-files-found: \${{ *inputs\.if-no-files-found *}}/s//if-no-files-found: warn/' "$1/${WRAPPER_REL}"; }
mut_default_comment() { # flip live default warn->error; keep a `default: warn` comment decoy.
	local f="$1/${WRAPPER_REL}"
	sed -i -e '/^  if-no-files-found:/,/^  overwrite:/s/^    default:[[:space:]]*['"'"'"]\?warn['"'"'"]\?[[:space:]]*\(#.*\)\?$/    default: error/' -e 's/^  if-no-files-found:$/  if-no-files-found:\n    # legacy note: default: warn/' "${f}"
}
mut_default_quoted() { sed -i "s/^    default: warn\$/    default: 'warn'/" "$1/${WRAPPER_REL}"; }
mut_default_trailing() { sed -i "s/^    default: warn\$/    default: warn  # still warn/" "$1/${WRAPPER_REL}"; }
mut_inline_drop() { drop_step_block "$1/${CONTRACTS_REL}" 'Verify query methodology evidence archived (fail-closed)'; }
mut_unwire() { sed -i "/${mirror_run//\//\\/}/d" "$1/${CONTRACTS_REL}"; }
mut_verify_coe_w() { coe_into "$1/${WRAPPER_REL}" 'Verify artifact upload (fail-closed)'; }
mut_verify_coe_c() { coe_into "$1/${CONTRACTS_REL}" 'Verify query methodology evidence archived (fail-closed)'; }
mut_verify_coe_sp_w() { local f="$1/${WRAPPER_REL}" top; top="$(awk -v s="$(marker_line "${f}" 'Verify artifact upload (fail-closed)')" 'NR<=s && /^    - /{t=NR} END{print t+0}' "${f}")"; sed -i "${top}a\\      continue-on-error : true" "${f}"; }
dup_after() { # <file> <marker> <anchor> <line>: insert line after anchor within owning step.
	local top aln; top="$(awk -v s="$(marker_line "$1" "$2")" 'NR<=s && /^    - /{t=NR} END{print t+0}' "$1")"
	aln="$(awk -v s="${top}" -v a="$3" 'NR>s && $0 ~ a {print NR; exit}' "$1")"; sed -i "${aln}a\\$4" "$1"
}
mut_dup_if_w() { dup_after "$1/${WRAPPER_REL}" 'Verify artifact upload (fail-closed)' '^      if:' '      if: ${{ success() }}'; }
mut_dup_if_c() { dup_after "$1/${CONTRACTS_REL}" 'Verify query methodology evidence archived (fail-closed)' '^      if:' '      if: ${{ success() }}'; }
mut_dup_id() { dup_after "$1/${WRAPPER_REL}" 'Upload artifact (attempt 1 of 3)' '^      id:' '      id: shadow-duplicate'; }
mut_verify_coe_q_w() { local f="$1/${WRAPPER_REL}" top; top="$(awk -v s="$(marker_line "${f}" 'Verify artifact upload (fail-closed)')" 'NR<=s && /^    - /{t=NR} END{print t+0}' "${f}")"; sed -i "${top}a\\      \"continue-on-error\": true" "${f}"; }
mut_quoted_id() { sed -i 's/^\( *\)id: upload-attempt-1/\1"id": upload-attempt-1/' "$1/${WRAPPER_REL}"; }
mut_wiring_off() { local f="$1/${CONTRACTS_REL}" top ifln; top="$(awk -v s="$(marker_line "${f}" 'Verify retry-upload-artifact mirror')" 'NR<=s && /^    - /{t=NR} END{print t+0}' "${f}")"; ifln="$(awk -v s="${top}" 'NR>s && /^[[:space:]]+if:/{print NR; exit}' "${f}")"; [ -n "${ifln}" ] || return 1; sed -i "${ifln}s/.*/      if: \${{ false }}/" "${f}"; }
mut_wiring_echo() { local f="$1/${CONTRACTS_REL}" top runln; top="$(awk -v s="$(marker_line "${f}" 'Verify retry-upload-artifact mirror')" 'NR<=s && /^    - /{t=NR} END{print t+0}' "${f}")"; runln="$(awk -v s="${top}" 'NR>s && /^[[:space:]]+run:/{print NR; exit}' "${f}")"; [ -n "${runln}" ] || return 1; sed -i "${runln}s|.*|      run: echo noop # run: scripts/test-retry-upload-artifact.sh|" "${f}"; }
mut_wiring_coe() { coe_into "$1/${CONTRACTS_REL}" 'Verify retry-upload-artifact mirror'; }
mut_verify_name() { sed -i 's/["'"'"']\?ARTIFACT_NAME["'"'"']\?[[:space:]]*:[[:space:]]*\${{ *inputs\.name *}}/ARTIFACT_NAME: ${{ inputs.path }}/' "$1/${WRAPPER_REL}"; }
mut_verify_extra() { sed -i '/^        ["'"'"']\?ARTIFACT_NAME["'"'"']\?[[:space:]]*:/a\        EXTRA_UNPINNED: ${{ inputs.name }}' "$1/${WRAPPER_REL}"; }
mut_dup_env_w() { dup_after "$1/${WRAPPER_REL}" 'Verify artifact upload (fail-closed)' '^      env:' '      env:'; }
mut_dup_path_w() { dup_after "$1/${WRAPPER_REL}" 'Upload artifact (attempt 1 of 3)' '^        path:' '        path: /tmp/evil'; }
mut_dup_default() { sed -i 's/^    default: warn$/    default: warn\n    default: error/' "$1/${WRAPPER_REL}"; }
mut_dup_input() { sed -i '/^runs:/i\  if-no-files-found:\n    description: duplicate input block (must trip passthrough).\n    required: false\n    default: error' "$1/${WRAPPER_REL}"; }
run_seed() { # <name> <mutator|''> <want>: mutated copy must FAIL naming want.
	local name="$1" mut="$2" want="$3" dir log outer_fail="${fail}"
	dir="$(mktemp -d "${tmp_root}/seed-${name}.XXXXXX")"
	copy_actions "${dir}"
	if [ -n "${mut}" ]; then cp -R "${dir}/.github" "${dir}/pristine"
		if ! "${mut}" "${dir}"; then printf 'FAIL: seed %s mutator errored (marker drift?)\n' "${name}"; fail=$((fail + 1)); return; fi
		if diff -r -q "${dir}/pristine" "${dir}/.github" >/dev/null; then printf 'FAIL: seed %s left tree unchanged (deflated seed)\n' "${name}"; fail=$((fail + 1)); return; fi
	fi
	log="${dir}/check.log"
	if check_tree "${dir}" >"${log}" 2>&1; then
		fail="${outer_fail}"
		printf 'FAIL: seed %s still passes (mutation not detected)\n' "${name}"
		fail=$((fail + 1))
		return
	fi
	if ! rg -qF "${want}" "${log}"; then
		fail="${outer_fail}"
		printf 'FAIL: seed %s failed for the wrong reason (want [%s])\n' "${name}" "${want}"
		fail=$((fail + 1))
		return
	fi
	fail="${outer_fail}"
	printf 'PASS: seed %s trips [%s]\n' "${name}" "${want}"
}
fail=0
check_tree "${repo_root}" || true
seed_green_like() { # <name> [mut]: copy (+ optional harmless mutation) must pass.
	local name="$1" mut="${2:-}" dir log rc outer_fail="${fail}"
	dir="$(mktemp -d "${tmp_root}/seed-green.XXXXXX")"
	copy_actions "${dir}"
	[ -n "${mut}" ] && "${mut}" "${dir}"
	log="${dir}/check.log"
	rc=0
	check_tree "${dir}" >"${log}" 2>&1 || rc=$?
	fail="${outer_fail}"
	if [ "${rc}" -ne 0 ]; then
		printf 'FAIL: seeded GREEN %s: copy fails the mirror\n' "${name}"
		sed -n '1,40p' "${log}" >&2
		fail=$((fail + 1))
	else
		printf 'PASS: seeded GREEN %s: copy passes the mirror\n' "${name}"
	fi
}
seed_green_like green
seed_green_like quoted-id mut_quoted_id
seed_green_like quoted-default mut_default_quoted
seed_green_like trailing-comment-default mut_default_trailing
run_seed drop-verify mut_drop_verify 'FAIL: wrapper: fail-closed verify binds'
run_seed attempt-count mut_attempt_count 'FAIL: wrapper: exactly 3 upload-artifact attempts'
run_seed remove-guard mut_guard 'FAIL: wrapper: attempt 1 runs only on guard success'
run_seed passthrough mut_passthrough 'FAIL: wrapper: if-no-files-found passed through'
run_seed default-comment mut_default_comment 'FAIL: wrapper: if-no-files-found passed through'
run_seed inline-drop mut_inline_drop 'FAIL: contracts: inlined copy fails closed'
run_seed unwire-mirror mut_unwire 'FAIL: contracts: verify-contracts runs this mirror'
run_seed verify-coe-wrapper mut_verify_coe_w 'FAIL: wrapper: fail-closed verify binds'
run_seed verify-coe-spaced mut_verify_coe_sp_w 'FAIL: wrapper: fail-closed verify binds'
run_seed verify-coe-quoted mut_verify_coe_q_w 'FAIL: wrapper: fail-closed verify binds'
run_seed verify-coe-contracts mut_verify_coe_c 'FAIL: contracts: inlined verify binds each attempt'
run_seed dup-if-wrapper mut_dup_if_w 'FAIL: wrapper: fail-closed verify binds'
run_seed dup-if-contracts mut_dup_if_c 'FAIL: contracts: inlined verify binds each attempt'
run_seed dup-id-attempt mut_dup_id 'FAIL: wrapper: attempt step ids are stable for chaining'
run_seed wiring-off mut_wiring_off 'FAIL: contracts: verify-contracts runs this mirror'
run_seed wiring-echo mut_wiring_echo 'FAIL: contracts: verify-contracts runs this mirror'
run_seed wiring-coe mut_wiring_coe 'FAIL: contracts: verify-contracts runs this mirror'
run_seed verify-name mut_verify_name 'FAIL: wrapper: fail-closed verify'
run_seed verify-extra-key mut_verify_extra 'FAIL: wrapper: fail-closed verify'
run_seed dup-env-wrapper mut_dup_env_w 'FAIL: wrapper: fail-closed verify binds'
run_seed dup-path-evil mut_dup_path_w 'FAIL: wrapper: name/path passed through'
run_seed dup-default mut_dup_default 'FAIL: wrapper: if-no-files-found passed through'
run_seed dup-input-block mut_dup_input 'FAIL: wrapper: if-no-files-found passed through'
echo
echo "test-retry-upload-artifact: ${fail} failed"
[ "${fail}" -eq 0 ]
