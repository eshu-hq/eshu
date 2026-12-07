#!/usr/bin/env bash
# test-retry-upload-artifact.sh - hermetic mirror for
# .github/actions/retry-upload-artifact/action.yml (#10569).
#
# The wrapper is consumed by the build / live-backend / replay-coverage /
# delta-union / live-postgres-readiness / golden-corpus surfaces (plus an
# inlined copy in ci-verify-contracts/action.yml), and nothing pinned its
# internals: silently dropping the verify step or weakening the guard would
# go green locally. This mirror pins the contract instead:
#   - guard fails fast on a missing source with NO retry (attempt 1 runs
#     only on guard success), and only when if-no-files-found is error
#     (warn keeps the warn-through fallback);
#   - exactly 3 upload attempts, chained failure-to-failure, each
#     continue-on-error, with every passthrough input threaded through;
#   - a fail-closed verify step that exits nonzero unless some attempt
#     succeeded;
#   - the ci-verify-contracts inlined copy keeps the same shape (guard +
#     3 attempts + fail-closed verify, error mode) with the documented
#     validator constraint;
#   - ci-verify-contracts runs this mirror in CI.
#
# Pure bash + rg over the checked-in YAML, plus executing the guard/verify
# `run:` bodies extracted from the real file under controlled env vars; no
# network, no GitHub runner. Seeded mutations run against scratch copies --
# the real tree is only ever read.
#
# Matching discipline (deliberate): expression matchers tolerate `${{ x }}`
# vs `${{x}}` spacing, `run: |` vs `run: |-`, quoted vs bare `warn`, and
# sibling-key order inside a step -- all semantically identical YAML. What
# they never tolerate is the WRONG binding (guard outcome wired where an
# attempt outcome belongs, `inputs.name` where `inputs.path` belongs), a
# disabled or reordered verify step, a hardcoded passthrough, a dropped
# truth-table branch, a fail-open exit code, a removed continue-on-error,
# a swapped guard glob, a renamed step id, or a version-prefix drift
# (`@v40` is not `@v4`). Structural checks are scoped to the owning step
# block, never file-wide substrings.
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

step_block() { # <file> <marker>: print the step block holding marker.
	local file="$1" marker="$2" start next
	start="$(rg -n -F "${marker}" "${file}" | head -n 1 | cut -d: -f1)"
	[ -n "${start}" ] || return 1
	next="$(awk -v s="${start}" 'NR>s && /^    - name: /{print NR; exit}' "${file}")"
	if [ -n "${next}" ]; then
		sed -n "${start},$((next - 1))p" "${file}"
	else
		sed -n "${start},\$p" "${file}"
	fi
}

w_guard_step() {
	local w="$1/${WRAPPER_REL}" blk
	blk="$(step_block "${w}" 'Guard upload sources exist (fail fast, no retry)')" || return 1
	printf '%s\n' "${blk}" | rg -qF 'id: guard' &&
		printf '%s\n' "${blk}" | rg -q -- 'if:\s*\$\{\{\s*always\(\)\s*\}\}'
}

w_guard_env() {
	local w="$1/${WRAPPER_REL}" blk
	blk="$(step_block "${w}" 'Guard upload sources exist (fail fast, no retry)')" || return 1
	printf '%s\n' "${blk}" | rg -q -- 'WRAPPER_PATH:\s*\$\{\{\s*inputs\.path\s*\}\}' &&
		printf '%s\n' "${blk}" | rg -q -- 'WRAPPER_IF_NO_FILES_FOUND:\s*\$\{\{\s*inputs\.if-no-files-found\s*\}\}'
}

w_guard_error_only() {
	local w="$1/${WRAPPER_REL}"
	rg -qF '[ "${WRAPPER_IF_NO_FILES_FOUND}" = "error" ]' "${w}" &&
		rg -qF 'no files match the upload path, failing fast without retry' "${w}"
}

w_no_retry() {
	rg -q -- "steps\\.guard\\.outcome\\s*==\\s*'success'" "$1/${WRAPPER_REL}"
}

w_three_attempts() {
	[ "$(rg -c -- 'uses:\s*actions/upload-artifact@v4\s*$' "$1/${WRAPPER_REL}")" -eq 3 ]
}

w_step_ids() {
	local w="$1/${WRAPPER_REL}"
	rg -qF 'id: upload-attempt-1' "${w}" &&
		rg -qF 'id: upload-attempt-2' "${w}" &&
		rg -qF 'id: upload-attempt-3' "${w}"
}

w_chain() {
	local w="$1/${WRAPPER_REL}"
	rg -q -- "steps\\.upload-attempt-1\\.outcome\\s*==\\s*'failure'" "${w}" &&
		rg -q -- "steps\\.upload-attempt-2\\.outcome\\s*==\\s*'failure'" "${w}"
}

w_continue_on_error() {
	[ "$(rg -c -- 'continue-on-error:\s*true' "$1/${WRAPPER_REL}")" -eq 3 ]
}

w_verify() {
	local w="$1/${WRAPPER_REL}" blk
	blk="$(step_block "${w}" 'Verify artifact upload (fail-closed)')" || return 1
	printf '%s\n' "${blk}" | rg -qF 'failing closed' &&
		printf '%s\n' "${blk}" | rg -q -- 'ATTEMPT_1:\s*\$\{\{\s*steps\.upload-attempt-1\.outcome\s*\}\}' &&
		printf '%s\n' "${blk}" | rg -q -- 'ATTEMPT_2:\s*\$\{\{\s*steps\.upload-attempt-2\.outcome\s*\}\}' &&
		printf '%s\n' "${blk}" | rg -q -- 'ATTEMPT_3:\s*\$\{\{\s*steps\.upload-attempt-3\.outcome\s*\}\}'
}

w_verify_always_ordered() {
	local w="$1/${WRAPPER_REL}" blk g a1 a2 a3 v
	blk="$(step_block "${w}" 'Verify artifact upload (fail-closed)')" || return 1
	printf '%s\n' "${blk}" | rg -q -- 'if:\s*\$\{\{\s*always\(\)\s*\}\}\s*$' || return 1
	g="$(rg -n -F 'Guard upload sources exist' "${w}" | head -n 1 | cut -d: -f1)"
	a1="$(rg -n -F 'Upload artifact (attempt 1 of 3)' "${w}" | head -n 1 | cut -d: -f1)"
	a2="$(rg -n -F 'attempt 2 of 3' "${w}" | head -n 1 | cut -d: -f1)"
	a3="$(rg -n -F 'attempt 3 of 3' "${w}" | head -n 1 | cut -d: -f1)"
	v="$(rg -n -F 'Verify artifact upload (fail-closed)' "${w}" | head -n 1 | cut -d: -f1)"
	[ -n "${g}" ] && [ -n "${a1}" ] && [ -n "${a2}" ] && [ -n "${a3}" ] && [ -n "${v}" ] &&
		[ "${g}" -lt "${a1}" ] && [ "${a1}" -lt "${a2}" ] && [ "${a2}" -lt "${a3}" ] && [ "${a3}" -lt "${v}" ]
}

w_verify_success_paths() {
	local blk
	blk="$(step_block "$1/${WRAPPER_REL}" 'Verify artifact upload (fail-closed)')" || return 1
	[ "$(printf '%s\n' "${blk}" | rg -c -- 'exit 0')" -eq 2 ]
}

w_passthrough() {
	local w="$1/${WRAPPER_REL}"
	[ "$(rg -c -- 'if-no-files-found:\s*\$\{\{\s*inputs\.if-no-files-found\s*\}\}' "${w}")" -eq 3 ] &&
		rg -q -- "default:\s*['\"]?warn['\"]?" "${w}"
}

w_passthrough_rest() {
	local w="$1/${WRAPPER_REL}"
	[ "$(rg -c -- 'overwrite:\s*\$\{\{\s*inputs\.overwrite\s*\}\}' "${w}")" -eq 3 ] &&
		[ "$(rg -c -- 'include-hidden-files:\s*\$\{\{\s*inputs\.include-hidden-files\s*\}\}' "${w}")" -eq 3 ] &&
		[ "$(rg -c -- 'retention-days:\s*\$\{\{\s*inputs\.retention-days\s*\}\}' "${w}")" -eq 3 ]
}

w_passthrough_name_path() {
	local w="$1/${WRAPPER_REL}"
	[ "$(rg -c -- '^\s+name:\s*\$\{\{\s*inputs\.name\s*\}\}' "${w}")" -eq 3 ] &&
		[ "$(rg -c -- '^\s+path:\s*\$\{\{\s*inputs\.path\s*\}\}' "${w}")" -eq 3 ]
}

c_guard() {
	local c="$1/${CONTRACTS_REL}"
	rg -qF 'qm-evidence-guard' "${c}" &&
		rg -qF 'failing fast without retry' "${c}" &&
		rg -qF "compgen -G '.proof-artifacts/query-methodology/*.json'" "${c}" &&
		rg -q -- "steps\\.qm-evidence-guard\\.outcome\\s*==\\s*'success'" "${c}"
}

c_attempts() {
	local c="$1/${CONTRACTS_REL}"
	[ "$(rg -c -- 'uses:\s*actions/upload-artifact@v4\s*$' "${c}")" -eq 3 ] &&
		rg -q -- "steps\\.qm-evidence-upload-1\\.outcome\\s*==\\s*'failure'" "${c}" &&
		rg -q -- "steps\\.qm-evidence-upload-2\\.outcome\\s*==\\s*'failure'" "${c}"
}

c_coe() {
	[ "$(rg -c -- 'continue-on-error:\s*true' "$1/${CONTRACTS_REL}")" -eq 3 ]
}

c_verify() {
	local c="$1/${CONTRACTS_REL}"
	rg -qF 'Verify query methodology evidence archived (fail-closed)' "${c}" &&
		rg -qF 'failing closed' "${c}" &&
		[ "$(rg -cF -- 'if-no-files-found: error' "${c}")" -eq 3 ]
}

c_verify_env() {
	local c="$1/${CONTRACTS_REL}" blk
	blk="$(step_block "${c}" 'Verify query methodology evidence archived (fail-closed)')" || return 1
	printf '%s\n' "${blk}" | rg -q -- 'ATTEMPT_1:\s*\$\{\{\s*steps\.qm-evidence-upload-1\.outcome\s*\}\}' &&
		printf '%s\n' "${blk}" | rg -q -- 'ATTEMPT_2:\s*\$\{\{\s*steps\.qm-evidence-upload-2\.outcome\s*\}\}' &&
		printf '%s\n' "${blk}" | rg -q -- 'ATTEMPT_3:\s*\$\{\{\s*steps\.qm-evidence-upload-3\.outcome\s*\}\}' &&
		printf '%s\n' "${blk}" | rg -q -- 'exit 1'
}

c_constraint_doc() {
	rg -qF 'inlines the retry-upload-artifact shape' "$1/${CONTRACTS_REL}"
}

s_wiring() {
	rg -qF "${mirror_run}" "$1/${CONTRACTS_REL}"
}

# --- behavioral predicates: run the real `run:` bodies under env control ---

extract_run_body() { # <file> <step-marker> <out>: dedented body, anchor-checked.
	local file="$1" marker="$2" out="$3"
	awk -v m="$marker" '
		index($0, m) { in_step = 1; next }
		in_step && $0 ~ /^      run: \|[-+]?[ \t]*$/ { in_run = 1; next }
		in_run && /^    - name: / { exit }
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
	if [ "${have_file}" -eq 1 ]; then
		printf 'evidence\n' >"${dir}/evidence.json"
	fi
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
	if [ "${have_file}" -eq 1 ]; then
		mkdir -p "${dir}/.proof-artifacts/query-methodology"
		printf '{}\n' >"${dir}/.proof-artifacts/query-methodology/evidence.json"
	fi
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
	t "wrapper: fail-closed verify step exits nonzero when all attempts fail" w_verify "${root}"
	t "wrapper: verify passes when attempt 1 or any retry succeeded" w_verify_success_paths "${root}"
	t "wrapper: if-no-files-found passed through on all 3 attempts (warn default)" w_passthrough "${root}"
	t "wrapper: overwrite/hidden-files/retention passed through on all 3 attempts" w_passthrough_rest "${root}"
	t "wrapper: guard env binds the live path input (not name)" w_guard_env "${root}"
	t "wrapper: verify always runs after all 3 attempts, in order" w_verify_always_ordered "${root}"
	t "wrapper: attempt step ids are stable for chaining" w_step_ids "${root}"
	t "wrapper: name/path passed through on all 3 attempts" w_passthrough_name_path "${root}"
	t "contracts: inlined guard fails fast with no retry" c_guard "${root}"
	t "contracts: inlined copy keeps 3 upload attempts chained failure-to-failure" c_attempts "${root}"
	t "contracts: inlined copy fails closed with error-mode uploads" c_verify "${root}"
	t "contracts: inlined copy documents the validator constraint" c_constraint_doc "${root}"
	t "contracts: verify-contracts runs this mirror in CI" s_wiring "${root}"
	t "contracts: inlined attempts stay continue-on-error" c_coe "${root}"
	t "contracts: inlined verify binds each attempt and fails closed" c_verify_env "${root}"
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

copy_actions() {
	local dest="$1"
	mkdir -p "${dest}/.github/actions"
	cp -R "${repo_root}/.github/actions/retry-upload-artifact" "${dest}/.github/actions/"
	cp -R "${repo_root}/.github/actions/ci-verify-contracts" "${dest}/.github/actions/"
}

drop_step_block() { # <file> <marker>: delete the step block holding marker.
	local file="$1" marker="$2" start next
	start="$(rg -n -F "${marker}" "${file}" | head -n 1 | cut -d: -f1)"
	[ -n "${start}" ] || {
		printf 'drop_step_block: marker not found: %s\n' "${marker}" >&2
		return 1
	}
	next="$(awk -v s="${start}" 'NR>s && /^    - name: /{print NR; exit}' "${file}")"
	if [ -n "${next}" ]; then
		sed -i "${start},$((next - 1))d" "${file}"
	else
		sed -i "${start},\$d" "${file}"
	fi
}

mut_drop_verify() { drop_step_block "$1/${WRAPPER_REL}" 'Verify artifact upload (fail-closed)'; }
mut_attempt_count() { sed -i '0,/uses: actions\/upload-artifact@v4/s//uses: actions\/upload-artifact@v3/' "$1/${WRAPPER_REL}"; }
mut_guard() { sed -i 's|always() && steps.guard.outcome == .success.|always()|' "$1/${WRAPPER_REL}"; }
mut_passthrough() { sed -i '0,/if-no-files-found: \${{ *inputs\.if-no-files-found *}}/s//if-no-files-found: warn/' "$1/${WRAPPER_REL}"; }
mut_inline_drop() { drop_step_block "$1/${CONTRACTS_REL}" 'Verify query methodology evidence archived (fail-closed)'; }
mut_unwire() { sed -i "/${mirror_run//\//\\/}/d" "$1/${CONTRACTS_REL}"; }

run_seed() { # <name> <mutator|''> <want>: mutated copy must FAIL naming want.
	local name="$1" mut="$2" want="$3"
	local dir log outer_fail="${fail}"
	dir="$(mktemp -d "${tmp_root}/seed-${name}.XXXXXX")"
	copy_actions "${dir}"
	if [ -n "${mut}" ]; then
		cp -R "${dir}/.github" "${dir}/pristine"
		if ! "${mut}" "${dir}"; then
			printf 'FAIL: seed %s mutator errored (marker drift?)\n' "${name}"
			fail=$((fail + 1))
			return
		fi
		if diff -r -q "${dir}/pristine" "${dir}/.github" >/dev/null; then
			printf 'FAIL: seed %s left tree unchanged (deflated seed)\n' "${name}"
			fail=$((fail + 1))
			return
		fi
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

seed_green() { # unedited copy must pass the whole mirror.
	local dir log rc outer_fail="${fail}"
	dir="$(mktemp -d "${tmp_root}/seed-green.XXXXXX")"
	copy_actions "${dir}"
	log="${dir}/check.log"
	rc=0
	check_tree "${dir}" >"${log}" 2>&1 || rc=$?
	fail="${outer_fail}"
	if [ "${rc}" -ne 0 ]; then
		printf 'FAIL: seeded GREEN: unedited copy fails the mirror\n'
		sed -n '1,40p' "${log}" >&2
		fail=$((fail + 1))
	else
		printf 'PASS: seeded GREEN: unedited copy passes the mirror\n'
	fi
}

seed_green
run_seed drop-verify mut_drop_verify 'FAIL: wrapper: fail-closed verify step'
run_seed attempt-count mut_attempt_count 'FAIL: wrapper: exactly 3 upload-artifact attempts'
run_seed remove-guard mut_guard 'FAIL: wrapper: attempt 1 runs only on guard success'
run_seed passthrough mut_passthrough 'FAIL: wrapper: if-no-files-found passed through'
run_seed inline-drop mut_inline_drop 'FAIL: contracts: inlined copy fails closed'
run_seed unwire-mirror mut_unwire 'FAIL: contracts: verify-contracts runs this mirror'

echo
echo "test-retry-upload-artifact: ${fail} failed"
[ "${fail}" -eq 0 ]
