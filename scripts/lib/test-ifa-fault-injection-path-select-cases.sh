#!/usr/bin/env bash
# shellcheck disable=SC2034,SC2154
# Hermetic contract & seeded RED/GREEN tests for per-PR path-to-family fault
# selection (scripts/lib/ifa_fault_path_select.sh, ifa_fault_path_rules.sh,
# ifa_fault_resolve_shard_scope.sh) and the 1-stack vs 2-stacks trial harness
# (scripts/bench-ifa-two-stacks.sh, ifa_fault_two_stacks_report.py) (#8791).
# Sourced by scripts/test-verify-ifa-fault-injection.sh.

test_ifa_fault_path_select_fail() {
	printf 'test-ifa-fault-injection-path-select-cases: %s\n' "$*" >&2
	exit 1
}

run_ifa_fault_injection_path_select_cases() {
	local repo_root script shard_lib path_select_lib path_rules_lib scope_resolver bench_script report_py workflow
	repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
	script="${repo_root}/scripts/verify-ifa-fault-injection.sh"
	shard_lib="${repo_root}/scripts/lib/ifa_fault_shard.sh"
	path_select_lib="${repo_root}/scripts/lib/ifa_fault_path_select.sh"
	path_rules_lib="${repo_root}/scripts/lib/ifa_fault_path_rules.sh"
	scope_resolver="${repo_root}/scripts/lib/ifa_fault_resolve_shard_scope.sh"
	bench_script="${repo_root}/scripts/bench-ifa-two-stacks.sh"
	report_py="${repo_root}/scripts/lib/ifa_fault_two_stacks_report.py"
	workflow="${repo_root}/.github/workflows/ifa-determinism-gate.yml"

	local f
	for f in "${path_select_lib}" "${path_rules_lib}" "${scope_resolver}" "${bench_script}" "${report_py}"; do
		[[ -f "${f}" ]] || test_ifa_fault_path_select_fail "missing ${f}"
	done
	bash -n "${path_select_lib}" || test_ifa_fault_path_select_fail "syntax error in ifa_fault_path_select.sh"
	bash -n "${path_rules_lib}" || test_ifa_fault_path_select_fail "syntax error in ifa_fault_path_rules.sh"
	bash -n "${scope_resolver}" || test_ifa_fault_path_select_fail "syntax error in ifa_fault_resolve_shard_scope.sh"
	bash -n "${bench_script}" || test_ifa_fault_path_select_fail "syntax error in bench-ifa-two-stacks.sh"
	[[ "$(wc -l <"${path_select_lib}" | tr -d ' ')" -lt 500 ]] || test_ifa_fault_path_select_fail "ifa_fault_path_select.sh >= 500 lines"
	[[ "$(wc -l <"${path_rules_lib}" | tr -d ' ')" -lt 500 ]] || test_ifa_fault_path_select_fail "ifa_fault_path_rules.sh >= 500 lines"
	[[ "$(wc -l <"${scope_resolver}" | tr -d ' ')" -lt 500 ]] || test_ifa_fault_path_select_fail "ifa_fault_resolve_shard_scope.sh >= 500 lines"
	[[ "$(wc -l <"${bench_script}" | tr -d ' ')" -lt 500 ]] || test_ifa_fault_path_select_fail "bench-ifa-two-stacks.sh >= 500 lines"

	if [[ -z "${IFA_FAULT_SHARD_BUDGET_SECONDS:-}" ]]; then
		# shellcheck source=scripts/lib/ifa_fault_shard.sh
		source "${shard_lib}"
	fi
	local n="${IFA_FAULT_SHARD_DEFAULT_N}"
	local full_count
	full_count="$("${script}" --list-cells | wc -l | tr -d '[:space:]')"

	# 1. Registry completeness & atomic-group integrity + seeded RED mutations.
	ifa_fault_path_check_registry \
		|| test_ifa_fault_path_select_fail "ifa_fault_path_check_registry failed on real tree"
	(IFA_FAULT_FAMILY_CELLS[advisory_group]="cell_baseline_advisory_group cell_failgraphwrite_advisory_group"; ifa_fault_path_check_registry) >/dev/null 2>&1 \
		&& test_ifa_fault_path_select_fail "seeded RED: split atomic group / orphan cell was accepted"
	(IFA_FAULT_FAMILY_CELLS[advisory_group]="cell_baseline_advisory_group cell_killworker_advisory_group cell_failgraphwrite_advisory_group cell_no_such_cell"; ifa_fault_path_check_registry) >/dev/null 2>&1 \
		&& test_ifa_fault_path_select_fail "seeded RED: unknown cell in family map was accepted"
	(IFA_FAULT_CORE_REQUIRED_CELLS=(cell_killworker); ifa_fault_path_check_registry) >/dev/null 2>&1 \
		&& test_ifa_fault_path_select_fail "seeded RED: dropped core-required cells were accepted"

	local scratch
	scratch="$(mktemp -d -t ifa-path-select-test.XXXXXX)"
	trap 'rm -rf "${scratch}"' RETURN

	# Helper: verify single-family selection produces exact expected cell set.
	_check_single_family() {
		local path="$1" expected_csv="$2"
		local cf="${scratch}/cf.txt" out got_sorted exp_sorted
		printf '%s\n' "${path}" >"${cf}"
		out="$("${script}" --list-cells --event pull_request --changed-files-file "${cf}")" \
			|| test_ifa_fault_path_select_fail "--list-cells failed for ${path}"
		got_sorted="$(printf '%s\n' "${out}" | sort)"
		exp_sorted="$(printf '%s\n' "${expected_csv}" | tr ',' '\n' | sort)"
		[[ "${got_sorted}" == "${exp_sorted}" ]] \
			|| test_ifa_fault_path_select_fail "wrong cell set for ${path}: got=$(printf '%s' "${out}" | paste -sd, -)"
	}

	local core_csv="cell_baseline,cell_killworker,cell_expirelease,cell_failgraphwrite,cell_restartbackend,cell_duplicatedelivery,cell_deltaretract"
	_check_single_family "go/internal/reducer/supplychain/advisory/group/handler.go" \
		"${core_csv},cell_baseline_advisory_group,cell_killworker_advisory_group,cell_failgraphwrite_advisory_group"
	_check_single_family "go/internal/reducer/code/sql/relationship/materialization.go" \
		"${core_csv},cell_killworker_sql,cell_failgraphwrite_sql"
	_check_single_family "testdata/cassettes/deployableunit/ifa-deployable-unit-family.json" \
		"${core_csv},cell_baseline_deployable_unit,cell_killworker_deployable_unit,cell_failgraphwrite_deployable_unit"
	_check_single_family "scripts/lib/ifa_fault_injection_uses_vault_policy_cells.sh" \
		"${core_csv},cell_baseline_uses_vault_policy,cell_kill_uses_vault_policy,cell_failgraphwrite_uses_vault_policy"
	_check_single_family "go/internal/storage/cypher/canonical_runs_in_edges.go" \
		"${core_csv},cell_baseline_symbol_runtime,cell_failgraphwrite_handles_route,cell_failgraphwrite_runs_in,cell_failgraphwrite_invokes_cloud_action,cell_killworker_handles_route,cell_killworker_runs_in,cell_killworker_invokes_cloud_action"
	_check_single_family "scripts/lib/ifa_fault_injection_impact_cells.sh" \
		"${core_csv},cell_impact_family"

	# Multi-family shared files select the union of every owning family + core.
	_check_single_family "go/internal/reducer/code/call/materialization/handler.go" \
		"${core_csv},cell_killworker_code_calls,cell_failgraphwrite_code_calls,cell_baseline_symbol_runtime,cell_failgraphwrite_handles_route,cell_failgraphwrite_runs_in,cell_failgraphwrite_invokes_cloud_action,cell_killworker_handles_route,cell_killworker_runs_in,cell_killworker_invokes_cloud_action"
	# Relocated edge/writer leaf subpackages select their owning families (never misclassified or silently dropped).
	_check_single_family "go/internal/storage/cypher/edge/writer/provenance/derived_from.go" \
		"${core_csv},cell_baseline_derived_from,cell_killworker_derived_from,cell_failgraphwrite_derived_from"
	_check_single_family "go/internal/storage/cypher/edge/writer/provenance/writer.go" \
		"${core_csv},cell_baseline_built_from,cell_killworker_built_from,cell_failgraphwrite_built_from,cell_baseline_publishes,cell_killworker_publishes,cell_failgraphwrite_publishes"
	_check_single_family "go/internal/storage/cypher/edge/writer/code/call/labels.go" \
		"${core_csv},cell_killworker_code_calls,cell_failgraphwrite_code_calls"
	_check_single_family "go/internal/storage/cypher/edge/writer/code/evidence/interproc.go" \
		"${core_csv},cell_baseline_code_interproc_evidence,cell_killworker_code_interproc_evidence,cell_failgraphwrite_code_interproc_evidence"
	_check_single_family "go/internal/storage/cypher/edge/writer/code/evidence/taint.go" \
		"${core_csv},cell_baseline_code_taint_evidence,cell_killworker_code_taint_evidence,cell_failgraphwrite_code_taint_evidence"
	_check_single_family "go/internal/storage/cypher/edge/writer/observability/coverage.go" \
		"${core_csv},cell_baseline_observability_coverage,cell_killworker_observability_coverage,cell_failgraphwrite_observability_coverage"
	_check_single_family "go/internal/storage/cypher/edge/writer/incident/routing.go" \
		"${core_csv},cell_baseline_incident_routing_evidence,cell_killworker_incident_routing_evidence,cell_failgraphwrite_incident_routing_evidence"
	_check_single_family "go/internal/storage/cypher/edge/writer/kubernetes/correlation/writer.go" \
		"${core_csv},cell_baseline_kubernetes_correlation,cell_killworker_kubernetes_correlation,cell_failgraphwrite_kubernetes_correlation"
	_check_single_family "go/internal/storage/cypher/edge/writer/runtime/declaration/writer.go" \
		"${core_csv},cell_baseline_runtime_declaration,cell_killworker_runtime_declaration,cell_failgraphwrite_runtime_declaration"
	_check_single_family "go/internal/storage/cypher/edge/writer/advisory/group.go" \
		"${core_csv},cell_baseline_advisory_group,cell_killworker_advisory_group,cell_failgraphwrite_advisory_group"
	_check_single_family "go/internal/reducer/aws/security/group/reachability_materialization.go" \
		"${core_csv},cell_baseline_security_group_sg_rule,cell_killworker_security_group_sg_rule,cell_failgraphwrite_security_group_sg_rule,cell_baseline_security_group_rule_endpoint,cell_killworker_security_group_rule_endpoint,cell_failgraphwrite_security_group_rule_endpoint"
	_check_single_family "go/internal/storage/cypher/cloud/aws/iam/secrets_graph_writer.go" \
		"${core_csv},cell_baseline_authenticates_vault_role,cell_killworker_authenticates_vault_role,cell_failgraphwrite_authenticates_vault_role,cell_baseline_uses_vault_policy,cell_kill_uses_vault_policy,cell_failgraphwrite_uses_vault_policy,cell_baseline_grants_secret_read,cell_kill_grants_secret_read,cell_failgraphwrite_grants_secret_read,cell_baseline_assumes_iam_role,cell_kill_assumes_iam_role,cell_failgraphwrite_assumes_iam_role,cell_baseline_uses_service_account,cell_kill_uses_service_account,cell_failgraphwrite_uses_service_account"
	_check_single_family "go/internal/storage/cypher/cloud/aws/iam/secrets_graph_cypher.go" \
		"${core_csv},cell_baseline_authenticates_vault_role,cell_killworker_authenticates_vault_role,cell_failgraphwrite_authenticates_vault_role,cell_baseline_uses_vault_policy,cell_kill_uses_vault_policy,cell_failgraphwrite_uses_vault_policy,cell_baseline_grants_secret_read,cell_kill_grants_secret_read,cell_failgraphwrite_grants_secret_read,cell_baseline_assumes_iam_role,cell_kill_assumes_iam_role,cell_failgraphwrite_assumes_iam_role,cell_baseline_uses_service_account,cell_kill_uses_service_account,cell_failgraphwrite_uses_service_account"

	# 2. Exact-cover partitioning + empty-shard skipping across all 15 shards.
	local cf_ag="${scratch}/ag.txt"
	printf 'go/internal/reducer/supplychain/advisory/group/handler.go\n' >"${cf_ag}"
	local k non_empty=0 empty=0 ag_shard_hits=0
	local -a union_nonbase=()
	for ((k = 1; k <= n; k++)); do
		local sout
		sout="$("${script}" --list-cells --shard "${k}/${n}" --event pull_request --changed-files-file "${cf_ag}")" \
			|| test_ifa_fault_path_select_fail "narrowed shard ${k}/${n} failed"
		if [[ -z "${sout}" ]]; then
			empty=$((empty + 1))
			continue
		fi
		non_empty=$((non_empty + 1))
		local first_line
		first_line="$(printf '%s\n' "${sout}" | head -n 1)"
		[[ "${first_line}" == "cell_baseline" ]] \
			|| test_ifa_fault_path_select_fail "non-empty narrowed shard ${k}/${n} must start with cell_baseline, got ${first_line}"
		if printf '%s\n' "${sout}" | rg --quiet '^cell_baseline_advisory_group$'; then
			ag_shard_hits=$((ag_shard_hits + 1))
			printf '%s\n' "${sout}" | rg --quiet '^cell_killworker_advisory_group$' \
				&& printf '%s\n' "${sout}" | rg --quiet '^cell_failgraphwrite_advisory_group$' \
				|| test_ifa_fault_path_select_fail "advisory_group atomic group split in shard ${k}/${n}"
		fi
		while IFS= read -r line; do
			[[ -n "${line}" && "${line}" != "cell_baseline" ]] && union_nonbase+=("${line}")
		done < <(printf '%s\n' "${sout}")
	done
	[[ "${non_empty}" -eq 7 && "${empty}" -eq $((n - 7)) && "${ag_shard_hits}" -eq 1 ]] \
		|| test_ifa_fault_path_select_fail "expected 7 active shards, $((n - 7)) empty shards, 1 advisory_group shard; got active=${non_empty} empty=${empty} ag=${ag_shard_hits}"
	local union_sorted expected_nonbase
	union_sorted="$(printf '%s\n' "${union_nonbase[@]}" | sort)"
	expected_nonbase="$(printf '%s\n' cell_killworker cell_expirelease cell_failgraphwrite cell_restartbackend cell_duplicatedelivery cell_deltaretract cell_baseline_advisory_group cell_killworker_advisory_group cell_failgraphwrite_advisory_group | sort)"
	[[ "${union_sorted}" == "${expected_nonbase}" ]] \
		|| test_ifa_fault_path_select_fail "narrowed 15-shard union does not match selected non-baseline cells"

	# 3. Fail-safe FULL fallback on shared/core/unmapped/empty/unreadable inputs.
	local p c
	for p in \
		"go/internal/reducer/engine/service.go" \
		"scripts/lib/ifa_fault_shard.sh" \
		"scripts/lib/ifa_fault_path_select.sh" \
		"scripts/lib/ifa_fault_path_rules.sh" \
		"go/internal/storage/postgres/queue/reducer/queue.go" \
		"some/brand_new/unmapped_file.go"; do
		printf '%s\n' "${p}" >"${scratch}/full.txt"
		c="$("${script}" --list-cells --event pull_request --changed-files-file "${scratch}/full.txt" | wc -l | tr -d '[:space:]')"
		[[ "${c}" == "${full_count}" ]] \
			|| test_ifa_fault_path_select_fail "shared/core/unmapped path ${p} did not fail safe to full (${c} != ${full_count})"
	done
	printf 'go/internal/reducer/supplychain/advisory/group/handler.go\ngo/internal/reducer/engine/service.go\n' >"${scratch}/mixed.txt"
	c="$("${script}" --list-cells --event pull_request --changed-files-file "${scratch}/mixed.txt" | wc -l | tr -d '[:space:]')"
	[[ "${c}" == "${full_count}" ]] || test_ifa_fault_path_select_fail "mixed family+core diff did not fail safe to full"
	: >"${scratch}/empty.txt"
	c="$("${script}" --list-cells --event pull_request --changed-files-file "${scratch}/empty.txt" | wc -l | tr -d '[:space:]')"
	[[ "${c}" == "${full_count}" ]] || test_ifa_fault_path_select_fail "empty changed-files list did not fail safe to full"
	c="$("${script}" --list-cells --event pull_request --changed-files-file "${scratch}/does-not-exist.txt" | wc -l | tr -d '[:space:]')"
	[[ "${c}" == "${full_count}" ]] || test_ifa_fault_path_select_fail "missing changed-files list did not fail safe to full"

	# 4. Non-PR events ALWAYS select FULL regardless of changed files.
	local ev
	for ev in push merge_group schedule workflow_dispatch; do
		c="$("${script}" --list-cells --event "${ev}" --changed-files-file "${cf_ag}" | wc -l | tr -d '[:space:]')"
		[[ "${c}" == "${full_count}" ]] \
			|| test_ifa_fault_path_select_fail "event=${ev} narrowed instead of running full (${c} != ${full_count})"
	done

	# 5. Seeded RED sensitivity proofs (mutated classifier / mutated fallback).
	(
		ifa_fault_path_classify_file() { printf 'code_calls\n'; }
		ifa_fault_path_resolve_selection pull_request "${cf_ag}"
		[[ " ${ifa_fault_active_cells[*]} " == *" cell_baseline_advisory_group "* ]]
	) && test_ifa_fault_path_select_fail "seeded RED: mis-mapped advisory_group passed"
	(
		ifa_fault_path_classify_file() { printf 'advisory_group\n'; }
		printf 'go/internal/reducer/engine/service.go\n' >"${scratch}/core.txt"
		ifa_fault_path_resolve_selection pull_request "${scratch}/core.txt"
		[[ "${ifa_fault_path_select_mode}" == "full" ]]
	) && test_ifa_fault_path_select_fail "seeded RED: broken core-file fallback passed"

	# 6. Resolver script hermetic git tests (2-parent merge commit + non-merge fail-safe).
	local fake_repo="${scratch}/repo"
	git init -q "${fake_repo}"
	git -C "${fake_repo}" config user.name test
	git -C "${fake_repo}" config user.email test@example.com
	mkdir -p "${fake_repo}/go/internal/reducer/supplychain/advisory/group"
	printf 'base\n' >"${fake_repo}/go/internal/reducer/supplychain/advisory/group/handler.go"
	git -C "${fake_repo}" add . && git -C "${fake_repo}" commit -q -m base
	git -C "${fake_repo}" checkout -q -b pr
	printf 'changed\n' >"${fake_repo}/go/internal/reducer/supplychain/advisory/group/handler.go"
	git -C "${fake_repo}" add . && git -C "${fake_repo}" commit -q -m pr-change
	# Non-merge checkout must fail safe to full.
	local res_nonmerge
	res_nonmerge="$(bash "${scope_resolver}" --shard "15/${n}" --event pull_request --repo-root "${fake_repo}" --out-file "${scratch}/out-nm.txt" 2>/dev/null)"
	printf '%s\n' "${res_nonmerge}" | rg --quiet '^mode=full$' \
		&& printf '%s\n' "${res_nonmerge}" | rg --quiet '^run_shard=true$' \
		|| test_ifa_fault_path_select_fail "non-merge checkout did not fail safe to full: ${res_nonmerge}"
	# Build synthetic 2-parent merge commit matching GitHub pull_request checkout.
	git -C "${fake_repo}" checkout -q -
	git -C "${fake_repo}" merge -q --no-ff pr -m "synthetic merge"
	local res_s1 res_s15 res_push
	res_s1="$(bash "${scope_resolver}" --shard "1/${n}" --event pull_request --repo-root "${fake_repo}" --out-file "${scratch}/out-s1.txt" 2>/dev/null)"
	printf '%s\n' "${res_s1}" | rg --quiet '^mode=selected$' \
		&& printf '%s\n' "${res_s1}" | rg --quiet '^run_shard=true$' \
		|| test_ifa_fault_path_select_fail "active PR shard 1/${n} did not select cleanly: ${res_s1}"
	res_s15="$(bash "${scope_resolver}" --shard "15/${n}" --event pull_request --repo-root "${fake_repo}" --out-file "${scratch}/out-s15.txt" 2>/dev/null)"
	printf '%s\n' "${res_s15}" | rg --quiet '^mode=selected$' \
		&& printf '%s\n' "${res_s15}" | rg --quiet '^run_shard=false$' \
		&& printf '%s\n' "${res_s15}" | rg --quiet '^cell_count=0$' \
		|| test_ifa_fault_path_select_fail "empty PR shard 15/${n} did not skip cleanly: ${res_s15}"
	res_push="$(bash "${scope_resolver}" --shard "15/${n}" --event push --repo-root "${fake_repo}" --out-file "${scratch}/out-push.txt" 2>/dev/null)"
	printf '%s\n' "${res_push}" | rg --quiet '^mode=full$' \
		&& printf '%s\n' "${res_push}" | rg --quiet '^run_shard=true$' \
		|| test_ifa_fault_path_select_fail "push event did not force full matrix: ${res_push}"

	# 7. Workflow wiring pins.
	rg --fixed-strings --quiet -- 'fetch-depth: 2' "${workflow}" \
		|| test_ifa_fault_path_select_fail "ifa-determinism-gate.yml missing fetch-depth: 2 for PR diff"
	rg --fixed-strings --quiet -- 'bash scripts/lib/ifa_fault_resolve_shard_scope.sh' "${workflow}" \
		|| test_ifa_fault_path_select_fail "ifa-determinism-gate.yml does not invoke ifa_fault_resolve_shard_scope.sh"
	rg --fixed-strings --quiet -- 'IFA_FAULT_EVENT: ${{ github.event_name }}' "${workflow}" \
		|| test_ifa_fault_path_select_fail "ifa-determinism-gate.yml does not pass IFA_FAULT_EVENT"
	rg --fixed-strings --quiet -- 'IFA_FAULT_CHANGED_FILES_FILE: ${{ steps.shard_scope.outputs.changed_files_file }}' "${workflow}" \
		|| test_ifa_fault_path_select_fail "ifa-determinism-gate.yml does not pass IFA_FAULT_CHANGED_FILES_FILE"

	# 8. Two-stacks A/B trial harness dry-run isolation & report verdict checks.
	local dry_dir="${scratch}/dry"
	bash "${bench_script}" --dry-run --shard "1/${n}" --out-dir "${dry_dir}" >/dev/null \
		|| test_ifa_fault_path_select_fail "bench-ifa-two-stacks.sh --dry-run failed"
	jq -e '.dry_run == true and .projects.one_stack != .projects.two_stack_slot0 and .projects.two_stack_slot0 != .projects.two_stack_slot1 and .ports.slot0 != .ports.slot1 and (.cells.slot0 | length) > 0 and (.cells.slot1 | length) > 0' \
		"${dry_dir}/dry-run-plan.json" >/dev/null \
		|| test_ifa_fault_path_select_fail "dry-run-plan.json failed isolation invariants"
	local rc=0
	bash "${bench_script}" --dry-run --slot0-ports 15642:7801:7688 --slot1-ports 15642:7811:7698 --out-dir "${scratch}/collide" >/dev/null 2>&1 || rc=$?
	[[ "${rc}" -eq 2 ]] || test_ifa_fault_path_select_fail "overlapping slot ports must exit 2, got ${rc}"
	rc=0
	bash "${bench_script}" --dry-run --cells cell_no_such_cell --out-dir "${scratch}/badcell" >/dev/null 2>&1 || rc=$?
	[[ "${rc}" -eq 2 ]] || test_ifa_fault_path_select_fail "unknown --cells entry must exit 2, got ${rc}"

	# Report generator: verify RECOMMEND_ADOPT vs KEEP_1_STACK_DEFAULT.
	local rdir="${scratch}/rep"
	mkdir -p "${rdir}"
	printf 'baseline: cell wall time: 100s\nkillworker: cell wall time: 110s\n' >"${rdir}/l1.log"
	printf 'baseline: cell wall time: 105s\n' >"${rdir}/l2s0.log"
	printf 'killworker: cell wall time: 115s\n' >"${rdir}/l2s1.log"
	printf 'ts\tcpu_busy_pct\tcpu_iowait_pct\tmem_used_mib\tmem_avail_mib\tswap_used_mib\tdisk_io_util_pct\tdisk_rw_kib_s\tdocker_containers\n1\t20.0\t1.0\t2000\t14000\t0\t5.0\t100.0\t2\n' >"${rdir}/t1.tsv"
	printf 'ts\tcpu_busy_pct\tcpu_iowait_pct\tmem_used_mib\tmem_avail_mib\tswap_used_mib\tdisk_io_util_pct\tdisk_rw_kib_s\tdocker_containers\n1\t42.0\t2.5\t4200\t11800\t0\t12.0\t240.0\t4\n' >"${rdir}/t2.tsv"
	printf '{"passed":true,"simultaneous_observed":true,"overlap_count":0,"leftover_count":0,"slot0_project":"p0","slot1_project":"p1","slot0_ports":"1:2:3","slot1_ports":"4:5:6"}\n' >"${rdir}/iso.json"
	printf '{"head_sha":"abc","host_os":"Linux","host_cpus":"4","host_mem_mib":"16384","slice_label":"test","all_cells":["cell_baseline","cell_killworker"],"slot0_cells":["cell_baseline"],"slot1_cells":["cell_killworker"],"pg_shared_buffers":"1GB","neo4j_heap":"512m","neo4j_pagecache":"512m","one_stack_wall_s":210,"one_stack_rc":0,"two_stack_wall_s":120,"two_stack_slot0_wall_s":105,"two_stack_slot1_wall_s":120,"two_stack_slot0_rc":0,"two_stack_slot1_rc":0}\n' >"${rdir}/meta.json"
	python3 "${report_py}" --meta "${rdir}/meta.json" --one-stack-log "${rdir}/l1.log" \
		--two-stack-slot0-log "${rdir}/l2s0.log" --two-stack-slot1-log "${rdir}/l2s1.log" \
		--telemetry-1stack "${rdir}/t1.tsv" --telemetry-2stack "${rdir}/t2.tsv" \
		--isolation-json "${rdir}/iso.json" --out-json "${rdir}/out.json" --out-md "${rdir}/out.md"
	jq -e '.summary.verdict == "RECOMMEND_ADOPT"' "${rdir}/out.json" >/dev/null \
		|| test_ifa_fault_path_select_fail "expected RECOMMEND_ADOPT on clean speedup fixture"
	# Regressed per-cell time must switch verdict to KEEP_1_STACK_DEFAULT.
	printf 'killworker: cell wall time: 190s\n' >"${rdir}/l2s1.log"
	python3 "${report_py}" --meta "${rdir}/meta.json" --one-stack-log "${rdir}/l1.log" \
		--two-stack-slot0-log "${rdir}/l2s0.log" --two-stack-slot1-log "${rdir}/l2s1.log" \
		--telemetry-1stack "${rdir}/t1.tsv" --telemetry-2stack "${rdir}/t2.tsv" \
		--isolation-json "${rdir}/iso.json" --out-json "${rdir}/out2.json" --out-md "${rdir}/out2.md"
	jq -e '.summary.verdict == "KEEP_1_STACK_DEFAULT"' "${rdir}/out2.json" >/dev/null \
		|| test_ifa_fault_path_select_fail "expected KEEP_1_STACK_DEFAULT on per-cell regression fixture"
	# Empty logs (zero parsed per-cell wall times) must never recommend adoption.
	: >"${rdir}/empty.log"
	python3 "${report_py}" --meta "${rdir}/meta.json" --one-stack-log "${rdir}/empty.log" \
		--two-stack-slot0-log "${rdir}/empty.log" --two-stack-slot1-log "${rdir}/empty.log" \
		--telemetry-1stack "${rdir}/t1.tsv" --telemetry-2stack "${rdir}/t2.tsv" \
		--isolation-json "${rdir}/iso.json" --out-json "${rdir}/out3.json" --out-md "${rdir}/out3.md"
	jq -e '.summary.verdict == "KEEP_1_STACK_DEFAULT"' "${rdir}/out3.json" >/dev/null \
		|| test_ifa_fault_path_select_fail "expected KEEP_1_STACK_DEFAULT when per-cell logs are empty"
	# Mismatched cell sets between legs must never recommend adoption.
	printf 'baseline: cell wall time: 105s\n' >"${rdir}/l2s0.log"
	: >"${rdir}/l2s1.log"
	python3 "${report_py}" --meta "${rdir}/meta.json" --one-stack-log "${rdir}/l1.log" \
		--two-stack-slot0-log "${rdir}/l2s0.log" --two-stack-slot1-log "${rdir}/l2s1.log" \
		--telemetry-1stack "${rdir}/t1.tsv" --telemetry-2stack "${rdir}/t2.tsv" \
		--isolation-json "${rdir}/iso.json" --out-json "${rdir}/out4.json" --out-md "${rdir}/out4.md"
	jq -e '.summary.verdict == "KEEP_1_STACK_DEFAULT"' "${rdir}/out4.json" >/dev/null \
		|| test_ifa_fault_path_select_fail "expected KEEP_1_STACK_DEFAULT when measured cell sets differ across legs"

	rg -Fq 'go/internal/storage/postgres/intents/*.go' "${repo_root}/scripts/lib/ifa_live_gate_selector_cases.sh" \
		|| test_ifa_fault_path_select_fail "expected intents subpackage glob in ifa_live_gate_selector_cases.sh"

	printf 'test-ifa-fault-injection-path-select-cases: pass (43 families, %d core+family cells covered, seeded RED/GREEN + 2-stack dry-run proven)\n' \
		"$((full_count - 1))"
}
