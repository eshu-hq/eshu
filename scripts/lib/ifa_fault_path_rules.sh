#!/usr/bin/env bash
# shellcheck shell=bash
# shellcheck disable=SC2034,SC2154
# Path-to-family classification rules and core-required cell roster for
# scripts/lib/ifa_fault_path_select.sh (issue #8791). Split from the selection
# logic to stay well under the repository's 500-line shell cap.
# This file is a plain data+function library: it does NOT set `set -euo pipefail`.

# Core non-family cells that EVERY narrowed PR must still execute whenever the
# fault-injection gate runs (worker kill + 1-min lease reclaim, mid-handler
# lease expiry + stale-ACK fencing, queue-retry graph-write fault, Neo4j
# restart between phase groups, duplicate delivery, and generation-2 delta
# retract). cell_baseline is added automatically per active shard.
declare -ga IFA_FAULT_CORE_REQUIRED_CELLS=(
	cell_killworker
	cell_expirelease
	cell_failgraphwrite
	cell_restartbackend
	cell_duplicatedelivery
	cell_deltaretract
)

# Authoritative family -> non-baseline cell list mapping. Every atomic group in
# IFA_FAULT_ATOMIC_GROUPS is wholly owned by one family entry so path selection
# never splits a family-scoped baseline from its recovery cells.
declare -gA IFA_FAULT_FAMILY_CELLS=(
	[sql_relationships]="cell_killworker_sql cell_failgraphwrite_sql"
	[code_calls]="cell_killworker_code_calls cell_failgraphwrite_code_calls"
	[documentation_edges]="cell_killworker_documentation cell_failgraphwrite_documentation"
	[rationale_edges]="cell_killworker_rationale cell_failgraphwrite_rationale"
	[deployable_unit_edges]="cell_baseline_deployable_unit cell_killworker_deployable_unit cell_failgraphwrite_deployable_unit"
	[codeowners_ownership_edges]="cell_baseline_codeowners cell_killworker_codeowners cell_failgraphwrite_codeowners"
	[repo_dependency]="cell_baseline_repo_dependency cell_killworker_repo_dependency cell_failgraphwrite_repo_dependency"
	[submodule_pin_edges]="cell_baseline_submodule_pin cell_killworker_submodule_pin cell_failgraphwrite_submodule_pin"
	[kubernetes_namespace_environment]="cell_baseline_kubernetes_namespace_environment cell_killworker_kubernetes_namespace_environment cell_failgraphwrite_kubernetes_namespace_environment"
	[iam_instance_profile_role]="cell_baseline_iam_instance_profile_role cell_killworker_iam_instance_profile_role cell_failgraphwrite_iam_instance_profile_role"
	[iam_can_assume]="cell_baseline_iam_can_assume cell_killworker_iam_can_assume cell_failgraphwrite_iam_can_assume"
	[iam_can_perform]="cell_baseline_iam_can_perform cell_killworker_iam_can_perform cell_failgraphwrite_iam_can_perform"
	[ec2_uses_profile]="cell_baseline_ec2_uses_profile cell_killworker_ec2_uses_profile cell_failgraphwrite_ec2_uses_profile"
	[s3_logs_to]="cell_baseline_s3_logs_to cell_killworker_s3_logs_to cell_failgraphwrite_s3_logs_to"
	[cloud_resource]="cell_baseline_cloud_resource cell_killworker_cloud_resource cell_failgraphwrite_cloud_resource"
	[iam_escalation]="cell_baseline_iam_escalation cell_killworker_iam_escalation cell_failgraphwrite_iam_escalation"
	[authenticates_vault_role]="cell_baseline_authenticates_vault_role cell_killworker_authenticates_vault_role cell_failgraphwrite_authenticates_vault_role"
	[uses_vault_policy]="cell_baseline_uses_vault_policy cell_kill_uses_vault_policy cell_failgraphwrite_uses_vault_policy"
	[built_from]="cell_baseline_built_from cell_killworker_built_from cell_failgraphwrite_built_from"
	[cloud_resource_container_image]="cell_baseline_cloud_resource_container_image cell_killworker_cloud_resource_container_image cell_failgraphwrite_cloud_resource_container_image"
	[crossplane_satisfied_by]="cell_baseline_crossplane_satisfied_by cell_killworker_crossplane_satisfied_by cell_failgraphwrite_crossplane_satisfied_by"
	[derived_from]="cell_baseline_derived_from cell_killworker_derived_from cell_failgraphwrite_derived_from"
	[code_interproc_evidence]="cell_baseline_code_interproc_evidence cell_killworker_code_interproc_evidence cell_failgraphwrite_code_interproc_evidence"
	[code_taint_evidence]="cell_baseline_code_taint_evidence cell_killworker_code_taint_evidence cell_failgraphwrite_code_taint_evidence"
	[observability_coverage]="cell_baseline_observability_coverage cell_killworker_observability_coverage cell_failgraphwrite_observability_coverage"
	[incident_routing_evidence]="cell_baseline_incident_routing_evidence cell_killworker_incident_routing_evidence cell_failgraphwrite_incident_routing_evidence"
	[publishes]="cell_baseline_publishes cell_killworker_publishes cell_failgraphwrite_publishes"
	[security_group_sg_rule]="cell_baseline_security_group_sg_rule cell_killworker_security_group_sg_rule cell_failgraphwrite_security_group_sg_rule"
	[security_group_rule_endpoint]="cell_baseline_security_group_rule_endpoint cell_killworker_security_group_rule_endpoint cell_failgraphwrite_security_group_rule_endpoint"
	[s3_external_principal_grant]="cell_baseline_s3_external_principal_grant cell_killworker_s3_external_principal_grant cell_failgraphwrite_s3_external_principal_grant"
	[grants_secret_read]="cell_baseline_grants_secret_read cell_kill_grants_secret_read cell_failgraphwrite_grants_secret_read"
	[semantic_entity_containment]="cell_baseline_semantic_entity_containment cell_killworker_semantic_entity_containment cell_failgraphwrite_semantic_entity_containment"
	[assumes_iam_role]="cell_baseline_assumes_iam_role cell_kill_assumes_iam_role cell_failgraphwrite_assumes_iam_role"
	[inheritance_edges]="cell_baseline_inheritance cell_killworker_inheritance cell_failgraphwrite_inheritance"
	[shell_exec]="cell_baseline_shell_exec cell_killworker_shell_exec cell_failgraphwrite_shell_exec"
	[workload_dependency]="cell_baseline_workload_dependency cell_killworker_workload_dependency cell_failgraphwrite_workload_dependency"
	[symbol_runtime]="cell_baseline_symbol_runtime cell_failgraphwrite_handles_route cell_failgraphwrite_runs_in cell_failgraphwrite_invokes_cloud_action cell_killworker_handles_route cell_killworker_runs_in cell_killworker_invokes_cloud_action"
	[kubernetes_correlation]="cell_baseline_kubernetes_correlation cell_killworker_kubernetes_correlation cell_failgraphwrite_kubernetes_correlation"
	[workload_cloud_relationship]="cell_baseline_workload_cloud_relationship cell_killworker_workload_cloud_relationship cell_failgraphwrite_workload_cloud_relationship"
	[runtime_declaration]="cell_baseline_runtime_declaration cell_killworker_runtime_declaration cell_failgraphwrite_runtime_declaration"
	[uses_service_account]="cell_baseline_uses_service_account cell_kill_uses_service_account cell_failgraphwrite_uses_service_account"
	[advisory_group]="cell_baseline_advisory_group cell_killworker_advisory_group cell_failgraphwrite_advisory_group"
	[supply_chain_impact]="cell_impact_family"
)

# ifa_fault_path_classify_file maps one repo-relative path to space-separated
# family names (keys in IFA_FAULT_FAMILY_CELLS) or "FULL" (fail-safe fallback
# for any shared, core, or unmapped path).
ifa_fault_path_classify_file() {
	local path="${1#./}"
	case "${path}" in
	"" | /* | ../* | */../* | */..) printf 'FULL\n'; return 0 ;;
	testdata/cassettes/sqlrelationships/* | go/tools/internal/ifa/testdata/sqlrelationships/* | \
	go/tools/internal/ifa/sql_relationship_odu*.go | go/internal/reducer/sql_relationship_*.go | \
	go/internal/reducer/code/sql/relationship/* | go/internal/storage/cypher/edge/writer/sql*.go | \
	scripts/lib/ifa_sql_delta_live.sh | scripts/lib/ifa_fault_injection_sql_cells.sh | \
	scripts/lib/ifa_family_registry/rows/*_sql_relationships.sh | scripts/lib/ifa_family_registry_pins/sql_relationships.sh)
		printf 'sql_relationships\n' ;;
	testdata/cassettes/codecalls/* | go/tools/internal/ifa/testdata/codecalls/* | \
	go/tools/internal/ifa/code_call_family_*.go | go/internal/storage/cypher/canonical/node/code_call_edges*.go | \
	go/internal/storage/cypher/edge/writer/code/call/*.go | go/internal/storage/cypher/*code_call*.go | scripts/lib/ifa_code_call_live.sh | \
	scripts/lib/ifa_fault_injection_code_call_cells.sh | scripts/tests/test-ifa-fault-injection-code-call-cases.sh | \
	scripts/lib/ifa_family_registry/rows/*_code_calls.sh | scripts/lib/ifa_family_registry_pins/code_calls.sh)
		printf 'code_calls\n' ;;
	go/internal/reducer/code_call*.go | go/internal/reducer/code/call/*)
		printf 'code_calls symbol_runtime\n' ;;
	testdata/cassettes/documentation/* | go/tools/internal/ifa/testdata/documentation/* | \
	go/tools/internal/ifa/documentation_family_*.go | go/tools/internal/ifa/familyodu/documentation_family_odu*.go | \
	go/internal/reducer/documentation_edge*.go | \
	go/internal/reducer/documentation_workload_resolution*.go | go/internal/reducer/documentation/* | \
	go/internal/storage/cypher/edge/writer/*documentation*.go | scripts/lib/ifa_documentation_live.sh | \
	scripts/lib/ifa_fault_injection_documentation_*.sh | scripts/tests/test-ifa-fault-injection-documentation-*.sh | \
	scripts/lib/ifa_family_registry/rows/*_documentation_edges.sh | scripts/lib/ifa_family_registry_pins/documentation_edges.sh)
		printf 'documentation_edges\n' ;;
	testdata/cassettes/rationale/* | go/tools/internal/ifa/testdata/rationale/* | \
	go/internal/reducer/rationale_*.go | go/internal/storage/cypher/canonical/node/rationale_edges*.go | \
	go/internal/storage/cypher/edge/writer/rationale_labels*.go | scripts/lib/ifa_rationale_live.sh | \
	scripts/lib/ifa_fault_injection_rationale_cells.sh | scripts/tests/test-ifa-fault-injection-rationale-cases.sh | \
	scripts/lib/ifa_family_registry/rows/*_rationale_edges.sh | scripts/lib/ifa_family_registry_pins/rationale_edges.sh)
		printf 'rationale_edges\n' ;;
	testdata/cassettes/deployableunit/* | go/tools/internal/ifa/testdata/deployableunit/* | \
	go/tools/internal/ifa/deployable_unit_family_*.go | go/tools/internal/ifa/familyodu/deployable_unit_family_odu*.go | \
	go/internal/reducer/deployable_unit*.go | go/internal/storage/cypher/canonical_deployable_unit_edges*.go | \
	scripts/lib/ifa_deployable_unit_live*.sh | scripts/lib/ifa_fault_injection_deployable_unit_*.sh | \
	scripts/tests/test-ifa-fault-injection-deployable-unit-*.sh | \
	scripts/lib/ifa_family_registry/rows/*_deployable_unit_edges.sh | scripts/lib/ifa_family_registry_pins/deployable_unit_edges.sh)
		printf 'deployable_unit_edges\n' ;;
	testdata/cassettes/codeowners/* | go/tools/internal/ifa/testdata/codeowners/* | \
	go/internal/reducer/code/owners/* | \
	go/internal/storage/cypher/*codeowners*.go | \
	scripts/lib/ifa_codeowners_live.sh | scripts/lib/ifa_fault_injection_codeowners_cells.sh | \
	scripts/tests/test-ifa-fault-injection-codeowners-cases.sh | \
	scripts/lib/ifa_family_registry/rows/*_codeowners_ownership_edges.sh | scripts/lib/ifa_family_registry_pins/codeowners_ownership_edges.sh)
		printf 'codeowners_ownership_edges\n' ;;
	testdata/cassettes/repodependency/* | go/tools/internal/ifa/testdata/repodependency/* | \
	go/internal/storage/cypher/edge/materialized/repo_dependency*.go | scripts/lib/ifa_repo_dependency_live.sh | \
	scripts/lib/ifa_fault_injection_repo_dependency_cells.sh | scripts/tests/test-ifa-fault-injection-repo-dependency-*.sh | \
	scripts/lib/ifa_family_registry/rows/*_repo_dependency.sh | scripts/lib/ifa_family_registry_pins/repo_dependency.sh)
		printf 'repo_dependency\n' ;;
	go/internal/reducer/repo_dependency_*.go)
		printf 'repo_dependency workload_dependency\n' ;;
	go/internal/reducer/workload/cross/repo/*)
		printf 'deployable_unit_edges repo_dependency workload_dependency\n' ;;
	testdata/cassettes/submodulepin/* | go/tools/internal/ifa/testdata/submodulepin/* | \
	go/internal/reducer/submodule_pin*.go | \
	go/internal/storage/cypher/*submodule*.go | \
	scripts/lib/ifa_submodule_pin_live.sh | scripts/lib/ifa_fault_injection_submodule_pin_cells.sh | \
	scripts/tests/test-ifa-fault-injection-submodule-pin-cases.sh | \
	scripts/lib/ifa_family_registry/rows/*_submodule_pin_edges.sh | scripts/lib/ifa_family_registry_pins/submodule_pin_edges.sh)
		printf 'submodule_pin_edges\n' ;;
	testdata/cassettes/inheritance/* | go/tools/internal/ifa/testdata/inheritance/* | \
	go/internal/reducer/code/inheritance/* | go/internal/storage/cypher/canonical/inheritance/* | \
	go/internal/storage/cypher/canonical_inheritance_*.go | go/internal/storage/cypher/edge/writer/inheritance_*.go | \
	scripts/lib/ifa_inheritance_live.sh | scripts/lib/ifa_fault_injection_inheritance_cells.sh | \
	scripts/lib/ifa_family_registry/rows/*_inheritance_edges.sh | scripts/lib/ifa_family_registry_pins/inheritance_edges.sh)
		printf 'inheritance_edges\n' ;;
	testdata/cassettes/shellexec/* | go/tools/internal/ifa/testdata/shellexec/* | \
	go/internal/reducer/code/shell/* | go/internal/storage/cypher/edge/writer/shell_exec*.go | \
	scripts/lib/ifa_shell_exec_live.sh | scripts/lib/ifa_fault_injection_shell_exec_cells.sh | \
	scripts/lib/ifa_family_registry/rows/*_shell_exec.sh | scripts/lib/ifa_family_registry_pins/shell_exec.sh)
		printf 'shell_exec\n' ;;
	testdata/cassettes/workloaddependency/* | go/tools/internal/ifa/testdata/workloaddependency/* | \
	go/internal/projector/runtime/workload_dependency_cassette_admission_test.go | \
	go/internal/reducer/workload_dependency_*.go | go/internal/reducer/workload_materialization_*.go | \
	go/internal/reducer/workload_materializer*.go | scripts/lib/ifa_workload_dependency_live.sh | \
	scripts/lib/ifa_fault_injection_workload_dependency_cells.sh | scripts/tests/test-ifa-fault-injection-workload-dependency-cases.sh | \
	scripts/lib/ifa_family_registry/rows/*_workload_dependency.sh | scripts/lib/ifa_family_registry_pins/workload_dependency.sh)
		printf 'workload_dependency\n' ;;
	testdata/cassettes/symbolruntime/* | go/tools/internal/ifa/testdata/handlesroute/* | \
	go/tools/internal/ifa/testdata/runsin/* | go/tools/internal/ifa/testdata/invokescloudaction/* | \
	go/tools/internal/ifa/symbol_runtime_family_odu*.go | go/tools/internal/ifa/familyodu/symbol_runtime_family_odu*.go | \
	go/internal/storage/cypher/canonical/node/handles_route_edges*.go | go/internal/storage/cypher/canonical_runs_in_edges*.go | \
	go/internal/storage/cypher/canonical_invokes_cloud_action_edges*.go | scripts/lib/ifa_symbol_runtime_live.sh | \
	scripts/lib/ifa_fault_injection_symbol_runtime_cells.sh | scripts/lib/ifa_family_registry/rows/*_handles_route.sh | \
	scripts/lib/ifa_family_registry_pins/handles_route.sh | scripts/lib/ifa_family_registry/rows/*_runs_in.sh | \
	scripts/lib/ifa_family_registry_pins/runs_in.sh | scripts/lib/ifa_family_registry/rows/*_invokes_cloud_action.sh | \
	scripts/lib/ifa_family_registry_pins/invokes_cloud_action.sh)
		printf 'symbol_runtime\n' ;;
	testdata/cassettes/kubernetesnamespaceenvironment/* | go/tools/internal/ifa/testdata/kubernetesnamespaceenvironment/* | \
	go/tools/internal/ifa/kubernetes_namespace_environment_family_odu*.go | go/tools/internal/ifa/familyodu/kubernetes_namespace_environment_family_odu*.go | \
	go/internal/reducer/kubernetes_namespace_*.go | go/internal/storage/cypher/kubernetes/namespace*.go | \
	scripts/lib/ifa_fault_injection_kubernetes_namespace_environment_cells.sh | scripts/tests/test-ifa-fault-injection-kubernetes-namespace-environment-cases.sh | \
	scripts/lib/ifa_family_registry/rows/*_kubernetes_namespace_environment.sh | scripts/lib/ifa_family_registry_pins/kubernetes_namespace_environment.sh)
		printf 'kubernetes_namespace_environment\n' ;;
	testdata/cassettes/iaminstanceprofilerole/* | go/tools/internal/ifa/testdata/iaminstanceprofilerole/* | \
	go/tools/internal/ifa/iam_instance_profile_role_family_odu*.go | go/tools/internal/ifa/familyodu/iam_instance_profile_role_family_odu*.go | \
	go/internal/reducer/aws/iam/instance/profile/* | go/internal/storage/cypher/cloud/aws/iam/instance_profile_role_edge_writer*.go | \
	scripts/lib/ifa_fault_injection_iam_instance_profile_role_cells.sh | scripts/tests/test-ifa-fault-injection-iam-instance-profile-role-cases.sh | \
	scripts/lib/ifa_family_registry/rows/*_iam_instance_profile_role.sh | scripts/lib/ifa_family_registry_pins/iam_instance_profile_role.sh)
		printf 'iam_instance_profile_role\n' ;;
	testdata/cassettes/iamcanassume/* | go/tools/internal/ifa/testdata/iamcanassume/* | \
	go/tools/internal/ifa/familyodu/iam_can_assume_family_odu*.go | go/internal/reducer/aws/iam/permissions/iam_can_assume*.go | \
	go/internal/storage/cypher/cloud/aws/iam/can_assume_edge_writer*.go | scripts/lib/ifa_fault_injection_iam_can_assume_cells.sh | \
	scripts/tests/test-ifa-fault-injection-iam-can-assume-cases.sh | scripts/lib/ifa_family_registry/rows/*_iam_can_assume.sh | \
	scripts/lib/ifa_family_registry_pins/iam_can_assume.sh)
		printf 'iam_can_assume\n' ;;
	testdata/cassettes/iamcanperform/* | go/tools/internal/ifa/testdata/iamcanperform/* | \
	go/tools/internal/ifa/familyodu/iam_can_perform_family_odu*.go | go/internal/reducer/aws/iam/permissions/iam_can_perform*.go | \
	go/internal/storage/cypher/cloud/aws/iam/can_perform_edge_writer*.go | scripts/lib/ifa_fault_injection_iam_can_perform_cells.sh | \
	scripts/tests/test-ifa-fault-injection-iam-can-perform-cases.sh | scripts/lib/ifa_family_registry/rows/*_iam_can_perform.sh | \
	scripts/lib/ifa_family_registry_pins/iam_can_perform.sh)
		printf 'iam_can_perform\n' ;;
	go/internal/reducer/aws/iam/permissions/*)
		printf 'iam_can_assume iam_can_perform\n' ;;
	testdata/cassettes/ec2usesprofile/* | go/tools/internal/ifa/testdata/ec2usesprofile/* | \
	go/tools/internal/ifa/familyodu/ec2_uses_profile_family_odu*.go | go/internal/reducer/aws/ec2/profile/* | \
	go/internal/reducer/ec2_profile_domains*.go | go/internal/storage/cypher/cloud/aws/ec2/uses_profile_edge_writer*.go | \
	scripts/lib/ifa_fault_injection_ec2_uses_profile_cells.sh | scripts/tests/test-ifa-fault-injection-ec2-uses-profile-cases.sh | \
	scripts/lib/ifa_family_registry/rows/*_ec2_uses_profile.sh | scripts/lib/ifa_family_registry_pins/ec2_uses_profile.sh)
		printf 'ec2_uses_profile\n' ;;
	testdata/cassettes/s3logsto/* | go/tools/internal/ifa/testdata/s3logsto/* | \
	go/tools/internal/ifa/familyodu/s3_logs_to_family_odu*.go | go/internal/reducer/aws/s3/logging/* | \
	go/internal/storage/cypher/cloud/aws/s3/logs_to_edge_writer*.go | scripts/lib/ifa_fault_injection_s3_logs_to_cells.sh | \
	scripts/tests/test-ifa-fault-injection-s3-logs-to-cases.sh | scripts/lib/ifa_family_registry/rows/*_s3_logs_to.sh | \
	scripts/lib/ifa_family_registry_pins/s3_logs_to.sh)
		printf 's3_logs_to\n' ;;
	testdata/cassettes/cloudresource/* | go/tools/internal/ifa/testdata/cloudresource/* | \
	go/tools/internal/ifa/familyodu/cloud_resource_family_odu*.go | go/internal/reducer/aws_relationship_*.go | \
	go/internal/reducer/azure_relationship_*.go | go/internal/storage/cypher/cloud/resource/edge_writer*.go | \
	go/internal/storage/cypher/cloud/gcp/relationship/gcp_cloud_resource_edge_writer*.go | \
	go/internal/storage/cypher/cloud/azure/relationship/azure_cloud_resource_edge_writer*.go | \
	scripts/lib/ifa_direct_family_live_cloud_resource.sh | scripts/lib/ifa_fault_injection_cloud_resource_cells.sh | \
	scripts/lib/ifa_family_registry/rows/*_cloud_resource.sh | scripts/lib/ifa_family_registry_pins/cloud_resource.sh)
		printf 'cloud_resource\n' ;;
	testdata/cassettes/iamescalation/* | go/tools/internal/ifa/testdata/iamescalation/* | \
	go/tools/internal/ifa/familyodu/iam_escalation_family_odu*.go | go/internal/reducer/aws/iam/escalation/* | \
	go/internal/storage/cypher/cloud/aws/iam/escalation_edge_writer*.go | scripts/lib/ifa_fault_injection_iam_escalation_cells.sh | \
	scripts/tests/test-ifa-fault-injection-iam-escalation-cases.sh | scripts/lib/ifa_family_registry/rows/*_iam_escalation.sh | \
	scripts/lib/ifa_family_registry_pins/iam_escalation.sh)
		printf 'iam_escalation\n' ;;
	testdata/cassettes/authenticatesvaultrole/* | go/tools/internal/ifa/testdata/authenticatesvaultrole/* | \
	go/tools/internal/ifa/familyodu/authenticates_vault_role_family_odu*.go | scripts/lib/ifa_fault_injection_authenticates_vault_role_*.sh | \
	scripts/tests/test-ifa-fault-injection-authenticates-vault-role-cases.sh | scripts/lib/ifa_family_registry/rows/*_authenticates_vault_role.sh | \
	scripts/lib/ifa_family_registry_pins/authenticates_vault_role.sh)
		printf 'authenticates_vault_role\n' ;;
	testdata/cassettes/usesvaultpolicy/* | go/tools/internal/ifa/testdata/usesvaultpolicy/* | \
	go/tools/internal/ifa/familyodu/uses_vault_policy_family_odu*.go | scripts/lib/ifa_fault_injection_uses_vault_policy_*.sh | \
	scripts/tests/test-ifa-fault-injection-uses-vault-policy-cases.sh | scripts/lib/ifa_family_registry/rows/*_uses_vault_policy.sh | \
	scripts/lib/ifa_family_registry_pins/uses_vault_policy.sh)
		printf 'uses_vault_policy\n' ;;
	testdata/cassettes/grantssecretread/* | go/tools/internal/ifa/testdata/grantssecretread/* | \
	go/tools/internal/ifa/familyodu/grants_secret_read_family_odu*.go | scripts/lib/ifa_fault_injection_grants_secret_read_*.sh | \
	scripts/tests/test-ifa-fault-injection-grants-secret-read-cases.sh | scripts/lib/ifa_family_registry/rows/*_grants_secret_read.sh | \
	scripts/lib/ifa_family_registry_pins/grants_secret_read.sh)
		printf 'grants_secret_read\n' ;;
	testdata/cassettes/assumesiamrole/* | go/tools/internal/ifa/testdata/assumesiamrole/* | \
	go/tools/internal/ifa/familyodu/assumes_iam_role_family_odu*.go | scripts/lib/ifa_fault_injection_assumes_iam_role_*.sh | \
	scripts/tests/test-ifa-fault-injection-assumes-iam-role-cases.sh | scripts/lib/ifa_family_registry/rows/*_assumes_iam_role.sh | \
	scripts/lib/ifa_family_registry_pins/assumes_iam_role.sh)
		printf 'assumes_iam_role\n' ;;
	testdata/cassettes/usesserviceaccount/* | go/tools/internal/ifa/testdata/usesserviceaccount/* | \
	go/tools/internal/ifa/familyodu/uses_service_account_family_odu*.go | scripts/lib/ifa_fault_injection_uses_service_account_*.sh | \
	scripts/tests/test-ifa-fault-injection-uses-service-account-cases.sh | scripts/lib/ifa_family_registry/rows/*_uses_service_account.sh | \
	scripts/lib/ifa_family_registry_pins/uses_service_account.sh)
		printf 'uses_service_account\n' ;;
	go/internal/reducer/security/secret/access/* | go/internal/storage/cypher/cloud/aws/iam/secrets_graph_writer*.go | go/internal/storage/cypher/cloud/aws/iam/secrets_graph_cypher*.go | \
	scripts/lib/ifa_vault_family_live.sh)
		printf 'authenticates_vault_role uses_vault_policy grants_secret_read assumes_iam_role uses_service_account\n' ;;
	testdata/cassettes/builtfrom/* | go/tools/internal/ifa/testdata/builtfrom/* | \
	go/tools/internal/ifa/familyodu/built_from_family_odu*.go | scripts/lib/ifa_direct_family_live_built_from.sh | \
	scripts/lib/ifa_fault_injection_built_from_cells.sh | scripts/tests/test-ifa-fault-injection-built-from-cases.sh | \
	scripts/lib/ifa_family_registry/rows/*_built_from.sh | scripts/lib/ifa_family_registry_pins/built_from.sh)
		printf 'built_from\n' ;;
	testdata/cassettes/derivedfrom/* | go/tools/internal/ifa/testdata/derivedfrom/* | \
	go/tools/internal/ifa/familyodu/derived_from_family_odu*.go | go/internal/storage/cypher/edge/writer/provenance/derived_from*.go | \
	scripts/lib/ifa_direct_family_live_derived_from.sh | scripts/lib/ifa_fault_injection_derived_from_cells.sh | \
	scripts/tests/test-ifa-fault-injection-derived-from-cases.sh | scripts/lib/ifa_family_registry/rows/*_derived_from.sh | \
	scripts/lib/ifa_family_registry_pins/derived_from.sh)
		printf 'derived_from\n' ;;
	go/internal/reducer/container/image/identity/*)
		printf 'built_from derived_from\n' ;;
	go/internal/storage/cypher/edge/writer/provenance/writer*.go)
		printf 'built_from publishes\n' ;;
	testdata/cassettes/cloudresourcecontainerimage/* | go/tools/internal/ifa/testdata/cloudresourcecontainerimage/* | \
	go/tools/internal/ifa/familyodu/cloud_resource_container_image_family_odu*.go | go/internal/reducer/aws/cloud/aws_cloud_image_*.go | \
	go/internal/storage/cypher/cloud/aws/image/container_edge_writer*.go | scripts/lib/ifa_direct_family_live_cloud_resource_container_image.sh | \
	scripts/lib/ifa_fault_injection_cloud_resource_container_image_cells.sh | scripts/tests/test-ifa-fault-injection-cloud-resource-container-image-cases.sh | \
	scripts/lib/ifa_family_registry/rows/*_cloud_resource_container_image.sh | scripts/lib/ifa_family_registry_pins/cloud_resource_container_image.sh)
		printf 'cloud_resource_container_image\n' ;;
	testdata/cassettes/crossplanesatisfiedby/* | go/tools/internal/ifa/testdata/crossplanesatisfiedby/* | \
	go/tools/internal/ifa/familyodu/crossplane_satisfied_by_family_odu*.go | go/internal/reducer/kubernetes/crossplane/* | \
	go/internal/storage/cypher/canonical/crossplane/* | scripts/lib/ifa_direct_family_live_crossplane_satisfied_by.sh | \
	scripts/lib/ifa_fault_injection_crossplane_satisfied_by_cells.sh | scripts/tests/test-ifa-fault-injection-crossplane-satisfied-by-cases.sh | \
	scripts/lib/ifa_family_registry/rows/*_crossplane_satisfied_by.sh | scripts/lib/ifa_family_registry_pins/crossplane_satisfied_by.sh)
		printf 'crossplane_satisfied_by\n' ;;
	testdata/cassettes/codeinterproc/* | go/tools/internal/ifa/testdata/codeinterproc/* | \
	go/tools/internal/ifa/familyodu/code_interproc_evidence_family_odu*.go | go/internal/reducer/code/taint/interproc_*.go | \
	go/internal/storage/cypher/edge/writer/code/evidence/interproc*.go | scripts/lib/ifa_direct_family_live_code_interproc_evidence.sh | \
	scripts/lib/ifa_fault_injection_code_interproc_evidence_cells.sh | scripts/tests/test-ifa-fault-injection-code-interproc-evidence-cases.sh | \
	scripts/lib/ifa_family_registry/rows/*_code_interproc_evidence.sh | scripts/lib/ifa_family_registry_pins/code_interproc_evidence.sh)
		printf 'code_interproc_evidence\n' ;;
	testdata/cassettes/codetaint/* | go/tools/internal/ifa/testdata/codetaint/* | \
	go/tools/internal/ifa/familyodu/code_taint_evidence_family_odu*.go | go/internal/reducer/code/taint/evidence_*.go | \
	go/internal/storage/cypher/edge/writer/code/evidence/taint*.go | scripts/lib/ifa_direct_family_live_code_taint_evidence.sh | \
	scripts/lib/ifa_fault_injection_code_taint_evidence_cells.sh | scripts/tests/test-ifa-fault-injection-code-taint-evidence-cases.sh | \
	scripts/lib/ifa_family_registry/rows/*_code_taint_evidence.sh | scripts/lib/ifa_family_registry_pins/code_taint_evidence.sh)
		printf 'code_taint_evidence\n' ;;
	go/internal/reducer/code/taint/*)
		printf 'code_interproc_evidence code_taint_evidence\n' ;;
	testdata/cassettes/obscoverage/* | go/tools/internal/ifa/testdata/obscoverage/* | \
	go/tools/internal/ifa/familyodu/observability_coverage_family_odu*.go | go/internal/reducer/observability/coverage/* | \
	go/internal/storage/cypher/edge/writer/observability/coverage*.go | scripts/lib/ifa_direct_family_live_observability_coverage.sh | \
	scripts/lib/ifa_fault_injection_observability_coverage_cells.sh | scripts/tests/test-ifa-fault-injection-observability-coverage-cases.sh | \
	scripts/lib/ifa_family_registry/rows/*_observability_coverage.sh | scripts/lib/ifa_family_registry_pins/observability_coverage.sh)
		printf 'observability_coverage\n' ;;
	testdata/cassettes/incidentrouting/* | go/tools/internal/ifa/testdata/incidentroutingevidence/* | \
	go/tools/internal/ifa/familyodu/incident_routing_evidence_family_odu*.go | go/internal/reducer/incident/* | \
	go/internal/storage/cypher/edge/writer/incident/routing*.go | scripts/lib/ifa_direct_family_live_incident_routing_evidence.sh | \
	scripts/lib/ifa_fault_injection_incident_routing_evidence_cells.sh | scripts/tests/test-ifa-fault-injection-incident-routing-evidence-cases.sh | \
	scripts/lib/ifa_family_registry/rows/*_incident_routing_evidence.sh | scripts/lib/ifa_family_registry_pins/incident_routing_evidence.sh)
		printf 'incident_routing_evidence\n' ;;
	testdata/cassettes/publishes/* | go/tools/internal/ifa/testdata/publishes/* | \
	go/tools/internal/ifa/familyodu/publishes_family_odu*.go | go/internal/reducer/packages/correlation/* | \
	scripts/lib/ifa_direct_family_live_publishes.sh | scripts/lib/ifa_fault_injection_publishes_cells.sh | \
	scripts/tests/test-ifa-fault-injection-publishes-cases.sh | scripts/lib/ifa_family_registry/rows/*_publishes.sh | \
	scripts/lib/ifa_family_registry_pins/publishes.sh)
		printf 'publishes\n' ;;
	scripts/lib/ifa_fault_injection_security_group_sg_rule_cells.sh | scripts/tests/test-ifa-fault-injection-security-group-sg-rule-cases.sh | \
	scripts/lib/ifa_family_registry/rows/*_security_group_sg_rule.sh | scripts/lib/ifa_family_registry_pins/security_group_sg_rule.sh)
		printf 'security_group_sg_rule\n' ;;
	scripts/lib/ifa_fault_injection_security_group_rule_endpoint_cells.sh | scripts/tests/test-ifa-fault-injection-security-group-rule-endpoint-cases.sh | \
	scripts/lib/ifa_family_registry/rows/*_security_group_rule_endpoint.sh | scripts/lib/ifa_family_registry_pins/security_group_rule_endpoint.sh)
		printf 'security_group_rule_endpoint\n' ;;
	testdata/cassettes/securitygroup/* | go/tools/internal/ifa/testdata/securitygroup/* | \
	go/tools/internal/ifa/familyodu/security_group_reachability_family_odu*.go | go/internal/reducer/aws/security/group/* | \
	go/internal/storage/cypher/cloud/aws/security/group/security_reachability_edge_writer*.go | scripts/lib/ifa_direct_family_live_security_group_reachability.sh)
		printf 'security_group_sg_rule security_group_rule_endpoint\n' ;;
	testdata/cassettes/s3grant/* | go/tools/internal/ifa/testdata/s3grant/* | \
	go/tools/internal/ifa/familyodu/s3_external_principal_grant_family_odu*.go | go/internal/reducer/aws/s3/grant/* | \
	go/internal/reducer/s3_external_principal_grant_*.go | go/internal/storage/cypher/cloud/aws/s3/external_principal_grant_writer*.go | \
	scripts/lib/ifa_direct_family_live_s3_external_principal_grant.sh | scripts/lib/ifa_fault_injection_s3_external_principal_grant_cells.sh | \
	scripts/tests/test-ifa-fault-injection-s3-external-principal-grant-cases.sh | scripts/lib/ifa_family_registry/rows/*_s3_external_principal_grant.sh | \
	scripts/lib/ifa_family_registry_pins/s3_external_principal_grant.sh)
		printf 's3_external_principal_grant\n' ;;
	testdata/cassettes/semanticentitycontainment/* | go/tools/internal/ifa/testdata/semanticentitycontainment/* | \
	go/internal/reducer/code/semantic/* | scripts/lib/ifa_fault_injection_semantic_entity_containment_cells.sh | \
	scripts/tests/test-ifa-fault-injection-semantic-entity-containment-cases.sh | scripts/lib/ifa_family_registry/rows/*_semantic_entity_containment.sh | \
	scripts/lib/ifa_family_registry_pins/semantic_entity_containment.sh)
		printf 'semantic_entity_containment\n' ;;
	testdata/cassettes/kubernetescorrelation/* | go/tools/internal/ifa/testdata/kubernetescorrelation/* | \
	go/tools/internal/ifa/familyodu/kubernetes_correlation_family_odu*.go | go/internal/reducer/kubernetes/correlation/* | \
	go/internal/storage/cypher/edge/writer/kubernetes/correlation/writer*.go | scripts/lib/ifa_fault_injection_kubernetes_correlation_cells.sh | \
	scripts/tests/test-ifa-fault-injection-kubernetes-correlation-cases.sh | scripts/lib/ifa_family_registry/rows/*_kubernetes_correlation.sh | \
	scripts/lib/ifa_family_registry_pins/kubernetes_correlation.sh)
		printf 'kubernetes_correlation\n' ;;
	testdata/cassettes/workloadcloudrelationship/* | go/tools/internal/ifa/testdata/workloadcloudrelationship/* | \
	go/tools/internal/ifa/familyodu/workload_cloud_relationship_family_odu*.go | go/internal/reducer/workload_cloud_relationship*.go | \
	go/internal/reducer/workload/cloud/* | go/internal/storage/cypher/cloud/aws/relationship/workload_cloud_writer*.go | \
	scripts/lib/ifa_fault_injection_workload_cloud_relationship_cells.sh | scripts/tests/test-ifa-fault-injection-workload-cloud-relationship-cases.sh | \
	scripts/lib/ifa_family_registry/rows/*_workload_cloud_relationship.sh | scripts/lib/ifa_family_registry_pins/workload_cloud_relationship.sh)
		printf 'workload_cloud_relationship\n' ;;
	testdata/cassettes/runtimedeclaration/* | go/tools/internal/ifa/testdata/runtimedeclaration/* | \
	go/tools/internal/ifa/familyodu/runtime_declaration_family_odu*.go | go/internal/reducer/workload/runtime/declaration/* | \
	go/internal/storage/cypher/edge/writer/runtime/declaration/writer*.go | scripts/lib/ifa_direct_family_live_runtime_declaration.sh | \
	scripts/lib/ifa_fault_injection_runtime_declaration_cells.sh | scripts/tests/test-ifa-fault-injection-runtime-declaration-cases.sh | \
	scripts/lib/ifa_family_registry/rows/*_runtime_declaration.sh | scripts/lib/ifa_family_registry_pins/runtime_declaration.sh)
		printf 'runtime_declaration\n' ;;
	testdata/cassettes/advisorygroup/* | go/tools/internal/ifa/testdata/advisorygroup/* | \
	go/tools/internal/ifa/familyodu/advisory_group_family_odu*.go | go/internal/reducer/supplychain/advisory/group/* | \
	go/internal/storage/cypher/edge/writer/advisory/group*.go | scripts/lib/ifa_advisory_group_live.sh | \
	scripts/lib/ifa_fault_injection_advisory_group_cells.sh | scripts/tests/test-ifa-fault-injection-advisory-group-cases.sh | \
	scripts/lib/ifa_family_registry/rows/*_advisory_group.sh | scripts/lib/ifa_family_registry_pins/advisory_group.sh)
		printf 'advisory_group\n' ;;
	testdata/golden/ifa-impact-family-digest.txt | go/internal/reducer/supplychain/* | \
	scripts/lib/ifa_fault_injection_impact_cells.sh)
		printf 'supply_chain_impact\n' ;;
	*)
		printf 'FULL\n' ;;
	esac
}
