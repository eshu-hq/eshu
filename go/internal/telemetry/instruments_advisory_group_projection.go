// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package telemetry

import (
	"context"
	"fmt"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// AdvisoryGroupProjectionOutcome* values are the closed outcome set of
// eshu_dp_advisory_group_projection_groups_total (#10411). Projected means
// the group's AdvisoryGroup node and its qualifying AFFECTED_BY edges were
// reconciled into the graph; Deleted means no winner qualified, so the
// reconcile removed the node and its edges; Failed means the reconcile
// errored and the intent retries or dead-letters.
const (
	// AdvisoryGroupProjectionOutcomeProjected is a group reconciled with at
	// least one qualifying winner edge.
	AdvisoryGroupProjectionOutcomeProjected = "projected"
	// AdvisoryGroupProjectionOutcomeDeleted is a group whose qualifying
	// winner set is empty, so its node and edges were retracted.
	AdvisoryGroupProjectionOutcomeDeleted = "deleted"
	// AdvisoryGroupProjectionOutcomeFailed is a group whose reconcile
	// returned an error.
	AdvisoryGroupProjectionOutcomeFailed = "failed"
	// AdvisoryGroupProjectionOutcomeEdgelessWithWinners is a group whose
	// qualifying winners exist but resolve to no (repository, package)
	// pair — in practice winners with an empty package id, since the
	// reader already drops empty repositories — so the anchor was deleted
	// even though qualifying winner rows were read. A steady rate here
	// points at package-less winner rows upstream, not advisory churn.
	AdvisoryGroupProjectionOutcomeEdgelessWithWinners = "edgeless_with_winners"
)

// AdvisoryGroupWatermarkMarkerLoss* values are the closed reason set of
// eshu_dp_advisory_group_projection_watermark_deferral_marker_missing_total
// (#11089): a row whose prior failure class is a winners-watermark wait
// class carried no usable same-cycle first-deferral marker, so the stale
// clock restarted at the current evaluation. Missing means the failure
// details carry no marker at all; Unparsable means a marker prefix is
// present but its timestamps or shape do not parse; FutureDated means the
// marker parses for the current cycle but its first-deferral instant is
// after the evaluation time. A parsable marker from a prior cycle is a
// designed reopen restart and is deliberately not counted.
const (
	// AdvisoryGroupWatermarkMarkerLossMissing is a prior wait verdict whose
	// failure details carry no deferral marker.
	AdvisoryGroupWatermarkMarkerLossMissing = "missing"
	// AdvisoryGroupWatermarkMarkerLossUnparsable is a marker whose shape or
	// timestamps do not parse.
	AdvisoryGroupWatermarkMarkerLossUnparsable = "unparsable"
	// AdvisoryGroupWatermarkMarkerLossFutureDated is a same-cycle marker
	// whose first-deferral instant lies after the evaluation time.
	AdvisoryGroupWatermarkMarkerLossFutureDated = "future_dated"
)

// MetricDimensionHoldState labels
// eshu_dp_advisory_group_projection_watermark_sweep_holds_total with the
// closed full-sweep hold state (#12030): active_sweep, stalled_sweep, or
// post_sweep_drain.
const MetricDimensionHoldState = "hold_state"

// AdvisoryGroupWatermarkSweepHold* values are the closed hold_state set of
// eshu_dp_advisory_group_projection_watermark_sweep_holds_total (#12030).
const (
	// AdvisoryGroupWatermarkSweepHoldActive is a running bounded full sweep
	// whose progress timestamp updated within the stall threshold.
	AdvisoryGroupWatermarkSweepHoldActive = "active_sweep"
	// AdvisoryGroupWatermarkSweepHoldStalled is a running bounded full sweep
	// whose progress timestamp is zero or older than the stall threshold.
	AdvisoryGroupWatermarkSweepHoldStalled = "stalled_sweep"
	// AdvisoryGroupWatermarkSweepHoldPostSweepDrain is a recently completed
	// full sweep whose completion post-dates the intent's first deferral,
	// granting a post-sweep drain window anchored on completion time.
	AdvisoryGroupWatermarkSweepHoldPostSweepDrain = "post_sweep_drain"
)

// AttrHoldState returns a hold_state attribute. v must be one of the
// AdvisoryGroupWatermarkSweepHold* constants.
func AttrHoldState(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionHoldState, v)
}

// registerAdvisoryGroupWatermarkSweepHold appends the hold_state metric
// dimension key (#12030).
func registerAdvisoryGroupWatermarkSweepHold() {
	metricDimensionKeys = append(metricDimensionKeys, MetricDimensionHoldState)
}

var (
	// advisoryGroupProjectionReconcileBuckets spans a single-group Cypher
	// reconcile: sub-10ms reads up to a 30 s pathological write.
	advisoryGroupProjectionReconcileBuckets = []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30}
	// advisoryGroupProjectionLagBuckets spans enqueue-to-completion lag,
	// which includes the winners maintainer cadence (30 s) and queue wait.
	advisoryGroupProjectionLagBuckets = []float64{1, 5, 15, 30, 60, 120, 300, 600, 1800, 3600}
)

// registerAdvisoryGroupProjectionInstruments registers the advisory-group
// graph projection signals of #10411 on inst. Every label is domain or a
// closed outcome: no label carries a group, CVE, advisory, repository, or
// package id.
//
//   - eshu_dp_advisory_group_projection_groups_total{domain,outcome}: groups
//     reconciled, by outcome (projected, deleted, edgeless_with_winners, failed).
//   - eshu_dp_advisory_group_projection_edges_upserted_total{domain}:
//     AFFECTED_BY edges the reconcile created.
//   - eshu_dp_advisory_group_projection_edges_retracted_total{domain}:
//     AFFECTED_BY edges the reconcile deleted.
//   - eshu_dp_advisory_group_projection_nodes_deleted_total{domain}:
//     AdvisoryGroup nodes the reconcile deleted.
//   - eshu_dp_advisory_group_projection_member_union_oversized_total{domain}:
//     groups whose member union exceeded 32 ids, the signal that alias
//     grouping produced an unusually wide group.
//   - eshu_dp_advisory_group_projection_enqueue_failures_total{domain}:
//     supply_chain_impact passes whose post-commit group-projection enqueue
//     failed. The pass fails retryable while its owed marker still stands,
//     so the queue reruns it as an owed recovery; this counter is how an
//     operator sees enqueue trouble that delays group convergence.
//   - eshu_dp_advisory_group_projection_reconcile_duration_seconds{domain}:
//     wall time of one group's graph reconcile.
//   - eshu_dp_advisory_group_projection_lag_seconds{domain}: enqueue to
//     completion seconds per projection intent, including the winners
//     watermark wait. A rising tail means the graph trails the winners
//     read model.
//   - eshu_dp_advisory_group_projection_first_claim_lag_seconds{domain}:
//     cycle start to claim seconds per watermark-wait verdict (#11075).
//     The claim timestamp is the row's last_attempt_at, overwritten on
//     every claim, so on retries this is the latest-claim lag, not the
//     first claim's — the name keeps the metric stable.
//   - eshu_dp_advisory_group_projection_post_claim_deferral_seconds{domain}:
//     first deferral to verdict seconds per wait verdict (#11075).
//   - eshu_dp_advisory_group_projection_watermark_age_seconds{domain}:
//     watermark age seconds at the verdict (#11075).
//   - eshu_dp_advisory_group_projection_watermark_gap_seconds{domain}:
//     bound-minus-watermark seconds at the verdict (#11075).
//   - eshu_dp_advisory_group_projection_watermark_waits_total{domain,
//     failure_class,attempt,origin}: wait verdicts by class, attempt
//     bucket, and closed advisory origin (nvd, ghsa, other; #11080).
//   - eshu_dp_advisory_group_projection_watermark_deferral_marker_missing_total
//     {domain,failure_class,reason}: wait verdicts whose prior wait class
//     carried no usable same-cycle deferral marker (#11089), by prior
//     failure class and closed reason (missing, unparsable, future_dated).
//   - eshu_dp_advisory_group_projection_watermark_sweep_holds_total
//     {domain,hold_state}: watermark wait verdicts evaluated under a bounded
//     full winners sweep (#12030), by closed hold state (active_sweep,
//     stalled_sweep, post_sweep_drain).
func registerAdvisoryGroupProjectionInstruments(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.AdvisoryGroupProjectionGroups, err = meter.Int64Counter(
		"eshu_dp_advisory_group_projection_groups_total",
		metric.WithDescription("Advisory groups the advisory_group_projection reducer reconciled into the graph, by outcome (projected, deleted, edgeless_with_winners, failed). Deleted means no canonical winner qualified, so the AdvisoryGroup node and its AFFECTED_BY edges were retracted."),
	); err != nil {
		return fmt.Errorf("register AdvisoryGroupProjectionGroups counter: %w", err)
	}
	if inst.AdvisoryGroupProjectionEdgesUpserted, err = meter.Int64Counter(
		"eshu_dp_advisory_group_projection_edges_upserted_total",
		metric.WithDescription("Repository-[AFFECTED_BY]->AdvisoryGroup edges the advisory-group projection created."),
	); err != nil {
		return fmt.Errorf("register AdvisoryGroupProjectionEdgesUpserted counter: %w", err)
	}
	if inst.AdvisoryGroupProjectionEdgesRetracted, err = meter.Int64Counter(
		"eshu_dp_advisory_group_projection_edges_retracted_total",
		metric.WithDescription("Repository-[AFFECTED_BY]->AdvisoryGroup edges the advisory-group projection deleted because their winner no longer qualifies."),
	); err != nil {
		return fmt.Errorf("register AdvisoryGroupProjectionEdgesRetracted counter: %w", err)
	}
	if inst.AdvisoryGroupProjectionNodesDeleted, err = meter.Int64Counter(
		"eshu_dp_advisory_group_projection_nodes_deleted_total",
		metric.WithDescription("AdvisoryGroup anchor nodes the advisory-group projection deleted because no canonical winner qualified for the group."),
	); err != nil {
		return fmt.Errorf("register AdvisoryGroupProjectionNodesDeleted counter: %w", err)
	}
	if inst.AdvisoryGroupProjectionMemberUnionOversized, err = meter.Int64Counter(
		"eshu_dp_advisory_group_projection_member_union_oversized_total",
		metric.WithDescription("Advisory groups whose member union (winner upstream members plus each winner's own CVE and advisory ids) exceeded 32 ids. A steady rate means alias grouping is producing unusually wide groups worth checking against the allow/deny lists."),
	); err != nil {
		return fmt.Errorf("register AdvisoryGroupProjectionMemberUnionOversized counter: %w", err)
	}
	if inst.AdvisoryGroupProjectionEnqueueFailures, err = meter.Int64Counter(
		"eshu_dp_advisory_group_projection_enqueue_failures_total",
		metric.WithDescription("supply_chain_impact passes whose post-commit advisory-group projection enqueue failed. The pass fails retryable before its owed marker clears, so the owed rerun re-enqueues the scope recovery groups; a non-zero rate means enqueue trouble is delaying group convergence."),
	); err != nil {
		return fmt.Errorf("register AdvisoryGroupProjectionEnqueueFailures counter: %w", err)
	}
	if inst.AdvisoryGroupProjectionReconcileDuration, err = meter.Float64Histogram(
		"eshu_dp_advisory_group_projection_reconcile_duration_seconds",
		metric.WithDescription("Wall time of one advisory group's graph reconcile (winner read plus AdvisoryGroup node and AFFECTED_BY edge write)."),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(advisoryGroupProjectionReconcileBuckets...),
	); err != nil {
		return fmt.Errorf("register AdvisoryGroupProjectionReconcileDuration histogram: %w", err)
	}
	if inst.AdvisoryGroupProjectionLag, err = meter.Float64Histogram(
		"eshu_dp_advisory_group_projection_lag_seconds",
		metric.WithDescription("Seconds from advisory-group projection intent enqueue to completion, including the wait for the supply-chain impact winners watermark to pass the enqueue time. It bounds how long the graph trails the winners read model for a touched group."),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(advisoryGroupProjectionLagBuckets...),
	); err != nil {
		return fmt.Errorf("register AdvisoryGroupProjectionLag histogram: %w", err)
	}
	if inst.AdvisoryGroupProjectionFirstClaimLag, err = meter.Float64Histogram(
		"eshu_dp_advisory_group_projection_first_claim_lag_seconds",
		metric.WithDescription("Seconds from the advisory-group projection repair-cycle start (COALESCE(reopened_at, created_at)) to the claim that produced the watermark-wait verdict (#11075). The pre-claim half of the wait split: queue residency before the handler ever evaluated the row. On retries this measures the latest claim (ClaimedAt is last_attempt_at, overwritten per claim), not the first."),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(advisoryGroupWatermarkWaitBuckets...),
	); err != nil {
		return fmt.Errorf("register AdvisoryGroupProjectionFirstClaimLag histogram: %w", err)
	}
	if inst.AdvisoryGroupProjectionPostClaimDeferral, err = meter.Float64Histogram(
		"eshu_dp_advisory_group_projection_post_claim_deferral_seconds",
		metric.WithDescription("Seconds from the first winners-watermark deferral of the current repair cycle to the verdict (#11075). Zero on a first deferral; in steady state past 1800 s the verdict flips to stale. While a bounded full winners resweep is running (#12030), the stale bound measures from max(first_deferral, sweep.UpdatedAt) and during post-sweep drain from last_full_completed_at, so this histogram alone no longer decides stale."),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(advisoryGroupWatermarkWaitBuckets...),
	); err != nil {
		return fmt.Errorf("register AdvisoryGroupProjectionPostClaimDeferral histogram: %w", err)
	}
	if inst.AdvisoryGroupProjectionWatermarkAge, err = meter.Float64Histogram(
		"eshu_dp_advisory_group_projection_watermark_age_seconds",
		metric.WithDescription("Seconds from the canonical winners watermark the verdict read to the verdict time (#11075). A maintainer stall reads as age growing past 1800 s; a slow-but-advancing maintainer reads as a small age with a positive gap."),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(advisoryGroupWatermarkWaitBuckets...),
	); err != nil {
		return fmt.Errorf("register AdvisoryGroupProjectionWatermarkAge histogram: %w", err)
	}
	if inst.AdvisoryGroupProjectionWatermarkGap, err = meter.Float64Histogram(
		"eshu_dp_advisory_group_projection_watermark_gap_seconds",
		metric.WithDescription("Seconds the canonical winners watermark still trails the repair-cycle bound at the verdict (#11075): the per-row E-R the watermark must close before the intent reconciles."),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(advisoryGroupWatermarkWaitBuckets...),
	); err != nil {
		return fmt.Errorf("register AdvisoryGroupProjectionWatermarkGap histogram: %w", err)
	}
	if inst.AdvisoryGroupProjectionWatermarkWaits, err = meter.Int64Counter(
		"eshu_dp_advisory_group_projection_watermark_waits_total",
		metric.WithDescription("Advisory-group projection winners-watermark wait verdicts (#11075), by failure class (advisory_group_winners_watermark_not_ready or advisory_group_winners_watermark_stale), attempt bucket (1, 2, 3plus), and closed advisory origin (nvd, ghsa, other; #11080). Born-stale churn reads as attempt-1 stale verdicts; a healthy regime reads as not_ready only."),
	); err != nil {
		return fmt.Errorf("register AdvisoryGroupProjectionWatermarkWaits counter: %w", err)
	}
	if inst.AdvisoryGroupProjectionWatermarkMarkerLoss, err = meter.Int64Counter(
		"eshu_dp_advisory_group_projection_watermark_deferral_marker_missing_total",
		metric.WithDescription("Advisory-group projection winners-watermark wait verdicts whose prior failure class was a watermark-wait class but whose same-cycle first-deferral marker was missing, unparsable, or future-dated (#11089), by prior failure class and reason. The stale clock restarted at that evaluation; a non-zero rate means deferral markers are being lost between verdicts. Genuine first deferrals, healthy markers, and prior-cycle markers are not counted."),
	); err != nil {
		return fmt.Errorf("register AdvisoryGroupProjectionWatermarkMarkerLoss counter: %w", err)
	}
	if inst.AdvisoryGroupProjectionWatermarkSweepHolds, err = meter.Int64Counter(
		"eshu_dp_advisory_group_projection_watermark_sweep_holds_total",
		metric.WithDescription("Advisory-group projection winners-watermark wait verdicts evaluated under a bounded full winners sweep (#12030), by closed hold_state (active_sweep, stalled_sweep, post_sweep_drain). Steady-state deferrals with no active or recent full sweep are not counted."),
	); err != nil {
		return fmt.Errorf("register AdvisoryGroupProjectionWatermarkSweepHolds counter: %w", err)
	}
	return nil
}

// RecordAdvisoryGroupReconciled counts one reconciled advisory group and
// the graph mutations its reconcile produced. Outcome is one of the
// AdvisoryGroupProjectionOutcome* constants. A nil Instruments or an
// unregistered counter records nothing, matching sibling handlers.
func (inst *Instruments) RecordAdvisoryGroupReconciled(
	ctx context.Context,
	domain string,
	outcome string,
	edgesCreated int,
	edgesDeleted int,
	nodesDeleted int,
) {
	if inst == nil {
		return
	}
	if inst.AdvisoryGroupProjectionGroups != nil {
		inst.AdvisoryGroupProjectionGroups.Add(ctx, 1, metric.WithAttributes(
			AttrDomain(domain), AttrOutcome(outcome),
		))
	}
	if edgesCreated > 0 && inst.AdvisoryGroupProjectionEdgesUpserted != nil {
		inst.AdvisoryGroupProjectionEdgesUpserted.Add(ctx, int64(edgesCreated), metric.WithAttributes(AttrDomain(domain)))
	}
	if edgesDeleted > 0 && inst.AdvisoryGroupProjectionEdgesRetracted != nil {
		inst.AdvisoryGroupProjectionEdgesRetracted.Add(ctx, int64(edgesDeleted), metric.WithAttributes(AttrDomain(domain)))
	}
	if nodesDeleted > 0 && inst.AdvisoryGroupProjectionNodesDeleted != nil {
		inst.AdvisoryGroupProjectionNodesDeleted.Add(ctx, int64(nodesDeleted), metric.WithAttributes(AttrDomain(domain)))
	}
}

// RecordAdvisoryGroupMemberUnionOversized counts one group whose member
// union exceeded the oversized threshold.
func (inst *Instruments) RecordAdvisoryGroupMemberUnionOversized(ctx context.Context, domain string) {
	if inst == nil || inst.AdvisoryGroupProjectionMemberUnionOversized == nil {
		return
	}
	inst.AdvisoryGroupProjectionMemberUnionOversized.Add(ctx, 1, metric.WithAttributes(AttrDomain(domain)))
}

// RecordAdvisoryGroupEnqueueFailure counts one failed advisory-group
// projection enqueue from a supply_chain_impact pass. The domain label
// carries the emitting pass's domain so the counter attributes to the
// writer that owed the enqueue.
func (inst *Instruments) RecordAdvisoryGroupEnqueueFailure(ctx context.Context, domain string) {
	if inst == nil || inst.AdvisoryGroupProjectionEnqueueFailures == nil {
		return
	}
	inst.AdvisoryGroupProjectionEnqueueFailures.Add(ctx, 1, metric.WithAttributes(AttrDomain(domain)))
}

// RecordAdvisoryGroupReconcileDuration records one group's reconcile wall
// time in seconds.
func (inst *Instruments) RecordAdvisoryGroupReconcileDuration(ctx context.Context, domain string, seconds float64) {
	if inst == nil || inst.AdvisoryGroupProjectionReconcileDuration == nil {
		return
	}
	inst.AdvisoryGroupProjectionReconcileDuration.Record(ctx, seconds, metric.WithAttributes(AttrDomain(domain)))
}

// RecordAdvisoryGroupLag records one projection intent's enqueue-to-
// completion lag in seconds. Negative samples (clock skew between the
// queue row and this process) are dropped rather than recorded.
func (inst *Instruments) RecordAdvisoryGroupLag(ctx context.Context, domain string, seconds float64) {
	if inst == nil || inst.AdvisoryGroupProjectionLag == nil || seconds < 0 {
		return
	}
	inst.AdvisoryGroupProjectionLag.Record(ctx, seconds, metric.WithAttributes(AttrDomain(domain)))
}

// RecordAdvisoryGroupWatermarkWait records one winners-watermark wait
// verdict (#11075): the pre-claim queue residency, the post-claim deferral
// the stale bound measures, the watermark age and bound gap at the verdict,
// and the verdict itself by failure class, attempt bucket, and closed
// advisory origin (#11080: nvd, ghsa, or other, never a raw id). A nil
// Instruments records nothing. Negative samples (clock skew) are dropped
// per signal rather than recorded.
func (inst *Instruments) RecordAdvisoryGroupWatermarkWait(
	ctx context.Context,
	domain string,
	failureClass string,
	attemptBucket string,
	origin string,
	claimLagSeconds float64,
	postClaimDeferralSeconds float64,
	watermarkAgeSeconds float64,
	watermarkGapSeconds float64,
) {
	if inst == nil {
		return
	}
	attrs := []attribute.KeyValue{AttrDomain(domain)}
	if inst.AdvisoryGroupProjectionFirstClaimLag != nil && claimLagSeconds >= 0 {
		inst.AdvisoryGroupProjectionFirstClaimLag.Record(ctx, claimLagSeconds, metric.WithAttributes(attrs...))
	}
	if inst.AdvisoryGroupProjectionPostClaimDeferral != nil && postClaimDeferralSeconds >= 0 {
		inst.AdvisoryGroupProjectionPostClaimDeferral.Record(ctx, postClaimDeferralSeconds, metric.WithAttributes(attrs...))
	}
	if inst.AdvisoryGroupProjectionWatermarkAge != nil && watermarkAgeSeconds >= 0 {
		inst.AdvisoryGroupProjectionWatermarkAge.Record(ctx, watermarkAgeSeconds, metric.WithAttributes(attrs...))
	}
	if inst.AdvisoryGroupProjectionWatermarkGap != nil && watermarkGapSeconds >= 0 {
		inst.AdvisoryGroupProjectionWatermarkGap.Record(ctx, watermarkGapSeconds, metric.WithAttributes(attrs...))
	}
	if inst.AdvisoryGroupProjectionWatermarkWaits != nil {
		inst.AdvisoryGroupProjectionWatermarkWaits.Add(ctx, 1, metric.WithAttributes(
			AttrDomain(domain), AttrFailureClass(failureClass), AttrAttempt(attemptBucket), AttrOrigin(origin),
		))
	}
}

// RecordAdvisoryGroupWatermarkMarkerLoss counts one winners-watermark
// wait verdict whose prior verdict was a watermark wait but whose
// same-cycle first-deferral marker was missing, unparsable, or
// future-dated (#11089). Prior failure class carries the class of the
// verdict that should have left the marker; reason is one of the
// AdvisoryGroupWatermarkMarkerLoss* constants. A nil Instruments or an
// unregistered counter records nothing, matching sibling handlers.
func (inst *Instruments) RecordAdvisoryGroupWatermarkMarkerLoss(
	ctx context.Context,
	domain string,
	priorFailureClass string,
	reason string,
) {
	if inst == nil || inst.AdvisoryGroupProjectionWatermarkMarkerLoss == nil {
		return
	}
	inst.AdvisoryGroupProjectionWatermarkMarkerLoss.Add(ctx, 1, metric.WithAttributes(
		AttrDomain(domain), AttrFailureClass(priorFailureClass), AttrReason(reason),
	))
}

// RecordAdvisoryGroupWatermarkSweepHold counts one winners-watermark wait
// verdict evaluated under a bounded full winners sweep (#12030). holdState
// must be one of the AdvisoryGroupWatermarkSweepHold* constants. A nil
// Instruments or unregistered counter records nothing.
func (inst *Instruments) RecordAdvisoryGroupWatermarkSweepHold(
	ctx context.Context,
	domain string,
	holdState string,
) {
	if inst == nil || inst.AdvisoryGroupProjectionWatermarkSweepHolds == nil {
		return
	}
	inst.AdvisoryGroupProjectionWatermarkSweepHolds.Add(ctx, 1, metric.WithAttributes(
		AttrDomain(domain), AttrHoldState(holdState),
	))
}

// registerAdvisoryCatalogRollupInstruments registers the #11492 precomputed
// advisory catalog rollup read-route and maintainer signals on inst.
func registerAdvisoryCatalogRollupInstruments(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.AdvisoryCatalogReadRoute, err = meter.Int64Counter(
		"eshu_dp_advisory_catalog_read_route_total",
		metric.WithDescription("Advisory catalog read requests by route (rollup, live_fallback, live_forced) (#11492)"),
	); err != nil {
		return fmt.Errorf("register AdvisoryCatalogReadRoute counter: %w", err)
	}
	if inst.AdvisoryCatalogRollupRuns, err = meter.Int64Counter(
		"eshu_dp_advisory_catalog_rollup_runs_total",
		metric.WithDescription("Advisory catalog rollup maintainer executions by phase (backfill, dirty_drain, full_sweep) and outcome (succeeded, skipped, failed) (#11492)"),
	); err != nil {
		return fmt.Errorf("register AdvisoryCatalogRollupRuns counter: %w", err)
	}
	if inst.AdvisoryCatalogRollupDuration, err = meter.Float64Histogram(
		"eshu_dp_advisory_catalog_rollup_duration_seconds",
		metric.WithDescription("Wall-clock duration of one advisory catalog rollup maintainer pass by phase (#11492)"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(advisoryCatalogRollupDurationBuckets...),
	); err != nil {
		return fmt.Errorf("register AdvisoryCatalogRollupDuration histogram: %w", err)
	}
	if inst.AdvisoryCatalogRollupKeysRecomputed, err = meter.Int64Counter(
		"eshu_dp_advisory_catalog_rollup_keys_recomputed_total",
		metric.WithDescription("Canonical advisory keys recomputed by the advisory catalog rollup maintainer by phase (#11492)"),
	); err != nil {
		return fmt.Errorf("register AdvisoryCatalogRollupKeysRecomputed counter: %w", err)
	}
	if inst.AdvisoryCatalogRollupDirtyRowsDrained, err = meter.Int64Counter(
		"eshu_dp_advisory_catalog_rollup_dirty_rows_drained_total",
		metric.WithDescription("Dirty-scope queue rows drained by the advisory catalog rollup maintainer (#11492)"),
	); err != nil {
		return fmt.Errorf("register AdvisoryCatalogRollupDirtyRowsDrained counter: %w", err)
	}
	if inst.AdvisoryCatalogRollupDirtyQueueDepth, err = meter.Int64Gauge(
		"eshu_dp_advisory_catalog_rollup_dirty_queue_depth",
		metric.WithDescription("Pending rows in advisory_catalog_dirty_scopes after the last maintainer observation (#11492)"),
	); err != nil {
		return fmt.Errorf("register AdvisoryCatalogRollupDirtyQueueDepth gauge: %w", err)
	}
	if inst.AdvisoryCatalogRollupBackfillComplete, err = meter.Int64Gauge(
		"eshu_dp_advisory_catalog_rollup_backfill_complete",
		metric.WithDescription("1 when advisory_catalog_rollup_state.backfill_complete is TRUE for the current contract version, 0 otherwise (#11492)"),
	); err != nil {
		return fmt.Errorf("register AdvisoryCatalogRollupBackfillComplete gauge: %w", err)
	}
	return nil
}
