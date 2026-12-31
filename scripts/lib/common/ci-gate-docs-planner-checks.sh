#!/usr/bin/env bash
# Check the shared Go completion assertion, lockstep filter, and docs-set exclusions.

run_docs_planner_checks() {
	local ci_workflow="$1" assertion="$2"
	local block lane lane_result selected_job

	# Both required Go status jobs must invoke the real assertion script with
	# the lane, plan, changes and head inputs. Static wiring is complemented by
	# scripts/tests/test-assert-go-complete.sh, which exercises the script behavior.
	for lane in go-race go-core; do
		printf -v lane_result 'LANE_RESULT: ${{ needs.%s.result }}' "${lane}"
		printf -v selected_job "SELECTED: \${{ contains(fromJSON(needs.pr-plan.outputs.jobs || '{}')['ci.yml'], '%s') }}" "${lane}"
		block="$(job_block "${ci_workflow}" "${lane}-complete")"
		if job_needs "${ci_workflow}" "${lane}-complete" changes &&
			job_needs "${ci_workflow}" "${lane}-complete" "${lane}" &&
			job_needs "${ci_workflow}" "${lane}-complete" pr-plan &&
			[[ "${block}" == *'if: ${{ always() }}'* ]] &&
			[[ "${block}" == *'uses: actions/checkout@'* ]] &&
			[[ "${block}" == *'run: bash scripts/ci/assert-go-complete.sh'* ]] &&
			[[ "${block}" == *"LANE: ${lane}"* ]] &&
			[[ "${block}" == *"${lane_result}"* ]] &&
			[[ "${block}" == *'CHANGES_RESULT: ${{ needs.changes.result }}'* ]] &&
			[[ "${block}" == *'CODE_CHANGED: ${{ needs.changes.outputs.code }}'* ]] &&
			[[ "${block}" == *'PLAN_RESULT: ${{ needs.pr-plan.result }}'* ]] &&
			[[ "${block}" == *'MODE: ${{ needs.pr-plan.outputs.mode }}'* ]] &&
			[[ "${block}" == *'HEAD_SHA: ${{ needs.pr-plan.outputs.head_sha }}'* ]] &&
			[[ "${block}" == *'PR_HEAD_SHA: ${{ github.event.pull_request.head.sha }}'* ]] &&
			[[ "${block}" == *'SOURCE_SHA: ${{ needs.pr-plan.outputs.source_sha }}'* ]] &&
			[[ "${block}" == *'TREE_SHA: ${{ needs.pr-plan.outputs.tree }}'* ]] &&
			[[ "${block}" == *"${selected_job}"* ]] &&
			{ [[ "${lane}" != go-race ]] || { [[ "${block}" == *'RACE_CHANGED: ${{ needs.changes.outputs.go_race }}'* ]] && [[ "${block}" == *'LOCKSTEP_CHANGED: ${{ needs.changes.outputs.lockstep }}'* ]]; }; } &&
			{ [[ "${lane}" != go-core ]] || { [[ "${block}" == *'CORE_CHANGED: ${{ needs.changes.outputs.go_core }}'* ]] && [[ "${block}" == *'LOCKSTEP_CHANGED: ${{ needs.changes.outputs.lockstep }}'* ]]; }; }; then
			ok "${lane}-complete runs the shared assertion with trusted plan, changes, and lane inputs"
		else
			bad "${lane}-complete must wire the checked-out shared assertion and trusted inputs"
		fi
	done

	if has "${assertion}" '[[ "${CHANGES_RESULT:-}" == success ]] || fail' &&
		has "${assertion}" '[[ "${LANE_RESULT:-}" == success ]] || fail "selected full' &&
		has "${assertion}" '[[ "${LANE_RESULT:-}" == success || "${LANE_RESULT:-}" == skipped ]] || fail' &&
		has "${assertion}" '[[ "${SELECTED:-}" == true ]] || fail "full PR plan did not select'; then
		ok 'shared Go assertion rejects failed changes and skipped selected full lanes while allowing docs-only skips'
	else
		bad 'shared Go assertion must fail closed for changes and selected full lanes'
	fi
}

# run_lockstep_checks <ci.yml> <security.yml> <manifest> — every code-gated
# lane must also run when only a lockstep test input changed.
run_lockstep_checks() {
	local t="$1" s="$2" manifest="$3"
	local wf entry line lockstep_quantifier lockstep_block ok_all=1
	for wf in "${t}" "${s}"; do
		if ! rg -q -- "^[[:space:]]+id: lockstep$" "${wf}"; then
			bad "$(basename "${wf}") has no dorny lockstep step (P1: lockstep-only PRs strand code-gated lanes)"
			ok_all=0
			continue
		fi
		lockstep_quantifier="$(awk '/id: lockstep$/{f=1} f && /predicate-quantifier:/{print; exit}' "${wf}")"
		if ! rg -q "'some'" <<<"${lockstep_quantifier}"; then
			bad "$(basename "${wf}") lockstep step must use the some quantifier (every over all-positive entries selects nothing)"
			ok_all=0
		fi
		if ! rg -qF 'lockstep: ${{ steps.lockstep.outputs.lockstep' "${wf}"; then
			bad "$(basename "${wf}") changes job does not export the lockstep filter"
			ok_all=0
		fi
		while IFS= read -r line; do
			case "${line}" in
				*"needs.changes.outputs.lockstep == 'true'"*) ;;
				*)
					bad "$(basename "${wf}") code-gated job if lacks the lockstep OR: ${line}"
					ok_all=0
					;;
			esac
		done < <(rg -nF "needs.changes.outputs.code == 'true'" "${wf}" || true)
		lockstep_block="$(filter_block_for "${wf}" lockstep lockstep)"
		if [[ -z "${lockstep_block}" ]]; then
			bad "$(basename "${wf}") lockstep filter resolves to nothing (neither shared file nor inline block)"
			ok_all=0
			continue
		fi
		while IFS= read -r entry; do
			case "${entry}" in ''|\#*) continue;; esac
			if ! rg -qF -- "- '${entry}'" <<<"${lockstep_block}"; then
				bad "$(basename "${wf}") lockstep filter lacks manifest entry ${entry}"
				ok_all=0
			fi
		done < "${manifest}"
	done
	if [[ "${ok_all}" -eq 1 ]]; then
		ok 'code-gated workflows run lockstep-only PRs through a manifest-pinned some-quantifier filter'
	fi
}

# run_docs_set_checks <ci.yml> <security.yml> <specs/ci/pr-workflows.d dir>
run_docs_set_checks() {
	local t="$1" s="$2" fragdir="$3"
	local wf block ok_all line
	local manifest="${fragdir}/../../baselines/ci-docs-lockstep-paths.txt"
	ok_all=1
	for wf in "${t}" "${s}"; do
		block="$(code_filter_block "${wf}")"
		for line in "- '!**/*.md'" "- '!*.json'" "- '!docs/**/*.json'" "- '!scripts/**/*.json'"; do
			if ! printf '%s\n' "${block}" | rg -qF -- "${line}"; then
				bad "$(basename "${wf}") code: filter lacks ${line} (#9200 docs set)"
				ok_all=0
			fi
		done
	done
	if [[ "${ok_all}" -eq 1 ]]; then
		ok 'code: filters negate nested markdown and the scoped JSON set'
	fi
	ok_all=1
	for frag in benchmarks.yml conformance-suite.yml e2e-integration.yml postgres-and-concurrency.yml; do
		if ! rg -qF -- "- '!**/*.md'" "${fragdir}/${frag}"; then
			bad "${frag} fragment lacks the '!**/*.md' exclusion (#9200)"
			ok_all=0
			continue
		fi
		neg_line=$(rg -n -F -- "- '!**/*.md'" "${fragdir}/${frag}" | head -1 | cut -d: -f1)
		jobs_line=$(rg -n -F -- "  jobs:" "${fragdir}/${frag}" | head -1 | cut -d: -f1)
		if [[ -z "${neg_line}" || -z "${jobs_line}" ]]; then
			bad "${frag} fragment has no readable paths/jobs anchor (#9200)"
			ok_all=0
		elif [[ "${jobs_line}" -gt "$((neg_line + 1))" ]]; then
			while IFS= read -r tail; do
				trimmed="$(printf '%s' "${tail}" | sed 's/^[[:space:]]*//')"
				case "${trimmed}" in
					''|\#*) continue ;;
				esac
				stripped="$(printf '%s' "${trimmed}" | sed 's/^- //;s/^'\''//;s/'\''$//')"
				if ! rg -qxF -- "${stripped}" "${manifest}"; then
					bad "${frag} fragment: '${stripped}' after the '!**/*.md' exclusion is not a lockstep manifest entry (last-match-wins would re-select markdown)"
					ok_all=0
				fi
			done < <(sed -n "$((neg_line + 1)),$((jobs_line - 1))p" "${fragdir}/${frag}" || true)
		fi
	done
	if [[ "${ok_all}" -eq 1 ]]; then
		ok 'heavy fragments exclude nested markdown from PR selection'
	fi
}
