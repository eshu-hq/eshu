#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
#
# review-attest-fallback.sh: the shell ancestry walk the pre-push adapter
# (scripts/dev/pre-push-review-attest.sh) uses ONLY when the Go hook cannot run
# (#12130: no go on PATH, a toolchain that cannot be fetched, a build failure).
# When Go works, Go decides every push. This file exists so a human push is not
# blocked by a missing toolchain while an agent push still is.
#
# The walk copies go/tools/internal/review/attestation (process.go, classify.go) step
# for step, and reads the SAME basename list Go embeds
# (go/tools/internal/review/attestation/agent-executables.txt). The two are held
# together by one table of fake ps outputs
# (go/tools/internal/review/attestation/testdata/ancestry-fixtures.tsv) that a Go test
# and scripts/tests/test-review-attest-fallback.sh both run.
#
# No environment variable or flag selects the ps binary, the list file or the
# class. The walk takes the ps command as an argument only so a test can pass a
# fake; the adapter always passes review_attest_ps_path. The one variable read is
# the existing ESHU_REVIEW_ATTEST_FORCE_AGENT=1, which can only force the agent
# class.
#
# Sourced by the adapter and by the test; defines functions only. bash 3.2 safe.

# review_attest_ps_path prints the first ps at a fixed absolute path, like Go's
# psCandidates. It prints nothing when neither exists.
review_attest_ps_path() {
	local candidate
	for candidate in /bin/ps /usr/bin/ps; do
		if [ -f "${candidate}" ] && [ -x "${candidate}" ]; then
			printf '%s' "${candidate}"
			return 0
		fi
	done
	return 0
}

# _ra_trim prints its argument without leading or trailing whitespace.
_ra_trim() {
	local s="$1"
	s="${s#"${s%%[![:space:]]*}"}"
	s="${s%"${s##*[![:space:]]}"}"
	printf '%s' "${s}"
}

# review_attest_classify <ps command> <start pid> <agent list file>
# prints exactly one line and always returns 0:
#   human
#   agent:<basename>        (agent:forced-agent under the force override)
#   error:<reason>          (the push cannot be classified; refuse it)
# The walk is Go's Ancestry: ps -o ppid=,comm= and ps -o lstart= for every pid,
# the whole chain is read before anything is decided, and any ps failure, loop,
# or walk deeper than 64 levels is an error, never a class.
review_attest_classify() {
	# The walk reads ASCII whitespace only, as Go does, whatever the caller's locale.
	local LC_ALL=C
	local ps_cmd="$1" start="$2" list="$3"
	local names="" line
	if [ ! -r "${list}" ]; then
		printf 'error:agent list %s is unreadable\n' "${list}"
		return 0
	fi
	while IFS= read -r line || [ -n "${line}" ]; do
		case "${line}" in '' | '#'*) continue ;; esac
		names="${names}${line}"$'\n'
	done <"${list}"
	if [ -z "${names}" ]; then
		printf 'error:agent list %s is empty\n' "${list}"
		return 0
	fi
	if [ "${ESHU_REVIEW_ATTEST_FORCE_AGENT:-}" = "1" ]; then
		printf 'agent:forced-agent\n'
		return 0
	fi
	if [ -z "${ps_cmd}" ]; then
		printf 'error:no ps executable at /bin/ps or /usr/bin/ps\n'
		return 0
	fi

	local pid="${start}" depth=0 seen=" " first="" done_walk=""
	local out trimmed ppid_text rest comm name started ppid
	while [ "${depth}" -lt 64 ]; do
		case "${seen}" in
		*" ${pid} "*)
			printf 'error:process ancestry loops at pid %s\n' "${pid}"
			return 0
			;;
		esac
		seen="${seen}${pid} "
		if ! out="$(LC_ALL=C TZ=UTC "${ps_cmd}" -o 'ppid=,comm=' -p "${pid}" 2>/dev/null)"; then
			printf 'error:look up pid %s\n' "${pid}"
			return 0
		fi
		trimmed="$(_ra_trim "${out}")"
		case "${trimmed}" in
		*" "*) ;;
		*)
			printf 'error:unexpected ps output for pid %s\n' "${pid}"
			return 0
			;;
		esac
		ppid_text="${trimmed%% *}"
		rest="${trimmed#* }"
		comm="$(_ra_trim "${rest}")"
		if ! [[ "${ppid_text}" =~ ^[+-]?[0-9]{1,18}$ ]] || [ -z "${comm}" ]; then
			printf 'error:unexpected ps output for pid %s\n' "${pid}"
			return 0
		fi
		if ! started="$(LC_ALL=C TZ=UTC "${ps_cmd}" -o 'lstart=' -p "${pid}" 2>/dev/null)"; then
			printf 'error:look up start time of pid %s\n' "${pid}"
			return 0
		fi
		if [ -z "$(_ra_trim "${started}")" ]; then
			printf 'error:ps reported no start time for pid %s\n' "${pid}"
			return 0
		fi
		# filepath.Base: drop trailing slashes, then take the last element.
		name="${comm}"
		while [ "${#name}" -gt 1 ] && [ "${name%/}" != "${name}" ]; do name="${name%/}"; done
		name="${name##*/}"
		[ -n "${name}" ] || name="/"
		if [ -z "${first}" ] && [[ $'\n'"${names}" == *$'\n'"${name}"$'\n'* ]]; then
			first="${name}"
		fi
		depth=$((depth + 1))
		# Atoi accepts a sign; compare as a decimal, not as octal.
		case "${ppid_text}" in
		-*) ppid=-$((10#${ppid_text#-})) ;;
		+*) ppid=$((10#${ppid_text#+})) ;;
		*) ppid=$((10#${ppid_text})) ;;
		esac
		if [ "${pid}" -le 1 ] || [ "${ppid}" -le 0 ]; then
			done_walk="yes"
			break
		fi
		pid="${ppid}"
	done
	if [ -z "${done_walk}" ]; then
		printf 'error:process ancestry deeper than 64 levels\n'
		return 0
	fi
	if [ -n "${first}" ]; then
		printf 'agent:%s\n' "${first}"
	else
		printf 'human\n'
	fi
	return 0
}

# review_attest_walk_kind <walk result> prints human, agent or error. Only the
# three shapes review_attest_classify prints are understood; anything else (an
# empty value, a second line, "agent:" with no name) is an error, never a human.
review_attest_walk_kind() {
	case "$1" in
	*$'\n'*) printf 'error\n' ;;
	human) printf 'human\n' ;;
	agent:?*) printf 'agent\n' ;;
	*) printf 'error\n' ;;
	esac
}

# review_attest_decide <walk result> prints the decision for a push the Go hook
# could not decide, as one TAB separated line: outcome (pass or refuse), class,
# signal and lane (the lane is empty on a refusal). Only a clean "human" passes.
review_attest_decide() {
	local walk="$1"
	case "$(review_attest_walk_kind "${walk}")" in
	human)
		printf 'pass\thuman\tshell-fallback:no-agent-ancestor\thuman\n'
		;;
	agent)
		if [ "${walk}" = "agent:forced-agent" ]; then
			printf 'refuse\tagent\tshell-fallback:forced-agent\t\n'
		else
			printf 'refuse\tagent\tshell-fallback:ancestor:%s\t\n' "${walk#agent:}"
		fi
		;;
	*)
		printf 'refuse\tunknown\tshell-fallback:process-table-error\t\n'
		;;
	esac
}

# review_attest_json_string <text> prints text as a JSON string literal.
review_attest_json_string() {
	printf '%s' "$1" | LC_ALL=C awk '
		BEGIN {
			for (i = 1; i < 32; i++) esc[sprintf("%c", i)] = sprintf("\\u%04x", i)
			esc["\n"] = "\\n"; esc["\t"] = "\\t"; esc["\r"] = "\\r"
			printf "\""
			first = 1
		}
		{
			if (!first) printf "\\n"
			first = 0
			n = length($0)
			for (i = 1; i <= n; i++) {
				c = substr($0, i, 1)
				if (c == "\\") printf "\\\\"
				else if (c == "\"") printf "\\\""
				else if (c in esc) printf "%s", esc[c]
				else printf "%s", c
			}
		}
		END { printf "\"" }'
}

# review_attest_log_line <class> <signal> <branch> <sha> <remote> <ref> <lane> <result> <reason>
# prints one push-log line holding only fields of attestation.LogEntry.
review_attest_log_line() {
	local now
	now="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
	printf '{"time":%s,"class":%s,"signal":%s,"branch":%s,"sha":%s,"remote":%s,"ref":%s,"lane":%s,"result":%s,"reason":%s}\n' \
		"$(review_attest_json_string "${now}")" "$(review_attest_json_string "$1")" \
		"$(review_attest_json_string "$2")" "$(review_attest_json_string "$3")" \
		"$(review_attest_json_string "$4")" "$(review_attest_json_string "$5")" \
		"$(review_attest_json_string "$6")" "$(review_attest_json_string "$7")" \
		"$(review_attest_json_string "$8")" "$(review_attest_json_string "$9")"
}
