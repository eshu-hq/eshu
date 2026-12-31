#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
#
# test-review-attest-fallback.sh: runs the shell ancestry walk that the pre-push
# adapter uses when the Go hook cannot run (scripts/lib/common/review-attest-fallback.sh)
# over the same table of fake ps outputs the Go Classify test runs
# (go/tools/internal/review/attestation/testdata/ancestry-fixtures.tsv). Both walks must
# agree with the expected class on every row (#12130).
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd -P)"
fixtures="${root}/go/tools/internal/review/attestation/testdata/ancestry-fixtures.tsv"
list="${root}/go/tools/internal/review/attestation/agent-executables.txt"
# shellcheck source=scripts/lib/common/review-attest-fallback.sh
. "${root}/scripts/lib/common/review-attest-fallback.sh"

unset ESHU_REVIEW_ATTEST_FORCE_AGENT
work="$(mktemp -d)"
trap 'rm -rf "${work}"' EXIT
failures=0
checked=0

pass() { printf 'test-review-attest-fallback: ok   %s\n' "$1"; }
fail() {
	printf 'test-review-attest-fallback: FAIL: %s\n' "$1" >&2
	failures=$((failures + 1))
}
expect_eq() { # expect_eq <description> <got> <want>
	checked=$((checked + 1))
	if [ "$2" = "$3" ]; then pass "$1"; else fail "$1: got '$2', want '$3'"; fi
}

# A fake ps. It answers from $0's sibling "data" directory: <pid>.lookup holds
# the text of `-o ppid=,comm=`, <pid>.lstart the text of `-o lstart=`; a file
# holding @fail, or a missing file, makes ps exit 1.
fake_ps="${work}/ps"
cat >"${fake_ps}" <<'PS'
#!/usr/bin/env bash
dir="$(dirname "$0")/data"
pid="${4:-}"
case "$2" in
ppid=,comm=) file="${dir}/${pid}.lookup" ;;
lstart=) file="${dir}/${pid}.lstart" ;;
*) exit 2 ;;
esac
[ -f "${file}" ] || exit 1
content="$(cat "${file}")"
[ "${content}" = "@fail" ] && exit 1
printf '%s\n' "${content}"
PS
chmod +x "${fake_ps}"

name="" expect="" start="" force=""
reset_case() {
	rm -rf "${work}/data"
	mkdir -p "${work}/data"
	name="" expect="" start="" force=""
}
reset_case
while IFS= read -r line || [ -n "${line}" ]; do
	case "${line}" in '' | '#'*) continue ;; esac
	IFS=$'\t' read -r kind a b c <<<"${line}"
	case "${kind}" in
	case) name="${a}" ;;
	expect) expect="${a}" ;;
	start) start="${a}" ;;
	force) force="1" ;;
	ps)
		printf '%s' "${b}" >"${work}/data/${a}.lookup"
		printf '%s' "${c}" >"${work}/data/${a}.lstart"
		;;
	end)
		got="$(ESHU_REVIEW_ATTEST_FORCE_AGENT="${force}" review_attest_classify "${fake_ps}" "${start}" "${list}")"
		case "${got}" in error:*) got="error" ;; esac
		expect_eq "fixture: ${name}" "${got}" "${expect}"
		reset_case
		;;
	esac
done <"${fixtures}"
[ "${checked}" -ge 30 ] || fail "only ${checked} fixtures ran"

# Guards the fixtures cannot express.
empty_list="${work}/empty.txt"
printf '# only a comment\n\n' >"${empty_list}"
reset_case
printf '0 /bin/bash' >"${work}/data/100.lookup"
printf 'Tue Jan  2 00:00:00 2026' >"${work}/data/100.lstart"
got="$(review_attest_classify "${fake_ps}" 100 "${empty_list}")"
expect_eq "an empty agent list is an error, not a human" "${got%%:*}" "error"
got="$(review_attest_classify "${fake_ps}" 100 "${work}/missing.txt")"
expect_eq "a missing agent list is an error" "${got%%:*}" "error"
got="$(review_attest_classify "" 100 "${list}")"
expect_eq "no ps executable is an error" "${got%%:*}" "error"
got="$(review_attest_classify "${fake_ps}" 100 "${list}")"
expect_eq "control: the same process table is a human" "${got}" "human"

# A ps earlier on PATH is never used by the adapter's lookup.
shim="${work}/shim"
mkdir -p "${shim}"
printf '#!/bin/sh\necho "1 /opt/claude"\n' >"${shim}/ps"
chmod +x "${shim}/ps"
real_ps="$(PATH="${shim}:${PATH}" review_attest_ps_path)"
case "${real_ps}" in /bin/ps | /usr/bin/ps) pass "review_attest_ps_path ignores a ps on PATH" ;; *) fail "review_attest_ps_path = '${real_ps}'" ;; esac

# The walk result decides the push. The adapter calls these two functions with
# the walk's own output, so each result maps to one kind, outcome, class and signal.
check_decision() { # check_decision <name> <walk result> <kind> <outcome> <class> <signal> <lane>
	local name="$1" walk="$2" row
	expect_eq "decision ${name}: kind" "$(review_attest_walk_kind "${walk}")" "$3"
	row="$(review_attest_decide "${walk}")"
	expect_eq "decision ${name}: outcome, class, signal, lane" "${row}" "$4"$'\t'"$5"$'\t'"$6"$'\t'"$7"
}
check_decision "human" "human" human pass human shell-fallback:no-agent-ancestor human
check_decision "an agent ancestor" "agent:claude" agent refuse agent shell-fallback:ancestor:claude ""
check_decision "a forced agent" "agent:forced-agent" agent refuse agent shell-fallback:forced-agent ""
check_decision "a process table error" "error:look up pid 7" error refuse unknown shell-fallback:process-table-error ""
check_decision "an empty result" "" error refuse unknown shell-fallback:process-table-error ""
check_decision "an unknown word" "maybe" error refuse unknown shell-fallback:process-table-error ""
check_decision "a human line followed by more text" $'human\nagent:claude' error refuse unknown shell-fallback:process-table-error ""
check_decision "an agent line followed by a human line" $'agent:claude\nhuman' error refuse unknown shell-fallback:process-table-error ""
check_decision "an agent with no name" "agent:" error refuse unknown shell-fallback:process-table-error ""

# JSON strings escape what a log line must not break on.
expect_eq "json string escapes quotes, backslashes and newlines" \
	"$(review_attest_json_string $'a"b\\c\nd\te')" '"a\"b\\c\nd\te"'
expect_eq "json string keeps non-ASCII bytes" "$(review_attest_json_string 'caf'$'\xc3\xa9')" '"caf'$'\xc3\xa9''"'

if [ "${failures}" -ne 0 ]; then
	printf 'test-review-attest-fallback: %s check(s) failed\n' "${failures}" >&2
	exit 1
fi
printf 'test-review-attest-fallback: all %s checks passed\n' "${checked}"
