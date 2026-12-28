// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package telemetry

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestMetricDimensionKeys(t *testing.T) {
	t.Parallel()

	want := []string{
		"scope_kind",
		"source",
		"source_class",
		"language",
		"source_system",
		"collector_kind",
		"analyzer",
		"target_kind",
		"limit_kind",
		"collector_instance_id",
		"claim_priority",
		"claim_mode",
		"constraint",
		"fairness_key",
		"domain",
		"pacing_signal",
		"execution_mode",
		"partition_key",
		"partition_id",
		"runner",
		"lookup_result",
		"error_type",
		"repo_size_tier",
		"skip_reason",
		"node_type",
		"edge_type",
		"write_phase",
		"outcome",
		"statement",
		"advisory_type",
		"guardrail",
		"policy_id",
		"evidence_class",
		"backend_kind",
		"confidence",
		"risk_type",
		"severity",
		"result",
		"reason",
		"kind",
		"action",
		"mcp_method",
		"auth_path",
		"provider",
		"provider_kind",
		"provider_profile_class",
		"event_kind",
		"decision",
		"status",
		"operation",
		"scope_class",
		"pattern_class",
		"gate",
		"status_class",
		"route",
		"failure_class",
		"attempt",
		"origin",
		"fact_kind",
		"resource_scope",
		"document_type",
		"service",
		"error_class",
		"account",
		"region",
		"media_family",
		"artifact_family",
		"safe_locator_hash",
		"warning_kind",
		"pack",
		"rule",
		"drift_kind",
		"resource_type",
		"relationship_type",
		"join_mode",
		"family",
		"coverage_signal",
		"resolution_mode",
		"endpoint_kind",
		"principal_kind",
		"budget_state",
		"budget_reason",
		"node_label",
		"age_bucket",
		"ecosystem",
		"cloudformation_section",
		"read",
		"caller",
		"gauge",
		"property",
		"link_kind",
		"phase",
		"writer",
		"state",
		"selector_kind",
		"classification",
		"model_key",
		"resolved_by",
		"table",
		"metadata_path",
		"coverage_state",
		"snapshot",
		"batch_class",
		"trigger_kind",
		"source_file_kind",
		"bootstrap_phase",
		"stage",
		"source_tool",
		"field_class",
		"page_count",
		"edge_kind",
		"transport",
		"host",
		"scope",
		"block",
		"direction",
		"class",
		"site",
		"wake_site",
		"search_path",
		"trigger",
		"quota_kind",
		"branch",
		"path",
		"transition",
		"worker",
		"mode",
		"pass_reason",
		"repend_cause",
		"changed",
		"change_class",
		"fanout_site",
		"hold_state",
		"invariant",
		"loop",
	}

	got := MetricDimensionKeys()
	if !slices.Equal(got, want) {
		t.Fatalf("MetricDimensionKeys() = %v, want %v", got, want)
	}

	got[0] = "mutated"
	if slices.Equal(MetricDimensionKeys(), got) {
		t.Fatalf("MetricDimensionKeys() returned shared storage")
	}
}

func TestSpanNames(t *testing.T) {
	t.Parallel()

	want := []string{
		"collector.observe",
		"collector.stream",
		"scope.assign",
		"fact.emit",
		"projector.run",
		"reducer_intent.enqueue",
		"reducer.run",
		"reducer.batch_claim",
		"semantic_extraction.queue.apply",
		"semantic_extraction.queue.claim",
		"semantic_extraction.queue.complete",
		"reducer.eshu_search_index_write",
		"reducer.drift_evidence_load",
		"reducer.aws_runtime_drift_evidence_load",
		"reducer.code_drifted_evidence_load",
		"reducer.multi_cloud_runtime_drift_evidence_load",
		"reducer.aws_relationship_materialization",
		"reducer.aws_cloud_image_materialization",
		"reducer.cloud_resource_ownership_correlation",
		"reducer.terraform_state_cloud_materialization",
		"reducer.dns_record_materialization",
		"reducer.cloudflare_resource_materialization",
		"reducer.cloud_security_finding_materialization",
		"reducer.gcp_relationship_materialization",
		"reducer.azure_relationship_materialization",
		"reducer.observability_coverage_materialization",
		"reducer.security_group_reachability_materialization",
		"reducer.iam_can_assume_materialization",
		"reducer.s3_logs_to_materialization",
		"reducer.s3_external_principal_grant_materialization",
		"reducer.rds_posture_materialization",
		"reducer.ec2_instance_identity_materialization",
		"reducer.ec2_uses_profile_materialization",
		"reducer.iam_instance_profile_role_materialization",
		"reducer.ec2_internet_exposure_materialization",
		"reducer.ec2_block_device_kms_posture_materialization",
		"reducer.s3_internet_exposure_materialization",
		"reducer.iam_escalation_materialization",
		"reducer.iam_can_perform_materialization",
		"reducer.secrets_iam_graph_projection",
		"reducer.secrets_iam_trust_chain",
		"canonical.write",
		"canonical.projection",
		"canonical.retract",
		"ingestion.evidence_discovery",
		"iac_reachability.materialize",
		"reducer.sql_relationship_materialization",
		"reducer.inheritance_materialization",
		"reducer.cross_repo_resolution",
		"reducer.code_import_repo_edge",
		"shared_acceptance.lookup",
		"shared_acceptance.upsert",
		"query.relationship_evidence",
		"query.admission_decisions",
		"query.evidence_citation_packet",
		"query.documentation_findings",
		"query.documentation_facts",
		"query.documentation_evidence_packet",
		"query.documentation_packet_freshness",
		"query.semantic_evidence",
		"query.semantic_search",
		"query.semantic_search.persisted_index",
		"query.semantic_search.vector_ready",
		"query.hybrid_rerank",
		"query.documentation_aggregate",
		"query.dead_iac",
		"query.iac_unmanaged_resources",
		"query.iac_management_status",
		"query.iac_management_explanation",
		"query.iac_terraform_import_plan",
		"query.aws_runtime_drift_findings",
		"query.terraform_config_state_drift_findings",
		"query.replatforming_selectors",
		"query.replatforming_posture",
		"query.replatforming_rogue_resources",
		"query.replatforming_plan",
		"query.iac_resources",
		"query.infra_resource_search",
		"query.infra_relationships",
		"query.infra_resource_aggregate",
		"query.ecosystem_dependency_graph",
		"query.cloud_resource_list",
		"query.cloud_inventory_readback",
		"query.ssm_host_inventory_readback",
		"query.ssm_host_inventory_summary",
		"query.cloud_dns_records",
		"query.cloud_runtime_drift_findings",
		"query.code_topic_investigation",
		"query.code_topic_partition",
		"query.hardcoded_secret_investigation",
		"query.dead_code_investigation",
		"query.call_graph_metrics",
		"query.graph_summary_packet",
		"query.graph_entity_inventory",
		"query.change_surface_investigation",
		"query.resource_investigation",
		"query.package_registry_packages",
		"query.package_registry_versions",
		"query.package_registry_dependencies",
		"query.package_registry_correlations",
		"query.package_registry_dependency_chains",
		"query.package_registry_aggregate",
		"query.ci_cd_run_correlations",
		"query.service_catalog_correlations",
		"query.kubernetes_correlations",
		"query.observability_coverage_correlations",
		"query.secrets_iam_identity_trust_chains",
		"query.secrets_iam_privilege_posture_observations",
		"query.secrets_iam_secret_access_paths",
		"query.secrets_iam_posture_gaps",
		"query.secrets_iam_posture_summary",
		"query.container_image_identities",
		"query.supply_chain_security_alerts",
		"query.sbom_attestation_attachments",
		"query.advisory_evidence",
		"query.incident_context",
		"query.work_item_evidence",
		"query.freshness_generation_lifecycle",
		"query.freshness_changed_since",
		"query.freshness_service_changed_since",
		"query.advisory_catalog",
		"vulnerability_intelligence.observe",
		"vulnerability_intelligence.fetch",
		"vulnerability_intelligence.plan",
		"security_alert.observe",
		"security_alert.fetch",
		"pagerduty.observe",
		"pagerduty.fetch",
		"jira.observe",
		"jira.fetch",
		"grafana.observe",
		"grafana.fetch",
		"prometheus_mimir.observe",
		"prometheus_mimir.fetch",
		"loki.observe",
		"loki.fetch",
		"tempo.observe",
		"tempo.fetch",
		"query.supply_chain_impact_findings",
		"query.vulnerability_suppression_mutation",
		"query.supply_chain_impact_explanation",
		"query.supply_chain_impact_aggregate",
		"query.security_alert_reconciliation_aggregate",
		"query.container_image_identity_aggregate",
		"query.sbom_attestation_attachment_aggregate",
		"query.ci_cd_run_correlation_aggregate",
		"query.dependencies",
		"query.manifest_dependencies",
		"query.codeowners_ownership",
		"query.language_query",
		"query.ownership_resolve",
		"query.runtime_declarations",
		"query.terraform.providers",
		"query.terraform.modules",
		"query.deployment_config",
		"query.container_image_tag_history",
		"query.repository_deployed_infrastructure",
		"query.repository_working_context",
		"query.toxic_combinations",
		"query.security_findings",
		"query.security_findings_summary",
		"query.security_findings_coverage",
		"query.security_cve_correlation",
		"query.security_posture",
		"query.security_remediation_top_actions",
		"query.security_remediation_resources",
		"query.security_groups",
		"query.security_edge_cloudflare",
		"query.security_compute_posture_list",
		"query.security_compute_posture_summary",
		"query.security_remediation_progress",
		"query.security_trusted_advisor_checks",
		"query.security_trusted_advisor_summary",
		"query.security_trusted_advisor_resources",
		"query.host_blast_radius",
		"scanner_worker.claim.process",
		"scanner_worker.analyze",
		"scanner_worker.fact.emit_batch",
		"tfstate.collector.claim.process",
		"tfstate.discovery.resolve",
		"tfstate.source.open",
		"tfstate.parser.stream",
		"tfstate.fact.emit_batch",
		"tfstate.coordinator.complete",
		"webhook.handle",
		"webhook.store",
		"oci_registry.scan",
		"oci_registry.api_call",
		"kubernetes_live.snapshot",
		"kubernetes_live.api_call",
		"vault_live.snapshot",
		"ci_cd_run.observe",
		"ci_cd_run.fetch",
		"aws.collector.claim.process",
		"aws.credentials.assume_role",
		"aws.service.scan",
		"aws.service.pagination.page",
		"postgres.exec",
		"postgres.query",
		"neo4j.execute",
		"reducer.infra_inventory_reconcile",
		"reducer.changed_since_link",
		"reducer.activation_obligation_settle",
		"reducer.producer_activation_settle",
		"reducer.status_summary.pass",
		"generation_retention.expired_report",
		"generation_retention.relationship_sweep",
		"generation_retention.container_image_support_sweep",
		"bootstrap.collector_cycle",
		"collector.claimed_run",
		"collector.snapshot_stage",
		"config_artifacts.derive",
		"mcp.router.find",
		"mcp.router.call",
		"owned_package_targets.read",
		"ocr.extract",
		"ocr.recognize",
		"stored_advisory_names.read",
		"owned_package_targets.resolve",
		"supply_chain_impact.winners_resweep",
		"ingestion.commit.claim_fence",
		"workflow.work_items.stats_analyze",
		"collector_instance_projection.repair",
		"reducer.advisory_catalog_rollup",
		"query.kubernetes_resources",
		"query.kubernetes_resource_summary",
		"query.kubernetes_topology",
		"query.observability.dashboards.list",
		"query.observability.rules.list",
		"query.observability.signals.list",
		"query.incident_list",
		"query.pagerduty_services",
		"query.pagerduty_escalation_policies",
		"query.pagerduty_oncall",
		"collector.aws_carry_forward",
		"query.read_cache",
		"content_search_index.finalize",
	}

	got := SpanNames()
	if !slices.Equal(got, want) {
		t.Fatalf("SpanNames() = %v, want %v", got, want)
	}
}

func TestLogKeys(t *testing.T) {
	t.Parallel()

	want := []string{
		"scope_id",
		"scope_kind",
		"source_system",
		"generation_id",
		"fairness_key",
		"collector_kind",
		"domain",
		"partition_key",
		"request_id",
		"failure_class",
		"refresh_skipped",
		"pipeline_phase",
		"acceptance.scope_id",
		"acceptance.unit_id",
		"acceptance.source_run_id",
		"acceptance.generation_id",
		"acceptance.stale_count",
		"resource.fingerprint",
		"resource.identity_kind",
		"resource.type",
		"depth",
		"prior_config_addresses",
		"state_only_addresses",
		"addresses_promoted_to_removed_from_config",
		"multi_element.prefix",
		"multi_element.count",
		"multi_element.source",
		"resource_type",
		"attribute_key",
		"path",
		"error",
		"group_call_id",
		"attempt",
		"statement_index",
		"statement_count",
		"template_id",
		"row_count",
		"run_duration_s",
		"consume_duration_s",
		"outcome",
		"attempts",
		"duration_s",
		"post_callback_duration_s",
		"graph_query_name",
		"graph_read.error",
		"postgres_store.operation",
		"postgres_store.sqlstate",
		"postgres_store.statement_head",
		"postgres_store.error",
		"lease_ttl_seconds",
		"fencing_token",
		"ci_cd_run.actions_reap_requeued",
		"ci_cd_run.actions_reap_exhausted",
		"refresh_skip_reason",
		"skip_retract",
		"skip_retract_reason",
		"semantic_extraction.status",
		"semantic_extraction.source_class",
		"semantic_extraction.provider_kind",
		"semantic_extraction.provider_profile_class",
		"semantic_extraction.budget_state",
		"semantic_extraction.budget_reason",
		"producer_grant.producer_id",
		"producer_grant.version",
		"producer_grant.decision",
		"producer_grant.stage",
		"producer_grant.reason",
		"producer_grant.fact_kind",
		"quota.collector_kind",
		"quota.quota_kind",
		"quota.limit",
		"quota.scope_id",
		"extension_status.origin",
		"extension_status.state",
		"extension_status.status_count",
		"extension_status.fact_count",
		"extension_status.warning_count",
		"extension_status.source_latency_ms",
		"extension_status.partial",
		"extension_status.retry_after_seconds",
		"extension_status.retry_after_requested_seconds",
		"extension_status.inflated_bytes",
		"extension_status.budget_bytes",
		"extension_status.compressed_bytes",
		"extension_status.nvd_seed_read_ms",
		"extension_status.nvd_seed_buckets",
		"extension_status.nvd_seed_bytes",
		"extension_status.aws_service_read_ms",
		"extension_status.aws_posture_duration_ms",
		"extension_status.aws_posture_coverage_pages",
		"extension_status.aws_posture_finding_pages",
		"extension_status.aws_posture_rows",
		"extension_status.aws_timing_records_dropped",
		"extension_status.aws_timings_truncated",
		"workflow.stats.admission",
		"workflow.stats.outcome",
		"workflow.stats.rows_admitted",
	}

	got := LogKeys()
	if !slices.Equal(got, want) {
		t.Fatalf("LogKeys() = %v, want %v", got, want)
	}
}

func TestAttrSourceTool(t *testing.T) {
	t.Parallel()
	attr := AttrSourceTool("terraform")
	if string(attr.Key) != MetricDimensionSourceTool {
		t.Fatalf("AttrSourceTool key = %q, want %q", attr.Key, MetricDimensionSourceTool)
	}
	if attr.Value.AsString() != "terraform" {
		t.Fatalf("AttrSourceTool value = %q, want %q", attr.Value.AsString(), "terraform")
	}
}

func TestMetricDimensionSourceToolValue(t *testing.T) {
	t.Parallel()
	if MetricDimensionSourceTool != "source_tool" {
		t.Fatalf("MetricDimensionSourceTool = %q, want %q", MetricDimensionSourceTool, "source_tool")
	}
}

func TestInstrumentDescriptionsHaveNoTrackerLeaksOrScrubScars(t *testing.T) {
	t.Parallel()
	files, err := filepath.Glob("instruments*.go")
	if err != nil {
		t.Fatalf("glob instruments*.go: %v", err)
	}
	leakRe := regexp.MustCompile(`(?i)(?:^|[^A-Za-z0-9_&/-])(?:[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+)?#[0-9]{3,6}(?:[^0-9]|$)|\b(?:issues?|PR|epic)\s+#[0-9]+|\barbiter\b|\bruling\s+a[0-9]|\bNo-Regression\s+Evidence:|\bNo-Observability-Change:`)
	scarRe := regexp.MustCompile(`\.\s+[a-z]+(?:[ ,;]|$)|\bper[.;,]`)

	fset := token.NewFileSet()
	checked := 0
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || len(call.Args) != 1 {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || sel.Sel.Name != "WithDescription" {
				return true
			}
			desc, ok := extractStringExpr(call.Args[0])
			if !ok {
				return true
			}
			checked++
			pos := fset.Position(call.Pos())
			if m := leakRe.FindString(desc); m != "" {
				t.Errorf("%s:%d description leaks internal tracker/review token %q: %q", pos.Filename, pos.Line, m, desc)
			}
			if m := scarRe.FindString(desc); m != "" {
				t.Errorf("%s:%d description has prose scrub scar %q: %q", pos.Filename, pos.Line, m, desc)
			}
			return true
		})
	}
	if checked < 500 {
		t.Fatalf("expected >= 500 instrument descriptions checked, got %d", checked)
	}
}

func extractStringExpr(expr ast.Expr) (string, bool) {
	switch e := expr.(type) {
	case *ast.BasicLit:
		if e.Kind != token.STRING {
			return "", false
		}
		v, err := strconv.Unquote(e.Value)
		return v, err == nil
	case *ast.BinaryExpr:
		if e.Op != token.ADD {
			return "", false
		}
		l, lok := extractStringExpr(e.X)
		r, rok := extractStringExpr(e.Y)
		return l + r, lok && rok
	default:
		return "", false
	}
}
