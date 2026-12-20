// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package telemetry

import (
	"fmt"

	"go.opentelemetry.io/otel/metric"
)

// registerDeferredBackfillTargeted registers the partition-scoped deferred
// maintenance instruments (#7584) on inst. Labels are closed sets:
//
//   - eshu_dp_deferred_backfill_targeted_duration_seconds{outcome}: one sample
//     per pass; outcome is "completed", a refusal reason ("catalog_changed",
//     "no_memo_baseline", "closure_too_deep", "fact_load_budget_exceeded"), or "error".
//   - eshu_dp_deferred_backfill_targeted_outcomes_total{outcome}: one count per
//     owed partition ("published", "not_active", "inapplicable", "retry"), never
//     per pass (pass-level refusal/error outcomes ride the duration histogram).
//   - eshu_dp_deferred_backfill_targeted_reopened_total{domain}: work items the
//     pass reopened, by reducer domain (deployment_mapping,
//     code_import_repo_edge, and each cross-scope correlation domain).
//   - eshu_dp_deferred_backfill_targeted_inbound_rows_total and
//     eshu_dp_deferred_backfill_targeted_inbound_bytes_total: the anchor-scoped
//     inbound facts the pass's closure streamed across all partitions, in total
//     rows and raw payload bytes (#9781, #12941). The inbound byte budget bounds
//     each individual partition rather than the cumulative pass total.
func registerDeferredBackfillTargeted(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.DeferredBackfillTargetedDuration, err = meter.Float64Histogram(
		"eshu_dp_deferred_backfill_targeted_duration_seconds",
		metric.WithDescription("Wall time of one partition-scoped deferred relationship maintenance pass (#7584, #11536), by pass outcome (completed, catalog_changed, no_memo_baseline, closure_too_deep, fact_load_budget_exceeded, error)"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(0.01, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60, 120),
	); err != nil {
		return fmt.Errorf("register DeferredBackfillTargetedDuration histogram: %w", err)
	}
	if inst.DeferredBackfillTargetedOutcomes, err = meter.Int64Counter(
		"eshu_dp_deferred_backfill_targeted_outcomes_total",
		metric.WithDescription("Partition-scoped deferred maintenance owed-partition results (#7584): one per owed partition (published, not_active, inapplicable, retry), never per pass"),
	); err != nil {
		return fmt.Errorf("register DeferredBackfillTargetedOutcomes counter: %w", err)
	}
	if inst.DeferredBackfillTargetedReopened, err = meter.Int64Counter(
		"eshu_dp_deferred_backfill_targeted_reopened_total",
		metric.WithDescription("Succeeded reducer work items the partition-scoped deferred maintenance pass reopened (#7584), by domain"),
	); err != nil {
		return fmt.Errorf("register DeferredBackfillTargetedReopened counter: %w", err)
	}
	if inst.DeferredBackfillTargetedInboundRows, err = meter.Int64Counter(
		"eshu_dp_deferred_backfill_targeted_inbound_rows_total",
		metric.WithDescription("Anchor-scoped inbound fact rows the partition-scoped deferred maintenance pass's closure streamed across all partitions and rounds (#9781, #12941); the inbound byte budget bounds each partition"),
	); err != nil {
		return fmt.Errorf("register DeferredBackfillTargetedInboundRows counter: %w", err)
	}
	if inst.DeferredBackfillTargetedInboundBytes, err = meter.Int64Counter(
		"eshu_dp_deferred_backfill_targeted_inbound_bytes_total",
		metric.WithDescription("Raw payload bytes of the anchor-scoped inbound facts the partition-scoped deferred maintenance pass's closure streamed across all partitions and rounds (#9781, #12941); the inbound byte budget bounds each partition"),
		metric.WithUnit("By"),
	); err != nil {
		return fmt.Errorf("register DeferredBackfillTargetedInboundBytes counter: %w", err)
	}
	return nil
}
