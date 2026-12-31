#!/usr/bin/env bash
# shellcheck disable=SC1090,SC2034,SC2154,SC2329
# Dynamic sources and indirect stub calls are the subject of these cases.
# Focused behavioral regressions for the authenticates_vault_role
# fault-injection cells (#6228 slice A). Split into its own module for
# the same reason test-ifa-fault-injection-documentation-cases.sh was: the
# top-level static verifier and the review-case module both sit near the
# repository's 500-line cap. Sourced by
# scripts/tests/test-verify-ifa-fault-injection.sh, and shares that script's
# ${repo_root} and `fail` helper.
#
# These cases are hermetic: every process, database, and signal the cells
# would touch is replaced by a shell stub, so they run in `make pre-pr`
# without Docker, Postgres, or a live gate. They prove the three seams that
# would otherwise fail silently in CI -- a lock that never actually blocked,
# a teardown signalling a PID it no longer owns, and a projection stage
# that claims before its read-model input exists -- not that the cells
# recover a real graph, which only the live fault matrix can show.

authenticates_vault_role_cells_lib="${repo_root}/scripts/lib/ifa_fault_injection_authenticates_vault_role_cells.sh"
[[ -f "${authenticates_vault_role_cells_lib}" ]] || fail "missing ${authenticates_vault_role_cells_lib}"
bash -n "${authenticates_vault_role_cells_lib}" || fail "ifa_fault_injection_authenticates_vault_role_cells.sh has a syntax error"

# ifa_authenticates_vault_role_start_fact_records_lock's whole job is to
# guarantee the fact_records blocker is actually HELD before the cell kills
# the reducer. If it returned success on a lock it never observed,
# cell_killworker_authenticates_vault_role would kill a handler that had
# already committed, and "non-vacuous: N blocked claimed/running row(s)
# observed" would become a race rather than a fact. This case drives the poll
# loop to exhaustion with a stubbed query and requires a non-zero return,
# then proves the success path reports the granted lock and registers the
# holder for teardown.
test_ifa_authenticates_vault_role_intent_lock_is_fail_closed() (
	source "${det_lib}"
	source "${authenticates_vault_role_cells_lib}"

	local lock_count_output lock_holder_pid rc
	# Stubs: no psql, no docker, no real waiting. `sleep` is neutered so the
	# 60-iteration timeout path runs instantly instead of taking 15 seconds.
	psql() { :; }
	sleep() { :; }
	ifa_det_pg() { printf '%s\n' "$*" >>"${log_dir}/queries.log"; printf '%s\n' "${lock_count_output}"; }

	use_compose=0
	ESHU_POSTGRES_DSN="postgresql://unused"
	compose_file="docker-compose.yaml"
	FAULT_COMPOSE_PROJECT="test"
	log_dir="$(mktemp -d -t ifa-authenticates-vault-role-lock.XXXXXX)"
	trap 'rm -rf "${log_dir}"' EXIT

	# The lock never appears: every poll reports zero granted locks.
	lock_count_output="0"
	bg_pids=()
	lock_holder_pid=""
	rc=0
	ifa_authenticates_vault_role_start_fact_records_lock nolock lock_holder_pid || rc=$?
	[[ "${rc}" -ne 0 ]] \
		|| fail "ifa_authenticates_vault_role_start_fact_records_lock returned 0 with no granted lock; the kill cell would then kill an unblocked handler and its non-vacuity claim would be a race"
	rg --quiet -- "blocker_snapshot" "${log_dir}/queries.log" \
		|| fail "ifa_authenticates_vault_role_start_fact_records_lock exhausted its window without snapshotting the fact_records blockers; the live killworkerkubernetesnamespaceenvironment failure named nothing"

	# The lock is granted on the first poll.
	lock_count_output=" 1 "
	bg_pids=()
	lock_holder_pid=""
	ifa_authenticates_vault_role_start_fact_records_lock haslock lock_holder_pid \
		|| fail "ifa_authenticates_vault_role_start_fact_records_lock rejected a granted AccessExclusiveLock"
	[[ "${lock_holder_pid}" =~ ^[0-9]+$ ]] \
		|| fail "ifa_authenticates_vault_role_start_fact_records_lock did not report the holder PID: ${lock_holder_pid}"
	[[ " ${bg_pids[*]} " == *" ${lock_holder_pid} "* ]] \
		|| fail "ifa_authenticates_vault_role_start_fact_records_lock did not track the holder PID; teardown would leave the blocker running into the next cell"
)

# ifa_authenticates_vault_role_release_fact_records_lock joins the
# lock-holder process, so that PID must stop being tracked as owned. If it
# stayed in bg_pids, teardown_cell would signal a PID the shell has already
# reaped -- and after PID reuse that signal lands on an unrelated process.
# Mirrors the code_calls and documentation cases of the same defect.
test_ifa_authenticates_vault_role_released_lock_holder_is_not_torn_down_twice() (
	source "${det_lib}"
	source "${driver_lib}"
	source "${authenticates_vault_role_cells_lib}"
	declare -F ifa_det_untrack_bg_pid >/dev/null \
		|| fail "determinism helpers do not expose ifa_det_untrack_bg_pid"

	local case_dir holder_pid survivor_pid
	case_dir="$(mktemp -d -t ifa-authenticates-vault-role-lock-owner.XXXXXX)"
	trap 'rm -rf "${case_dir}"' EXIT
	holder_pid=41005
	survivor_pid=41006
	bg_pids=("${holder_pid}" "${survivor_pid}")
	use_compose=0
	FAULT_COMPOSE_PROJECT="test"
	ESHU_POSTGRES_DSN="postgresql://unused"
	compose_file="docker-compose.yaml"

	ifa_det_pg() { return 0; }
	wait() { return 0; }
	kill() { printf '%s\n' "$@" >>"${case_dir}/kill.log"; }
	log() { :; }

	ifa_authenticates_vault_role_release_fact_records_lock test "${holder_pid}"
	[[ " ${bg_pids[*]} " != *" ${holder_pid} "* ]] \
		|| fail "joined authenticates-vault-role lock-holder PID remained in tracked ownership"
	teardown_cell test
	if rg --line-regexp --quiet -- "${holder_pid}" "${case_dir}/kill.log"; then
		fail "teardown signaled the joined authenticates-vault-role lock-holder PID; PID reuse could target an unrelated process"
	fi
	rg --line-regexp --quiet -- "${survivor_pid}" "${case_dir}/kill.log" \
		|| fail "teardown stopped tracking the still-owned background PID"
)

# Postgres stores at most 64 bytes of application_name: a longer lock name is
# silently truncated, the grant poll on the full name misses forever, and
# the release's terminate-by-name misses too -- proven live by the sibling
# kubernetes family's 83-char name dying while holding its own granted
# lock. The start function must fail closed on an overlong name instead of
# polling a match that can never arrive -- even when the grant query itself
# reports success.
test_ifa_authenticates_vault_role_overlong_lock_name_is_rejected() (
	source "${det_lib}"
	source "${authenticates_vault_role_cells_lib}"

	local lock_holder_pid rc long_cell
	psql() { :; }
	sleep() { :; }
	ifa_det_pg() { printf ' 1 \n'; }

	use_compose=0
	ESHU_POSTGRES_DSN="postgresql://unused"
	compose_file="docker-compose.yaml"
	FAULT_COMPOSE_PROJECT="test"
	log_dir="$(mktemp -d -t ifa-authenticates-vault-role-lock.XXXXXX)"
	trap 'rm -rf "${log_dir}"' EXIT

	# 20-char ifa_auth_vault_lock_ prefix plus a cell this long exceeds
	# the 63-byte application_name cap.
	long_cell="killworker_authenticates_vault_role_xpad0123456789"
	((${#long_cell} > 43)) || fail "test cell name too short to exercise the 63-byte application_name guard"
	bg_pids=()
	lock_holder_pid=""
	rc=0
	ifa_authenticates_vault_role_start_fact_records_lock "${long_cell}" lock_holder_pid || rc=$?
	[[ "${rc}" -ne 0 ]] \
		|| fail "ifa_authenticates_vault_role_start_fact_records_lock accepted a lock name Postgres truncates; the grant poll would miss forever"
)

# The start function takes the lock under one application_name and the release
# function terminates it by name: if the two literals disagree, release
# terminates nothing, the holder leaks through its whole pg_sleep, and the
# replacement reducer's fact reads stay blocked for minutes while the cell
# still reports green. Surname-level typo bait after any rename, so pin the
# agreement behaviorally: capture both names off the stubbed query log and
# require them equal.
test_ifa_authenticates_vault_role_lock_start_and_release_agree_on_name() (
	source "${det_lib}"
	source "${authenticates_vault_role_cells_lib}"

	local lock_holder_pid start_name release_name
	psql() { :; }
	sleep() { :; }
	ifa_det_pg() { printf '%s\n' "$*" >>"${log_dir}/queries.log"; printf ' 1 \n'; }

	use_compose=0
	ESHU_POSTGRES_DSN="postgresql://unused"
	compose_file="docker-compose.yaml"
	FAULT_COMPOSE_PROJECT="test"
	log_dir="$(mktemp -d -t ifa-authenticates-vault-role-lock.XXXXXX)"
	trap 'rm -rf "${log_dir}"' EXIT

	bg_pids=()
	lock_holder_pid=""
	ifa_authenticates_vault_role_start_fact_records_lock samecell lock_holder_pid \
		|| fail "ifa_authenticates_vault_role_start_fact_records_lock rejected a granted lock"
	ifa_authenticates_vault_role_release_fact_records_lock samecell "${lock_holder_pid}"
	start_name="$(rg -o -- "application_name = '[^']*'" "${log_dir}/queries.log" | head -n 1)"
	release_name="$(rg -- "pg_terminate_backend" "${log_dir}/queries.log" | rg -o -- "application_name = '[^']*'" | head -n 1)"
	[[ -n "${start_name}" && "${start_name}" == "${release_name}" ]] \
		|| fail "lock start names ${start_name:-<none>} but release terminates ${release_name:-<none>}; the holder would leak"
)

# ifa_authenticates_vault_role_wait_for_read_models banks the projection
# stage's INPUT before the fact_records lock is taken: the projection handler
# loads reducer-owned read-model facts, so locking first lets it claim an
# empty generation, succeed vacuously, and never re-run. The helper resolves
# the scope off the trust-chain row and polls fact_records for the two
# read-model kinds. Fail-closed throughout: no trust-chain row, a failed
# query, or budget exhaustion all return non-zero.
test_ifa_authenticates_vault_role_wait_for_read_models_cases() (
	source "${det_lib}"
	source "${authenticates_vault_role_cells_lib}"

	local rc
	psql() { :; }
	sleep() { :; }
	ifa_det_pg() {
		case "$*" in
			*fact_records*) printf '%s\n' "${fact_count_output}" ;;
			*) printf '%s\n' "${scope_output}" ;;
		esac
	}

	use_compose=0
	ESHU_POSTGRES_DSN="postgresql://unused"
	compose_file="docker-compose.yaml"
	FAULT_COMPOSE_PROJECT="test"
	log_dir="$(mktemp -d -t ifa-authenticates-vault-role-readmodels.XXXXXX)"
	trap 'rm -rf "${log_dir}"' EXIT

	# Read models already committed: returns success without consuming budget.
	scope_output="vault:eshu-fixture-authenticates-account"
	fact_count_output="3"
	rc=0
	ifa_authenticates_vault_role_wait_for_read_models readycell 5 || rc=$?
	[[ "${rc}" -eq 0 ]] \
		|| fail "ifa_authenticates_vault_role_wait_for_read_models failed while read-model facts exist"

	# Read models never appear: exhausts the budget and fails.
	scope_output="vault:eshu-fixture-authenticates-account"
	fact_count_output="0"
	rc=0
	ifa_authenticates_vault_role_wait_for_read_models unready 2 || rc=$?
	[[ "${rc}" -ne 0 ]] \
		|| fail "ifa_authenticates_vault_role_wait_for_read_models returned success with no read-model facts; the kill cell would lock before input and project vacuously"

	# No trust-chain row to resolve a scope from: fails instead of polling
	# for facts in a scope nobody named.
	scope_output=""
	fact_count_output="3"
	rc=0
	ifa_authenticates_vault_role_wait_for_read_models norow 2 || rc=$?
	[[ "${rc}" -ne 0 ]] \
		|| fail "ifa_authenticates_vault_role_wait_for_read_models returned success with no trust-chain row to resolve"
)

run_ifa_fault_injection_authenticates_vault_role_cases() {
	test_ifa_authenticates_vault_role_intent_lock_is_fail_closed
	test_ifa_authenticates_vault_role_released_lock_holder_is_not_torn_down_twice
	test_ifa_authenticates_vault_role_overlong_lock_name_is_rejected
	test_ifa_authenticates_vault_role_lock_start_and_release_agree_on_name
	test_ifa_authenticates_vault_role_wait_for_read_models_cases
	test_ifa_authenticates_vault_role_waits_for_trust_chain_ack
	test_ifa_authenticates_vault_role_kill_cell_proves_attempts_above_baseline
}

# Read-model facts can commit before the trust-chain queue acknowledgment.
# Stopping the reducer in that window strands the claimed row and fences the
# projection row with the same scope key. Drive the real stage against a queue
# that advances from claimed to succeeded and observe when it sends SIGTERM.
test_ifa_authenticates_vault_role_waits_for_trust_chain_ack() (
	source "${det_lib}"
	source "${authenticates_vault_role_cells_lib}"
	local case_dir poll_count killed_at
	case_dir="$(mktemp -d -t ifa-auth-vault-ack.XXXXXX)"
	trap 'rm -rf "${case_dir}"' EXIT
	printf '0\n' >"${case_dir}/polls"
	log_dir="${case_dir}"
	use_compose=0
	FAULT_COMPOSE_PROJECT="test"
	ESHU_POSTGRES_DSN="postgresql://unused"
	compose_file="docker-compose.yaml"
	bin_dir="${case_dir}"
	bg_pids=()
	ifa_det_start_bg() { printf -v "$3" '%s' 41007; }
	ifa_authenticates_vault_role_wait_for_read_models() { return 0; }
	ifa_det_pg() {
		local n
		n="$(cat "${case_dir}/polls")"
		n=$((n + 1))
		printf '%s\n' "${n}" >"${case_dir}/polls"
		if ((n == 1)) || [[ "${queue_stuck:-0}" -eq 1 ]]; then printf 'claimed|1\n'; else printf 'succeeded|1\n'; fi
	}
	sleep() { :; }
	kill() { cat "${case_dir}/polls" >"${case_dir}/killed-at"; }
	wait() { :; }
	ifa_det_untrack_bg_pid() { :; }
	ifa_authenticates_vault_role_run_trust_chain_stage staged
	poll_count="$(cat "${case_dir}/polls")"
	killed_at="$(cat "${case_dir}/killed-at")"
	[[ "${poll_count}" -ge 2 && "${killed_at}" -ge 2 ]] \
		|| fail "trust-chain worker stopped before its claimed queue row reached succeeded (polls=${poll_count}, kill=${killed_at})"

	# Exhausting the ACK wait must fail without a SIGTERM. The live driver
	# owns teardown of the still-running reducer after the cell fails.
	printf '0\n' >"${case_dir}/polls"
	rm "${case_dir}/killed-at"
	queue_stuck=1
	die() { exit 7; }
	local rc=0
	(ifa_authenticates_vault_role_run_trust_chain_stage stuck) || rc=$?
	[[ "${rc}" -ne 0 && ! -e "${case_dir}/killed-at" ]] \
		|| fail "trust-chain worker stopped while its queue row remained claimed (rc=${rc})"
)

# Same saturating single-row shape as the k8s kill cell (proved behaviorally
# in test_ifa_direct_family_retry_attempts_above_counts_attempts_not_rows):
# one work item means the row-count form caps at 1, so the
# authenticates-vault-role kill cell must reach for the attempt-totals helper
# with its own domain.
test_ifa_authenticates_vault_role_kill_cell_proves_attempts_above_baseline() (
	rg -U --quiet -- '(?s)ifa_fault_assert_retry_attempts_above.{0,400}"secrets_iam_graph_projection"' "${authenticates_vault_role_cells_lib}" \
		|| fail "kill-worker authenticates-vault-role cell does not pass its own projection domain to ifa_fault_assert_retry_attempts_above; the row-count form saturates at 1 for its single work item"
)
