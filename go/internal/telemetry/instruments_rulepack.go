// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package telemetry

import (
	"fmt"

	"go.opentelemetry.io/otel/metric"
)

// rulePackStageBuckets are second-scale boundaries for one declarative
// rule-pack handler stage (readiness, load, evaluate, admission, retract, write).
var rulePackStageBuckets = []float64{0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30}

// registerRulePackInstruments registers the three parameterized instruments
// every DeclarativeRulePackHandler domain shares (#13746). Labels are closed
// and bounded: domain is the manifest-validated reducer domain (a small
// operator-curated set), outcome and stage are fixed enums, resolution_mode is
// the pack's own bounded output kind. No scope, generation, fact, or intent id
// is ever a label.
func registerRulePackInstruments(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.RulePackOutputs, err = meter.Int64Counter(
		"eshu_dp_rule_pack_outputs_total",
		metric.WithDescription("Declarative rule-pack outputs by domain, outcome (written, suppressed_foreign_owner and unmatched_target count rows: a node row a foreign-owned node kept, a node_properties row that matched no node; retracted counts retract operations, one per output definition per generation, not rows; collision, failed) and resolution_mode (node, edge, node_properties; all for a collision or failed write that spans kinds)"),
	); err != nil {
		return fmt.Errorf("register RulePackOutputs counter: %w", err)
	}
	if inst.RulePackSkipped, err = meter.Int64Counter(
		"eshu_dp_rule_pack_skipped_total",
		metric.WithDescription("Declarative rule-pack decisions and intents not written, by domain and skip_reason (a non-admitted pack state such as rejected, ambiguous, or missing_evidence; shadowed; finding_unwritten; readiness_not_ready)"),
	); err != nil {
		return fmt.Errorf("register RulePackSkipped counter: %w", err)
	}
	if inst.RulePackStageDuration, err = meter.Float64Histogram(
		"eshu_dp_rule_pack_stage_duration_seconds",
		metric.WithDescription("Duration of one declarative rule-pack handler stage by domain and stage (readiness, load, evaluate, admission, retract, write)"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(rulePackStageBuckets...),
	); err != nil {
		return fmt.Errorf("register RulePackStageDuration histogram: %w", err)
	}
	return nil
}
