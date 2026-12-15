// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package telemetry

import (
	"fmt"

	"go.opentelemetry.io/otel/metric"
)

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
		metric.WithDescription("Component-extension claim results by collector_kind, state (complete, unchanged, partial, retryable, terminal), and failure_class, including host verdicts (invalid_claim, launch_failure, invalid_result, identity_mismatch, status_record, source_state_record) (#8908, #9420)"),
	); err != nil {
		return fmt.Errorf("register ComponentExtensionResults counter: %w", err)
	}
	if inst.ComponentExtensionStatusRecords, err = meter.Int64Counter(
		"eshu_dp_component_extension_status_records_total",
		metric.WithDescription("Validated component-extension SDK status rows by collector_kind, state, status_class, and failure_class (#8908)"),
	); err != nil {
		return fmt.Errorf("register ComponentExtensionStatusRecords counter: %w", err)
	}
	if inst.ComponentExtensionReportedFacts, err = meter.Int64Counter(
		"eshu_dp_component_extension_reported_facts_total",
		metric.WithDescription("Fact counts component extensions reported in SDK status rows, by collector_kind and state; committed facts are eshu_dp_workflow_claim_facts_emitted_total (#8908)"),
	); err != nil {
		return fmt.Errorf("register ComponentExtensionReportedFacts counter: %w", err)
	}
	if inst.ComponentExtensionReportedWarnings, err = meter.Int64Counter(
		"eshu_dp_component_extension_reported_warnings_total",
		metric.WithDescription("Warning counts component extensions reported in SDK status rows, by collector_kind and state (#8908)"),
	); err != nil {
		return fmt.Errorf("register ComponentExtensionReportedWarnings counter: %w", err)
	}
	if inst.ComponentExtensionSourceLatency, err = meter.Float64Histogram(
		"eshu_dp_component_extension_source_latency_seconds",
		metric.WithDescription("Source latency component extensions reported in SDK status rows (source_latency_ms), by collector_kind and state (#8908)"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60, 120, 300),
	); err != nil {
		return fmt.Errorf("register ComponentExtensionSourceLatency histogram: %w", err)
	}
	if inst.ComponentExtensionRetryAfter, err = meter.Float64Gauge(
		"eshu_dp_component_extension_retry_after_seconds",
		metric.WithDescription("Retry delay the extension requested on the latest claim result for the collector_kind, after the one-hour cap; 0 when the latest result was not retryable. Recorded before ClaimedService decides: it applies max(poll interval, this), and none once the attempt budget is spent (#8908)"),
		metric.WithUnit("s"),
	); err != nil {
		return fmt.Errorf("register ComponentExtensionRetryAfter gauge: %w", err)
	}
	if inst.ExtensionExecutionAborts, err = meter.Int64Counter(
		"eshu_dp_extension_execution_aborts_total",
		metric.WithDescription("Component-extension satellite runs aborted by execution timeout, claim lease loss, or context cancellation, by collector_kind and closed reason (execution_timeout, claim_lease_lost, context_deadline_exceeded, context_canceled) (#12854)"),
	); err != nil {
		return fmt.Errorf("register ExtensionExecutionAborts counter: %w", err)
	}
	if inst.AWSCarryForwardSlices, err = meter.Int64Counter(
		"eshu_dp_aws_carry_forward_slices_total",
		metric.WithDescription("AWS service/region slices whose loader failed transiently, and posture reads cut short, in a component-extension claim, by failure_class (the warning's error class) and outcome (carried, expired, no_predecessor, no_source_rows, grant_denied, source_changed); a carried slice's predecessor rows are handed to the new generation's commit (a source_changed on the same slice means they did not commit), and an expired slice or cut carried nothing because rows were past the carry bound, so they retract (#12471)"),
	); err != nil {
		return fmt.Errorf("register AWSCarryForwardSlices counter: %w", err)
	}
	if inst.AWSCarryForwardFacts, err = meter.Int64Counter(
		"eshu_dp_aws_carry_forward_facts_total",
		metric.WithDescription("Predecessor fact rows for transiently failed AWS slices and cut posture reads, by failure_class and outcome: carried rows handed to the new generation's commit (a commit the source_changed verification refuses rolls them back), expired rows dropped because their slice, or a posture row, outlived the carry bound, and grant_denied rows the live producer grants rejected (#12471)"),
	); err != nil {
		return fmt.Errorf("register AWSCarryForwardFacts counter: %w", err)
	}
	if inst.AWSCarryForwardAge, err = meter.Float64Histogram(
		"eshu_dp_aws_carry_forward_age_seconds",
		metric.WithDescription("Age in seconds of the oldest predecessor row a slice or posture cut carried or expired at decision time (an expired slice reports the row that expired it), by failure_class and outcome (carried, expired); one observation per outcome with a known age (#12471, #12540)"),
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
		metric.WithDescription("Derived scopes the workflow coordinator planned for a component activation per reconcile pass, before open-target admission, by collector kind, collector instance, and ecosystem (#9311)"),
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
		metric.WithDescription("Go reachability generations the workflow coordinator retracted because the repository left the commit they measured more than two rotation periods ago and no successor landed, by collector kind, ecosystem, and reason (#10055)"),
	); err != nil {
		return fmt.Errorf("register ActivationDerivedScopesFenced counter: %w", err)
	}
	return nil
}
