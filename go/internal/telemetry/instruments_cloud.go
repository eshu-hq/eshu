// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package telemetry // Consolidated instrument registrations for the cloud domain (#13610); the registry is reviewed as one table per domain, mirroring instruments.go.

import (
	"fmt"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// --- Consolidated from instruments_cicd_webhook.go (issue #13610). ---

// registerCICDRunWebhookInstruments records the bounded Actions wake-up
// signals used by the workflow coordinator. No repository, delivery, or run
// identifiers are metric labels.
func registerCICDRunWebhookInstruments(meter metric.Meter, inst *Instruments) error {
	var err error
	inst.CICDRunWebhookHandoffs, err = meter.Int64Counter(
		"eshu_dp_ci_cd_run_webhook_handoffs_total",
		metric.WithDescription("Verified GitHub Actions webhook handoff attempts by closed outcome: admitted, recovered, blocked, unauthorized, or failed"),
	)
	if err != nil {
		return fmt.Errorf("register CICDRunWebhookHandoffs counter: %w", err)
	}
	inst.CICDRunWebhookReaps, err = meter.Int64Counter(
		"eshu_dp_ci_cd_run_webhook_reaps_total",
		metric.WithDescription("Expired GitHub Actions delivery leases by closed reaper outcome: requeued or exhausted"),
	)
	if err != nil {
		return fmt.Errorf("register CICDRunWebhookReaps counter: %w", err)
	}
	inst.CICDRunPollFallback, err = meter.Int64Counter(
		"eshu_dp_ci_cd_run_poll_fallback_total",
		metric.WithDescription("Scheduled CI/CD run target work admitted as webhook backfill or fallback"),
	)
	if err != nil {
		return fmt.Errorf("register CICDRunPollFallback counter: %w", err)
	}
	inst.CICDRunWebhookLag, err = meter.Float64Histogram(
		"eshu_dp_ci_cd_run_webhook_lag_seconds",
		metric.WithDescription("Seconds from a verified GitHub Actions delivery receipt to durable workflow handoff admission or exact-work recovery"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(0, 1, 5, 15, 30, 60, 120, 300, 900, 3600, 21600),
	)
	if err != nil {
		return fmt.Errorf("register CICDRunWebhookLag histogram: %w", err)
	}
	return nil
}

// --- Consolidated from instruments_component_extension.go (issue #13610). ---

// AWSCarryForwardAgeBuckets are the upper bounds in seconds of the
// eshu_dp_aws_carry_forward_age_seconds histogram: 1h, 3h, 6h, 12h, 24h, 48h,
// 72h (the default carry bound), 7d, 14d, and 30d (the longest bound an
// operator may set is 720h).
var AWSCarryForwardAgeBuckets = []float64{3600, 10800, 21600, 43200, 86400, 172800, 259200, 604800, 1209600, 2592000}

// registerComponentExtensionInstruments registers the #8908 component
// extension status family on inst. Record it through
// ComponentExtensionStatusRecorder, which folds every label into its bounded
// set (collector_kind, state, status_class, failure_class) and never labels a
// scope, instance, work item, URL, or provider value.
func registerComponentExtensionInstruments(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.ComponentExtensionResults, err = meter.Int64Counter(
		"eshu_dp_component_extension_results_total",
		metric.WithDescription("Component-extension claim results by collector_kind, state (complete, unchanged, partial, retryable, terminal), and failure_class, including host verdicts (invalid_claim, launch_failure, invalid_result, identity_mismatch, status_record, source_state_record)"),
	); err != nil {
		return fmt.Errorf("register ComponentExtensionResults counter: %w", err)
	}
	if inst.ComponentExtensionStatusRecords, err = meter.Int64Counter(
		"eshu_dp_component_extension_status_records_total",
		metric.WithDescription("Validated component-extension SDK status rows by collector_kind, state, status_class, and failure_class"),
	); err != nil {
		return fmt.Errorf("register ComponentExtensionStatusRecords counter: %w", err)
	}
	if inst.ComponentExtensionReportedFacts, err = meter.Int64Counter(
		"eshu_dp_component_extension_reported_facts_total",
		metric.WithDescription("Fact counts component extensions reported in SDK status rows, by collector_kind and state; committed facts are eshu_dp_workflow_claim_facts_emitted_total"),
	); err != nil {
		return fmt.Errorf("register ComponentExtensionReportedFacts counter: %w", err)
	}
	if inst.ComponentExtensionReportedWarnings, err = meter.Int64Counter(
		"eshu_dp_component_extension_reported_warnings_total",
		metric.WithDescription("Warning counts component extensions reported in SDK status rows, by collector_kind and state"),
	); err != nil {
		return fmt.Errorf("register ComponentExtensionReportedWarnings counter: %w", err)
	}
	if inst.ComponentExtensionSourceLatency, err = meter.Float64Histogram(
		"eshu_dp_component_extension_source_latency_seconds",
		metric.WithDescription("Source latency component extensions reported in SDK status rows (source_latency_ms), by collector_kind and state"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60, 120, 300),
	); err != nil {
		return fmt.Errorf("register ComponentExtensionSourceLatency histogram: %w", err)
	}
	if inst.ComponentExtensionRetryAfter, err = meter.Float64Gauge(
		"eshu_dp_component_extension_retry_after_seconds",
		metric.WithDescription("Retry delay the extension requested on the latest claim result for the collector_kind, after the one-hour cap; 0 when the latest result was not retryable. Recorded before ClaimedService decides: it applies max(poll interval, this), and none once the attempt budget is spent"),
		metric.WithUnit("s"),
	); err != nil {
		return fmt.Errorf("register ComponentExtensionRetryAfter gauge: %w", err)
	}
	if inst.ExtensionExecutionAborts, err = meter.Int64Counter(
		"eshu_dp_extension_execution_aborts_total",
		metric.WithDescription("Component-extension satellite runs aborted by execution timeout, claim lease loss, or context cancellation, by collector_kind and closed reason (execution_timeout, claim_lease_lost, context_deadline_exceeded, context_canceled)"),
	); err != nil {
		return fmt.Errorf("register ExtensionExecutionAborts counter: %w", err)
	}
	if inst.ComponentExtensionFactQuotaAborts, err = meter.Int64Counter(
		"eshu_dp_component_extension_fact_quota_aborts_total",
		metric.WithDescription("Component-extension generations aborted because emission would exceed the effective facts-per-generation quota, by closed collector_kind"),
	); err != nil {
		return fmt.Errorf("register ComponentExtensionFactQuotaAborts counter: %w", err)
	}
	if inst.AWSCarryForwardSlices, err = meter.Int64Counter(
		"eshu_dp_aws_carry_forward_slices_total",
		metric.WithDescription("AWS service/region slices whose loader failed transiently, and posture reads cut short, in a component-extension claim, by failure_class (the warning's error class) and outcome (carried, expired, no_predecessor, no_source_rows, grant_denied, source_changed); a carried slice's predecessor rows are handed to the new generation's commit (a source_changed on the same slice means they did not commit), and an expired slice or cut carried nothing because rows were past the carry bound, so they retract"),
	); err != nil {
		return fmt.Errorf("register AWSCarryForwardSlices counter: %w", err)
	}
	if inst.AWSCarryForwardFacts, err = meter.Int64Counter(
		"eshu_dp_aws_carry_forward_facts_total",
		metric.WithDescription("Predecessor fact rows for transiently failed AWS slices and cut posture reads, by failure_class and outcome: carried rows handed to the new generation's commit (a commit the source_changed verification refuses rolls them back), expired rows dropped because their slice, or a posture row, outlived the carry bound, and grant_denied rows the live producer grants rejected"),
	); err != nil {
		return fmt.Errorf("register AWSCarryForwardFacts counter: %w", err)
	}
	if inst.AWSCarryForwardAge, err = meter.Float64Histogram(
		"eshu_dp_aws_carry_forward_age_seconds",
		metric.WithDescription("Age in seconds of the oldest predecessor row a slice or posture cut carried or expired at decision time (an expired slice reports the row that expired it), by failure_class and outcome (carried, expired); one observation per outcome with a known age"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(AWSCarryForwardAgeBuckets...),
	); err != nil {
		return fmt.Errorf("register AWSCarryForwardAge histogram: %w", err)
	}
	return nil
}

// registerActivationDerivedScopeInstruments registers the #9311 counter of
// derived scopes the workflow coordinator plans for a component activation
// (a vulnerability-intelligence activation's OSV scopes, and a Go reachability
// activation's repository scopes with ecosystem "go", #10027). It increments
// once per reconcile pass per ecosystem by the number of scopes planned before
// open-target admission, so a repeat pass inside one plan bucket counts the
// same scopes again; the enqueue log carries what was admitted. Labels are
// collector_kind, collector_instance_id (one per configured activation), and
// ecosystem (the closed OSV ecosystem set the derive contract admits, plus "go").
// Never a repository id or URL.
func registerActivationDerivedScopeInstruments(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.ActivationDerivedScopesPlanned, err = meter.Int64Counter(
		"eshu_dp_workflow_coordinator_activation_derived_scopes_planned_total",
		metric.WithDescription("Derived scopes the workflow coordinator planned for a component activation per reconcile pass, before open-target admission, by collector kind, collector instance, and ecosystem"),
	); err != nil {
		return fmt.Errorf("register ActivationDerivedScopesPlanned counter: %w", err)
	}
	// ActivationDerivedScopesFenced is the #10055 commit-skew fence: go-reachability
	// generations retracted because the repository left the commit they measured
	// more than two rotation periods ago and no successor landed. It counts
	// retractions, not candidates, so a fence that lost the race to a successor adds
	// nothing. Labels are collector_kind, ecosystem, and reason (closed set:
	// stale_evidence). Never a repository id or URL.
	if inst.ActivationDerivedScopesFenced, err = meter.Int64Counter(
		"eshu_dp_workflow_coordinator_activation_derived_scopes_fenced_total",
		metric.WithDescription("Go reachability generations the workflow coordinator retracted because the repository left the commit they measured more than two rotation periods ago and no successor landed, by collector kind, ecosystem, and reason"),
	); err != nil {
		return fmt.Errorf("register ActivationDerivedScopesFenced counter: %w", err)
	}
	return nil
}

// --- Consolidated from instruments_infra_search_key.go (issue #13610). ---

// MetricDimensionSearchPath labels eshu_dp_infra_search_path_total with the
// statement that served an infra resource search (#7245). The value set is
// closed: fulltext (the infra_search_key_ft read) or legacy (the per-label
// scan).
const MetricDimensionSearchPath = "search_path"

// AttrSearchPath returns a search_path attribute. v must be fulltext or
// legacy.
func AttrSearchPath(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionSearchPath, v)
}

// registerInfraSearchKeyInstruments registers the #7245 infra search read
// cutover signals on inst: the per-request path counter and the readiness
// gauges the API and MCP server refresh every few minutes.
func registerInfraSearchKeyInstruments(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.InfraSearchPath, err = meter.Int64Counter(
		"eshu_dp_infra_search_path_total",
		metric.WithDescription("Infra resource searches by the statement that served them (search_path: fulltext "+
			"or legacy) and why (reason: ready, flag_off, not_ready, index_not_online, unkeyed, ft_error, "+
			"backend, no_query, query_too_long). legacy/ft_error means the infra_search_key_ft read failed and the legacy "+
			"statement answered that request"),
	); err != nil {
		return fmt.Errorf("register InfraSearchPath counter: %w", err)
	}
	if inst.InfraSearchKeyReady, err = meter.Int64Gauge(
		"eshu_dp_infra_search_key_ready",
		metric.WithDescription("1 when the last infra search key readiness probe found infra_search_key_ft "+
			"ONLINE and no unkeyed infra node that holds a searched field, else 0. Only a ready process "+
			"can serve the full-text search"),
	); err != nil {
		return fmt.Errorf("register InfraSearchKeyReady gauge: %w", err)
	}
	if inst.InfraSearchKeyIndexOnline, err = meter.Int64Gauge(
		"eshu_dp_infra_search_key_index_online",
		metric.WithDescription("1 when the last readiness probe read infra_search_key_ft as ONLINE, else 0 "+
			"(missing, POPULATING, FAILED, or the probe failed)"),
	); err != nil {
		return fmt.Errorf("register InfraSearchKeyIndexOnline gauge: %w", err)
	}
	if inst.InfraSearchKeyUnkeyedNodes, err = meter.Int64Gauge(
		"eshu_dp_infra_search_key_unkeyed_nodes",
		metric.WithDescription("Infra search label nodes with no infra_search_ovf flag that hold at least one "+
			"searched field, at the last successful readiness probe: nodes the search could match but the "+
			"full-text index cannot find. Non-zero keeps the search on the legacy statement"),
	); err != nil {
		return fmt.Errorf("register InfraSearchKeyUnkeyedNodes gauge: %w", err)
	}
	return nil
}

// registerInfraSearchKey appends the search_path dimension (#7245). reason is
// already in the root registry.
func registerInfraSearchKey() {
	metricDimensionKeys = append(metricDimensionKeys, MetricDimensionSearchPath)
}

// --- Consolidated from instruments_runtime_declaration_query.go (issue #13610). ---

// Closed label values for the runtime declaration read surface (#8817).
const (
	// RuntimeDeclarationOperationList is the page read.
	RuntimeDeclarationOperationList = "list"
	// RuntimeDeclarationOperationExcludedCount is the count of declarations a
	// version comparison could not place.
	RuntimeDeclarationOperationExcludedCount = "excluded_count"
	// RuntimeDeclarationOperationRepositoryNames is the display-name read for
	// the rows of a page.
	RuntimeDeclarationOperationRepositoryNames = "repository_names"
	// RuntimeDeclarationOperationContextSection is the get_repo_context
	// section read.
	RuntimeDeclarationOperationContextSection = "context_section"

	// RuntimeDeclarationOutcomeOK and RuntimeDeclarationOutcomeError close the
	// outcome label.
	RuntimeDeclarationOutcomeOK    = "ok"
	RuntimeDeclarationOutcomeError = "error"
)

// registerRuntimeDeclarationQuery registers the runtime declaration read
// surface instruments (#8817) on inst.
func registerRuntimeDeclarationQuery(meter metric.Meter, inst *Instruments) error {
	var err error
	// The buckets cover the measured warm reads (single-digit to tens of
	// milliseconds at 50,000 declarations) and the declared production
	// capability budget (1.5 s) with headroom for a cold page cache.
	buckets := []float64{0.002, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 1.5, 2.5, 5, 10}
	if inst.RuntimeDeclarationQueryDuration, err = meter.Float64Histogram(
		"eshu_dp_runtime_declaration_query_duration_seconds",
		metric.WithDescription("Graph read duration behind the runtime declaration read surface, by closed operation and outcome"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(buckets...),
	); err != nil {
		return fmt.Errorf("register RuntimeDeclarationQueryDuration histogram: %w", err)
	}
	if inst.RuntimeDeclarationQueryExcluded, err = meter.Int64Counter(
		"eshu_dp_runtime_declaration_query_excluded_total",
		metric.WithDescription("Declarations a version comparison could not place, by closed reason (range, alias, unresolved, partial, other)"),
		metric.WithUnit("{declaration}"),
	); err != nil {
		return fmt.Errorf("register RuntimeDeclarationQueryExcluded counter: %w", err)
	}
	return nil
}

// --- Consolidated from instruments_secret_lines_repair.go (issue #13610). ---

// registerSecretLinesRepairInstruments registers the reducer's hardcoded-secret
// side table repair counter (#8833 ruling-3) on inst.
func registerSecretLinesRepairInstruments(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.SecretLinesRepairRuns, err = meter.Int64Counter(
		"eshu_dp_secret_lines_repair_runs_total",
		metric.WithDescription("Reducer polls of the hardcoded-secret side table repair by outcome (skipped_ready, skipped_locked, skipped_paused, published, superseded, cancelled, failed). While the state is not ready, reads use the legacy scan; repeated failed means the repair cannot publish."),
	); err != nil {
		return fmt.Errorf("register SecretLinesRepairRuns counter: %w", err)
	}
	return nil
}

// --- Consolidated from instruments_security_alert_query.go (issue #13610). ---

// MetricDimensionCoverageState labels
// eshu_dp_query_security_alert_empty_answers_total with the coverage state an
// empty security-alert answer reported (#8803). The value set is closed:
// complete, target_incomplete, or not_configured.
const MetricDimensionCoverageState = "coverage_state"

// AttrCoverageState returns a coverage_state attribute. v must be complete,
// target_incomplete, or not_configured.
func AttrCoverageState(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionCoverageState, v)
}

// registerSecurityAlertQueryInstruments registers the empty security-alert
// answer counter on inst (#8803).
func registerSecurityAlertQueryInstruments(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.QuerySecurityAlertEmptyAnswers, err = meter.Int64Counter(
		"eshu_dp_query_security_alert_empty_answers_total",
		metric.WithDescription("Empty security-alert reconciliation answers (list, count, inventory) classified from collector state, by coverage_state (complete, target_incomplete, not_configured) and reason (none for a healthy empty answer; otherwise collector_not_configured, repository_outside_target_set, host_scope_membership_unknown, no_committed_generation, collector_state_unavailable, no_authorized_repositories, org_repository_fanout_cap_reached, org_repository_read_rate_limited, org_repository_read_failed, org_repository_fanout_stopped, org_repository_alerts_disabled, provider_open_alert_page_limit_reached, org_repository_read_incomplete, or terminal_fetch_failure:<auth_denied|not_found|rate_limited|terminal|retryable|attempt_budget_exhausted|identity_mismatch|collect_failure|commit_failure|unclassified>)"),
	); err != nil {
		return fmt.Errorf("register QuerySecurityAlertEmptyAnswers counter: %w", err)
	}
	return nil
}

// registerSecurityAlertReconciliationImpactWait registers the #8827 counter of
// security alert reconciliation impact-wait decisions, by domain and outcome.
func registerSecurityAlertReconciliationImpactWait(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.SecurityAlertReconciliationImpactWait, err = meter.Int64Counter(
		"eshu_dp_security_alert_reconciliation_impact_wait_total",
		metric.WithDescription("Security alert reconciliation impact-wait decisions by reducer domain and outcome "+
			"(deferred_in_flight/gave_up_unmatched/gave_up_bound_exceeded/producer_settled): whether a reconciliation "+
			"waiting on impact evidence deferred without spending an attempt because the same scope generation's "+
			"supply_chain_impact work was in flight, gave up at its attempt cap and wrote unmatched decisions, "+
			"or wrote them at the cap after that work all succeeded, a genuine no-match"),
	); err != nil {
		return fmt.Errorf("register SecurityAlertReconciliationImpactWait counter: %w", err)
	}
	return nil
}

// --- Consolidated from instruments_service_catalog_runtime_readiness.go (issue #13610). ---

// registerServiceCatalogRuntimeReadiness registers the #7816 counter of
// service catalog runtime readiness fence decisions, by domain and outcome.
func registerServiceCatalogRuntimeReadiness(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.ServiceCatalogRuntimeReadiness, err = meter.Int64Counter(
		"eshu_dp_service_catalog_runtime_readiness_total",
		metric.WithDescription("Service catalog runtime readiness fence decisions by reducer domain and outcome "+
			"(ready/no_producer/deferred/bound_exceeded): whether the runtime evidence read waited on "+
			"in-flight workload_materialization work"),
	); err != nil {
		return fmt.Errorf("register ServiceCatalogRuntimeReadiness counter: %w", err)
	}
	return nil
}

// registerServiceCatalogRuntimeRetrigger registers the #8169 counter of
// service catalog correlation re-triggers by a workload_materialization ACK,
// by producer domain and outcome.
func registerServiceCatalogRuntimeRetrigger(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.ServiceCatalogRuntimeRetrigger, err = meter.Int64Counter(
		"eshu_dp_service_catalog_runtime_retrigger_total",
		metric.WithDescription("Service catalog correlation rows re-triggered by a succeeded runtime producer ACK, "+
			"by producer domain and outcome (reopened/replay_flagged add rows; none adds one per ACK that "+
			"matched no catalog row)"),
	); err != nil {
		return fmt.Errorf("register ServiceCatalogRuntimeRetrigger counter: %w", err)
	}
	return nil
}

// --- Consolidated from instruments_terraform_drift_read.go (issue #13610). ---

// registerTerraformDriftReadInstruments registers the delta-base union
// counter for the Terraform drift overlay readers (issue #10006) on inst.
// Each reader (canonical backend rows, backend facts, config resources)
// records one decision per delta-active scope it reached, mirroring the
// manifest reader's PackageManifestDependencyReadDeltaUnion contract.
func registerTerraformDriftReadInstruments(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.TerraformDriftReadDeltaUnion, err = meter.Int64Counter(
		"eshu_dp_terraform_drift_read_delta_union_total",
		metric.WithDescription("Delta-base union decisions of Terraform drift overlay reads, one per delta-active scope a read reached (union_resolve_failed: once per failed read), by read and outcome"),
	); err != nil {
		return fmt.Errorf("register TerraformDriftReadDeltaUnion counter: %w", err)
	}
	return nil
}
