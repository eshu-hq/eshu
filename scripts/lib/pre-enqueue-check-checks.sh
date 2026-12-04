#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
# shellcheck disable=SC2154 # globals are set by the sourcing script.
#
# The checks arm of scripts/dev/pre-enqueue-check.sh (#8381, #9094). Sourced,
# not run: run_checks_arm uses the caller's GH, repo, want, pr_json, in_group,
# pass, fail and note, plus ruleset_contexts, manifest_contexts, disp_ctx and
# disp_reason from pre-enqueue-check-contexts.sh.
#
# The merge rule (enforced by scripts/dev/pre-enqueue-check.sh): every ruleset-required
# context (including reviewd) is success on this head, no latest-attempt check
# or status is red (fix it, never waive it), and no superseded red attempt is
# left without a linked disposition. So:
#   - a ruleset-required context that is pending, expected, red, absent or not
#     success fails;
#   - a non-required check, pending or absent, is a note (except a pending or
#     expected reviewd or reviewd/* commit status, which always blocks);
#   - any latest-attempt completed red check run (failure, cancelled, timed_out,
#     action_required) or failure/error commit status always fails and cannot
#     be waived with --dispositioned;
#   - a superseded red attempt (attempt 1 red, latest attempt green on HEAD)
#     fails unless --dispositioned <context>=<issue> names it, and ONLY for
#     non-ruleset, non-reviewd checks whose latest attempt on HEAD is green;
#   - outside a merge group, mergeStateStatus must be CLEAN; UNSTABLE, BLOCKED,
#     DIRTY, BEHIND, DRAFT and UNKNOWN all fail.

is_reviewd_context() {
	[[ "$1" == "reviewd" || "$1" == reviewd/* ]]
}

# run_checks_arm: print the checks PASS/FAIL line (and notes) for the head.
#
# Check rows come from the REST check-runs endpoint, not `gh pr checks --json`:
# gh 2.46.0 has no --json there (#8381). --paginate with --jq emits one compact
# row per check run across every page. REST, not GraphQL: a wide GraphQL check
# query times out on this repository. The endpoint's default filter=latest
# returns the latest run per name within each check suite; a re-triggered
# workflow on the same SHA adds a second suite, and every suite's rows count
# except for the manifest contexts, where the newest suite wins (older suites'
# rows of those names leave the tally, see tally_json). Never filter=all, and
# never collapse by name: one job name defined by 13 workflows is 13 distinct
# checks, and a newer pass must not hide an older failure. A run is judged by its
# status and conclusion, never by its name, because check NAMES can contain words
# like "fail" or "pending". A zero-row read is an error, never "pending".
run_checks_arm() {
	local runs_err runs_raw runs_rc checks_json tally_json generic_json total
	local failing_sel pending_sel pending failing unknown multi_names orphan_hint
	local manifest_json ruleset_json nonruleset_json
	local -a checks_bad=()
	failing_sel='select(.status == "completed" and (.conclusion | IN("failure","cancelled","timed_out","action_required")))'
	pending_sel='select(.status != "completed")'
	runs_err="$(mktemp)"
	generic_json='[]'
	manifest_json="$(json_array "${manifest_contexts[@]}")"
	ruleset_json="$(json_array "${ruleset_contexts[@]}")"
	nonruleset_json="$(jq -c --argjson r "${ruleset_json}" '[.[] | select(IN($r[]) | not)]' <<<"${manifest_json}")"
	runs_raw="$("${GH}" api --paginate "repos/${repo}/commits/${want}/check-runs?per_page=100" \
		--jq '.check_runs[] | {id,name,status,conclusion,suite:(.check_suite.id // 0)}' 2>"${runs_err}")"
	runs_rc=$?
	checks_json='[]'
	if [[ "${runs_rc}" -ne 0 ]]; then
		checks_bad+=("gh api check-runs read failed (exit ${runs_rc}): $(head -n1 "${runs_err}" | cut -c1-160)")
	elif ! checks_json="$(jq -s 'if all(.[]; type == "object") then . else error("not rows") end' <<<"${runs_raw}" 2>/dev/null)"; then
		checks_json='[]'
		checks_bad+=("gh api check-runs returned unparseable rows")
	elif [[ "$(jq 'length' <<<"${checks_json}")" -eq 0 ]]; then
		checks_bad+=("no check rows reported for ${want}")
	else
		# completed + success/skipped/neutral is fine; completed + failure,
		# cancelled, timed_out or action_required is red; not completed is pending;
		# any other conclusion (stale, null, ...) is unclassified and fails closed.
		# All rows count here, across every suite: fail-closed. The one exception is
		# the manifest contexts (each pinned to one workflow and job, see the
		# context loop below): only their newest suite's rows are tallied, so a
		# stale failure in an older suite does not keep the arm red. Suite 0 is a
		# row with no check_suite: it is never superseded and always tallied.
		tally_json="$(jq -c --argjson req "${manifest_json}" '
			(reduce .[] as $r ({}; if $r.suite == 0 then . else .[$r.name] = ([(.[$r.name] // 0), $r.suite] | max) end)) as $top
			| [.[] | select(((.name | IN($req[])) | not) or .suite == 0 or .suite == $top[.name])]' <<<"${checks_json}")"
		# Contexts the ruleset does not require are judged by the context loop
		# below (check run or status, newest suite), not as rows.
		generic_json="$(jq -c --argjson n "${nonruleset_json}" '[.[] | select((.name | IN($n[])) | not)]' <<<"${tally_json}")"
		total="$(jq 'length' <<<"${checks_json}")"
		pending="$(jq "[.[] | ${pending_sel}] | length" <<<"${generic_json}")"
		failing="$(jq "[.[] | ${failing_sel}] | length" <<<"${generic_json}")"
		unknown="$(jq '[.[] | select(.status == "completed" and (.conclusion | IN("success","skipped","neutral","failure","cancelled","timed_out","action_required") | not))] | length' <<<"${generic_json}")"
		note checks "rows=${total} pending=${pending} fail=${failing} unknown=${unknown}"
		# A name with rows in more than one suite has no GitHub-defined winner.
		while IFS= read -r multi_line; do
			[[ -z "${multi_line}" ]] || note checks "multi-suite: ${multi_line}"
		done < <(jq -r '[group_by(.name)[] | (map(.suite) | unique) as $s | select(($s | length) > 1)
			| "\(.[0].name) (\($s | length) suites: \($s | map(tostring) | join(", ")))"] | .[]' <<<"${checks_json}")
		multi_names="$(jq -c '[group_by(.name)[] | select((map(.suite) | unique | length) > 1) | .[0].name]' <<<"${checks_json}")"
		orphan_hint=" -- older run on the same SHA still counted; GitHub defines no winner across suites; wait for or cancel the orphan (gh run list --commit ${want})"
		# rows_entry <label> <count> <selector> [extra-jq-args...]: "label=count:
		# names", plus the orphan hint when a picked name is multi-suite.
		rows_entry() {
			local label="$1" count="$2" sel="$3" names hits hint=""
			shift 3
			names="$(jq -r "[.[] | ${sel} | .name] | unique | join(\", \")" "$@" <<<"${generic_json}")"
			hits="$(jq --argjson m "${multi_names}" "[.[] | ${sel} | .name | select(IN(\$m[]))] | length" "$@" <<<"${generic_json}")"
			[[ "${hits}" -eq 0 ]] || hint="${orphan_hint}"
			printf '%s=%s: %s%s' "${label}" "${count}" "${names}" "${hint}"
		}
		# Pending rows of checks the ruleset does not require never block (#9094).
		[[ "${pending}" -eq 0 ]] || note checks "$(rows_entry pending "${pending}" "${pending_sel}")"
		[[ "${failing}" -eq 0 ]] ||
			checks_bad+=("$(rows_entry fail "${failing}" "${failing_sel}")")
		[[ "${unknown}" -eq 0 ]] || checks_bad+=("unclassified=${unknown}")
	fi
	# A rerun that went green hides the red attempt before it from the read
	# above (#10148): read every attempt and keep the superseded completed reds.
	superseded_json='[]'
	if [[ "$(jq 'length' <<<"${checks_json}")" -gt 0 ]] && ! load_superseded_reds "${checks_json}"; then
		checks_bad+=("${superseded_error}")
	fi
	local status_json status_err status_rc ctx ctx_state superseded red_states="" s_ctx s_state
	status_err="$(mktemp)"
	status_json="$("${GH}" api "repos/${repo}/commits/${want}/status?per_page=100" 2>"${status_err}")"
	status_rc=$?
	if [[ "${status_rc}" -ne 0 ]]; then
		checks_bad+=("gh api commit status read failed (exit ${status_rc}): $(head -n1 "${status_err}" | cut -c1-160)")
		status_json='{}'
	elif ! jq -e 'type == "object"' >/dev/null 2>&1 <<<"${status_json}"; then
		checks_bad+=("gh api commit status returned unparseable JSON")
		status_json='{}'
	else
		# A commit status outside the manifest (another reporter) has no check-run
		# row, so the tally above never sees it. Any failure or error always fails
		# and cannot be waived with --dispositioned.
		while IFS=$'\t' read -r s_ctx s_state; do
			[[ -n "${s_ctx}" ]] || continue
			red_states+="${s_ctx}"$'\t'"${s_state}"$'\n'
			checks_bad+=("${s_ctx}=${s_state} (commit status; latest-attempt red cannot be dispositioned)")
		done < <(jq -r --argjson m "${manifest_json}" '[.statuses[]? | select(((.context // "") | IN($m[])) | not)
			| select(.state == "failure" or .state == "error")] | unique_by(.context) | .[]
			| "\(.context // "")\t\(.state)"' <<<"${status_json}" 2>/dev/null)
		# A pending/expected reviewd or reviewd/* commit status means reviewd is
		# waiting on CI or actively reviewing this head; always block regardless
		# of manifest membership, and never allow --dispositioned to waive it.
		while IFS=$'\t' read -r s_ctx s_state; do
			[[ -n "${s_ctx}" ]] || continue
			red_states+="${s_ctx}"$'\t'"${s_state}"$'\n'
			checks_bad+=("${s_ctx}=${s_state} (reviewd still running; wait for reviewd)")
		done < <(jq -r '[.statuses[]?
			| select((((.context // "") == "reviewd") or ((.context // "") | startswith("reviewd/")))
				and (.state == "pending" or .state == "expected"))]
			| unique_by(.context) | .[] | "\(.context // "")\t\(.state)"' <<<"${status_json}" 2>/dev/null)
	fi
	rm -f "${status_err}"
	# Every manifest context is read here. go-core-complete and go-race-complete
	# publish as check runs, reviewd (and any legacy aggregate) as commit
	# statuses. A check run of that name wins; the status is the fallback.
	for ctx in "${manifest_contexts[@]}"; do
		ctx_state="$(jq -r --arg c "${ctx}" '
			[.[] | select(.name == $c)] as $all
			| if ($all | length) == 0 then "absent"
			  else ($all | map(.suite) | max) as $top
			  | [$all[] | select(.suite == $top or .suite == 0)] as $r
			  | if all($r[]; .status == "completed" and .conclusion == "success") then "success"
			    elif any($r[]; .status != "completed") then "pending"
			    else ([$r[] | select(.conclusion != "success") | .conclusion] | first // "unknown") end end' <<<"${checks_json}" 2>/dev/null)"
		superseded="$(jq -r --arg c "${ctx}" '
			[.[] | select(.name == $c)] as $all
			| ($all | map(.suite) | max) as $top
			| [$all[] | select(.suite != $top and .suite != 0 and (.status != "completed" or .conclusion != "success")) | .suite]
			| unique | map(tostring) | join(", ")' <<<"${checks_json}" 2>/dev/null)"
		if [[ -n "${superseded}" ]]; then
			note checks "${ctx}: newest suite $(jq -r --arg c "${ctx}" '[.[] | select(.name == $c) | .suite] | max' <<<"${checks_json}") wins; superseded suite(s): ${superseded}"
		fi
		if [[ "${ctx_state}" == absent ]]; then
			ctx_state="$(jq -r --arg c "${ctx}" '[.statuses[]? | select(.context == $c) | .state] | first // "absent"' <<<"${status_json}" 2>/dev/null)"
			[[ -n "${ctx_state}" ]] || ctx_state="unreadable"
		fi
		if in_list "${ctx}" "${ruleset_contexts[@]}"; then
			if [[ "${ctx_state}" != success ]]; then
				if ! (is_reviewd_context "${ctx}" && [[ "${ctx_state}" == pending || "${ctx_state}" == expected ]] &&
					[[ -n "$(RED_CTX="${ctx}" awk -F'\t' '$1 == ENVIRON["RED_CTX"] {print $2; exit}' <<<"${red_states}")" ]]); then
					checks_bad+=("${ctx}=${ctx_state}")
				fi
			fi
			continue
		fi
		# Not ruleset-required: success, skipped and neutral are fine; pending and
		# absent are a note (except pending reviewd, already blocked above); any
		# completed red always fails and cannot be dispositioned.
		case "${ctx_state}" in
		success | skipped | neutral) ;;
		pending | absent)
			if ! (is_reviewd_context "${ctx}" && [[ "${ctx_state}" == pending ]]); then
				note checks "${ctx}=${ctx_state} (not ruleset-required; does not block)"
			fi
			;;
		*)
			red_states+="${ctx}"$'\t'"${ctx_state}"$'\n'
			checks_bad+=("${ctx}=${ctx_state} (latest-attempt red cannot be dispositioned)")
			;;
		esac
	done
	# latest_attempt_is_green <ctx>: true when the check has at least one latest
	# check-run row on HEAD, every latest row is completed green
	# (success/skipped/neutral), and no red commit status exists for it.
	latest_attempt_is_green() {
		local name="$1" rs
		rs="$(RED_CTX="${name}" awk -F'\t' '$1 == ENVIRON["RED_CTX"] {print $2; exit}' <<<"${red_states}")"
		[[ -z "${rs}" ]] || return 1
		jq -e --arg c "${name}" '
			[.[] | select(.name == $c)] as $latest
			| ($latest | length) > 0
			  and all($latest[]; .status == "completed" and (.conclusion | IN("success","skipped","neutral")))' \
			<<<"${checks_json}" >/dev/null 2>&1
	}
	# A superseded completed red fails unless --dispositioned names it AND the
	# check is neither reviewd nor ruleset-required AND its latest attempt on
	# HEAD is green.
	local sup_name sup_entry sup_count
	while IFS= read -r sup_name; do
		[[ -n "${sup_name}" ]] || continue
		sup_count="$(jq --arg n "${sup_name}" '[.[] | select(.name == $n)] | length' <<<"${superseded_json}")"
		sup_entry="$(superseded_entry "${sup_name}")"
		if is_reviewd_context "${sup_name}"; then
			checks_bad+=("superseded-red=${sup_count}: ${sup_name} ${sup_entry}; reviewd cannot be dispositioned")
		elif in_list "${sup_name}" "${ruleset_contexts[@]}"; then
			checks_bad+=("superseded-red=${sup_count}: ${sup_name} ${sup_entry}; ruleset-required check cannot be dispositioned")
		elif ! latest_attempt_is_green "${sup_name}"; then
			checks_bad+=("superseded-red=${sup_count}: ${sup_name} ${sup_entry}; latest attempt is not green and cannot be dispositioned")
		elif ! in_list "${sup_name}" ${disp_ctx[@]+"${disp_ctx[@]}"}; then
			checks_bad+=("superseded-red=${sup_count}: ${sup_name} ${sup_entry}; a rerun went green but this attempt completed red on the same head; pass --dispositioned ${sup_name}=<issue-or-reason> to accept")
		fi
	done < <(jq -r '.[]' <<<"$(superseded_names_json)")
	local i state rows red_state sup_rows
	for ((i = 0; i < ${#disp_ctx[@]}; i++)); do
		ctx="${disp_ctx[i]}"
		sup_rows="$(jq -r --arg c "${ctx}" '[.[] | select(.name == $c)] | length' <<<"${superseded_json}")"
		if is_reviewd_context "${ctx}"; then
			state="ignored: reviewd cannot be dispositioned"
		elif in_list "${ctx}" "${ruleset_contexts[@]}"; then
			state="ignored: ruleset-required"
		else
			red_state="$(RED_CTX="${ctx}" awk -F'\t' '$1 == ENVIRON["RED_CTX"] {print $2; exit}' <<<"${red_states}")"
			rows="$(jq -r --arg c "${ctx}" "[.[] | select(.name == \$c) | ${failing_sel}] | length" <<<"${generic_json}" 2>/dev/null)"
			if [[ -n "${red_state}" || "${rows:-0}" -gt 0 ]]; then
				state="ignored: latest-attempt red cannot be dispositioned"
			elif [[ "${sup_rows}" -gt 0 ]]; then
				if latest_attempt_is_green "${ctx}"; then
					state="applied: ${sup_rows} superseded red attempt(s)"
				else
					state="ignored: latest attempt is not green"
				fi
			else
				state="unused: no superseded red attempt"
			fi
		fi
		note checks "dispositioned: ${ctx}=${disp_reason[i]} (${state})"
	done
	local mss group_label="" ruleset_list
	mss="$(jq -r '.mergeStateStatus // "?"' <<<"${pr_json}")"
	# A PR already in a merge group reads mergeStateStatus UNKNOWN (PR #8000,
	# rulings a9-135.2, a9-139.2): the row is labeled IN-GROUP and accepts only
	# UNKNOWN or CLEAN; any other value fails. Any other PR needs CLEAN:
	# latest-attempt reds cannot be waived, so UNSTABLE always fails.
	if [[ "${in_group}" -eq 1 ]]; then
		group_label="IN-GROUP: "
		[[ "${mss}" == UNKNOWN || "${mss}" == CLEAN ]] || checks_bad+=("mergeStateStatus=${mss}")
	else
		[[ "${mss}" == CLEAN ]] || checks_bad+=("mergeStateStatus=${mss}")
	fi
	ruleset_list="$(IFS=,; echo "${ruleset_contexts[*]}")"
	if [[ ${#checks_bad[@]} -eq 0 && -n "${group_label}" ]]; then
		pass checks "${group_label}complete; ${ruleset_list}=success; mergeStateStatus=${mss} (PR is in a merge group)"
	elif [[ ${#checks_bad[@]} -eq 0 ]]; then
		pass checks "complete; ${ruleset_list}=success; mergeStateStatus=CLEAN"
	else
		fail checks "${group_label}$(printf '%s; ' "${checks_bad[@]}")"
	fi
	rm -f "${runs_err}"
}
