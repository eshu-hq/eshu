#!/usr/bin/env bash
# shellcheck disable=SC2154
# Drain-failure dump (#11228) case module for
# scripts/tests/test-verify-ifa-determinism.sh, split out so that mirror stays
# under the repository's 500-line cap. `fail`, `require_code`,
# `require_code_count`, `require_lib`, `lib`, `script`, and
# `deployable_unit_converge_lib` come from the parent. It also pins the
# incremental-default cell's activation_obligations timeout dump (#12581),
# the other failure dump, whose home case file is at the line cap.
run_ifa_determinism_drain_dump_cases() {
	# The N-loop drain failure must dump state, not tail 30 lines: the
	# 30-line tail hid the projector Ack of the stuck scope in run
	# 44992661362, so the lost wake was inferred instead of observed.
	require_code "drain failure dumps queue state and full logs" \
		'ifa_det_dump_drain_failure "N=${n}" "${DETERMINISM_COMPOSE_PROJECT}" "${use_compose}" "${ESHU_POSTGRES_DSN}" "${compose_file}" "${log_dir}" "reducer-n${n}" "projector-n${n}"'
	require_code_count "drain failure no longer tails the reducer log" \
		'tail -30 "${log_dir}/reducer-n${n}.log"' 0
	require_code_count "drain failure no longer tails the projector log" \
		'tail -30 "${log_dir}/projector-n${n}.log"' 0
	require_lib "dump helper exists" 'ifa_det_dump_drain_failure() {'

	# Behaviour: run the real helper against a fake psql and 100-line logs.
	# Every section prints, the first and last log lines both appear (the
	# full log, not a tail), and a failing query neither hides the other
	# sections nor fails the helper.
	local tmp out rc
	tmp="$(mktemp -d)"
	seq -f 'reducer line %g' 1 100 >"${tmp}/reducer-n2.log"
	seq -f 'projector line %g' 1 100 >"${tmp}/projector-n2.log"
	out="$(
		# shellcheck source=scripts/lib/ifa_determinism_common.sh
		source "${lib}"
		ifa_det_pg() {
			case "$4" in
			*reducer_waiting_items*) return 1 ;;
			*) printf 'ROWS FOR: %s\n' "$4" ;;
			esac
		}
		ifa_det_dump_drain_failure "N=2" proj 0 dsn compose.yml "${tmp}" reducer-n2 projector-n2 2>&1
		printf 'RC=%s\n' "$?"
	)"
	rm -rf "${tmp}"
	local needle
	for needle in \
		"=== N=2: drain failure dump: scope_generations ===" \
		"ROWS FOR: SELECT scope_id, generation_id, status" \
		"=== N=2: drain failure dump: reducer_waiting_items ===" \
		"N=2: query for reducer_waiting_items failed" \
		"=== N=2: drain failure dump: fact_work_items (non-terminal) ===" \
		"WHERE status NOT IN ('succeeded', 'superseded')" \
		"full log reducer-n2.log" "reducer line 1" "reducer line 100" \
		"full log projector-n2.log" "projector line 1" "projector line 100" \
		"RC=0"; do
		[[ "${out}" == *"${needle}"* ]] \
			|| fail "drain failure dump output is missing: ${needle}"
	done
	rc=0
	[[ "${out}" == *"reducer line 1"$'\n'"reducer line 2"* ]] || rc=1
	[[ "${rc}" -eq 0 ]] || fail "drain failure dump must print the reducer log from its first line"

	# Incremental-default obligation timeout dump (#12581): the cell must
	# print the activation_obligations rows (state, claim_token,
	# lease_until) instead of only the bare completed count. Pins first:
	# the helper exists, reads the lease columns, and is called from both
	# the poll-timeout branch and the final completed-count failure.
	local converge_text
	converge_text="$(<"${deployable_unit_converge_lib}")"
	for needle in \
		'ifa_deployable_unit_live_dump_activation_obligations() {' \
		'SELECT scope_id, generation_id, state, claim_token, lease_owner, lease_until'; do
		[[ "${converge_text}" == *"${needle}"* ]] \
			|| fail "obligation timeout dump is missing: ${needle}"
	done
	local dump_calls
	dump_calls="$(rg -c --fixed-strings -- 'ifa_deployable_unit_live_dump_activation_obligations "${compose_project}"' "${deployable_unit_converge_lib}")"
	[[ "${dump_calls}" -eq 2 ]] \
		|| fail "obligation timeout dump call sites = ${dump_calls}, want 2 (poll timeout and final count failure)"

	# Behaviour: run the real helper against a fake ifa_det_pg. Rows print
	# with their header; an empty result and a failing query each print a
	# named line and never fail the helper.
	out="$(
		# shellcheck source=scripts/lib/ifa_deployable_unit_live_converge.sh
		source "${deployable_unit_converge_lib}"
		ifa_det_pg() { printf 'scope-probe|gen-probe|leased|3|owner-probe|2026-01-01 00:30:00+00|2026-01-01 00:00:00+00||2026-01-01 00:00:05+00\n'; }
		ifa_deployable_unit_live_dump_activation_obligations proj 0 dsn compose.yml 2>&1
		printf 'RC=%s\n' "$?"
		ifa_det_pg() { printf '\n'; }
		ifa_deployable_unit_live_dump_activation_obligations proj 0 dsn compose.yml 2>&1
		printf 'RC=%s\n' "$?"
		ifa_det_pg() { return 1; }
		ifa_deployable_unit_live_dump_activation_obligations proj 0 dsn compose.yml 2>&1
		printf 'RC=%s\n' "$?"
	)"
	for needle in \
		"activation_obligations rows" \
		"scope-probe|gen-probe|leased|3|owner-probe|2026-01-01 00:30:00+00" \
		"activation_obligations dump: no rows" \
		"activation_obligations dump query failed" \
		"RC=0"; do
		[[ "${out}" == *"${needle}"* ]] \
			|| fail "obligation timeout dump output is missing: ${needle}"
	done
	local rc_zero_count
	rc_zero_count="$(printf '%s\n' "${out}" | rg -c --fixed-strings -- 'RC=0')"
	[[ "${rc_zero_count}" -eq 3 ]] \
		|| fail "obligation timeout dump must succeed in all 3 cases, RC=0 seen ${rc_zero_count} times"
}
