// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
)

// censusOwners maps a query package to the capabilities it serves and the
// tables it reads that no capability answers from. The census compares the
// package's SQL literals to the union of its capabilities' declarations plus
// the supporting tables, so a package cannot read an undeclared store by not
// having a probe.
var censusOwners = map[string]struct {
	capabilities []string
	supporting   map[string]string
}{
	".": {
		capabilities: []string{
			"code_divergence.findings",
			"code_quality.dead_code",
			"platform_impact.context_overview",
			"platform_impact.cloud_resource_list",
			"relationship_evidence.drilldown",
			"supply_chain.container_image_identities.list",
			"supply_chain.container_image_identities.aggregate",
			"supply_chain.impact_explanation.read",
			"supply_chain.impact_findings.list",
			"supply_chain.sbom_attestation_attachments.list",
			"supply_chain.sbom_attestation_attachments.aggregate",
			"supply_chain.security_alert_reconciliations.list",
			"supply_chain.security_alert_reconciliations.aggregate",
		},
		supporting: map[string]string{
			// Acceptance scoping CTE in deadCodeIncomingBoundQuery
			// (content_reader_dead_code_candidates.go): acceptance
			// contributes only (scope_id, source_run_id, generation_id)
			// pair keys to active_run; is_delta comes from
			// scope_generations and no acceptance column is projected.
			audit.ReadTablePrefix + "shared_projection_acceptance": "dead-code bound-gate scoping keys only; no projected column",
		},
	},
	"supply/chain/impact": {
		capabilities: []string{
			"supply_chain.impact_findings.list",
			"supply_chain.impact_findings.aggregate",
			"supply_chain.impact_explanation.read",
		},
		supporting: supportingImpactTables(),
	},
	"supply/chain/advisory": {
		capabilities: []string{"supply_chain.advisory_evidence.list", "supply_chain.advisory_catalog.list"},
	},
	"supply/chain/alerts": {
		capabilities: []string{
			"supply_chain.security_alert_reconciliations.list",
			"supply_chain.security_alert_reconciliations.aggregate",
		},
	},
	"supply/readmodel": {
		capabilities: []string{
			"supply_chain.sbom_components.list",
			"supply_chain.code_scanning_alerts.list",
			"supply_chain.secret_scanning_alerts.list",
			"platform_impact.context_overview",
		},
	},
	"observability/coverage": {
		capabilities: []string{
			"observability.coverage.correlations.list",
		},
	},
	"observability/assets": {
		capabilities: []string{
			"observability.dashboards.list",
			"observability.rules.list",
			"observability.signals.list",
		},
	},
	"cloud/dns": {
		capabilities: []string{
			"cloud_dns.records.list",
		},
	},
	"security/progress": {
		capabilities: []string{
			"security.remediation.progress",
		},
	},
	"codetopicparallel": {
		capabilities: []string{
			"code_search.topic_investigation",
		},
	},
	"support": {
		capabilities: []string{"platform_impact.context_overview"},
	},
	"cicd": {
		capabilities: []string{
			"ci_cd.run_correlations.list",
			"ci_cd.run_correlations.aggregate",
			"ci_cd.runs.list",
			"ci_cd.deployments.list",
		},
	},
	"workitem": {
		capabilities: []string{
			"work_item.evidence.list",
			"work_items.list",
			"work_items.detail",
		},
	},
	"search/unscoped": {
		capabilities: []string{"code_search.content_search"},
	},
	"semanticsearch": {
		capabilities: []string{"semantic_search.curated_retrieval"},
	},
	"secrets": {
		capabilities: []string{
			"secrets_iam.identity_trust_chains.list",
			"secrets_iam.privilege_posture_observations.list",
			"secrets_iam.secret_access_paths.list",
			"secrets_iam.posture_gaps.list",
			"secrets_iam.posture_summary.read",
			"vault.inventory.list",
		},
	},
	"package/registry": {
		capabilities: []string{
			"package_registry.packages.list",
			"package_registry.versions.list",
			"package_registry.dependencies.list",
			"package_registry.correlations.list",
			"package_registry.dependency_chains.list",
			"package_registry.packages.aggregate",
		},
	},
	"service": {
		capabilities: []string{"service_catalog.correlations.list"},
	},
	"impact/deployment": {
		capabilities: []string{
			"platform_impact.deployment_chain",
			"platform_impact.deployment_config_influence",
		},
	},
	"codemodel": {
		capabilities: []string{
			"code_flow.taint_path",
			"code_flow.reaching_def",
			"code_flow.cfg_summary",
			"code_flow.pdg_summary",
			"graph_query.read_only_cypher",
		},
	},
	"iac": {
		capabilities: []string{
			"iac_quality.dead_iac",
			"iac_management.find_unmanaged_resources",
			"iac_management.get_status",
			"iac_management.explain_status",
			"iac_management.propose_terraform_import_plan",
			"aws_runtime_drift.findings.list",
			"iac_inventory.resources.list",
		},
	},
	"kubernetes": {
		capabilities: []string{
			"kubernetes.correlations.list",
			"kubernetes.resources.list",
			"kubernetes.resources.summary",
			"kubernetes.topology.get",
		},
		supporting: map[string]string{
			// Owner-ledger liveness join in PostgresRuntimeWorkloadStore
			// (runtime_workload_store.go): the supply-chain runtime admission
			// gate re-reads each candidate owner's winning-row source fact to
			// prove it is live in an active generation and visible to the
			// caller. A supply handler probe wires this store, but the
			// recorder yields no impact candidates, so it is wired yet
			// unexercised today; the ledger is supporting, not declared.
			audit.ReadTablePrefix + "graph_node_owner": "supply-chain runtime admission liveness join; wired but unexercised by probes today",
		},
	},
	"incident": {
		capabilities: []string{
			"incident.list",
			"incident.pagerduty.services.list",
			"incident.pagerduty.escalation_policies.list",
			"incident.pagerduty.oncall.read",
		},
	},
	"incident/store": {
		capabilities: []string{
			"incident.context.read",
		},
	},
	"incident/sql": {
		capabilities: []string{
			"incident.context.read",
		},
	},
	"admin/store": {
		capabilities: []string{
			"operator.dead_letters.list",
			"operator.reducer_input_invalid_facts.list",
			"operator.changed_since_poisoned_links.list",
			"operator.work_items.list",
			"operator.replay_events.list",
			"operator.repository_catalog.lookup",
		},
		supporting: map[string]string{
			// Candidate selection inside the ReopenCompletedWork mutation
			// (reopen.go): the picked intent ids are the UPDATE...RETURNING
			// outcome of that same mutation, so the intents table is the
			// mutation's own target, not a declared read.
			audit.ReadTablePrefix + "shared_projection_intents": "ReopenCompletedWork mutation candidate selection; returned ids are the UPDATE...RETURNING outcome",
			// Acceptance join in the same candidate selection: acceptance
			// contributes only join keys and ORDER BY recency, and no
			// projected column reaches the response.
			audit.ReadTablePrefix + "shared_projection_acceptance": "ReopenCompletedWork candidate join keys and ordering only; no projected column",
		},
	},
	"codequery/deadcode": {
		capabilities: []string{
			"code_quality.dead_code",
		},
		supporting: map[string]string{
			// Intent existence probe inside the consumer-coverage WHERE CASE
			// (cross_repo_consumer_coverage_sql.go): a scalar LIMIT 1 probe
			// over the scope's active-generation code_calls or
			// inheritance_edges intents, reached only for a scope whose
			// watermark is already missing, truncated, or older-epoch, that
			// decides whether that watermark gap counts. No probe reaches it
			// live: with an empty recorder the candidate scan yields no
			// candidates, so the coverage check never runs.
			audit.ReadTablePrefix + "shared_projection_intents": "consumer-coverage intent existence probe; gates whether a watermark gap counts, unreached by probes",
			// Acceptance scoping join for the same intent probe: acceptance
			// keys the intents to the scope's active generation and
			// repository (acceptance_unit_id = source_key) and contributes
			// only that scoping, never a projected column. Same gating and
			// same unreached reason as the intents probe.
			audit.ReadTablePrefix + "shared_projection_acceptance": "consumer-coverage intent probe scoping join only; unreached by probes",
			// Reducer-work existence probe OR'd with the intent probe in the
			// same WHERE CASE: a scalar LIMIT 1 probe for outstanding
			// code_call or inheritance materialization work that keeps a
			// watermark-gated scope a gap. Same gating and same unreached
			// reason as the intents probe.
			audit.ReadTablePrefix + "fact_work_items": "consumer-coverage reducer-work existence probe; gates whether a watermark gap counts, unreached by probes",
		},
	},
}

func supportingImpactTables() map[string]string {
	const authority = "protected source-vector authority join in the closed derived branch; no probe reaches it live (finding authority opens with #9468)"
	out := map[string]string{}
	for _, table := range []string{
		"eshu_security.role_policy_state", "tenant_scope_grants", "tenants", "workspaces",
		"scanner_advisory_generation_facts", "scanner_advisory_generation_receipts", "scanner_advisory_private_bindings",
		"scanner_advisory_producer_grants", "scanner_advisory_public_activations", "scanner_advisory_public_generations",
		"scanner_advisory_public_registrations", "scanner_authority_epochs", "scanner_image_result_publications",
		"scanner_image_result_reuse_receipts", "scanner_image_scan_fact_associations", "scanner_image_scan_results",
		"scanner_image_target_attempts", "scanner_image_target_sources",
		"scanner_running_image_active_scopes", "scanner_running_image_generations", "scanner_running_image_observations",
		"scanner_running_image_producer_grants", "scanner_static_impact_finding_authority_revisions",
		"scanner_static_impact_public_advisory_evidence",
	} {
		out[audit.ReadTablePrefix+table] = authority
	}
	return out
}
