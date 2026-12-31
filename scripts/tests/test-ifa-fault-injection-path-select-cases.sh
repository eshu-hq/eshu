#!/usr/bin/env bash
# shellcheck disable=SC2034,SC2154
# Hermetic contract & seeded RED/GREEN tests for the fault-injection cadence
# and per-PR path-to-family fault selection (scripts/lib/ifa/fault-path-select.sh,
# scripts/lib/ifa/fault-path-rules.sh, scripts/lib/ifa/fault-resolve-shard-scope.sh)
# (#8791, #13648): pull_request narrows by path with a fail-safe full, push on
# refs/heads/main runs the fixed core smoke set and never widens, every other
# event or ref runs the full matrix.
# Sourced by scripts/tests/test-verify-ifa-fault-injection.sh.

test_ifa_fault_path_select_fail() {
	printf 'test-ifa-fault-injection-path-select-cases: %s\n' "$*" >&2
	exit 1
}

run_ifa_fault_injection_path_select_cases() {
	local repo_root script shard_lib path_select_lib path_rules_lib scope_resolver workflow
	repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
	script="${repo_root}/scripts/verify/ifa-fault-injection.sh"
	shard_lib="${repo_root}/scripts/lib/ifa/fault-shard.sh"
	path_select_lib="${repo_root}/scripts/lib/ifa/fault-path-select.sh"
	path_rules_lib="${repo_root}/scripts/lib/ifa/fault-path-rules.sh"
	scope_resolver="${repo_root}/scripts/lib/ifa/fault-resolve-shard-scope.sh"
	workflow="${repo_root}/.github/workflows/ifa-proofs.yml"

	local f
	for f in "${path_select_lib}" "${path_rules_lib}" "${scope_resolver}"; do
		[[ -f "${f}" ]] || test_ifa_fault_path_select_fail "missing ${f}"
	done
	bash -n "${path_select_lib}" || test_ifa_fault_path_select_fail "syntax error in ifa_fault_path_select.sh"
	bash -n "${path_rules_lib}" || test_ifa_fault_path_select_fail "syntax error in ifa_fault_path_rules.sh"
	bash -n "${scope_resolver}" || test_ifa_fault_path_select_fail "syntax error in ifa_fault_resolve_shard_scope.sh"
	[[ "$(wc -l <"${path_select_lib}" | tr -d ' ')" -lt 500 ]] || test_ifa_fault_path_select_fail "ifa_fault_path_select.sh >= 500 lines"
	[[ "$(wc -l <"${path_rules_lib}" | tr -d ' ')" -lt 500 ]] || test_ifa_fault_path_select_fail "ifa_fault_path_rules.sh >= 500 lines"
	[[ "$(wc -l <"${scope_resolver}" | tr -d ' ')" -lt 500 ]] || test_ifa_fault_path_select_fail "ifa_fault_resolve_shard_scope.sh >= 500 lines"

	if [[ -z "${IFA_FAULT_SHARD_BUDGET_SECONDS:-}" ]]; then
		# shellcheck source=scripts/lib/ifa/fault-shard.sh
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
	_check_single_family "scripts/lib/ifa/fault-injection-uses-vault-policy-cells.sh" \
		"${core_csv},cell_baseline_uses_vault_policy,cell_kill_uses_vault_policy,cell_failgraphwrite_uses_vault_policy"
	_check_single_family "go/internal/storage/cypher/canonical_runs_in_edges.go" \
		"${core_csv},cell_baseline_symbol_runtime,cell_failgraphwrite_handles_route,cell_failgraphwrite_runs_in,cell_failgraphwrite_invokes_cloud_action,cell_killworker_handles_route,cell_killworker_runs_in,cell_killworker_invokes_cloud_action"
	_check_single_family "scripts/lib/ifa/fault-injection-impact-cells.sh" \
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
		"scripts/lib/ifa/fault-shard.sh" \
		"scripts/lib/ifa/fault-path-select.sh" \
		"scripts/lib/ifa/fault-path-rules.sh" \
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

	# 4. Cadence (#13648 ruling 4b). Every event/ref other than pull_request
	# and push-on-main selects FULL regardless of changed files: tag pushes,
	# other branches, and schedule/dispatch runs that happen to be on main
	# (the event is checked before the ref), plus an unset event.
	local ev_ref ev ref
	for ev_ref in \
		"push refs/tags/v1.0.0" \
		"push refs/heads/feature" \
		"push -" \
		"schedule refs/heads/main" \
		"workflow_dispatch refs/heads/main" \
		"merge_group refs/heads/main" \
		"- refs/heads/main"; do
		read -r ev ref <<<"${ev_ref}"
		local -a cadence_args=(--list-cells --changed-files-file "${cf_ag}")
		[[ "${ev}" != "-" ]] && cadence_args+=(--event "${ev}")
		[[ "${ref}" != "-" ]] && cadence_args+=(--ref "${ref}")
		c="$(GITHUB_EVENT_NAME='' IFA_FAULT_EVENT='' IFA_FAULT_REF='' "${script}" "${cadence_args[@]}" | wc -l | tr -d '[:space:]')"
		[[ "${c}" == "${full_count}" ]] \
			|| test_ifa_fault_path_select_fail "event=${ev} ref=${ref} did not run the full matrix (${c} != ${full_count})"
	done

	# 4b. push on refs/heads/main runs EXACTLY the fixed smoke set
	# (cell_baseline + IFA_FAULT_CORE_REQUIRED_CELLS) whatever the diff says:
	# a family path, a shared path that would make a PR go full, a missing
	# list, or no list at all. It never widens to full.
	local smoke_expected smoke_got cf_case
	smoke_expected="$(printf '%s\n' "${core_csv}" | tr ',' '\n' | sort)"
	printf 'go/internal/reducer/engine/service.go\n' >"${scratch}/shared.txt"
	for cf_case in "${cf_ag}" "${scratch}/shared.txt" "${scratch}/does-not-exist.txt" ""; do
		local -a smoke_args=(--list-cells --event push --ref refs/heads/main)
		[[ -n "${cf_case}" ]] && smoke_args+=(--changed-files-file "${cf_case}")
		smoke_got="$("${script}" "${smoke_args[@]}" | sort)"
		[[ "${smoke_got}" == "${smoke_expected}" ]] \
			|| test_ifa_fault_path_select_fail "push to main with changed-files '${cf_case:-<none>}' did not select the fixed smoke set: got=$(printf '%s' "${smoke_got}" | paste -sd, -)"
	done
	# Smoke legs: every non-empty shard starts with cell_baseline, the union of
	# non-baseline cells is exactly the core roster, and the rest exit early.
	local smoke_active=0 smoke_empty=0 sout_smoke
	local -a smoke_union=()
	for ((k = 1; k <= n; k++)); do
		sout_smoke="$("${script}" --list-cells --shard "${k}/${n}" --event push --ref refs/heads/main)" \
			|| test_ifa_fault_path_select_fail "smoke shard ${k}/${n} failed"
		if [[ -z "${sout_smoke}" ]]; then
			smoke_empty=$((smoke_empty + 1))
			continue
		fi
		smoke_active=$((smoke_active + 1))
		[[ "$(printf '%s\n' "${sout_smoke}" | head -n 1)" == "cell_baseline" ]] \
			|| test_ifa_fault_path_select_fail "smoke shard ${k}/${n} must start with cell_baseline"
		while IFS= read -r line; do
			[[ -n "${line}" && "${line}" != "cell_baseline" ]] && smoke_union+=("${line}")
		done < <(printf '%s\n' "${sout_smoke}")
	done
	[[ "$(printf '%s\n' "${smoke_union[@]}" | sort)" == "$(printf '%s\n' "${IFA_FAULT_CORE_REQUIRED_CELLS[@]}" | sort)" ]] \
		|| test_ifa_fault_path_select_fail "smoke 15-shard union is not the core roster: $(printf '%s ' "${smoke_union[@]}")"
	[[ "${smoke_active}" -ge 1 && "${smoke_active}" -le "${#IFA_FAULT_CORE_REQUIRED_CELLS[@]}" && $((smoke_active + smoke_empty)) -eq "${n}" ]] \
		|| test_ifa_fault_path_select_fail "smoke leg count out of range: active=${smoke_active} empty=${smoke_empty}"
	[[ "${smoke_active}" -lt "${n}" ]] \
		|| test_ifa_fault_path_select_fail "smoke ran every leg (${smoke_active}/${n}); push to main must leave legs to exit early"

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
	# Each check below must catch its mutation: a cadence that sends push-to-main
	# to full, a smoke that widens to every cell, and a cadence that gives a tag
	# push the smoke.
	(
		ifa_fault_path_cadence() { printf 'full\n'; }
		ifa_fault_path_resolve_selection push "" refs/heads/main
		[[ "${ifa_fault_path_select_mode}" == "smoke" ]]
	) && test_ifa_fault_path_select_fail "seeded RED: push-to-main resolving full passed the smoke check"
	(
		ifa_fault_path_apply_smoke() { ifa_fault_path_reset_selection "widened"; }
		ifa_fault_path_resolve_selection push "" refs/heads/main
		[[ "${ifa_fault_path_select_mode}" == "smoke" && "${#ifa_fault_active_cells[@]}" -eq "${#IFA_FAULT_CORE_REQUIRED_CELLS[@]}" ]]
	) && test_ifa_fault_path_select_fail "seeded RED: widened smoke passed the smoke check"
	(
		ifa_fault_path_cadence() { printf 'smoke\n'; }
		ifa_fault_path_resolve_selection push "" refs/tags/v1.0.0
		[[ "${ifa_fault_path_select_mode}" == "full" ]]
	) && test_ifa_fault_path_select_fail "seeded RED: tag push resolving smoke passed the full check"
	# GREEN of the same three checks on the real resolver.
	(
		ifa_fault_path_resolve_selection push "" refs/heads/main
		[[ "${ifa_fault_path_select_mode}" == "smoke" && "${#ifa_fault_active_cells[@]}" -eq "${#IFA_FAULT_CORE_REQUIRED_CELLS[@]}" ]]
	) || test_ifa_fault_path_select_fail "GREEN: real resolver did not pick the smoke for push to main"
	(
		ifa_fault_path_resolve_selection push "" refs/tags/v1.0.0
		[[ "${ifa_fault_path_select_mode}" == "full" ]]
	) || test_ifa_fault_path_select_fail "GREEN: real resolver did not pick full for a tag push"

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
	local res_nonmerge res_smoke_nm
	res_nonmerge="$(bash "${scope_resolver}" --shard "15/${n}" --event pull_request --repo-root "${fake_repo}" --out-file "${scratch}/out-nm.txt" 2>/dev/null)"
	printf '%s\n' "${res_nonmerge}" | rg --quiet '^mode=full$' \
		&& printf '%s\n' "${res_nonmerge}" | rg --quiet '^run_shard=true$' \
		|| test_ifa_fault_path_select_fail "non-merge checkout did not fail safe to full: ${res_nonmerge}"
	# push to main reads no diff, so a non-merge checkout still gets the smoke.
	res_smoke_nm="$(bash "${scope_resolver}" --shard "1/${n}" --event push --ref refs/heads/main --repo-root "${fake_repo}" 2>/dev/null)"
	printf '%s\n' "${res_smoke_nm}" | rg --quiet '^mode=smoke$' \
		&& printf '%s\n' "${res_smoke_nm}" | rg --quiet '^run_shard=true$' \
		&& printf '%s\n' "${res_smoke_nm}" | rg --quiet '^changed_files_file=$' \
		|| test_ifa_fault_path_select_fail "push to main on a non-merge checkout did not resolve the smoke: ${res_smoke_nm}"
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
	local res_ev_ref
	for ev_ref in "push refs/tags/v1.0.0" "push refs/heads/feature" "push -" "schedule refs/heads/main" "workflow_dispatch refs/heads/main"; do
		read -r ev ref <<<"${ev_ref}"
		local -a res_args=(--shard "15/${n}" --event "${ev}" --repo-root "${fake_repo}" --out-file "${scratch}/out-push.txt")
		[[ "${ref}" != "-" ]] && res_args+=(--ref "${ref}")
		res_push="$(bash "${scope_resolver}" "${res_args[@]}" 2>/dev/null)"
		printf '%s\n' "${res_push}" | rg --quiet '^mode=full$' \
			&& printf '%s\n' "${res_push}" | rg --quiet '^run_shard=true$' \
			|| test_ifa_fault_path_select_fail "event=${ev} ref=${ref} did not force the full matrix: ${res_push}"
	done
	# push to main: a smoke leg runs, a leg holding no core cell exits early.
	res_push="$(bash "${scope_resolver}" --shard "15/${n}" --event push --ref refs/heads/main --repo-root "${fake_repo}" 2>/dev/null)"
	printf '%s\n' "${res_push}" | rg --quiet '^mode=smoke$' \
		&& printf '%s\n' "${res_push}" | rg --quiet '^run_shard=false$' \
		&& printf '%s\n' "${res_push}" | rg --quiet '^cell_count=0$' \
		|| test_ifa_fault_path_select_fail "smoke shard 15/${n} did not exit early: ${res_push}"

	# 7. Workflow wiring pins.
	rg --fixed-strings --quiet -- 'fetch-depth: 2' "${workflow}" \
		|| test_ifa_fault_path_select_fail "ifa-proofs.yml missing fetch-depth: 2 for PR diff"
	rg --fixed-strings --quiet -- 'bash scripts/lib/ifa/fault-resolve-shard-scope.sh' "${workflow}" \
		|| test_ifa_fault_path_select_fail "ifa-proofs.yml does not invoke ifa_fault_resolve_shard_scope.sh"
	rg --fixed-strings --quiet -- 'IFA_FAULT_EVENT: ${{ github.event_name }}' "${workflow}" \
		|| test_ifa_fault_path_select_fail "ifa-proofs.yml does not pass IFA_FAULT_EVENT"
	rg --fixed-strings --quiet -- 'IFA_FAULT_CHANGED_FILES_FILE: ${{ steps.shard_scope.outputs.changed_files_file }}' "${workflow}" \
		|| test_ifa_fault_path_select_fail "ifa-proofs.yml does not pass IFA_FAULT_CHANGED_FILES_FILE"
	rg --fixed-strings --quiet -- 'IFA_FAULT_REF: ${{ github.ref }}' "${workflow}" \
		|| test_ifa_fault_path_select_fail "ifa-proofs.yml does not pass IFA_FAULT_REF"
	rg --fixed-strings --quiet -- '--ref "${GITHUB_REF}"' "${workflow}" \
		|| test_ifa_fault_path_select_fail "ifa-proofs.yml does not pass --ref to the shard-scope resolver"
	rg --fixed-strings --quiet -- "- cron: '10 1 * * *'" "${workflow}" \
		|| test_ifa_fault_path_select_fail "ifa-proofs.yml lacks the nightly full fault-matrix cron '10 1 * * *'"
	rg --fixed-strings --quiet -- "github.event.schedule == '10 1 * * *'" "${workflow}" \
		|| test_ifa_fault_path_select_fail "fault-injection job if: lacks the nightly '10 1 * * *' arm"
	rg --fixed-strings --quiet -- "tags: ['v*']" "${workflow}" \
		|| test_ifa_fault_path_select_fail "ifa-proofs.yml on.push lacks tags: ['v*'] (full matrix on release tags)"
	! rg --quiet -i 'two-stacks|two_stacks' "${workflow}" \
		|| test_ifa_fault_path_select_fail "ifa-proofs.yml still names the retired two-stacks trial"

	rg -Fq 'go/internal/storage/postgres/intents/*.go' "${repo_root}/scripts/lib/ifa/live-gate-selector-cases.sh" \
		|| test_ifa_fault_path_select_fail "expected intents subpackage glob in ifa_live_gate_selector_cases.sh"

	printf 'test-ifa-fault-injection-path-select-cases: pass (43 families, %d core+family cells covered, smoke/full/narrowed cadence + seeded RED/GREEN proven)\n' \
		"$((full_count - 1))"
}
