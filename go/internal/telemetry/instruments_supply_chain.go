// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package telemetry //nolint:filelength // Consolidated instrument registrations for the supply chain domain (#13610); the registry is reviewed as one table per domain, mirroring instruments.go.

import (
	"context"
	"fmt"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// --- Consolidated from instruments_advisory_group_projection.go (issue #13610). ---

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
		metric.WithDescription("Seconds from the advisory-group projection repair-cycle start (COALESCE(reopened_at, created_at)) to the claim that produced the watermark-wait verdict. The pre-claim half of the wait split: queue residency before the handler ever evaluated the row. On retries this measures the latest claim (ClaimedAt is last_attempt_at, overwritten per claim), not the first."),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(advisoryGroupWatermarkWaitBuckets...),
	); err != nil {
		return fmt.Errorf("register AdvisoryGroupProjectionFirstClaimLag histogram: %w", err)
	}
	if inst.AdvisoryGroupProjectionPostClaimDeferral, err = meter.Float64Histogram(
		"eshu_dp_advisory_group_projection_post_claim_deferral_seconds",
		metric.WithDescription("Seconds from the first winners-watermark deferral of the current repair cycle to the verdict. Zero on a first deferral; in steady state past 1800 s the verdict flips to stale. While a bounded full winners resweep is running, the stale bound measures from max(first_deferral, sweep.UpdatedAt) and during post-sweep drain from last_full_completed_at, so this histogram alone no longer decides stale."),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(advisoryGroupWatermarkWaitBuckets...),
	); err != nil {
		return fmt.Errorf("register AdvisoryGroupProjectionPostClaimDeferral histogram: %w", err)
	}
	if inst.AdvisoryGroupProjectionWatermarkAge, err = meter.Float64Histogram(
		"eshu_dp_advisory_group_projection_watermark_age_seconds",
		metric.WithDescription("Seconds from the canonical winners watermark the verdict read to the verdict time. A maintainer stall reads as age growing past 1800 s; a slow-but-advancing maintainer reads as a small age with a positive gap."),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(advisoryGroupWatermarkWaitBuckets...),
	); err != nil {
		return fmt.Errorf("register AdvisoryGroupProjectionWatermarkAge histogram: %w", err)
	}
	if inst.AdvisoryGroupProjectionWatermarkGap, err = meter.Float64Histogram(
		"eshu_dp_advisory_group_projection_watermark_gap_seconds",
		metric.WithDescription("Seconds the canonical winners watermark still trails the repair-cycle bound at the verdict: the per-row E-R the watermark must close before the intent reconciles."),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(advisoryGroupWatermarkWaitBuckets...),
	); err != nil {
		return fmt.Errorf("register AdvisoryGroupProjectionWatermarkGap histogram: %w", err)
	}
	if inst.AdvisoryGroupProjectionWatermarkWaits, err = meter.Int64Counter(
		"eshu_dp_advisory_group_projection_watermark_waits_total",
		metric.WithDescription("Advisory-group projection winners-watermark wait verdicts, by failure class (advisory_group_winners_watermark_not_ready or advisory_group_winners_watermark_stale), attempt bucket (1, 2, 3plus), and closed advisory origin (nvd, ghsa, other). Born-stale churn reads as attempt-1 stale verdicts; a healthy regime reads as not_ready only."),
	); err != nil {
		return fmt.Errorf("register AdvisoryGroupProjectionWatermarkWaits counter: %w", err)
	}
	if inst.AdvisoryGroupProjectionWatermarkMarkerLoss, err = meter.Int64Counter(
		"eshu_dp_advisory_group_projection_watermark_deferral_marker_missing_total",
		metric.WithDescription("Advisory-group projection winners-watermark wait verdicts whose prior failure class was a watermark-wait class but whose same-cycle first-deferral marker was missing, unparsable, or future-dated, by prior failure class and reason. The stale clock restarted at that evaluation; a non-zero rate means deferral markers are being lost between verdicts. Genuine first deferrals, healthy markers, and prior-cycle markers are not counted."),
	); err != nil {
		return fmt.Errorf("register AdvisoryGroupProjectionWatermarkMarkerLoss counter: %w", err)
	}
	if inst.AdvisoryGroupProjectionWatermarkSweepHolds, err = meter.Int64Counter(
		"eshu_dp_advisory_group_projection_watermark_sweep_holds_total",
		metric.WithDescription("Advisory-group projection winners-watermark wait verdicts evaluated under a bounded full winners sweep, by closed hold_state (active_sweep, stalled_sweep, post_sweep_drain). Steady-state deferrals with no active or recent full sweep are not counted."),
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
		metric.WithDescription("Advisory catalog read requests by route (rollup, live_fallback, live_forced)"),
	); err != nil {
		return fmt.Errorf("register AdvisoryCatalogReadRoute counter: %w", err)
	}
	if inst.AdvisoryCatalogRollupRuns, err = meter.Int64Counter(
		"eshu_dp_advisory_catalog_rollup_runs_total",
		metric.WithDescription("Advisory catalog rollup maintainer executions by phase (backfill, dirty_drain, full_sweep) and outcome (succeeded, skipped, failed)"),
	); err != nil {
		return fmt.Errorf("register AdvisoryCatalogRollupRuns counter: %w", err)
	}
	if inst.AdvisoryCatalogRollupDuration, err = meter.Float64Histogram(
		"eshu_dp_advisory_catalog_rollup_duration_seconds",
		metric.WithDescription("Wall-clock duration of one advisory catalog rollup maintainer pass by phase"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(advisoryCatalogRollupDurationBuckets...),
	); err != nil {
		return fmt.Errorf("register AdvisoryCatalogRollupDuration histogram: %w", err)
	}
	if inst.AdvisoryCatalogRollupKeysRecomputed, err = meter.Int64Counter(
		"eshu_dp_advisory_catalog_rollup_keys_recomputed_total",
		metric.WithDescription("Canonical advisory keys recomputed by the advisory catalog rollup maintainer by phase"),
	); err != nil {
		return fmt.Errorf("register AdvisoryCatalogRollupKeysRecomputed counter: %w", err)
	}
	if inst.AdvisoryCatalogRollupDirtyRowsDrained, err = meter.Int64Counter(
		"eshu_dp_advisory_catalog_rollup_dirty_rows_drained_total",
		metric.WithDescription("Dirty-scope queue rows drained by the advisory catalog rollup maintainer"),
	); err != nil {
		return fmt.Errorf("register AdvisoryCatalogRollupDirtyRowsDrained counter: %w", err)
	}
	if inst.AdvisoryCatalogRollupDirtyQueueDepth, err = meter.Int64Gauge(
		"eshu_dp_advisory_catalog_rollup_dirty_queue_depth",
		metric.WithDescription("Pending rows in advisory_catalog_dirty_scopes after the last maintainer observation"),
	); err != nil {
		return fmt.Errorf("register AdvisoryCatalogRollupDirtyQueueDepth gauge: %w", err)
	}
	if inst.AdvisoryCatalogRollupBackfillComplete, err = meter.Int64Gauge(
		"eshu_dp_advisory_catalog_rollup_backfill_complete",
		metric.WithDescription("1 when advisory_catalog_rollup_state.backfill_complete is TRUE for the current contract version, 0 otherwise"),
	); err != nil {
		return fmt.Errorf("register AdvisoryCatalogRollupBackfillComplete gauge: %w", err)
	}
	return nil
}

// --- Consolidated from instruments_ecosystem_dependency_graph.go (issue #13610). ---

// Closed label values for the ecosystem dependency graph read surface. The
// scope label mirrors the route's three validated scopes and the outcome
// label is binary, so neither label can grow with caller input.
const (
	EcosystemDependencyGraphScopePlatform  = "platform"
	EcosystemDependencyGraphScopeConnected = "connected"
	EcosystemDependencyGraphScopeAll       = "all"

	EcosystemDependencyGraphOutcomeOK    = "ok"
	EcosystemDependencyGraphOutcomeError = "error"
)

// registerEcosystemDependencyGraph registers the duration histogram and error
// counter behind GET /api/v0/ecosystem/dependency-graph on inst.
func registerEcosystemDependencyGraph(meter metric.Meter, inst *Instruments) error {
	var err error
	buckets := []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30}
	if inst.EcosystemDependencyGraphDuration, err = meter.Float64Histogram(
		"eshu_dp_ecosystem_dependency_graph_duration_seconds",
		metric.WithDescription("Bounded ecosystem dependency graph read duration, by closed scope and outcome"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(buckets...),
	); err != nil {
		return fmt.Errorf("register EcosystemDependencyGraphDuration histogram: %w", err)
	}
	if inst.EcosystemDependencyGraphErrors, err = meter.Int64Counter(
		"eshu_dp_ecosystem_dependency_graph_errors_total",
		metric.WithDescription("Failed ecosystem dependency graph reads, by closed scope"),
		metric.WithUnit("{read}"),
	); err != nil {
		return fmt.Errorf("register EcosystemDependencyGraphErrors counter: %w", err)
	}
	return nil
}

// RecordEcosystemDependencyGraph records one dependency graph read. Unknown
// scope or outcome values fold into the connected/error defaults so a caller
// bug can never create an unbounded label value. A nil receiver or missing
// instrument records nothing.
func (inst *Instruments) RecordEcosystemDependencyGraph(
	ctx context.Context, scope, outcome string, duration time.Duration,
) {
	if inst == nil {
		return
	}
	switch scope {
	case EcosystemDependencyGraphScopePlatform,
		EcosystemDependencyGraphScopeConnected,
		EcosystemDependencyGraphScopeAll:
	default:
		scope = EcosystemDependencyGraphScopeConnected
	}
	switch outcome {
	case EcosystemDependencyGraphOutcomeOK, EcosystemDependencyGraphOutcomeError:
	default:
		outcome = EcosystemDependencyGraphOutcomeError
	}
	attrs := metric.WithAttributes(
		attribute.String("scope", scope),
		attribute.String("outcome", outcome),
	)
	if inst.EcosystemDependencyGraphDuration != nil {
		inst.EcosystemDependencyGraphDuration.Record(ctx, duration.Seconds(), attrs)
	}
	if outcome == EcosystemDependencyGraphOutcomeError && inst.EcosystemDependencyGraphErrors != nil {
		inst.EcosystemDependencyGraphErrors.Add(ctx, 1, metric.WithAttributes(
			attribute.String("scope", scope),
		))
	}
}

// --- Consolidated from instruments_fanout_read_duration.go (issue #13610). ---

// Fan-out holder read kinds (#10643): the closed set naming which statement
// of the supply-chain impact holder fan-out a read-duration sample measures.
const (
	// FanOutReadKindHolders is the shipped holder statement: one packed chunk
	// of cold ids, or a hot singleton on a port without key ranges. Since
	// #11520 H2 the split read reports its lane instead (holders_hot for a
	// probe-hot singleton, holders_cold for every other shipped statement),
	// so this kind now marks only the long-id fallback statement a hot read
	// runs for a lookup id over 1,024 bytes.
	FanOutReadKindHolders = "holders"
	// FanOutReadKindHoldersHot is one hot-lane holder statement of the #11520
	// H2 split read: a probe-hot singleton id, running the shipped single
	// holder statement text under the same 10 s guard.
	FanOutReadKindHoldersHot = "holders_hot"
	// FanOutReadKindHoldersCold is one cold-lane holder statement of the
	// #11520 H2 split read: a packed cold statement or any other shipped
	// single holder statement that is not a probe-hot singleton, running the
	// shipped statement text under the same 10 s guard.
	FanOutReadKindHoldersCold = "holders_cold"
	// FanOutReadKindHoldersKeyRange is one fact_id key-range statement of a
	// hot singleton id: its cve_id and advisory_id arms over the range and,
	// since #10643 PR 2, its share of the advisory-group member arm as the
	// foreign-member token arm. There is no separate member-arm statement:
	// the former "holders_members" kind is retired and emits nothing.
	FanOutReadKindHoldersKeyRange = "holders_key_range"
	// FanOutReadKindMassProbe is the per-chunk holder-mass probe, and one
	// routing-mass count per probe-hot singleton on a port with the
	// key-range seam (#10972 H2 A2, Lane-1b): both are mass-planning reads
	// feeding the split plan.
	FanOutReadKindMassProbe = "mass_probe"
	// FanOutReadKindHoldersKeyRangeRead is one whole key-range read of a hot
	// singleton id: every key-range statement, which is also how long its
	// REPEATABLE READ snapshot pinned xmin.
	FanOutReadKindHoldersKeyRangeRead = "holders_key_range_read"
	// FanOutReadKindHolderPrefilter is the #10972 queued-holder prefilter: one
	// set read per claim over the collected holder list.
	FanOutReadKindHolderPrefilter = "holder_prefilter"
	// FanOutReadKindInFlightEarly is the in-flight claim read a findings pass
	// takes when its evidence load ends (#10972 D4b, set A).
	FanOutReadKindInFlightEarly = "in_flight_early"
)

// AttrFanOutReadKind returns the kind attribute for the fan-out
// read-duration histogram, on the existing MetricDimensionKind key. v must be
// one of the FanOutReadKind* constants.
func AttrFanOutReadKind(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionKind, v)
}

// registerFanOutReadDurationInstruments registers the #10643 holder fan-out
// read-duration histogram on inst: one sample per holder-read statement, by
// kind (holders, holders_hot and holders_cold for the #11520 H2 lanes,
// holders_key_range, mass_probe,
// holders_key_range_read for a whole key-range read, and holder_prefilter for
// the #10972 queued-holder set read) and
// outcome (ok, read_timeout, read_error). The buckets bracket the 2 s
// per-statement bar and the 10 s statement guard, so p95 against the bar and
// the share of samples at the guard read straight off the histogram. No scope,
// id, or generation label: those are unbounded.
func registerFanOutReadDurationInstruments(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.SupplyChainImpactFanOutReadDuration, err = meter.Float64Histogram(
		"eshu_dp_supply_chain_impact_fanout_read_duration_seconds",
		metric.WithDescription("Supply-chain impact holder fan-out read statement duration in seconds by kind (holders, holders_hot, holders_cold, holders_key_range, mass_probe, holders_key_range_read) and outcome (ok, read_timeout, read_error)"),
		metric.WithExplicitBucketBoundaries(0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2, 5, 10, 30, 60, 180),
	); err != nil {
		return fmt.Errorf("register SupplyChainImpactFanOutReadDuration histogram: %w", err)
	}
	return nil
}

// --- Consolidated from instruments_fanout_read_site.go (issue #13610). ---

// Fan-out read sites (#10564 H): the closed set naming which read of the
// supply-chain impact holder fan-out failed. The holder lookup is one
// statement per site entry here (the H3 pair-union), so the three lookup
// arms share the holders site.
const (
	// FanOutReadSiteHolders is the CVE/advisory/member holder lookup.
	FanOutReadSiteHolders = "holders"
	// FanOutReadSiteHolderPrefilter is the #10972 set read that drops holders
	// whose active-generation item is already pending or retrying.
	FanOutReadSiteHolderPrefilter = "holder_prefilter"
	// FanOutReadSiteInFlight is the claimed-or-running queue-state read.
	FanOutReadSiteInFlight = "in_flight"
	// FanOutReadSiteInFlightEarly is the in-flight claim read a findings pass
	// takes when its evidence load ends (#10972 D4b). Its failure never fails
	// the pass: the fan-out then flags every in-flight claim.
	FanOutReadSiteInFlightEarly = "in_flight_early"
	// FanOutReadSiteManifestGeneration is the #9874 manifest generation read.
	FanOutReadSiteManifestGeneration = "manifest_generation"
	// FanOutReadSitePackage is the #9874/#10061 package-keyed holder read.
	FanOutReadSitePackage = "package"
	// FanOutReadSiteRepository is the #10059 repository-keyed holder read.
	FanOutReadSiteRepository = "repository"
)

// AttrFanOutReadSite returns a site attribute for the holder fan-out
// counter's read outcomes. v must be one of the FanOutReadSite* constants.
func AttrFanOutReadSite(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionSite, v)
}

// --- Consolidated from instruments_package_manifest_dependency_read.go (issue #13610). ---

// registerPackageManifestDependencyReadInstruments registers the per-read
// wall-time and page-count histograms of the paged manifest dependency read
// (#9586) on inst.
func registerPackageManifestDependencyReadInstruments(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.PackageManifestDependencyReadDuration, err = meter.Float64Histogram(
		"eshu_dp_package_manifest_dependency_read_seconds",
		metric.WithDescription("Wall time of one completed manifest dependency read across all of its keyset pages, by read (plain or maven_family)"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60),
	); err != nil {
		return fmt.Errorf("register PackageManifestDependencyReadDuration histogram: %w", err)
	}
	if inst.PackageManifestDependencyReadPages, err = meter.Int64Histogram(
		"eshu_dp_package_manifest_dependency_read_pages",
		metric.WithDescription("Keyset pages one completed manifest dependency read issued, by read (plain or maven_family)"),
		metric.WithExplicitBucketBoundaries(1, 2, 3, 5, 10, 20, 50, 100, 200, 500, 1000),
	); err != nil {
		return fmt.Errorf("register PackageManifestDependencyReadPages histogram: %w", err)
	}
	if inst.PackageManifestDependencyReadDeltaUnion, err = meter.Int64Counter(
		"eshu_dp_package_manifest_dependency_read_delta_union_total",
		metric.WithDescription("Delta-base union decisions of manifest dependency reads, one per delta-active scope a read reached (union_resolve_failed: once per failed read), by read and outcome"),
	); err != nil {
		return fmt.Errorf("register PackageManifestDependencyReadDeltaUnion counter: %w", err)
	}
	return nil
}

// --- Consolidated from instruments_repo_dependency_replay.go (issue #13610). ---

// Closed reason values for eshu_dp_repo_dependency_replay_skipped_total.
const (
	// RepoDependencyReplaySkipInactiveGeneration marks a workload
	// materialization replay request whose generation is no longer the active
	// generation of its scope, so there is nothing left to replay.
	RepoDependencyReplaySkipInactiveGeneration = "inactive_generation"
)

// Closed reason values for eshu_dp_repo_dependency_generation_anomalies_total.
const (
	// RepoDependencyAnomalySupersededItemOnActiveGeneration marks a replay
	// request on the scope's active generation whose stable
	// workload-materialization work item is terminally superseded. The queue
	// never revives it, so the request fails the cycle closed.
	RepoDependencyAnomalySupersededItemOnActiveGeneration = "superseded_item_on_active_generation"
	// RepoDependencyAnomalyUnscheduledFencedReplayOnActiveGeneration marks a
	// fenced workload replay on the scope's active generation that the queue
	// could not schedule for a generic or unexpected reason (such as a failed
	// or missing item, or a boolean-only replayer). Superseded and dead-lettered
	// items reported by an outcome-aware replayer use their dedicated reasons.
	// The cycle fails closed and quarantines the partition lease.
	RepoDependencyAnomalyUnscheduledFencedReplayOnActiveGeneration = "unscheduled_fenced_replay_on_active_generation"
	// RepoDependencyAnomalyDeadLetteredItemOnActiveGeneration marks an
	// active-generation repo-dependency acceptance unit deferred because its
	// target workload-materialization work item is dead_lettered (#11874).
	// Only that acceptance unit is deferred and its intents stay pending; the
	// partition lease is released cleanly without quarantine so healthy
	// repositories in the same partition keep projecting.
	RepoDependencyAnomalyDeadLetteredItemOnActiveGeneration = "dead_lettered_item_on_active_generation"
	// RepoDependencyAnomalyInactiveAcceptedGeneration marks active repo
	// dependency rows whose accepted generation is no longer the scope's
	// active generation. The rows still project; the counter only makes the
	// stale acceptance visible.
	RepoDependencyAnomalyInactiveAcceptedGeneration = "inactive_accepted_generation"
)

// registerRepoDependencyReplayCounters registers the repo-dependency replay
// skip and generation-anomaly counters (#7670) on inst. The runner owes a
// workload-materialization replay for every scope generation its cycle wrote
// edges for, but the acceptance row it reads is not rewritten when a
// generation is retired, so a retired generation has nothing left to replay.
// The skip counter makes that visible instead of quarantining the lane; the
// anomaly counter marks the states that still fail closed, defer one unit, or
// still project.
func registerRepoDependencyReplayCounters(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.RepoDependencyReplaySkipped, err = meter.Int64Counter(
		"eshu_dp_repo_dependency_replay_skipped_total",
		metric.WithDescription("Repo-dependency workload-materialization replay requests skipped because their generation is no longer the scope's active generation, by reason (inactive_generation)"),
	); err != nil {
		return fmt.Errorf("register RepoDependencyReplaySkipped counter: %w", err)
	}
	if inst.RepoDependencyGenerationAnomalies, err = meter.Int64Counter(
		"eshu_dp_repo_dependency_generation_anomalies_total",
		metric.WithDescription("Repo-dependency generation states that need an operator's eye, by reason (superseded_item_on_active_generation and unscheduled_fenced_replay_on_active_generation fail the cycle closed; dead_lettered_item_on_active_generation defers only the affected acceptance unit without lease quarantine; inactive_accepted_generation counts rows that still project)"),
	); err != nil {
		return fmt.Errorf("register RepoDependencyGenerationAnomalies counter: %w", err)
	}
	return nil
}

// --- Consolidated from instruments_supply_chain_graph.go (issue #13610). ---

// Supply-chain graph write outcomes (#12258), recorded on the outcome
// dimension of eshu_dp_supply_chain_graph_writes_total. The value set is
// closed; the family dimension is the closed graph family set
// (sbom_attestation_graph, cicd_graph, security_alert_graph,
// advisory_group_impact).
const (
	// SupplyChainGraphOutcomeEdgesDesired counts edges the builder decided
	// from exact evidence, before any write.
	SupplyChainGraphOutcomeEdgesDesired = "edges_desired"
	// SupplyChainGraphOutcomeAmbiguousSkipped counts edges withheld because
	// the evidence disagreed (two digests, repositories, environments, or
	// advisory sets for one node).
	SupplyChainGraphOutcomeAmbiguousSkipped = "ambiguous_skipped"
	// SupplyChainGraphOutcomeUndecodableSkipped counts own facts that failed
	// decode; the hosting handler's read-model projector quarantines them.
	SupplyChainGraphOutcomeUndecodableSkipped = "undecodable_skipped"
	// SupplyChainGraphOutcomeUnresolvedSkipped counts decoded evidence that
	// names no exact anchor identity, so no edge is guessed: an SBOM
	// component with no package_id and no parseable purl, or a security
	// alert whose provider repository resolves to no canonical repository.
	// An ambiguous repository counts as ambiguous_skipped.
	SupplyChainGraphOutcomeUnresolvedSkipped = "unresolved_skipped"
	// SupplyChainGraphOutcomeNodesCreated counts nodes the write created.
	SupplyChainGraphOutcomeNodesCreated = "nodes_created"
	// SupplyChainGraphOutcomeNodesDeleted counts nodes tombstones deleted.
	SupplyChainGraphOutcomeNodesDeleted = "nodes_deleted"
	// SupplyChainGraphOutcomeEdgesCreated counts edges the write created. A
	// desired edge whose anchor node is absent creates nothing.
	SupplyChainGraphOutcomeEdgesCreated = "edges_created"
	// SupplyChainGraphOutcomeEdgesDeleted counts stale edges retracted.
	SupplyChainGraphOutcomeEdgesDeleted = "edges_deleted"
	// SupplyChainGraphOutcomeFenceRejected counts node updates and node
	// deletions the stored node's generation-aware fence outranked, so the
	// write left the node unchanged (#12769). A steady non-zero rate for a
	// family whose generations keep advancing means stale leases or late
	// retries are arriving; a frozen projection shows here, not as an error.
	SupplyChainGraphOutcomeFenceRejected = "fence_rejected"
	// SupplyChainGraphOutcomeFailed counts writes that returned an error.
	SupplyChainGraphOutcomeFailed = "failed"
	// GraphBridgeOutcomeExact counts incident-security-finding edges an
	// exact finding key proved (#12857), on the bridge counter.
	GraphBridgeOutcomeExact = "exact"
	// GraphBridgeOutcomeDerived counts incident-security-finding edges the
	// bounded account/type/time derivation proved (#12857).
	GraphBridgeOutcomeDerived = "derived"
	// GraphBridgeOutcomeUnlinked counts incidents no tier linked (#12857):
	// the honest negative, distinct from ambiguous_skipped.
	GraphBridgeOutcomeUnlinked = "unlinked"
)

// registerSupplyChainGraphInstruments registers the #12258 graph write
// counter and the #12263 graph bridge counter on inst, labeled only by the
// closed family and outcome sets.
func registerSupplyChainGraphInstruments(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.SupplyChainGraphWrites, err = meter.Int64Counter(
		"eshu_dp_supply_chain_graph_writes_total",
		metric.WithDescription("Supply-chain graph projection outcomes by family (sbom_attestation_graph, cicd_graph, security_alert_graph, advisory_group_impact) and outcome (edges_desired, ambiguous_skipped, undecodable_skipped, unresolved_skipped, nodes_created, nodes_deleted, edges_created, edges_deleted, fence_rejected, failed)"),
	); err != nil {
		return fmt.Errorf("register SupplyChainGraphWrites counter: %w", err)
	}
	if inst.GraphBridgeWrites, err = meter.Int64Counter(
		"eshu_dp_graph_bridge_writes_total",
		metric.WithDescription("/ graph bridge projection outcomes by family (work_item_graph, incident_work_item_tracking, documentation_document_graph, incident_security_finding) and outcome (edges_desired, ambiguous_skipped, undecodable_skipped, unresolved_skipped, nodes_created, nodes_deleted, edges_created, edges_deleted, fence_rejected, failed, exact, derived, unlinked)"),
	); err != nil {
		return fmt.Errorf("register GraphBridgeWrites counter: %w", err)
	}
	if inst.ServiceStorySectionWithheld, err = meter.Int64Counter(
		"eshu_dp_service_story_section_withheld_total",
		metric.WithDescription("Bounded service-story sections withheld for scoped callers by family (cloud_resources, vault_access_paths) and reason (uncorrelated_cloud_resources_withheld_for_scoped_token, vault_access_paths_require_unscoped_or_scope_grant)"),
	); err != nil {
		return fmt.Errorf("register ServiceStorySectionWithheld counter: %w", err)
	}
	return nil
}

// RecordServiceStorySectionWithheld increments ServiceStorySectionWithheld for
// a closed family (cloud_resources, vault_access_paths) and closed reason.
func (i *Instruments) RecordServiceStorySectionWithheld(ctx context.Context, section, reason string) {
	if i == nil || i.ServiceStorySectionWithheld == nil {
		return
	}
	i.ServiceStorySectionWithheld.Add(ctx, 1, metric.WithAttributes(
		AttrOwnershipFamily(section),
		AttrReason(reason),
	))
}

// RecordGraphBridgeWrites adds count to GraphBridgeWrites (#12263, #12857) for
// a closed family (work_item_graph, incident_work_item_tracking,
// documentation_document_graph, incident_security_finding) and a
// SupplyChainGraphOutcome* or GraphBridgeOutcome* outcome (including exact,
// derived, unlinked). A non-positive count records nothing.
func (i *Instruments) RecordGraphBridgeWrites(ctx context.Context, family, outcome string, count int64) {
	if i == nil || i.GraphBridgeWrites == nil || count <= 0 {
		return
	}
	i.GraphBridgeWrites.Add(ctx, count, metric.WithAttributes(AttrOwnershipFamily(family), AttrOutcome(outcome)))
}

// RecordSupplyChainGraphWrites adds count to SupplyChainGraphWrites for a
// closed family and outcome. A non-positive count records nothing.
func (i *Instruments) RecordSupplyChainGraphWrites(ctx context.Context, family, outcome string, count int64) {
	if i == nil || i.SupplyChainGraphWrites == nil || count <= 0 {
		return
	}
	i.SupplyChainGraphWrites.Add(ctx, count, metric.WithAttributes(AttrOwnershipFamily(family), AttrOutcome(outcome)))
}

// --- Consolidated from instruments_supply_chain_impact_asset_dirty_triggers.go (issue #13610). ---

// Closed outcome labels for eshu_dp_supply_chain_impact_asset_dirty_triggers_enqueued_total.
const (
	// SupplyChainImpactAssetDirtyTriggerOutcomeInserted counts a newly created
	// coalesced dirty-trigger row for an asset scope.
	SupplyChainImpactAssetDirtyTriggerOutcomeInserted = "inserted"
	// SupplyChainImpactAssetDirtyTriggerOutcomeCoalesced counts a trigger folded
	// into an existing dirty-trigger row (either in-batch or via ON CONFLICT).
	SupplyChainImpactAssetDirtyTriggerOutcomeCoalesced = "coalesced"
	// SupplyChainImpactAssetDirtyTriggerOutcomeError counts a failed enqueue call.
	SupplyChainImpactAssetDirtyTriggerOutcomeError = "error"
)

// Closed outcome labels for eshu_dp_supply_chain_impact_asset_dirty_triggers_completed_total.
const (
	// SupplyChainImpactAssetDirtyTriggerCompleteOutcomeCompleted counts a CAS
	// delete that matched the observed dirty_version and removed the row.
	SupplyChainImpactAssetDirtyTriggerCompleteOutcomeCompleted = "completed"
	// SupplyChainImpactAssetDirtyTriggerCompleteOutcomeRequeued counts a CAS
	// delete that matched 0 rows because a concurrent update bumped dirty_version
	// while the worker still owned the claim lease (preserving the wake for a
	// follow-up pass after ReleaseAssetDirtyTriggerClaim succeeded).
	SupplyChainImpactAssetDirtyTriggerCompleteOutcomeRequeued = "requeued"
	// SupplyChainImpactAssetDirtyTriggerCompleteOutcomeLeaseLost counts a claimed
	// CAS delete that matched 0 rows because the worker no longer owned the lease
	// (expired/taken over or completed+reinserted ABA), confirmed when
	// ReleaseAssetDirtyTriggerClaim also matched 0 rows.
	SupplyChainImpactAssetDirtyTriggerCompleteOutcomeLeaseLost = "lease_lost"
	// SupplyChainImpactAssetDirtyTriggerCompleteOutcomeError counts a failed CAS
	// delete or post-miss lease release call.
	SupplyChainImpactAssetDirtyTriggerCompleteOutcomeError = "error"
)

// Closed target and outcome labels for #11943 Stage 2B-1 catalog/asset index
// sync, invalidation, and evaluation-mode telemetry.
const (
	SupplyChainImpactCatalogIndexTargetVulnCatalog = "vuln_catalog"
	SupplyChainImpactCatalogIndexTargetAssetKeys   = "asset_keys"

	SupplyChainImpactCatalogIndexSyncOutcomeWritten = "written"
	SupplyChainImpactCatalogIndexSyncOutcomeDeleted = "deleted"
	SupplyChainImpactCatalogIndexSyncOutcomeError   = "error"

	SupplyChainImpactAssetInvalidationSourcePackageIndex    = "package_index"
	SupplyChainImpactAssetInvalidationSourceCPEIndex        = "cpe_index"
	SupplyChainImpactAssetInvalidationSourceWinnersCVEOwner = "winners_cve_owner"
	SupplyChainImpactAssetInvalidationSourceTotal           = "total"

	SupplyChainImpactEvalModeLegacy                  = "legacy"
	SupplyChainImpactEvalModeAssetOwned              = "asset_owned"
	SupplyChainImpactEvalModeVulnIntelCutover        = "vuln_intel_cutover"
	SupplyChainImpactEvalModeVulnIntelCutoverRefused = "vuln_intel_cutover_refused"
)

// registerSupplyChainImpactAssetDirtyTriggerInstruments registers the #11943
// Stage 1 coalesced asset dirty-trigger and Stage 2B-1 catalog/asset index
// signals on inst. No label carries a scope, repository, or CVE id.
func registerSupplyChainImpactAssetDirtyTriggerInstruments(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.SupplyChainImpactAssetDirtyTriggersEnqueued, err = meter.Int64Counter(
		"eshu_dp_supply_chain_impact_asset_dirty_triggers_enqueued_total",
		metric.WithDescription("Supply-chain impact coalesced asset dirty triggers enqueued, by outcome (inserted, coalesced, error)."),
	); err != nil {
		return fmt.Errorf("register SupplyChainImpactAssetDirtyTriggersEnqueued counter: %w", err)
	}
	if inst.SupplyChainImpactAssetDirtyTriggersCompleted, err = meter.Int64Counter(
		"eshu_dp_supply_chain_impact_asset_dirty_triggers_completed_total",
		metric.WithDescription("Supply-chain impact asset dirty-trigger CAS completion attempts, by outcome (completed, requeued, lease_lost, error)."),
	); err != nil {
		return fmt.Errorf("register SupplyChainImpactAssetDirtyTriggersCompleted counter: %w", err)
	}
	if inst.SupplyChainImpactAssetDirtyTriggersBacklogDepth, err = meter.Int64Gauge(
		"eshu_dp_supply_chain_impact_asset_dirty_triggers_backlog_depth",
		metric.WithDescription("Current number of pending coalesced rows in supply_chain_impact_asset_dirty_triggers."),
	); err != nil {
		return fmt.Errorf("register SupplyChainImpactAssetDirtyTriggersBacklogDepth gauge: %w", err)
	}
	if inst.SupplyChainImpactCatalogIndexSyncDuration, err = meter.Float64Histogram(
		"eshu_dp_supply_chain_impact_catalog_index_sync_duration_seconds",
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60),
		metric.WithDescription("Wall-clock duration of normalized vulnerability catalog and asset key index sync transactions, by target (vuln_catalog, asset_keys)."),
	); err != nil {
		return fmt.Errorf("register SupplyChainImpactCatalogIndexSyncDuration histogram: %w", err)
	}
	if inst.SupplyChainImpactCatalogIndexSyncRows, err = meter.Int64Counter(
		"eshu_dp_supply_chain_impact_catalog_index_sync_rows_total",
		metric.WithDescription("Rows written or deleted during normalized catalog and asset key index syncs, by target and outcome."),
	); err != nil {
		return fmt.Errorf("register SupplyChainImpactCatalogIndexSyncRows counter: %w", err)
	}
	if inst.SupplyChainImpactAssetInvalidationTargets, err = meter.Int64Counter(
		"eshu_dp_supply_chain_impact_asset_invalidation_targets_total",
		metric.WithDescription("Impacted asset scopes identified by set-based catalog-to-asset invalidation, by source (package_index, cpe_index, winners_cve_owner, total)."),
	); err != nil {
		return fmt.Errorf("register SupplyChainImpactAssetInvalidationTargets counter: %w", err)
	}
	if inst.SupplyChainImpactEvaluationMode, err = meter.Int64Counter(
		"eshu_dp_supply_chain_impact_evaluation_mode_total",
		metric.WithDescription("Supply-chain impact reducer passes executed, by closed evaluation mode (legacy, asset_owned, vuln_intel_cutover, vuln_intel_cutover_refused)."),
	); err != nil {
		return fmt.Errorf("register SupplyChainImpactEvaluationMode counter: %w", err)
	}
	if inst.SupplyChainImpactAssetIndexBackfillComplete, err = meter.Int64Gauge(
		"eshu_dp_supply_chain_impact_asset_index_backfill_complete",
		metric.WithDescription("Whether the Stage 2B-1 catalog and asset key index backfill markers have converged (1=complete, 0=incomplete)."),
	); err != nil {
		return fmt.Errorf("register SupplyChainImpactAssetIndexBackfillComplete gauge: %w", err)
	}
	return nil
}

// RecordSupplyChainImpactAssetDirtyTriggersEnqueued records count enqueued or
// coalesced asset dirty triggers under outcome. Nil-safe and ignores non-positive counts.
func (i *Instruments) RecordSupplyChainImpactAssetDirtyTriggersEnqueued(ctx context.Context, outcome string, count int64) {
	if i == nil || i.SupplyChainImpactAssetDirtyTriggersEnqueued == nil || count <= 0 {
		return
	}
	i.SupplyChainImpactAssetDirtyTriggersEnqueued.Add(ctx, count, metric.WithAttributes(AttrOutcome(outcome)))
}

// RecordSupplyChainImpactAssetDirtyTriggersCompleted records count CAS delete
// outcomes (completed, requeued, lease_lost, error) for asset dirty triggers. Nil-safe.
func (i *Instruments) RecordSupplyChainImpactAssetDirtyTriggersCompleted(ctx context.Context, outcome string, count int64) {
	if i == nil || i.SupplyChainImpactAssetDirtyTriggersCompleted == nil || count <= 0 {
		return
	}
	i.SupplyChainImpactAssetDirtyTriggersCompleted.Add(ctx, count, metric.WithAttributes(AttrOutcome(outcome)))
}

// RecordSupplyChainImpactAssetDirtyTriggersBacklogDepth records the current
// pending row count in supply_chain_impact_asset_dirty_triggers. Nil-safe.
func (i *Instruments) RecordSupplyChainImpactAssetDirtyTriggersBacklogDepth(ctx context.Context, depth int64) {
	if i == nil || i.SupplyChainImpactAssetDirtyTriggersBacklogDepth == nil || depth < 0 {
		return
	}
	i.SupplyChainImpactAssetDirtyTriggersBacklogDepth.Record(ctx, depth)
}

// RecordSupplyChainImpactCatalogIndexSyncDuration records the duration of a
// normalized catalog or asset key index sync transaction. Nil-safe.
func (i *Instruments) RecordSupplyChainImpactCatalogIndexSyncDuration(ctx context.Context, target string, d time.Duration) {
	if i == nil || i.SupplyChainImpactCatalogIndexSyncDuration == nil || d < 0 {
		return
	}
	i.SupplyChainImpactCatalogIndexSyncDuration.Record(ctx, d.Seconds(), metric.WithAttributes(attribute.String("target", target)))
}

// RecordSupplyChainImpactCatalogIndexSyncRows counts rows synced in a catalog
// or asset key index transaction under closed target and outcome labels. Nil-safe.
func (i *Instruments) RecordSupplyChainImpactCatalogIndexSyncRows(ctx context.Context, target, outcome string, count int64) {
	if i == nil || i.SupplyChainImpactCatalogIndexSyncRows == nil || count <= 0 {
		return
	}
	i.SupplyChainImpactCatalogIndexSyncRows.Add(ctx, count, metric.WithAttributes(
		attribute.String("target", target),
		AttrOutcome(outcome),
	))
}

// RecordSupplyChainImpactAssetInvalidationTargets counts impacted asset scopes
// matched by set-based catalog-to-asset invalidation under source. Nil-safe.
func (i *Instruments) RecordSupplyChainImpactAssetInvalidationTargets(ctx context.Context, source string, count int64) {
	if i == nil || i.SupplyChainImpactAssetInvalidationTargets == nil || count <= 0 {
		return
	}
	i.SupplyChainImpactAssetInvalidationTargets.Add(ctx, count, metric.WithAttributes(AttrSource(source)))
}

// RecordSupplyChainImpactEvaluationMode counts one supply_chain_impact pass
// under its closed evaluation mode. Nil-safe.
func (i *Instruments) RecordSupplyChainImpactEvaluationMode(ctx context.Context, mode string) {
	if i == nil || i.SupplyChainImpactEvaluationMode == nil {
		return
	}
	i.SupplyChainImpactEvaluationMode.Add(ctx, 1, metric.WithAttributes(attribute.String("mode", mode)))
}

// RecordSupplyChainImpactAssetIndexBackfillComplete sets the Stage 2B-1 index
// backfill readiness gauge (1=complete, 0=incomplete). Nil-safe.
func (i *Instruments) RecordSupplyChainImpactAssetIndexBackfillComplete(ctx context.Context, complete bool) {
	if i == nil || i.SupplyChainImpactAssetIndexBackfillComplete == nil {
		return
	}
	var value int64
	if complete {
		value = 1
	}
	i.SupplyChainImpactAssetIndexBackfillComplete.Record(ctx, value)
}

// --- Consolidated from instruments_supply_chain_impact_fanout_site.go (issue #13610). ---

// MetricDimensionFanOutSite labels eshu_dp_supply_chain_impact_fanout_site_duration_seconds
// with the part of the holder fan-out that took the time (#10972). It is a
// separate key from the `site` label of the fan-out counter's read failures,
// which names the read that failed, not where the pass spent its time.
const MetricDimensionFanOutSite = "fanout_site"

// Fan-out time sites (#10972). One fan-out pass reports the total time it
// spent in each site it entered. The set is closed; SupplyChainImpactFanOutSites
// lists it.
const (
	// SupplyChainImpactFanOutSiteInFlightEarly is the load-end in-flight read
	// (set A of the D4b narrowing, #10972) that runs before the writer. It is
	// reported with the fan-out pass it feeds; a pass that took no set A read
	// (a one-hop rerun) reports nothing for it.
	SupplyChainImpactFanOutSiteInFlightEarly = "in_flight_early"
	// SupplyChainImpactFanOutSiteInFlightRead is the claimed-or-running queue
	// state read that finds the holders to flag.
	SupplyChainImpactFanOutSiteInFlightRead = "inflight_read"
	// SupplyChainImpactFanOutSiteHolderReads is every holder lookup statement
	// of the pass (the packed, split and key-range reads).
	SupplyChainImpactFanOutSiteHolderReads = "holder_reads"
	// SupplyChainImpactFanOutSiteHolderPrefilter is the one set read that drops
	// the holders whose queued pass already covers the stamp (#10972).
	SupplyChainImpactFanOutSiteHolderPrefilter = "holder_prefilter"
	// SupplyChainImpactFanOutSiteReopenLoop is the per-holder reopen or
	// replay-flag writes.
	SupplyChainImpactFanOutSiteReopenLoop = "reopen_loop"
	// SupplyChainImpactFanOutSiteStateUpdate is the replay-flag clear and the
	// calling item's fan-out state write.
	SupplyChainImpactFanOutSiteStateUpdate = "state_update"
)

// SupplyChainImpactFanOutSites returns the closed fan-out time site set.
func SupplyChainImpactFanOutSites() []string {
	return []string{
		SupplyChainImpactFanOutSiteInFlightEarly,
		SupplyChainImpactFanOutSiteInFlightRead,
		SupplyChainImpactFanOutSiteHolderReads,
		SupplyChainImpactFanOutSiteHolderPrefilter,
		SupplyChainImpactFanOutSiteReopenLoop,
		SupplyChainImpactFanOutSiteStateUpdate,
	}
}

// AttrSupplyChainImpactFanOutSite returns the fan-out time site attribute. v
// is one of the SupplyChainImpactFanOutSite* constants.
func AttrSupplyChainImpactFanOutSite(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionFanOutSite, v)
}

// registerSupplyChainImpactFanOutSiteInstruments registers the #10972 fan-out
// site duration histogram on inst: one sample per site a fan-out pass entered,
// valued at the pass's total time in that site. The buckets bracket the 2 s
// per-statement bar and the 10 s statement guard of the read-duration
// histogram, out to the minutes a hot fan-out can take. No scope, holder or
// CVE id is a label.
func registerSupplyChainImpactFanOutSiteInstruments(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.SupplyChainImpactFanOutSiteDuration, err = meter.Float64Histogram(
		"eshu_dp_supply_chain_impact_fanout_site_duration_seconds",
		metric.WithDescription("Supply-chain impact holder fan-out time in seconds by site (in_flight_early, inflight_read, holder_reads, holder_prefilter, reopen_loop, state_update), one sample per site a pass entered"),
		metric.WithExplicitBucketBoundaries(0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2, 5, 10, 30, 60, 180),
	); err != nil {
		return fmt.Errorf("register SupplyChainImpactFanOutSiteDuration histogram: %w", err)
	}
	return nil
}

// registerSupplyChainImpactFanOutSite appends the fan-out site metric
// dimension key (#10972).
func registerSupplyChainImpactFanOutSite() {
	metricDimensionKeys = append(metricDimensionKeys, MetricDimensionFanOutSite)
}

// --- Consolidated from instruments_supply_chain_impact_fence.go (issue #13610). ---

// goFenceAdvisoryLockWaitBuckets spans a fence wait from an uncontended grant
// (microseconds) to its 2 s lock timeout and a little past, so a timeout lands in
// the last finite bucket.
var goFenceAdvisoryLockWaitBuckets = []float64{0.0005, 0.001, 0.005, 0.025, 0.1, 0.25, 0.5, 1, 1.5, 2, 2.5, 5}

// supplyChainImpactWriteTxBuckets spans an impact write transaction from a few
// milliseconds (an unchanged replay) to past the minute a pass takes on a loaded
// database, so the tail that decides the fence's wait and the abort cost is visible.
var supplyChainImpactWriteTxBuckets = []float64{0.01, 0.05, 0.1, 0.25, 0.5, 1, 2, 5, 10, 20, 30, 60, 120, 300}

// supplyChainImpactGoEvidenceLockWaitBuckets spans a pass's wait for the shared
// go-evidence lock from an uncontended grant to a wait behind a fence and a few of
// the passes that queued ahead of it.
var supplyChainImpactGoEvidenceLockWaitBuckets = []float64{0.0005, 0.001, 0.005, 0.025, 0.1, 0.25, 0.5, 1, 2, 5, 10, 30, 60}

// registerSupplyChainImpactFenceInstruments registers the go-evidence fence
// signals of #11327 on inst, called from registerSupplyChainImpactSupportsInstruments.
//
//   - eshu_dp_supply_chain_impact_go_evidence_recheck_aborts_total{reason}: passes
//     aborted at the end of their write transaction because the Go evidence they
//     loaded went stale (reason generation_changed) or the shared go-evidence
//     lock timed out behind a fence (reason lock_timeout). Each one retries
//     without spending an attempt.
//
//   - eshu_dp_go_fence_advisory_lock_timeouts_total: Go-modules fence attempts
//     that hit the lock timeout waiting for the exclusive go-evidence advisory
//     lock behind an in-flight pass. Nothing was detached.
//
//   - eshu_dp_go_fence_advisory_lock_wait_seconds: wall time the fence waited
//     for the exclusive lock, granted or timed out. The tail is the longest
//     pass write transaction that held the shared lock.
//
//   - eshu_dp_supply_chain_impact_write_tx_duration_seconds{outcome}: wall time
//     of one impact write transaction, begin to commit or rollback, by outcome
//     (committed, rolled_back, recheck_aborted).
//
//   - eshu_dp_supply_chain_impact_go_evidence_lock_wait_seconds: wall time a
//     pass spent in the closing statements after its first shared go-evidence
//     advisory lock. Passes with no resolved Go scope record nothing.
//
// No label carries a scope, repository, canonical key or CVE.
func registerSupplyChainImpactFenceInstruments(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.SupplyChainImpactGoEvidenceRecheckAborts, err = meter.Int64Counter(
		"eshu_dp_supply_chain_impact_go_evidence_recheck_aborts_total",
		metric.WithDescription("Supply-chain impact passes aborted at the end of their write transaction, so their writes rolled back, because the Go evidence they loaded no longer names its go scope's active generation (reason generation_changed) or the shared go-evidence lock timed out behind a fence (reason lock_timeout). Each one retries without spending an attempt; the retry reloads the evidence."),
	); err != nil {
		return fmt.Errorf("register SupplyChainImpactGoEvidenceRecheckAborts counter: %w", err)
	}
	if inst.GoFenceAdvisoryLockTimeouts, err = meter.Int64Counter(
		"eshu_dp_go_fence_advisory_lock_timeouts_total",
		metric.WithDescription("Go-modules fence attempts that hit the lock timeout (SQLSTATE 55P03) waiting for the exclusive go-evidence advisory lock behind an in-flight supply-chain impact pass. Nothing was detached; the coordinator retries the page. No labels."),
	); err != nil {
		return fmt.Errorf("register GoFenceAdvisoryLockTimeouts counter: %w", err)
	}
	if inst.GoFenceAdvisoryLockWait, err = meter.Float64Histogram(
		"eshu_dp_go_fence_advisory_lock_wait_seconds",
		metric.WithDescription("Wall time the Go-modules fence waited for the exclusive go-evidence advisory lock, granted or timed out. The tail is the longest supply-chain impact pass write transaction that held the shared lock. No labels."),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(goFenceAdvisoryLockWaitBuckets...),
	); err != nil {
		return fmt.Errorf("register GoFenceAdvisoryLockWait histogram: %w", err)
	}
	if inst.SupplyChainImpactWriteTxDuration, err = meter.Float64Histogram(
		"eshu_dp_supply_chain_impact_write_tx_duration_seconds",
		metric.WithDescription("Wall time of one supply-chain impact write transaction, begin to commit or rollback, by outcome: committed, rolled_back (any failure) or recheck_aborted (the go-evidence recheck refused it, so the whole transaction was spent for nothing). The tail is how long a Go-modules fence can wait behind a pass and how much work an abort throws away."),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(supplyChainImpactWriteTxBuckets...),
	); err != nil {
		return fmt.Errorf("register SupplyChainImpactWriteTxDuration histogram: %w", err)
	}
	if inst.SupplyChainImpactGoEvidenceLockWait, err = meter.Float64Histogram(
		"eshu_dp_supply_chain_impact_go_evidence_lock_wait_seconds",
		metric.WithDescription("Wall time a supply-chain impact pass spent in the closing statements that follow its first shared go-evidence advisory lock: taking the locks, granted or refused, and its owed marker, which can wait on its work-item row. A tail means passes queue behind a Go-modules fence or a stalled marker, and is the time a fence can wait behind the pass. Passes with no resolved Go scope record nothing. No labels."),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(supplyChainImpactGoEvidenceLockWaitBuckets...),
	); err != nil {
		return fmt.Errorf("register SupplyChainImpactGoEvidenceLockWait histogram: %w", err)
	}
	return nil
}

// RecordSupplyChainImpactGoEvidenceRecheckAbort counts one pass aborted at the end of its
// write transaction (its writes rolled back) because its loaded Go evidence went stale (#11327). reason is one of the
// supplychaincore.GoEvidenceCause values; it is a closed set, so no scope or
// generation reaches the metric. It is safe on a nil receiver.
func (i *Instruments) RecordSupplyChainImpactGoEvidenceRecheckAbort(ctx context.Context, reason string) {
	if i == nil || i.SupplyChainImpactGoEvidenceRecheckAborts == nil {
		return
	}
	i.SupplyChainImpactGoEvidenceRecheckAborts.Add(ctx, 1, metric.WithAttributes(AttrReason(reason)))
}

// RecordGoFenceAdvisoryLockWait records how long the Go-modules fence waited for the
// exclusive go-evidence lock and, when the wait ended in the lock timeout, counts it.
// It carries no label. It is safe on a nil receiver.
func (i *Instruments) RecordGoFenceAdvisoryLockWait(ctx context.Context, wait time.Duration, timedOut bool) {
	if i == nil {
		return
	}
	if i.GoFenceAdvisoryLockWait != nil {
		i.GoFenceAdvisoryLockWait.Record(ctx, wait.Seconds())
	}
	if timedOut && i.GoFenceAdvisoryLockTimeouts != nil {
		i.GoFenceAdvisoryLockTimeouts.Add(ctx, 1)
	}
}

// RecordSupplyChainImpactWriteTx records the wall time of one impact write
// transaction by outcome (committed, rolled_back, recheck_aborted) and, when the pass
// took the shared go-evidence lock, how long taking it waited. It is safe on a nil
// receiver and on an Instruments that did not register the instruments.
func (i *Instruments) RecordSupplyChainImpactWriteTx(ctx context.Context, outcome string, duration time.Duration, lockTaken bool, lockWait time.Duration) {
	if i == nil {
		return
	}
	if i.SupplyChainImpactWriteTxDuration != nil {
		i.SupplyChainImpactWriteTxDuration.Record(ctx, duration.Seconds(), metric.WithAttributes(AttrOutcome(outcome)))
	}
	if lockTaken && i.SupplyChainImpactGoEvidenceLockWait != nil {
		i.SupplyChainImpactGoEvidenceLockWait.Record(ctx, lockWait.Seconds())
	}
}

// --- Consolidated from instruments_supply_chain_impact_pass_outcome.go (issue #13610). ---

// Metric dimension keys of eshu_dp_supply_chain_impact_pass_outcome_total
// (#10972). Each takes values from a closed set declared below; none carries
// a scope, generation, intent, or CVE id.
const (
	// MetricDimensionPassMode labels how a findings pass ran (full, scoped,
	// scoped_fallback_sentinel, scoped_fallback_out_of_stamp). It mirrors the
	// `mode` label of eshu_dp_supply_chain_impact_pass_total.
	MetricDimensionPassMode = "mode"
	// MetricDimensionPassReason labels why the pass ran scoped or full: the
	// split of the lumped full mode.
	MetricDimensionPassReason = "pass_reason"
	// MetricDimensionRependCause labels why the pass was claimed.
	MetricDimensionRependCause = "repend_cause"
	// MetricDimensionPassChanged labels whether the pass changed output.
	MetricDimensionPassChanged = "changed"
	// MetricDimensionChangeClass labels what kind of change the pass wrote.
	MetricDimensionChangeClass = "change_class"
)

// Re-pend causes (#10972): why a supply_chain_impact findings pass was
// claimed, derived only from what the claim already loaded. The set is
// closed; SupplyChainImpactRependCauses lists it in registration order.
const (
	// SupplyChainImpactRependCauseFirst is the first claim of a work item
	// that was never re-pended.
	SupplyChainImpactRependCauseFirst = "first"
	// SupplyChainImpactRependCauseRetry is a claim after a failed or
	// crashed attempt (attempt count above one).
	SupplyChainImpactRependCauseRetry = "retry"
	// SupplyChainImpactRependCauseDrain is a claim of an item that carries a
	// holder continuation list left by an earlier pass's capped fan-out.
	SupplyChainImpactRependCauseDrain = "drain"
	// SupplyChainImpactRependCauseFanOutRerun is a claim of an item the
	// holder fan-out stamped (fanout_origin): either a reopen of a
	// succeeded item or the replay of an item that was in flight when the
	// stamp landed. The payload is identical for both, so the two are not
	// told apart here.
	SupplyChainImpactRependCauseFanOutRerun = "fanout_rerun"
	// SupplyChainImpactRependCauseOtherRepend is a claim of an item that was
	// re-pended and is not a one-hop fan-out rerun: a completion fan-out, an
	// operator replay, or a stamped first attempt that also carries the owed
	// marker (a genuine pass).
	SupplyChainImpactRependCauseOtherRepend = "other_repend"
	// SupplyChainImpactRependCauseUnknown means the claim carried too little
	// to tell (no stamp and no usable timestamps).
	SupplyChainImpactRependCauseUnknown = "unknown"
)

// Pass reasons (#10972): why a findings pass ran scoped or full. mode lumps
// no_stamp, no_seed and engaged_protection into full and counts only
// out_of_stamp and sentinel as fallbacks; the reason names each. The set is
// closed; SupplyChainImpactPassReasons lists it.
const (
	// SupplyChainImpactPassReasonScoped is a pass that re-derived the stamped
	// CVEs only.
	SupplyChainImpactPassReasonScoped = "scoped"
	// SupplyChainImpactPassReasonNoStamp is a pass with no bounded stamp to
	// scope by: a genuine pass, an unstamped one, a retry, or one with an
	// empty stamp.
	SupplyChainImpactPassReasonNoStamp = "no_stamp"
	// SupplyChainImpactPassReasonSentinel is a one-hop pass whose stamp names
	// an unbounded change.
	SupplyChainImpactPassReasonSentinel = "sentinel"
	// SupplyChainImpactPassReasonNoSeed is a pass with a bounded stamp that
	// ran full because nothing seeded a scope: no finding row and no local
	// stamped advisory, a loader without the seed seam, or a failed seed
	// read.
	SupplyChainImpactPassReasonNoSeed = "no_seed"
	// SupplyChainImpactPassReasonOutOfStamp is a pass that qualified for a
	// scoped re-derivation but ran full because the holder carried active
	// finding rows outside the stamp (#10415).
	SupplyChainImpactPassReasonOutOfStamp = "out_of_stamp"
	// SupplyChainImpactPassReasonEngagedProtection is a pass with a bounded
	// stamp that never scoped because the load ran the engaged protected
	// evidence path, whose authorization witnesses cover the whole static
	// input. It follows the load, not the handler's wiring: a disengaged load
	// is no_seed.
	SupplyChainImpactPassReasonEngagedProtection = "engaged_protection"
)

// Pass change outcomes (#10972).
const (
	// SupplyChainImpactPassChanged means the pass's writer commit changed a
	// finding row, retracted one, or touched an advisory group.
	SupplyChainImpactPassChanged = "changed"
	// SupplyChainImpactPassUnchanged means the pass rewrote nothing new.
	SupplyChainImpactPassUnchanged = "unchanged"
)

// Change classes (#10972).
const (
	// SupplyChainImpactChangeClassNone is the class of an unchanged pass.
	SupplyChainImpactChangeClassNone = "none"
	// SupplyChainImpactChangeClassUnknown is the class of a changed pass.
	// Telling an enrichment-only change (EPSS or KEV derived fields) from
	// another one needs the stored row's fields, which the writer's digest
	// read does not return; reading them would add to the hot path, so the
	// split waits for a follow-up.
	SupplyChainImpactChangeClassUnknown = "unknown"
)

// SupplyChainImpactRependCauses returns the closed re-pend cause set.
func SupplyChainImpactRependCauses() []string {
	return []string{
		SupplyChainImpactRependCauseFirst,
		SupplyChainImpactRependCauseRetry,
		SupplyChainImpactRependCauseDrain,
		SupplyChainImpactRependCauseFanOutRerun,
		SupplyChainImpactRependCauseOtherRepend,
		SupplyChainImpactRependCauseUnknown,
	}
}

// SupplyChainImpactPassReasons returns the closed pass reason set.
func SupplyChainImpactPassReasons() []string {
	return []string{
		SupplyChainImpactPassReasonScoped,
		SupplyChainImpactPassReasonNoStamp,
		SupplyChainImpactPassReasonSentinel,
		SupplyChainImpactPassReasonNoSeed,
		SupplyChainImpactPassReasonOutOfStamp,
		SupplyChainImpactPassReasonEngagedProtection,
	}
}

// SupplyChainImpactPassChanges returns the closed changed value set.
func SupplyChainImpactPassChanges() []string {
	return []string{SupplyChainImpactPassChanged, SupplyChainImpactPassUnchanged}
}

// SupplyChainImpactChangeClasses returns the closed change_class value set.
func SupplyChainImpactChangeClasses() []string {
	return []string{SupplyChainImpactChangeClassNone, SupplyChainImpactChangeClassUnknown}
}

// AttrSupplyChainImpactPassMode returns the pass mode attribute. v is one of
// the supplychain core pass-mode constants.
func AttrSupplyChainImpactPassMode(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionPassMode, v)
}

// AttrSupplyChainImpactPassReason returns the pass reason attribute. v is one
// of the SupplyChainImpactPassReason* constants.
func AttrSupplyChainImpactPassReason(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionPassReason, v)
}

// AttrSupplyChainImpactRependCause returns the re-pend cause attribute. v is
// one of the SupplyChainImpactRependCause* constants.
func AttrSupplyChainImpactRependCause(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionRependCause, v)
}

// AttrSupplyChainImpactPassChanged returns the changed attribute. v is one of
// SupplyChainImpactPassChanged or SupplyChainImpactPassUnchanged.
func AttrSupplyChainImpactPassChanged(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionPassChanged, v)
}

// AttrSupplyChainImpactChangeClass returns the change class attribute. v is
// one of the SupplyChainImpactChangeClass* constants.
func AttrSupplyChainImpactChangeClass(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionChangeClass, v)
}

// registerSupplyChainImpactPassOutcomeInstruments registers the #10972
// pass-outcome counter on inst. One increment per findings pass that
// completes its write, labeled by domain, mode, pass reason, re-pend cause,
// whether the pass changed output, and the change class: at most 72 series.
// The reason fixes the mode (six mode and reason pairs), the cause has six
// values, and changed fixes the change class. No id is in any label.
func registerSupplyChainImpactPassOutcomeInstruments(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.SupplyChainImpactPassOutcomeTotal, err = meter.Int64Counter(
		"eshu_dp_supply_chain_impact_pass_outcome_total",
		metric.WithDescription("Completed supply-chain impact findings passes by reducer domain, mode (full, scoped, scoped_fallback_sentinel, scoped_fallback_out_of_stamp), pass reason (scoped, no_stamp, sentinel, no_seed, out_of_stamp, engaged_protection), re-pend cause (first, retry, drain, fanout_rerun, other_repend, unknown), whether the pass changed output (changed, unchanged) and change class (none, unknown)"),
	); err != nil {
		return fmt.Errorf("register SupplyChainImpactPassOutcomeTotal counter: %w", err)
	}
	return nil
}

// registerSupplyChainImpactPassOutcome appends the pass-outcome metric
// dimension keys (#10972).
func registerSupplyChainImpactPassOutcome() {
	metricDimensionKeys = append(metricDimensionKeys,
		MetricDimensionPassMode,
		MetricDimensionPassReason,
		MetricDimensionRependCause,
		MetricDimensionPassChanged,
		MetricDimensionChangeClass,
	)
}

// --- Consolidated from instruments_supply_chain_impact_supports.go (issue #13610). ---

// SupplyChainImpactOwnerScopeFillPauseProbeError is the pause reason the
// live legacy retraction sweep logs when its pause probe cannot be read
// (#12921; the owner-scope fill that owned the sibling reasons is deleted).
const SupplyChainImpactOwnerScopeFillPauseProbeError = "probe_error"

// Per-support table row actions for eshu_dp_supply_chain_impact_supports_rows_total.
// They are the closed set of the action label.
const (
	// SupplyChainImpactSupportsActionInserted counts a support row created.
	SupplyChainImpactSupportsActionInserted = "inserted"
	// SupplyChainImpactSupportsActionUpdated counts a support row whose derived
	// columns changed and was rewritten.
	SupplyChainImpactSupportsActionUpdated = "updated"
	// SupplyChainImpactSupportsActionUnchanged counts a support the write-on-change
	// guard left alone (a replay of an unchanged finding).
	SupplyChainImpactSupportsActionUnchanged = "unchanged"
	// SupplyChainImpactSupportsActionDeleted counts a support row removed with
	// the fact a retraction tombstoned.
	SupplyChainImpactSupportsActionDeleted = "deleted"
)

// Per-support table writers for the source label of
// eshu_dp_supply_chain_impact_supports_rows_total.
const (
	// SupplyChainImpactSupportsSourceWriter is the impact writer's transaction.
	// The backfill source retired with the Gen-1 backfill in #12921.
	SupplyChainImpactSupportsSourceWriter = "writer"
)

// Reducer reads of the per-support table (#10880 PR-B2) for the reader
// label (carried as the source dimension, a closed set) and outcome of
// eshu_dp_supply_chain_impact_supports_reads_total.
const (
	// SupplyChainImpactSupportsReaderSecurityAlertReconciliation is the
	// security-alert reconciliation evidence loader.
	SupplyChainImpactSupportsReaderSecurityAlertReconciliation = "security_alert_reconciliation"
	// SupplyChainImpactSupportsReaderServiceVulnerabilityAdvisory is the
	// service-catalog vulnerability loader.
	SupplyChainImpactSupportsReaderServiceVulnerabilityAdvisory = "service_vulnerability_advisory"
	// SupplyChainImpactSupportsReaderFanoutHolders is the impact pass's
	// reopen fan-out holder read.
	SupplyChainImpactSupportsReaderFanoutHolders = "fanout_holders"
	// SupplyChainImpactSupportsReaderFanoutHoldersKeyRange is the fan-out's
	// key-range holder read.
	SupplyChainImpactSupportsReaderFanoutHoldersKeyRange = "fanout_holders_key_range"
	// SupplyChainImpactSupportsReaderFanoutHolderMass is the fan-out's
	// mass-probe holder read.
	SupplyChainImpactSupportsReaderFanoutHolderMass = "fanout_holder_mass"
	// SupplyChainImpactSupportsReaderRepositoryHolders is the repository
	// holder read.
	SupplyChainImpactSupportsReaderRepositoryHolders = "repository_holders"
	// SupplyChainImpactSupportsReaderScopedPackages is the scoped-package
	// holder read.
	SupplyChainImpactSupportsReaderScopedPackages = "scoped_packages"
	// SupplyChainImpactSupportsReaderOutOfStamp is the out-of-stamp holder
	// read.
	SupplyChainImpactSupportsReaderOutOfStamp = "out_of_stamp"
	// SupplyChainImpactSupportsReaderFactWriteStop is the writer's entry check that the
	// finding-fact reject trigger is enabled (#10880 PR-C2 k): a pass defers, non-counting,
	// while it is not, because a supports-only write must never run before the stop it
	// replaces the fact write with exists.
	SupplyChainImpactSupportsReaderFactWriteStop = "fact_write_stop"
	// SupplyChainImpactSupportsReaderWinnersFull is the ruled #9805 chunked
	// rebuild's per-resweep probe pick: served ran the triple-guarded
	// presence probe. The resweep never refuses.
	SupplyChainImpactSupportsReaderWinnersFull = "winners_full"
)

// Outcomes of a reducer read of the per-support table. They are the closed set
// of the outcome label of eshu_dp_supply_chain_impact_supports_reads_total.
const (
	// SupplyChainImpactSupportsReadServed is a read that loaded every page.
	SupplyChainImpactSupportsReadServed = "served"
	// SupplyChainImpactSupportsReadNotReady is a read the reader refused
	// fail-closed; the intent retries. Since #12921 its only producer is the
	// fact-write-stop entry check.
	SupplyChainImpactSupportsReadNotReady = "not_ready"
	// SupplyChainImpactSupportsReadFailed is a read that failed on a page load.
	SupplyChainImpactSupportsReadFailed = "failed"
)

// supplyChainImpactSupportsDrainRowBuckets spans a drain from a handful of rows to
// the millions a hot package could hold.
var supplyChainImpactSupportsDrainRowBuckets = []float64{0, 1, 10, 100, 1000, 10000, 100000, 1000000, 10000000}

// supplyChainImpactSupportsDrainDurationBuckets spans a drain from a few
// milliseconds (one page) to the hour a drain of a very hot key could take.
var supplyChainImpactSupportsDrainDurationBuckets = []float64{0.01, 0.05, 0.1, 0.5, 1, 5, 15, 30, 60, 120, 300, 600, 1200, 3600}

// registerSupplyChainImpactSupportsInstruments registers the per-support table
// signals of #10880 PR-B1 on inst.
//
//   - eshu_dp_supply_chain_impact_supports_rows_total{action,source}: support
//     rows the impact writer's transaction wrote (counted after it commits, so
//     a rollback adds nothing). A writer whose inserted and updated stay flat
//     while findings are written is a maintainer that stopped.
//
//   - eshu_dp_supply_chain_impact_supports_reads_total{source,outcome}: reducer
//     reads of the supports table by reader (carried as source) and outcome
//     (served, not_ready, failed).
//
//   - eshu_dp_supply_chain_impact_supports_drain_raw_rows{source}: raw supports
//     rows one drain read (one whole call for the service-catalog reader; every
//     row the ordered key scans returned, active or not, including the rows a failed
//     drain read before it stopped), by reader. A drain whose raw rows run far above its active
//     rows is reading superseded generations; a drain in the hundred thousands is
//     a hot key.
//
//   - eshu_dp_supply_chain_impact_supports_drain_duration_seconds{source}: wall time
//     of one drain (one whole call for the service-catalog reader), by reader. A drain near half the domain's handler
//     timeout is the signal to return the hot-key page contract to its owner.
//
//   - eshu_dp_supply_chain_impact_stored_key_missing_total (#10880 PR-C1 b): stored
//     rows the writer's supports-backed read found with no stable key on the support
//     or its fact twin, counted at commit. Each one reads as changed, so a steady
//     rate means supports written before migration 350 have not been filled.
//
//   - eshu_dp_supply_chain_impact_stored_key_fallback_total (#11415): stored rows the
//     writer's read served through the fact_records fallback because the support
//     key was NULL, counted at commit; the meter for accepted cold pre-350 reads.
//
//   - eshu_dp_supply_chain_impact_winners_supports_not_ready_total{path} (#10880
//     PR-C1 R2): winners maintainer and audit ticks the maintainer's supports
//     gate refused, by path (full, keyed, audit). A refused tick writes nothing.
//     Since #12921 the storage gate is unconditionally ready, so this stays flat.
//
//   - eshu_dp_supply_chain_impact_fact_write_rejected_total: finding fact writes the
//     PR-C reject trigger refused; above zero means an old reducer image still runs.
//
//   - eshu_dp_supply_chain_impact_write_tx_statement_duration_seconds{statement,
//     outcome}: the wall time of one statement group inside one impact write
//     transaction (#11430). The fact_insert sample aggregates the whole chunked
//     bulk insert to one observation per pass; a rolled-back pass records the
//     groups that ran. Compare the committed fact_insert and commit series to
//     split the write_findings tail.
//
// No label carries a scope, repository, canonical key or CVE.
func registerSupplyChainImpactSupportsInstruments(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.SupplyChainImpactSupportsRows, err = meter.Int64Counter(
		"eshu_dp_supply_chain_impact_supports_rows_total",
		metric.WithDescription("Per-support table rows written, by action (inserted, updated, unchanged, deleted) and source (writer). The impact writer's rows count after its transaction commits."),
	); err != nil {
		return fmt.Errorf("register SupplyChainImpactSupportsRows counter: %w", err)
	}
	if inst.SupplyChainImpactSupportsReads, err = meter.Int64Counter(
		"eshu_dp_supply_chain_impact_supports_reads_total",
		metric.WithDescription("Reducer reads of the per-support table by reader (source label) and outcome (served, not_ready, failed)."),
	); err != nil {
		return fmt.Errorf("register SupplyChainImpactSupportsReads counter: %w", err)
	}
	if inst.SupplyChainImpactFactWriteRejected, err = meter.Int64Counter(
		"eshu_dp_supply_chain_impact_fact_write_rejected_total",
		metric.WithDescription("Supply-chain impact finding fact writes the reject trigger refused (SQLSTATE 55000, constraint fact_records_reject_supply_chain_impact_finding). Each one is a reducer on an image that still writes the kind after the write stop; the intent retries without spending an attempt. No labels. A count above zero means an old reducer image is still running."),
	); err != nil {
		return fmt.Errorf("register SupplyChainImpactFactWriteRejected counter: %w", err)
	}
	if inst.SupplyChainImpactStoredKeyMissing, err = meter.Int64Counter(
		"eshu_dp_supply_chain_impact_stored_key_missing_total",
		metric.WithDescription("Stored supply-chain impact findings the writer read with no stable_fact_key on the support and none on its fact row. Each is treated as a changed finding for that pass. Counted when the writer transaction commits. No labels. A steady non-zero rate means supports written before migration 350 whose facts are gone, or a writer that does not fill the key."),
	); err != nil {
		return fmt.Errorf("register SupplyChainImpactStoredKeyMissing counter: %w", err)
	}
	if err = registerSupplyChainImpactStoredKeyFallbackInstrument(meter, inst); err != nil {
		return err
	}
	if inst.SupplyChainImpactWinnersSupportsNotReady, err = meter.Int64Counter(
		"eshu_dp_supply_chain_impact_winners_supports_not_ready_total",
		metric.WithDescription("Supply-chain impact winners maintainer ticks the maintainer supports gate refused, by path (full, keyed, audit). A refused tick claims no lease, writes nothing and leaves the watermark alone. Since the storage gate is unconditionally ready, so this stays flat"),
	); err != nil {
		return fmt.Errorf("register SupplyChainImpactWinnersSupportsNotReady counter: %w", err)
	}
	if err = registerSupplyChainImpactFenceInstruments(meter, inst); err != nil {
		return err
	}
	if inst.SupplyChainImpactSupportsDrainRawRows, err = meter.Int64Histogram(
		"eshu_dp_supply_chain_impact_supports_drain_raw_rows",
		metric.WithDescription("Raw per-support rows one drain read (one whole call for the service-catalog reader; active or not, and the rows a failed drain read before it stopped), by reader (source label). Raw rows far above the active rows mean the key's supports sit mostly in superseded generations; a drain in the hundred thousands is a hot key."),
		metric.WithExplicitBucketBoundaries(supplyChainImpactSupportsDrainRowBuckets...),
	); err != nil {
		return fmt.Errorf("register SupplyChainImpactSupportsDrainRawRows histogram: %w", err)
	}
	if inst.SupplyChainImpactSupportsDrainDuration, err = meter.Float64Histogram(
		"eshu_dp_supply_chain_impact_supports_drain_duration_seconds",
		metric.WithDescription("Wall time of one drain of the per-support table (one whole call for the service-catalog reader), by reader (source label). A drain near half the domain's handler timeout means a hot key is paging too slowly."),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(supplyChainImpactSupportsDrainDurationBuckets...),
	); err != nil {
		return fmt.Errorf("register SupplyChainImpactSupportsDrainDuration histogram: %w", err)
	}
	if inst.SupplyChainImpactFactWriteStopArmed, err = meter.Int64Gauge(
		"eshu_dp_supply_chain_impact_fact_write_stop_armed",
		metric.WithDescription("1 while the finding-fact reject trigger on fact_records is enabled, 0 while it is disabled or missing, as the reducer last read it from pg_trigger. The supports-only impact writer defers non-counting while it reads 0: a 0 after the roll means the trigger was disabled (the rollback switch) or never applied."),
	); err != nil {
		return fmt.Errorf("register SupplyChainImpactFactWriteStopArmed gauge: %w", err)
	}
	return nil
}

// RecordSupplyChainImpactSupportsRows counts support rows written under action
// by source. A zero count records nothing. It is safe on a nil receiver.
func (i *Instruments) RecordSupplyChainImpactSupportsRows(ctx context.Context, action, source string, rows int64) {
	if i == nil || i.SupplyChainImpactSupportsRows == nil || rows <= 0 {
		return
	}
	i.SupplyChainImpactSupportsRows.Add(ctx, rows, metric.WithAttributes(AttrAction(action), AttrSource(source)))
}

// RecordSupplyChainImpactFactWriteRejected counts one impact-finding fact write
// the reject trigger refused. It carries no label, so no scope, generation or fact
// id can reach the metric. It is safe on a nil receiver and on an Instruments that
// did not register the counter.
func (i *Instruments) RecordSupplyChainImpactFactWriteRejected(ctx context.Context) {
	if i == nil || i.SupplyChainImpactFactWriteRejected == nil {
		return
	}
	i.SupplyChainImpactFactWriteRejected.Add(ctx, 1)
}

// RecordSupplyChainImpactStoredKeyMissing counts stored findings read with no
// stable key. It carries no label, ignores a zero or negative count, and is safe
// on a nil receiver and on an Instruments that did not register the counter.
func (i *Instruments) RecordSupplyChainImpactStoredKeyMissing(ctx context.Context, rows int64) {
	if i == nil || i.SupplyChainImpactStoredKeyMissing == nil || rows <= 0 {
		return
	}
	i.SupplyChainImpactStoredKeyMissing.Add(ctx, rows)
}

// RecordSupplyChainImpactSupportsRead counts one reducer read of the supports
// table by reader and outcome, which must be one of the
// SupplyChainImpactSupportsRead* constants. It is safe on a nil receiver.
func (i *Instruments) RecordSupplyChainImpactSupportsRead(ctx context.Context, reader, outcome string) {
	if i == nil || i.SupplyChainImpactSupportsReads == nil {
		return
	}
	i.SupplyChainImpactSupportsReads.Add(ctx, 1, metric.WithAttributes(AttrSource(reader), AttrOutcome(outcome)))
}

// RecordSupplyChainImpactSupportsDrainRawRows records the raw supports rows one
// drain read (one whole call for the service-catalog reader, including the rows a
// failed drain read before it stopped), by reader (one of the SupplyChainImpactSupportsReader*
// constants). It is safe on a nil receiver.
func (i *Instruments) RecordSupplyChainImpactSupportsDrainRawRows(ctx context.Context, reader string, rawRows int64) {
	if i == nil || i.SupplyChainImpactSupportsDrainRawRows == nil || rawRows < 0 {
		return
	}
	i.SupplyChainImpactSupportsDrainRawRows.Record(ctx, rawRows, metric.WithAttributes(AttrSource(reader)))
}

// RecordSupplyChainImpactSupportsDrainDuration records the wall time of one
// drain of the supports table (one whole call for the service-catalog reader), by
// reader. It is safe on a nil receiver.
func (i *Instruments) RecordSupplyChainImpactSupportsDrainDuration(ctx context.Context, reader string, d time.Duration) {
	if i == nil || i.SupplyChainImpactSupportsDrainDuration == nil {
		return
	}
	i.SupplyChainImpactSupportsDrainDuration.Record(ctx, d.Seconds(), metric.WithAttributes(AttrSource(reader)))
}

// RecordSupplyChainImpactFactWriteStopArmed sets eshu_dp_supply_chain_impact_fact_write_stop_armed
// to 1 when the finding-fact reject trigger reads enabled and 0 otherwise. It is safe on a nil
// receiver and on an Instruments that did not register the gauge.
func (i *Instruments) RecordSupplyChainImpactFactWriteStopArmed(ctx context.Context, armed bool) {
	if i == nil || i.SupplyChainImpactFactWriteStopArmed == nil {
		return
	}
	var value int64
	if armed {
		value = 1
	}
	i.SupplyChainImpactFactWriteStopArmed.Record(ctx, value)
}

// SupplyChainImpactWinnersFullReasonSupportsReady is the start reason of a full
// resweep that ran because the supports table became ready after the last
// committed resweep (#10880 PR-C1), one of the closed set of reasons on
// eshu_dp_supply_chain_impact_winners_full_resweeps_total.
const SupplyChainImpactWinnersFullReasonSupportsReady = "supports_ready"

// RecordSupplyChainImpactWinnersSupportsNotReady counts one winners maintainer
// tick or audit tick the maintainer supports gate refused, on path
// (one of the SupplyChainImpactWinnersPath* constants). It is safe on a nil
// receiver and on an Instruments that did not register the counter.
func (i *Instruments) RecordSupplyChainImpactWinnersSupportsNotReady(ctx context.Context, path string) {
	if i == nil || i.SupplyChainImpactWinnersSupportsNotReady == nil {
		return
	}
	i.SupplyChainImpactWinnersSupportsNotReady.Add(ctx, 1, metric.WithAttributes(AttrPath(path)))
}

// --- Consolidated from instruments_supply_chain_impact_supports_fallback.go (issue #13610). ---

// Pause reasons returned by StableKeyFillLimits.PauseReason (#12921). The
// fill loops that counted them are deleted; the values stay because the
// shared pause contract and the live retraction sweep still log them.
const (
	// SupplyChainImpactStableKeyFillPauseReplayLag is a pause for replica lag.
	SupplyChainImpactStableKeyFillPauseReplayLag = "replay_lag"
	// SupplyChainImpactStableKeyFillPauseFreeDisk is a pause for low disk.
	SupplyChainImpactStableKeyFillPauseFreeDisk = "free_disk"
	// SupplyChainImpactStableKeyFillPauseDiskUnreadable is a pause for an unreadable disk reading.
	SupplyChainImpactStableKeyFillPauseDiskUnreadable = "disk_unreadable"
	// SupplyChainImpactStableKeyFillPauseIndexBuild is a pause for a running index build.
	SupplyChainImpactStableKeyFillPauseIndexBuild = "index_build"
)

// SupplyChainImpactStableKeyFillPauseProbeError is a pause because a pause
// condition could not be read.
const SupplyChainImpactStableKeyFillPauseProbeError = "probe_error"

// registerSupplyChainImpactStoredKeyFallbackInstrument registers
// eshu_dp_supply_chain_impact_stored_key_fallback_total (#11415): the stored
// findings the impact writer read through the fact_records primary-key fallback
// because the support's own stable_fact_key was NULL, counted at commit. It is the
// meter for the cold pre-350 reads accepted instead of a one-shot fill: a support
// written before migration 350 pays one fact_records probe per read until a real
// change rewrites it. No label carries a scope, repository, canonical key or CVE.
func registerSupplyChainImpactStoredKeyFallbackInstrument(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.SupplyChainImpactStoredKeyFallback, err = meter.Int64Counter(
		"eshu_dp_supply_chain_impact_stored_key_fallback_total",
		metric.WithDescription("Stored supply-chain impact findings the writer read through the fact_records primary-key fallback because the support's stable_fact_key was NULL (a support written before migration 350 that no change has rewritten). Each row costs one fact_records probe whether or not the fact row supplied a key; rows with no key anywhere also count in eshu_dp_supply_chain_impact_stored_key_missing_total. Counted when the writer transaction commits. No labels. It falls toward 0 as real changes rewrite the supports; a steady rate means cold reads are being accepted, not that findings are wrong."),
	); err != nil {
		return fmt.Errorf("register SupplyChainImpactStoredKeyFallback counter: %w", err)
	}
	return nil
}

// RecordSupplyChainImpactStoredKeyFallback counts stored findings read through the
// fact_records fallback. It carries no label, ignores a zero or negative count,
// and is safe on a nil receiver and on an Instruments that did not register the
// counter.
func (i *Instruments) RecordSupplyChainImpactStoredKeyFallback(ctx context.Context, rows int64) {
	if i == nil || i.SupplyChainImpactStoredKeyFallback == nil || rows <= 0 {
		return
	}
	i.SupplyChainImpactStoredKeyFallback.Add(ctx, rows)
}

// --- Consolidated from instruments_supply_chain_impact_winners.go (issue #13610). ---

// MetricDimensionTransition labels eshu_dp_supply_chain_impact_stale_copy_repairs_total
// with the retraction-state change of the repaired copy (#10765). The value set
// is closed: the SupplyChainImpactStaleCopyTransition* constants.
const MetricDimensionTransition = "transition"

// Stale-copy repair transition label values. They are the closed set of the
// transition label. "Active" means any suppression state other than
// advisory_retracted.
const (
	// SupplyChainImpactStaleCopyTransitionActiveToRetracted counts a copy that
	// was not retracted and a pass has now rewritten as advisory_retracted.
	SupplyChainImpactStaleCopyTransitionActiveToRetracted = "active_to_retracted"
	// SupplyChainImpactStaleCopyTransitionRetractedToActive counts a copy that
	// was advisory_retracted and a pass has now rewritten as not retracted.
	SupplyChainImpactStaleCopyTransitionRetractedToActive = "retracted_to_active"
)

// AttrTransition returns a transition attribute. v must be one of the
// SupplyChainImpactStaleCopyTransition* constants.
func AttrTransition(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionTransition, v)
}

// Winner-table action label values for eshu_dp_supply_chain_impact_winners_rows_total.
// They are the closed set of the action label.
const (
	// SupplyChainImpactWinnersActionInserted counts winner rows a resweep added.
	SupplyChainImpactWinnersActionInserted = "inserted"
	// SupplyChainImpactWinnersActionUpdated counts winner rows whose content changed.
	SupplyChainImpactWinnersActionUpdated = "updated"
	// SupplyChainImpactWinnersActionDeleted counts winner rows a resweep removed.
	SupplyChainImpactWinnersActionDeleted = "deleted"
	// SupplyChainImpactWinnersActionUnchanged counts current winners a resweep
	// compared and left untouched, so wrote no row version for.
	SupplyChainImpactWinnersActionUnchanged = "unchanged"
)

// supplyChainImpactWinnersResweepBuckets reach 300 s because the resweep is
// O(findings) and already takes tens of seconds at QA scale: an operator must see
// a statement pass the 60 s lease TTL, not only a sub-second to few-second range.
var supplyChainImpactWinnersResweepBuckets = []float64{0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 20, 30, 60, 120, 300}

// registerSupplyChainImpactWinnersInstruments registers the signals of the
// supply-chain impact winners resweep (#9774) on inst.
//
//   - eshu_dp_supply_chain_impact_winners_resweep_duration_seconds: wall time of
//     one committed resweep statement. The recompute is O(findings); a statement
//     past the 60 s lease TTL can overlap another instance.
//   - eshu_dp_supply_chain_impact_winners_rows_total{action}: winner rows by
//     inserted, updated, deleted and unchanged. Only inserted, updated and
//     deleted write a row version.
//   - eshu_dp_supply_chain_impact_winners_resweep_skipped_total: resweeps that
//     found another in flight, or a sweep start or step that found the
//     supports gate closed, and wrote nothing. A rate unmatched by
//     full_sweep_skips_total{reason="supports_not_ready"} is lease overrun.
//   - eshu_dp_supply_chain_impact_winners_watermark_age_seconds: now minus the
//     last watermark the maintainer saw, computed at scrape time. It keeps
//     climbing through a stall, when no resweep commits and no read succeeds, and
//     it never queries Postgres from a scrape. It has no value until the
//     process first sees a watermark.
//   - eshu_dp_supply_chain_impact_stale_copy_repairs_total{transition}: stored
//     finding copies a pass rewrote across the retraction boundary, by
//     active_to_retracted and retracted_to_active (#10765). It counts the
//     retraction-state flips a pass wrote, the originating scope's own flip
//     included; it does not measure how many stale copies remain.
//
// No label carries a canonical key, scope, repository or CVE.
func registerSupplyChainImpactWinnersInstruments(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.SupplyChainImpactWinnersResweepDuration, err = meter.Float64Histogram(
		"eshu_dp_supply_chain_impact_winners_resweep_duration_seconds",
		metric.WithDescription("Wall time of one committed supply-chain impact winners resweep statement. The recompute is O(findings), and a statement past the 60 s lease TTL can overlap another instance. A failed or skipped resweep records no sample; the resweep failure log carries the error."),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(supplyChainImpactWinnersResweepBuckets...),
	); err != nil {
		return fmt.Errorf("register SupplyChainImpactWinnersResweepDuration histogram: %w", err)
	}
	if inst.SupplyChainImpactWinnersRows, err = meter.Int64Counter(
		"eshu_dp_supply_chain_impact_winners_rows_total",
		metric.WithDescription("Supply-chain impact winner rows a committed resweep handled, by action (inserted, updated, deleted, unchanged). Only inserted, updated and deleted write a row version; unchanged rows are compared and skipped."),
	); err != nil {
		return fmt.Errorf("register SupplyChainImpactWinnersRows counter: %w", err)
	}
	if inst.SupplyChainImpactWinnersResweepSkipped, err = meter.Int64Counter(
		"eshu_dp_supply_chain_impact_winners_resweep_skipped_total",
		metric.WithDescription("Supply-chain impact winners resweeps that found another resweep in flight, so wrote and stamped nothing. A resweep can only overlap another after outlasting the lease TTL, so a rising rate means statements are running past it."),
	); err != nil {
		return fmt.Errorf("register SupplyChainImpactWinnersResweepSkipped counter: %w", err)
	}
	if inst.SupplyChainImpactStaleCopyRepairs, err = meter.Int64Counter(
		"eshu_dp_supply_chain_impact_stale_copy_repairs_total",
		metric.WithDescription("Retraction-state flips a pass wrote against its stored baseline, by transition (active_to_retracted, retracted_to_active), the originating scope's own first-derivation flip included. It does not say how many stale copies remain: a stale active copy can outrank a retracted copy in the default findings view until its scope re-derives, and that remaining count is not measured."),
	); err != nil {
		return fmt.Errorf("register SupplyChainImpactStaleCopyRepairs counter: %w", err)
	}
	inst.supplyChainImpactWinnersWatermarkUnixNano = new(atomic.Int64)
	if inst.SupplyChainImpactWinnersWatermarkAge, err = meter.Float64ObservableGauge(
		"eshu_dp_supply_chain_impact_winners_watermark_age_seconds",
		metric.WithDescription("Seconds since the supply-chain impact winners read watermark was stamped, computed at scrape time from the last watermark this process saw. It rises between resweeps and drops on each commit, and keeps climbing through a stall. Above the API freshness window the read reports stale."),
		metric.WithUnit("s"),
		metric.WithFloat64Callback(func(_ context.Context, o metric.Float64Observer) error {
			if at := inst.supplyChainImpactWinnersWatermarkUnixNano.Load(); at != 0 {
				o.Observe(time.Since(time.Unix(0, at)).Seconds())
			}
			return nil
		}),
	); err != nil {
		return fmt.Errorf("register SupplyChainImpactWinnersWatermarkAge gauge: %w", err)
	}
	return registerSupplyChainImpactWinnersContractInstruments(meter, inst)
}

// RecordSupplyChainImpactWinnersWatermark sets the watermark the age gauge ages
// from. It is safe on a nil receiver and from any goroutine.
func (i *Instruments) RecordSupplyChainImpactWinnersWatermark(at time.Time) {
	if i == nil || i.supplyChainImpactWinnersWatermarkUnixNano == nil {
		return
	}
	i.supplyChainImpactWinnersWatermarkUnixNano.Store(at.UnixNano())
}

// RecordSupplyChainImpactStaleCopyRepairs counts retraction-state flips under
// transition, which must be one of the SupplyChainImpactStaleCopyTransition*
// constants. It is safe on a nil receiver and adds nothing for a count below
// one.
func (i *Instruments) RecordSupplyChainImpactStaleCopyRepairs(ctx context.Context, transition string, repairs int64) {
	if i == nil || i.SupplyChainImpactStaleCopyRepairs == nil || repairs <= 0 {
		return
	}
	i.SupplyChainImpactStaleCopyRepairs.Add(ctx, repairs, metric.WithAttributes(AttrTransition(transition)))
}

// registerSupplyChainImpactAttachmentWait registers the #11105 counter on
// inst, labeled by domain and the closed outcome set deferred_in_flight,
// producer_failed, bound_exceeded.
func registerSupplyChainImpactAttachmentWait(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.SupplyChainImpactAttachmentWait, err = meter.Int64Counter(
		"eshu_dp_supply_chain_impact_attachment_wait_total",
		metric.WithDescription("Supply chain impact sibling-wait decisions on the same scope generation's "+
			"sbom_attestation_attachment work, by reducer domain and outcome "+
			"(deferred_in_flight/producer_failed/bound_exceeded): whether an impact pass deferred without "+
			"spending an attempt because its own attachment work was in flight, or ran without an attachment "+
			"that dead-lettered or failed, or that showed no sign of life past the bound"),
	); err != nil {
		return fmt.Errorf("register SupplyChainImpactAttachmentWait counter: %w", err)
	}
	return nil
}

// Full-resweep start reasons for
// eshu_dp_supply_chain_impact_winners_full_resweeps_total (#11117). The value
// set is closed.
const (
	// SupplyChainImpactWinnersFullReasonNoWatermark is a full that ran because
	// no resweep had ever committed (no watermark row).
	SupplyChainImpactWinnersFullReasonNoWatermark = "no_watermark"
	// SupplyChainImpactWinnersFullReasonContractVersion is a full that ran
	// because the stored contract version was NULL or below the binary's.
	SupplyChainImpactWinnersFullReasonContractVersion = "contract_version"
	// SupplyChainImpactWinnersFullReasonKeyedCap is a keyed tick whose
	// consumed keys passed the cap, so it started the bounded full sweep instead.
	SupplyChainImpactWinnersFullReasonKeyedCap = "keyed_cap"
)

// Contract-version kinds for eshu_dp_supply_chain_impact_winners_contract_version
// (#11117), the closed set of its kind label.
const (
	// SupplyChainImpactWinnersContractStored is the version the last
	// committed full recorded; 0 when none is recorded.
	SupplyChainImpactWinnersContractStored = "stored"
	// SupplyChainImpactWinnersContractBinary is this binary's version.
	SupplyChainImpactWinnersContractBinary = "binary"
)

// winnersContractPaths is the closed path set the in-flight and last-commit
// gauges report.
var winnersContractPaths = []string{
	SupplyChainImpactWinnersPathFull,
	SupplyChainImpactWinnersPathKeyed,
}

// winnersContractState is the process-local state the #11117 gauges read at
// scrape time: the start of the resweep in flight and the last commit, by
// path, in Unix nanoseconds (0 for none), and the last contract read.
type winnersContractState struct {
	inFlight   map[string]*atomic.Int64
	lastCommit map[string]*atomic.Int64
	read       atomic.Bool
	stored     atomic.Int64
	binary     atomic.Int64
}

func newWinnersContractState() *winnersContractState {
	st := &winnersContractState{inFlight: map[string]*atomic.Int64{}, lastCommit: map[string]*atomic.Int64{}}
	for _, path := range winnersContractPaths {
		st.inFlight[path] = new(atomic.Int64)
		st.lastCommit[path] = new(atomic.Int64)
	}
	return st
}

// registerSupplyChainImpactWinnersContractInstruments registers the winners
// contract signals of #11117 on inst.
//
//   - eshu_dp_supply_chain_impact_winners_resweep_in_flight_age_seconds{path}:
//     seconds the resweep in flight on this process has run, 0 when none. A
//     full past its usual duration, or a keyed tick past seconds, is visible
//     before it commits or fails.
//   - eshu_dp_supply_chain_impact_winners_last_commit_timestamp_seconds{path}:
//     Unix time of the last committed resweep by path, distinct from the
//     watermark value it stamped. No value until the path first commits.
//   - eshu_dp_supply_chain_impact_winners_contract_version{kind}: the stored
//     contract version (0 when none is recorded) and this binary's, from the
//     last contract read. No value until the first read.
//   - eshu_dp_supply_chain_impact_winners_full_resweeps_total{reason}:
//     committed fulls by start reason (no_watermark, contract_version,
//     keyed_cap, supports_ready). A matching-version roll adds nothing unless
//     the supports marker completed after the last committed resweep, which
//     adds one supports_ready full (#10880 PR-C1).
//   - eshu_dp_supply_chain_impact_winners_stand_downs_total: ticks this binary
//     stood down because a newer contract is stored.
//
// No label carries a canonical key, scope, repository or CVE.
func registerSupplyChainImpactWinnersContractInstruments(meter metric.Meter, inst *Instruments) error {
	st := newWinnersContractState()
	inst.supplyChainImpactWinnersContract = st
	var err error
	if inst.SupplyChainImpactWinnersInFlightAge, err = meter.Float64ObservableGauge(
		"eshu_dp_supply_chain_impact_winners_resweep_in_flight_age_seconds",
		metric.WithDescription("Seconds the supply-chain impact winners resweep in flight on this process has run, by path (full, keyed); 0 when none is in flight. It shows a long full or a stuck keyed tick before it commits or fails."),
		metric.WithUnit("s"),
		metric.WithFloat64Callback(func(_ context.Context, o metric.Float64Observer) error {
			for _, path := range winnersContractPaths {
				age := 0.0
				if at := st.inFlight[path].Load(); at != 0 {
					age = time.Since(time.Unix(0, at)).Seconds()
				}
				o.Observe(age, metric.WithAttributes(AttrPath(path)))
			}
			return nil
		}),
	); err != nil {
		return fmt.Errorf("register SupplyChainImpactWinnersInFlightAge gauge: %w", err)
	}
	if inst.SupplyChainImpactWinnersLastCommit, err = meter.Float64ObservableGauge(
		"eshu_dp_supply_chain_impact_winners_last_commit_timestamp_seconds",
		metric.WithDescription("Unix time of the last supply-chain impact winners resweep this process committed, by path (full, keyed). It is the commit time, not the watermark value the resweep stamped. No value until the path first commits."),
		metric.WithUnit("s"),
		metric.WithFloat64Callback(func(_ context.Context, o metric.Float64Observer) error {
			for _, path := range winnersContractPaths {
				if at := st.lastCommit[path].Load(); at != 0 {
					o.Observe(float64(at)/float64(time.Second), metric.WithAttributes(AttrPath(path)))
				}
			}
			return nil
		}),
	); err != nil {
		return fmt.Errorf("register SupplyChainImpactWinnersLastCommit gauge: %w", err)
	}
	if inst.SupplyChainImpactWinnersContractVersion, err = meter.Int64ObservableGauge(
		"eshu_dp_supply_chain_impact_winners_contract_version",
		metric.WithDescription("Supply-chain impact winners contract version by kind: stored (what the last committed full recorded, 0 when none) and binary (this process). Stored below binary runs one full; equal runs keyed ticks; stored above binary stands this process down."),
		metric.WithInt64Callback(func(_ context.Context, o metric.Int64Observer) error {
			if st.read.Load() {
				o.Observe(st.stored.Load(), metric.WithAttributes(AttrKind(SupplyChainImpactWinnersContractStored)))
				o.Observe(st.binary.Load(), metric.WithAttributes(AttrKind(SupplyChainImpactWinnersContractBinary)))
			}
			return nil
		}),
	); err != nil {
		return fmt.Errorf("register SupplyChainImpactWinnersContractVersion gauge: %w", err)
	}
	if inst.SupplyChainImpactWinnersFullResweeps, err = meter.Int64Counter(
		"eshu_dp_supply_chain_impact_winners_full_resweeps_total",
		metric.WithDescription("Committed supply-chain impact winners full resweeps, by start reason (no_watermark, contract_version, keyed_cap, supports_ready). A reducer roll with an unchanged contract adds nothing, except one supports_ready full when the supports marker completed after the last committed resweep."),
	); err != nil {
		return fmt.Errorf("register SupplyChainImpactWinnersFullResweeps counter: %w", err)
	}
	if inst.SupplyChainImpactWinnersStandDowns, err = meter.Int64Counter(
		"eshu_dp_supply_chain_impact_winners_stand_downs_total",
		metric.WithDescription("Supply-chain impact winners maintainer ticks that stood down because the stored contract version is above this binary's, at the decision read or under the resweep lock on a keyed tick or a supports_ready full: no full or keyed tick ran. Any rate means an older binary is running beside a newer one."),
	); err != nil {
		return fmt.Errorf("register SupplyChainImpactWinnersStandDowns counter: %w", err)
	}
	return registerSupplyChainImpactWinnersFullSweepInstruments(meter, inst)
}

// BeginSupplyChainImpactWinnersResweep marks a resweep on path in flight for
// the in-flight age gauge and returns the call that clears it. It is safe on a
// nil receiver; path must be one of the SupplyChainImpactWinnersPath*
// constants.
func (i *Instruments) BeginSupplyChainImpactWinnersResweep(path string) (end func()) {
	if i == nil || i.supplyChainImpactWinnersContract == nil {
		return func() {}
	}
	slot, ok := i.supplyChainImpactWinnersContract.inFlight[path]
	if !ok {
		return func() {}
	}
	slot.Store(time.Now().UnixNano())
	return func() { slot.Store(0) }
}

// RecordSupplyChainImpactWinnersCommit records at as the last commit time of
// path. It is safe on a nil receiver.
func (i *Instruments) RecordSupplyChainImpactWinnersCommit(path string, at time.Time) {
	if i == nil || i.supplyChainImpactWinnersContract == nil {
		return
	}
	if slot, ok := i.supplyChainImpactWinnersContract.lastCommit[path]; ok {
		slot.Store(at.UnixNano())
	}
}

// RecordSupplyChainImpactWinnersContract records the last contract read:
// stored is 0 when no version is recorded. It is safe on a nil receiver.
func (i *Instruments) RecordSupplyChainImpactWinnersContract(stored, binary int64) {
	if i == nil || i.supplyChainImpactWinnersContract == nil {
		return
	}
	i.supplyChainImpactWinnersContract.stored.Store(stored)
	i.supplyChainImpactWinnersContract.binary.Store(binary)
	i.supplyChainImpactWinnersContract.read.Store(true)
}

// RecordSupplyChainImpactWinnersFullResweep counts one committed full under
// reason, one of the SupplyChainImpactWinnersFullReason* constants. It is safe
// on a nil receiver.
func (i *Instruments) RecordSupplyChainImpactWinnersFullResweep(ctx context.Context, reason string) {
	if i == nil || i.SupplyChainImpactWinnersFullResweeps == nil {
		return
	}
	i.SupplyChainImpactWinnersFullResweeps.Add(ctx, 1, metric.WithAttributes(AttrReason(reason)))
}

// RecordSupplyChainImpactWinnersStandDown counts one stand-down tick. It is
// safe on a nil receiver.
func (i *Instruments) RecordSupplyChainImpactWinnersStandDown(ctx context.Context) {
	if i == nil || i.SupplyChainImpactWinnersStandDowns == nil {
		return
	}
	i.SupplyChainImpactWinnersStandDowns.Add(ctx, 1)
}

// --- Consolidated from instruments_supply_chain_impact_winners_full_sweep.go (issue #13610). ---

// supplyChainImpactWinnersFullSweepBuckets cover a bounded full sweep batch:
// the copies budget targets 20 s per batch and the statement guard is 60 s.
var supplyChainImpactWinnersFullSweepBuckets = []float64{0.1, 0.5, 1, 2.5, 5, 10, 15, 20, 25, 30, 45, 60, 120}

// registerSupplyChainImpactWinnersFullSweepInstruments registers the bounded
// full winners sweep's signals (#11119):
//
//   - eshu_dp_supply_chain_impact_winners_full_sweep_batch_duration_seconds:
//     wall time of one committed batch transaction (fold, range probe,
//     rank, apply, cursor advance, commit). The acceptance bar is that every
//     sweep transaction stays at or under 60 s; the budget doubles under 5 s,
//     holds up to 20 s and halves above it, so batches settle between 5 s and
//     20 s.
//   - ..._full_sweep_lock_wait_seconds: time one sweep step spent retrying
//     the resweep advisory lock before it claimed it or gave the tick back,
//     by outcome (claimed, busy).
//   - ..._full_sweep_starts_total by restart (true when a running sweep of an
//     older contract or the other side of the gate was replaced), and
//     ..._full_sweep_finishes_total.
//   - ..._full_sweep_budget_halvings_total by cause (statement_timeout,
//     step_deadline): a batch aborted and retried the same cursor at half
//     the copies budget.
//   - ..._full_sweep_skips_total by reason: a sweep call that ran no step
//     (lock_busy, contract_current, stood_down, supports_not_ready,
//     full_not_needed, no_running_sweep, restart_not_proven).
//   - ..._full_sweep_aborts_total by cause: a running sweep a step ended
//     without a stamp (supports_not_ready, full_not_needed,
//     restart_not_proven); the next start is a new sweep from a NULL cursor.
//   - ..._full_sweep_in_progress, ..._full_sweep_batches_done and
//     ..._full_sweep_copies_scanned: the persisted sweep row as this process
//     last read it, set after each sweep commit and sampled on every
//     maintainer contract read, so every pod reports the shared sweep.
//   - ..._scanned_volume_escapes_total: keyed ticks whose first admitted
//     identifier alone held more pre-filter copies than twice the
//     scanned-copies budget (#11442), handing off to the bounded full sweep
//     (reason scanned_volume) instead of probing past the statement guard.
func registerSupplyChainImpactWinnersFullSweepInstruments(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.SupplyChainImpactWinnersFullSweepBatchDuration, err = meter.Float64Histogram(
		"eshu_dp_supply_chain_impact_winners_full_sweep_batch_duration_seconds",
		metric.WithDescription("Wall time of one committed bounded full winners sweep batch transaction: staging fold, range probe, rank, apply, cursor advance and commit. Every sweep transaction must stay at or under 60 s; the copies budget doubles under 5 s, holds up to 20 s and halves above 20 s."),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(supplyChainImpactWinnersFullSweepBuckets...),
	); err != nil {
		return fmt.Errorf("register SupplyChainImpactWinnersFullSweepBatchDuration histogram: %w", err)
	}
	if inst.SupplyChainImpactWinnersFullSweepLockWait, err = meter.Float64Histogram(
		"eshu_dp_supply_chain_impact_winners_full_sweep_lock_wait_seconds",
		metric.WithDescription("Time one bounded full winners sweep call spent retrying the resweep advisory lock, by outcome: claimed (a step ran after the wait) or busy (the call gave the tick back; the persisted cursor resumes on the next tick)."),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(supplyChainImpactWinnersFullSweepBuckets...),
	); err != nil {
		return fmt.Errorf("register SupplyChainImpactWinnersFullSweepLockWait histogram: %w", err)
	}
	if inst.SupplyChainImpactWinnersFullSweepStarts, err = meter.Int64Counter(
		"eshu_dp_supply_chain_impact_winners_full_sweep_starts_total",
		metric.WithDescription("Bounded full winners sweeps started, by restart: true when a running sweep of an older contract or pinned not-ready by an older binary was replaced, which discards its cursor."),
	); err != nil {
		return fmt.Errorf("register SupplyChainImpactWinnersFullSweepStarts counter: %w", err)
	}
	if inst.SupplyChainImpactWinnersFullSweepFinishes, err = meter.Int64Counter(
		"eshu_dp_supply_chain_impact_winners_full_sweep_finishes_total",
		metric.WithDescription("Bounded full winners sweeps whose final transaction committed the watermark and contract stamp."),
	); err != nil {
		return fmt.Errorf("register SupplyChainImpactWinnersFullSweepFinishes counter: %w", err)
	}
	if inst.SupplyChainImpactWinnersFullSweepHalvings, err = meter.Int64Counter(
		"eshu_dp_supply_chain_impact_winners_full_sweep_budget_halvings_total",
		metric.WithDescription("Bounded full winners sweep batches that aborted and retried the same cursor at half the copies budget, by cause: statement_timeout (SQLSTATE 57014) or step_deadline (the 55 s per-step transaction deadline). At the 2,500-copy floor the abort is the call's error instead."),
	); err != nil {
		return fmt.Errorf("register SupplyChainImpactWinnersFullSweepHalvings counter: %w", err)
	}
	if inst.SupplyChainImpactWinnersFullSweepSkips, err = meter.Int64Counter(
		"eshu_dp_supply_chain_impact_winners_full_sweep_skips_total",
		metric.WithDescription("Bounded full winners sweep calls that ran no step, by reason: lock_busy (the resweep lock stayed busy; the cursor resumes next tick), contract_current, stood_down, supports_not_ready (a closed gate writes nothing), full_not_needed (the supports-ready start re-read full_needed false under the lock), no_running_sweep and restart_not_proven (a continue-only call never starts a sweep)."),
	); err != nil {
		return fmt.Errorf("register SupplyChainImpactWinnersFullSweepSkips counter: %w", err)
	}
	if inst.SupplyChainImpactWinnersFullSweepAborts, err = meter.Int64Counter(
		"eshu_dp_supply_chain_impact_winners_full_sweep_aborts_total",
		metric.WithDescription("Running bounded full winners sweeps a step ended without a stamp, by cause: supports_not_ready (the gate closed mid-sweep), full_not_needed or restart_not_proven (a restart the call could not prove its start reason for). The aborted sweep's batches stay committed; the next start is a new sweep from a NULL cursor."),
	); err != nil {
		return fmt.Errorf("register SupplyChainImpactWinnersFullSweepAborts counter: %w", err)
	}
	if inst.SupplyChainImpactWinnersFullSweepInProgress, err = meter.Int64Gauge(
		"eshu_dp_supply_chain_impact_winners_full_sweep_in_progress",
		metric.WithDescription("1 while the persisted bounded full winners sweep row has a sweep running, 0 when none, as this process last read it (after each sweep commit and on every maintainer contract read)."),
	); err != nil {
		return fmt.Errorf("register SupplyChainImpactWinnersFullSweepInProgress gauge: %w", err)
	}
	if inst.SupplyChainImpactWinnersFullSweepBatchesDone, err = meter.Int64Gauge(
		"eshu_dp_supply_chain_impact_winners_full_sweep_batches_done",
		metric.WithDescription("Batches the running bounded full winners sweep has committed, from the persisted sweep row as this process last read it; 0 when no sweep runs. It survives pod rolls because the row does."),
	); err != nil {
		return fmt.Errorf("register SupplyChainImpactWinnersFullSweepBatchesDone gauge: %w", err)
	}
	if inst.SupplyChainImpactWinnersFullSweepCopiesScanned, err = meter.Int64Gauge(
		"eshu_dp_supply_chain_impact_winners_full_sweep_copies_scanned",
		metric.WithDescription("covering_winner_idx entries the running bounded full winners sweep has read, from the persisted sweep row as this process last read it; 0 when no sweep runs. Compare it with the supports row estimate to read progress."),
	); err != nil {
		return fmt.Errorf("register SupplyChainImpactWinnersFullSweepCopiesScanned gauge: %w", err)
	}
	if inst.SupplyChainImpactWinnersScannedVolumeEscapes, err = meter.Int64Counter(
		"eshu_dp_supply_chain_impact_winners_scanned_volume_escapes_total",
		metric.WithDescription("Keyed winners ticks whose first admitted identifier alone held more pre-filter copies than twice the scanned-copies budget, so the tick admitted nothing and started or deferred to the bounded full sweep with reason scanned_volume instead of wedging on the probe. The hot copy count rides the tick log and span, never a metric label."),
	); err != nil {
		return fmt.Errorf("register SupplyChainImpactWinnersScannedVolumeEscapes counter: %w", err)
	}
	return registerSupplyChainImpactWinnersScopeBudgetInstruments(meter, inst)
}

// SupplyChainImpactWinnersFullReasonScannedVolume is a keyed tick whose
// first admitted identifier alone holds more pre-filter copies than the
// scanned-volume escape threshold (#11442), so it admitted nothing and
// handed off to the bounded full sweep instead of wedging on the probe.
const SupplyChainImpactWinnersFullReasonScannedVolume = "scanned_volume"

// RecordSupplyChainImpactWinnersScannedVolumeEscape counts one keyed tick
// that took the #11442 scanned-volume escape. It is safe on a nil receiver.
func (i *Instruments) RecordSupplyChainImpactWinnersScannedVolumeEscape(ctx context.Context) {
	if i == nil || i.SupplyChainImpactWinnersScannedVolumeEscapes == nil {
		return
	}
	i.SupplyChainImpactWinnersScannedVolumeEscapes.Add(ctx, 1)
}

// SupplyChainImpactWinnersFullSweepHalvingCause* are the closed cause values
// of the budget halvings counter.
const (
	// SupplyChainImpactWinnersFullSweepHalvingStatementTimeout is a batch
	// statement aborted with SQLSTATE 57014.
	SupplyChainImpactWinnersFullSweepHalvingStatementTimeout = "statement_timeout"
	// SupplyChainImpactWinnersFullSweepHalvingStepDeadline is the per-step
	// transaction deadline expiring.
	SupplyChainImpactWinnersFullSweepHalvingStepDeadline = "step_deadline"
)

// SupplyChainImpactWinnersFullSweepSkip* are the closed reason values of the
// skips counter; the abort causes reuse supports_not_ready, full_not_needed
// and restart_not_proven.
const (
	// SupplyChainImpactWinnersFullSweepSkipLockBusy is the resweep lock
	// staying busy through every retry.
	SupplyChainImpactWinnersFullSweepSkipLockBusy = "lock_busy"
	// SupplyChainImpactWinnersFullSweepSkipContractCurrent is the guard
	// finding the stored contract current.
	SupplyChainImpactWinnersFullSweepSkipContractCurrent = "contract_current"
	// SupplyChainImpactWinnersFullSweepSkipStoodDown is a newer binary's
	// contract or sweep target.
	SupplyChainImpactWinnersFullSweepSkipStoodDown = "stood_down"
	// SupplyChainImpactWinnersFullSweepSkipFullNotNeeded is the supports-ready
	// start re-reading full_needed false under the lock.
	SupplyChainImpactWinnersFullSweepSkipFullNotNeeded = "full_not_needed"
	// SupplyChainImpactWinnersFullSweepSkipNoRunningSweep is a continue-only
	// call that found no sweep running.
	SupplyChainImpactWinnersFullSweepSkipNoRunningSweep = "no_running_sweep"
	// SupplyChainImpactWinnersFullSweepSkipRestartNotProven is a continue-only
	// call that found a running sweep needing a restart it may not start.
	SupplyChainImpactWinnersFullSweepSkipRestartNotProven = "restart_not_proven"
)

// RecordSupplyChainImpactWinnersFullSweepSkipped counts one sweep call that
// ran no step under reason, a SupplyChainImpactWinnersFullSweepSkip* value.
// It is safe on a nil receiver.
func (i *Instruments) RecordSupplyChainImpactWinnersFullSweepSkipped(ctx context.Context, reason string) {
	if i == nil || i.SupplyChainImpactWinnersFullSweepSkips == nil {
		return
	}
	i.SupplyChainImpactWinnersFullSweepSkips.Add(ctx, 1, metric.WithAttributes(attribute.String("reason", reason)))
}

// RecordSupplyChainImpactWinnersFullSweepAbort counts one running sweep a
// step ended without a stamp under cause. It is safe on a nil receiver.
func (i *Instruments) RecordSupplyChainImpactWinnersFullSweepAbort(ctx context.Context, cause string) {
	if i == nil || i.SupplyChainImpactWinnersFullSweepAborts == nil {
		return
	}
	i.SupplyChainImpactWinnersFullSweepAborts.Add(ctx, 1, metric.WithAttributes(attribute.String("cause", cause)))
}

// RecordSupplyChainImpactWinnersFullSweepHalving counts one abort-and-retry
// at half the budget under cause, one of the
// SupplyChainImpactWinnersFullSweepHalving* constants. It is safe on a nil
// receiver.
func (i *Instruments) RecordSupplyChainImpactWinnersFullSweepHalving(ctx context.Context, cause string) {
	if i == nil || i.SupplyChainImpactWinnersFullSweepHalvings == nil {
		return
	}
	i.SupplyChainImpactWinnersFullSweepHalvings.Add(ctx, 1, metric.WithAttributes(attribute.String("cause", cause)))
}

// RecordSupplyChainImpactWinnersFullSweepProgress sets the three sweep-row
// gauges: running, committed batches and copies scanned. A sweep that is not
// running records 0 batches and 0 copies, whatever the row's last counts. It
// is safe on a nil receiver.
func (i *Instruments) RecordSupplyChainImpactWinnersFullSweepProgress(ctx context.Context, running bool, batchesDone, copiesScanned int64) {
	if i == nil {
		return
	}
	inProgress := int64(0)
	if running {
		inProgress = 1
	} else {
		batchesDone, copiesScanned = 0, 0
	}
	if i.SupplyChainImpactWinnersFullSweepInProgress != nil {
		i.SupplyChainImpactWinnersFullSweepInProgress.Record(ctx, inProgress)
	}
	if i.SupplyChainImpactWinnersFullSweepBatchesDone != nil {
		i.SupplyChainImpactWinnersFullSweepBatchesDone.Record(ctx, batchesDone)
	}
	if i.SupplyChainImpactWinnersFullSweepCopiesScanned != nil {
		i.SupplyChainImpactWinnersFullSweepCopiesScanned.Record(ctx, copiesScanned)
	}
}

// RecordSupplyChainImpactWinnersFullSweepBatch records one committed batch's
// wall time. It is safe on a nil receiver.
func (i *Instruments) RecordSupplyChainImpactWinnersFullSweepBatch(ctx context.Context, elapsed time.Duration) {
	if i == nil || i.SupplyChainImpactWinnersFullSweepBatchDuration == nil {
		return
	}
	i.SupplyChainImpactWinnersFullSweepBatchDuration.Record(ctx, elapsed.Seconds())
}

// RecordSupplyChainImpactWinnersFullSweepLockWait records one sweep call's
// lock retry wait; claimed is false when the call gave the tick back. It is
// safe on a nil receiver.
func (i *Instruments) RecordSupplyChainImpactWinnersFullSweepLockWait(ctx context.Context, waited time.Duration, claimed bool) {
	if i == nil || i.SupplyChainImpactWinnersFullSweepLockWait == nil {
		return
	}
	outcome := "claimed"
	if !claimed {
		outcome = "busy"
	}
	i.SupplyChainImpactWinnersFullSweepLockWait.Record(ctx, waited.Seconds(), metric.WithAttributes(attribute.String("outcome", outcome)))
}

// RecordSupplyChainImpactWinnersFullSweepStart counts one sweep start. It is
// safe on a nil receiver.
func (i *Instruments) RecordSupplyChainImpactWinnersFullSweepStart(ctx context.Context, restart bool) {
	if i == nil || i.SupplyChainImpactWinnersFullSweepStarts == nil {
		return
	}
	i.SupplyChainImpactWinnersFullSweepStarts.Add(ctx, 1, metric.WithAttributes(attribute.Bool("restart", restart)))
}

// RecordSupplyChainImpactWinnersFullSweepFinish counts one committed final
// stamp. It is safe on a nil receiver.
func (i *Instruments) RecordSupplyChainImpactWinnersFullSweepFinish(ctx context.Context) {
	if i == nil || i.SupplyChainImpactWinnersFullSweepFinishes == nil {
		return
	}
	i.SupplyChainImpactWinnersFullSweepFinishes.Add(ctx, 1)
}

// --- Consolidated from instruments_supply_chain_impact_winners_keyed.go (issue #13610). ---

// MetricDimensionPath labels eshu_dp_supply_chain_impact_winners_resweep_duration_seconds
// with the path that produced the sample (#9805). The value set is closed: the
// SupplyChainImpactWinnersPath* constants.
const MetricDimensionPath = "path"

// Write-conflict sites for
// eshu_dp_supply_chain_impact_winners_write_conflicts_total (#10851). The
// value set is closed: the SupplyChainImpactWinnersConflictSite* constants.
const (
	// SupplyChainImpactWinnersConflictSiteWriterCapture is the writer's
	// capture statement (fact_upsert staging, fact_retract staging).
	SupplyChainImpactWinnersConflictSiteWriterCapture = "writer_capture"
	// SupplyChainImpactWinnersConflictSiteWriterCommit is the writer
	// transaction's commit.
	SupplyChainImpactWinnersConflictSiteWriterCommit = "writer_commit"
	// SupplyChainImpactWinnersConflictSiteTick is any phase of a keyed
	// tick: the claim, the collapse, the consume, the build, the apply,
	// the stamp, or the commit.
	SupplyChainImpactWinnersConflictSiteTick = "tick"
)

// Resweep path label values. They are the closed set of the path label.
const (
	// SupplyChainImpactWinnersPathFull is the whole-table resweep: the startup
	// reconcile, or a keyed tick the cap sent to the bounded full sweep.
	SupplyChainImpactWinnersPathFull = "full"
	// SupplyChainImpactWinnersPathKeyed is a keyed resweep of the keys the dirty
	// log named.
	SupplyChainImpactWinnersPathKeyed = "keyed"
)

// Settle skip reason label values for
// eshu_dp_supply_chain_impact_winners_settle_skipped_rows_total (#9975 drain
// discriminator). They name why an admitted row stayed queued after the
// applied drain deleted, and are the closed set of the reason label on that
// counter.
const (
	// SupplyChainImpactWinnersSettleSkipNotInChunk is an admitted row the
	// chunk did not apply: the bounded-tick remainder the next tick
	// re-admits.
	SupplyChainImpactWinnersSettleSkipNotInChunk = "admitted_not_in_chunk"
	// SupplyChainImpactWinnersSettleSkipVersionMismatch is an admitted row
	// the chunk applied but whose dirty_version moved after admission, so
	// the version recheck kept it queued.
	SupplyChainImpactWinnersSettleSkipVersionMismatch = "in_chunk_version_mismatch"
)

// Dirty-log capture source label values for
// eshu_dp_supply_chain_impact_winners_capture_rows_total. They match the source
// column of supply_chain_impact_winners_dirty_log, and are the closed set of the
// source label on that counter.
const (
	// SupplyChainImpactWinnersSourceFactUpsert is a finding the writer inserted
	// or rewrote with changed content.
	SupplyChainImpactWinnersSourceFactUpsert = "fact_upsert"
	// SupplyChainImpactWinnersSourceFactRetract is a finding the writer retracted.
	SupplyChainImpactWinnersSourceFactRetract = "fact_retract"
	// SupplyChainImpactWinnersSourceActivation is a generation activation flip.
	SupplyChainImpactWinnersSourceActivation = "activation"
	// SupplyChainImpactWinnersSourceOperator is an operator-suppression
	// generation change.
	SupplyChainImpactWinnersSourceOperator = "operator"
	// SupplyChainImpactWinnersSourceScanner is a scanner classification or
	// association change.
	SupplyChainImpactWinnersSourceScanner = "scanner"
)

// Keyed winners tick phase label values (#9975). They are the closed set of the
// phase label on eshu_dp_supply_chain_impact_winners_tick_phase_duration_seconds.
// Each names one contiguous group of statements of ResweepWinnersKeyed, so the
// phases of a tick that reached them sum to the tick's wall time less the
// transaction rollback.
const (
	// SupplyChainImpactWinnersPhaseClaim is the transaction begin and the
	// resweep try-lock. It is the only phase of a tick that lost the lock.
	SupplyChainImpactWinnersPhaseClaim = "claim"
	// SupplyChainImpactWinnersPhaseConsume admits the oldest dirty-log window
	// into the consumed temp table (#9805 chunked consume). The per-source
	// tally and the delete of the applied rows run under the apply phase, once
	// the chunk bound has decided which admitted rows the tick applies.
	SupplyChainImpactWinnersPhaseConsume = "consume"
	// SupplyChainImpactWinnersPhaseCollapse folds the shared staging queue
	// into the dirty log (#10837 direction C): one atomic key-ordered
	// GROUP BY merge-upsert plus the seq-bounded delete, under the resweep
	// lock before the tick-clock read. A slow collapse reads as a slow
	// staging drain, not as a slow read or write.
	SupplyChainImpactWinnersPhaseCollapse = "collapse"
	// SupplyChainImpactWinnersPhaseBuildIdents is the identifier set built from
	// the consumed rows, its ANALYZE, and the cap check on it.
	SupplyChainImpactWinnersPhaseBuildIdents = "build_idents"
	// SupplyChainImpactWinnersPhaseBuildActiveFacts is the keyed active_facts
	// temp table (the probe into fact_records), the operator facts added to it,
	// and its ANALYZE.
	SupplyChainImpactWinnersPhaseBuildActiveFacts = "build_active_facts"
	// SupplyChainImpactWinnersPhaseApply converts a partially applied scope
	// row's remainder to fact rows, lock-then-deletes exactly the admitted
	// dirty rows this chunk applied in the global key order (tallying their
	// dirty_version sums by capture source; a re-marked key keeps its bumped
	// version for the next tick), and runs the winner select and the row
	// writes of one keyed apply statement.
	SupplyChainImpactWinnersPhaseApply = "apply"
	// SupplyChainImpactWinnersPhaseFullRebuild was the whole-table rebuild a
	// tick ran in place of the keyed build and apply because it went over the
	// cap. No tick emits it since #11119: an over-cap tick starts the bounded
	// full sweep instead (SupplyChainImpactWinnersPhaseSweepStart).
	SupplyChainImpactWinnersPhaseFullRebuild = "full_rebuild"
	// SupplyChainImpactWinnersPhaseSweepStart is an over-cap tick starting
	// the bounded full sweep in its own transaction (#11119 rule B): the sweep
	// row read, the start compare-and-set and the scope-mark record.
	SupplyChainImpactWinnersPhaseSweepStart = "sweep_start"
	// SupplyChainImpactWinnersPhaseStamp is the watermark stamp of a tick that
	// consumed nothing.
	SupplyChainImpactWinnersPhaseStamp = "stamp"
	// SupplyChainImpactWinnersPhaseCommit is the transaction commit.
	SupplyChainImpactWinnersPhaseCommit = "commit"
)

// SupplyChainImpactWinnersTickPhaseEvent is the span event each keyed winners
// tick phase adds to the active resweep span (#9975), carrying phase,
// duration_seconds, outcome (ok or error), and error_class when classified.
const SupplyChainImpactWinnersTickPhaseEvent = "supply_chain_impact.winners_tick_phase"

// Keyed winners tick phase span-event outcome values (#9975). They are the
// closed outcome set on SupplyChainImpactWinnersTickPhaseEvent.
const (
	SupplyChainImpactWinnersTickPhaseOutcomeOK    = "ok"
	SupplyChainImpactWinnersTickPhaseOutcomeError = "error"
)

// supplyChainImpactWinnersKeysBuckets span a quiet tick (a few keys) to the cap
// (50,000 identifiers) so an operator sees a tick approach the full-rebuild
// fallback.
var supplyChainImpactWinnersKeysBuckets = []float64{1, 10, 100, 1000, 5000, 10000, 25000, 50000, 100000}

// AttrPath returns a path attribute. v must be one of the
// SupplyChainImpactWinnersPath* constants.
func AttrPath(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionPath, v)
}

// supplyChainImpactWinnersDirtyLog holds the last dirty-log depth and oldest-row
// age a tick sampled, for the observable gauges to report at scrape time.
type supplyChainImpactWinnersDirtyLog struct {
	depth         atomic.Int64
	oldestAgeNano atomic.Int64
	sampled       atomic.Bool
}

// supplyChainImpactWinnersStaging holds the last staging-queue depth and
// oldest-row age a tick sampled (#10837 direction C), for the observable
// staging gauges to report at scrape time.
type supplyChainImpactWinnersStaging struct {
	depth         atomic.Int64
	oldestAgeNano atomic.Int64
	upperBound    atomic.Bool
	sampled       atomic.Bool
}

// registerSupplyChainImpactWinnersKeyedInstruments registers the keyed-resweep
// signals of #9805 on inst.
//
//   - eshu_dp_supply_chain_impact_winners_keys_per_sweep: canonical keys a keyed
//     tick recomputed. A value near the cap is the signal before a tick starts
//     the bounded full sweep.
//
//   - eshu_dp_supply_chain_impact_winners_identifiers_consumed_total: dirty-log
//     identifier rows a keyed tick consumed.
//
//   - eshu_dp_supply_chain_impact_winners_capture_rows_total{source}: dirty-log
//     marks appended to the log, by capture source. The impact writer counts
//     fact_upsert and fact_retract once their transaction commits; the maintainer counts
//     activation, operator and scanner (database triggers cannot emit a metric)
//     when it consumes them, summing dirty_version so one consumed row counts
//     every mark it collapsed. A source that goes flat while the others move is a
//     capture path that stopped.
//
//   - eshu_dp_supply_chain_impact_winners_dirty_log_depth and
//     ..._dirty_log_oldest_age_seconds: the dirty log's backlog and how long its
//     oldest row has waited, sampled every tick.
//
//   - eshu_dp_supply_chain_impact_winners_chunked_ticks_total: keyed ticks
//     that stopped at the chunk bound with dirty rows still queued and so
//     stamped no watermark. Rising with a falling depth is a healthy drain.
//
//   - eshu_dp_supply_chain_impact_winners_tick_phase_duration_seconds{phase}:
//     wall time of each phase of one keyed tick, so a slow tick reads as a slow
//     read (build_idents, build_active_facts), a slow write (apply, commit), or
//     a slow consume. A phase that fails still records the time it spent.
//
//   - eshu_dp_supply_chain_impact_winners_write_conflicts_total{site,
//     failure_class}: writer and tick statements the database aborted with a
//     deadlock or a serialization failure. The victim is classified only;
//     nothing retries.
//
// No label carries a canonical key, scope, repository or CVE.
func registerSupplyChainImpactWinnersKeyedInstruments(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.SupplyChainImpactWinnersKeysPerSweep, err = meter.Int64Histogram(
		"eshu_dp_supply_chain_impact_winners_keys_per_sweep",
		metric.WithDescription("Canonical keys one keyed supply-chain impact winners resweep recomputed. A value near the 50,000 identifier cap is the signal before a tick starts the bounded full sweep."),
		metric.WithExplicitBucketBoundaries(supplyChainImpactWinnersKeysBuckets...),
	); err != nil {
		return fmt.Errorf("register SupplyChainImpactWinnersKeysPerSweep histogram: %w", err)
	}
	if inst.SupplyChainImpactWinnersIdentifiersConsumed, err = meter.Int64Counter(
		"eshu_dp_supply_chain_impact_winners_identifiers_consumed_total",
		metric.WithDescription("Supply-chain impact winners dirty-log marks a keyed resweep consumed: the drain sums dirty_version, so one consumed row counts every mark it collapsed."),
	); err != nil {
		return fmt.Errorf("register SupplyChainImpactWinnersIdentifiersConsumed counter: %w", err)
	}
	if inst.SupplyChainImpactWinnersCaptureRows, err = meter.Int64Counter(
		"eshu_dp_supply_chain_impact_winners_capture_rows_total",
		metric.WithDescription("Supply-chain impact winners dirty-log marks appended, by source (fact_upsert, fact_retract, activation, operator, scanner). The impact writer counts fact_upsert and fact_retract after its transaction commits, so a rollback adds nothing; the maintainer counts the trigger sources activation, operator and scanner when it consumes them, summing dirty_version so one consumed row counts every mark it collapsed. A source that goes flat while the others move is a capture path that stopped."),
	); err != nil {
		return fmt.Errorf("register SupplyChainImpactWinnersCaptureRows counter: %w", err)
	}
	if inst.SupplyChainImpactWinnersChunkedTicks, err = meter.Int64Counter(
		"eshu_dp_supply_chain_impact_winners_chunked_ticks_total",
		metric.WithDescription("Keyed supply-chain impact winners ticks that stopped at the identifier chunk bound (post-expansion identifiers per transaction) with dirty-log rows still queued, so committed their chunk without stamping the watermark. A rising counter with a falling dirty-log depth is a backlog draining in bounded ticks; a rising counter with a flat or climbing depth means arrivals outpace the bound."),
	); err != nil {
		return fmt.Errorf("register SupplyChainImpactWinnersChunkedTicks counter: %w", err)
	}
	if inst.SupplyChainImpactWinnersTickPhaseDuration, err = meter.Float64Histogram(
		"eshu_dp_supply_chain_impact_winners_tick_phase_duration_seconds",
		metric.WithDescription("Wall time of one phase of a keyed supply-chain impact winners tick, by phase (claim, collapse, consume, build_idents, build_active_facts, apply, sweep_start, stamp, commit). One sample per phase the tick ran; a phase whose statement failed still records the time it spent, and a tick that lost the resweep lock records only claim. It splits the tick's resweep_duration_seconds into reads (build_idents, build_active_facts) and writes (apply, commit)."),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(supplyChainImpactWinnersResweepBuckets...),
	); err != nil {
		return fmt.Errorf("register SupplyChainImpactWinnersTickPhaseDuration histogram: %w", err)
	}
	inst.supplyChainImpactWinnersDirtyLog = new(supplyChainImpactWinnersDirtyLog)
	dirty := inst.supplyChainImpactWinnersDirtyLog
	if inst.SupplyChainImpactWinnersDirtyLogDepth, err = meter.Float64ObservableGauge(
		"eshu_dp_supply_chain_impact_winners_dirty_log_depth",
		metric.WithDescription("Rows waiting in the supply-chain impact winners dirty log at the last keyed tick this process sampled. A depth that keeps climbing means the keyed resweep is not keeping up or is not running."),
		metric.WithFloat64Callback(func(_ context.Context, o metric.Float64Observer) error {
			if dirty.sampled.Load() {
				o.Observe(float64(dirty.depth.Load()))
			}
			return nil
		}),
	); err != nil {
		return fmt.Errorf("register SupplyChainImpactWinnersDirtyLogDepth gauge: %w", err)
	}
	if inst.SupplyChainImpactWinnersDirtyLogOldestAge, err = meter.Float64ObservableGauge(
		"eshu_dp_supply_chain_impact_winners_dirty_log_oldest_age_seconds",
		metric.WithDescription("Age of the oldest row in the supply-chain impact winners dirty log at the last keyed tick this process sampled, 0 when the log was empty. It bounds how stale a winner can be behind the facts."),
		metric.WithUnit("s"),
		metric.WithFloat64Callback(func(_ context.Context, o metric.Float64Observer) error {
			if dirty.sampled.Load() {
				o.Observe(time.Duration(dirty.oldestAgeNano.Load()).Seconds())
			}
			return nil
		}),
	); err != nil {
		return fmt.Errorf("register SupplyChainImpactWinnersDirtyLogOldestAge gauge: %w", err)
	}
	inst.supplyChainImpactWinnersStaging = new(supplyChainImpactWinnersStaging)
	staging := inst.supplyChainImpactWinnersStaging
	if inst.SupplyChainImpactWinnersStagingDepth, err = meter.Float64ObservableGauge(
		"eshu_dp_supply_chain_impact_winners_staging_depth",
		metric.WithDescription("Rows waiting in the supply-chain impact winners staging queue at the last keyed tick this process sampled. A depth that keeps climbing means captures outpace the per-tick collapse."),
		metric.WithFloat64Callback(func(_ context.Context, o metric.Float64Observer) error {
			if staging.sampled.Load() {
				o.Observe(float64(staging.depth.Load()))
			}
			return nil
		}),
	); err != nil {
		return fmt.Errorf("register SupplyChainImpactWinnersStagingDepth gauge: %w", err)
	}
	if inst.SupplyChainImpactWinnersStagingOldestAge, err = meter.Float64ObservableGauge(
		"eshu_dp_supply_chain_impact_winners_staging_oldest_age_seconds",
		metric.WithDescription("Age of the oldest row in the supply-chain impact winners staging queue at the last keyed tick this process sampled, 0 when the queue was empty. It bounds how stale a capture can sit before the collapse folds it in."),
		metric.WithUnit("s"),
		metric.WithFloat64Callback(func(_ context.Context, o metric.Float64Observer) error {
			if staging.sampled.Load() {
				o.Observe(time.Duration(staging.oldestAgeNano.Load()).Seconds())
			}
			return nil
		}),
	); err != nil {
		return fmt.Errorf("register SupplyChainImpactWinnersStagingOldestAge gauge: %w", err)
	}
	if inst.SupplyChainImpactWinnersStagingDepthUpperBound, err = meter.Float64ObservableGauge(
		"eshu_dp_supply_chain_impact_winners_staging_depth_upper_bound",
		metric.WithDescription("1 when the last sampled supply-chain impact winners staging depth, and the dirty-log depth that includes it, is an upper bound (the visible seq span once the staged backlog passes the exact-count cap of one collapse budget), 0 when it is exact. The oldest-age gauges stay exact either way."),
		metric.WithFloat64Callback(func(_ context.Context, o metric.Float64Observer) error {
			if staging.sampled.Load() {
				bound := 0.0
				if staging.upperBound.Load() {
					bound = 1
				}
				o.Observe(bound)
			}
			return nil
		}),
	); err != nil {
		return fmt.Errorf("register SupplyChainImpactWinnersStagingDepthUpperBound gauge: %w", err)
	}
	if inst.SupplyChainImpactWinnersStagingCollapsed, err = meter.Int64Counter(
		"eshu_dp_supply_chain_impact_winners_staging_collapsed_rows_total",
		metric.WithDescription("Supply-chain impact winners staged rows one keyed tick collapsed into the dirty log: the seq-bounded delete count, so one collapsed group counts every mark it combined."),
	); err != nil {
		return fmt.Errorf("register SupplyChainImpactWinnersStagingCollapsed counter: %w", err)
	}
	if inst.SupplyChainImpactWinnersScopeRemainderConverted, err = meter.Int64Counter(
		"eshu_dp_supply_chain_impact_winners_scope_remainder_converted_rows_total",
		metric.WithDescription("Supply-chain impact winners dirty-log fact rows a keyed tick wrote (inserted or merged) when it converted the unapplied remainder of a partly applied scope row. Each converted row keeps its scope row's capture time, so while any is queued the watermark stays under that activation's scope mark: a rising rate with a flat watermark means a large activation is draining over bounded ticks."),
	); err != nil {
		return fmt.Errorf("register SupplyChainImpactWinnersScopeRemainderConverted counter: %w", err)
	}
	if inst.SupplyChainImpactWinnersSettleSkipped, err = meter.Int64Counter(
		"eshu_dp_supply_chain_impact_winners_settle_skipped_rows_total",
		metric.WithDescription("Supply-chain impact winners admitted dirty-log rows the applied drain left queued, by reason (admitted_not_in_chunk: the chunk did not apply them, the bounded-tick remainder; in_chunk_version_mismatch: the chunk applied them but their dirty_version moved after admission, so the version recheck kept them). A dominant admitted_not_in_chunk share with a flat watermark means the chunk bound holds the drain; a rising in_chunk_version_mismatch with a rising scope_remainder_converted rate names convert self-bump as the suppressor."),
	); err != nil {
		return fmt.Errorf("register SupplyChainImpactWinnersSettleSkipped counter: %w", err)
	}
	if inst.SupplyChainImpactWinnersWriteConflicts, err = meter.Int64Counter(
		"eshu_dp_supply_chain_impact_winners_write_conflicts_total",
		metric.WithDescription("Supply-chain impact winners writer and tick statements the database aborted with a deadlock (40P01) or a serialization failure (40001), by site (writer_capture, writer_commit, tick) and failure_class (deadlock, serialization_failure). The counter classifies the victim only: nothing retries, the transaction rolls back and the queue re-drives it."),
	); err != nil {
		return fmt.Errorf("register SupplyChainImpactWinnersWriteConflicts counter: %w", err)
	}
	return nil
}

// RecordSupplyChainImpactWinnersDirtyLog sets the dirty-log depth and oldest-row
// age the gauges report. It is safe on a nil receiver and from any goroutine.
func (i *Instruments) RecordSupplyChainImpactWinnersDirtyLog(depth int64, oldest time.Duration) {
	if i == nil || i.supplyChainImpactWinnersDirtyLog == nil {
		return
	}
	d := i.supplyChainImpactWinnersDirtyLog
	d.depth.Store(depth)
	d.oldestAgeNano.Store(int64(oldest))
	d.sampled.Store(true)
}

// RecordSupplyChainImpactWinnersTickPhase records the wall time one phase of a
// keyed winners tick spent, whether the phase succeeded or failed (#9975). phase
// must be one of the SupplyChainImpactWinnersPhase* constants. It is safe on a
// nil receiver and from any goroutine.
func (i *Instruments) RecordSupplyChainImpactWinnersTickPhase(ctx context.Context, phase string, spent time.Duration) {
	if i == nil || i.SupplyChainImpactWinnersTickPhaseDuration == nil {
		return
	}
	i.SupplyChainImpactWinnersTickPhaseDuration.Record(ctx, spent.Seconds(), metric.WithAttributes(AttrPhase(phase)))
}

// RecordSupplyChainImpactWinnersCapture counts rows appended to the winners
// dirty log under source: by the impact writer once its transaction commits, or by the
// maintainer at consume time for the trigger-owned sources. source must be one of the
// SupplyChainImpactWinnersSource* constants. A zero count records nothing, so a
// writer that captured nothing leaves its source's counter flat, which is the
// signal for a capture path that stopped. It is safe on a nil receiver.
func (i *Instruments) RecordSupplyChainImpactWinnersCapture(ctx context.Context, source string, rows int64) {
	if i == nil || i.SupplyChainImpactWinnersCaptureRows == nil || rows <= 0 {
		return
	}
	i.SupplyChainImpactWinnersCaptureRows.Add(ctx, rows, metric.WithAttributes(AttrSource(source)))
}

// RecordSupplyChainImpactWinnersStaging sets the staging-queue depth and
// oldest-row age the staging gauges report (#10837 direction C), and whether
// the depth is an upper bound (#11129). An empty queue reads as zero depth
// and zero age. It is safe on a nil receiver and from any goroutine.
func (i *Instruments) RecordSupplyChainImpactWinnersStaging(depth int64, oldest time.Duration, upperBound bool) {
	if i == nil || i.supplyChainImpactWinnersStaging == nil {
		return
	}
	s := i.supplyChainImpactWinnersStaging
	s.depth.Store(depth)
	s.oldestAgeNano.Store(int64(oldest))
	s.upperBound.Store(upperBound)
	s.sampled.Store(true)
}

// RecordSupplyChainImpactWinnersStagingCollapsed counts the staged rows one
// keyed tick collapsed into the dirty log (#10837 direction C): the
// seq-bounded delete count, so one collapsed group counts every mark it
// combined. A zero count records nothing. It is safe on a nil receiver.
func (i *Instruments) RecordSupplyChainImpactWinnersStagingCollapsed(ctx context.Context, rows int64) {
	if i == nil || i.SupplyChainImpactWinnersStagingCollapsed == nil || rows <= 0 {
		return
	}
	i.SupplyChainImpactWinnersStagingCollapsed.Add(ctx, rows)
}

// RecordSupplyChainImpactWinnersScopeRemainderConverted counts the dirty-log
// fact rows one keyed tick's scope-remainder convert wrote (#11145). A zero or
// negative count records nothing. It is safe on a nil receiver.
func (i *Instruments) RecordSupplyChainImpactWinnersScopeRemainderConverted(ctx context.Context, rows int64) {
	if i == nil || i.SupplyChainImpactWinnersScopeRemainderConverted == nil || rows <= 0 {
		return
	}
	i.SupplyChainImpactWinnersScopeRemainderConverted.Add(ctx, rows)
}

// RecordSupplyChainImpactWinnersSettleSkipped counts admitted dirty-log rows
// the applied drain left queued under reason (#9975 drain discriminator).
// reason must be one of the SupplyChainImpactWinnersSettleSkip* constants; a
// zero count or an unknown reason records nothing, so a tick that drained its
// window leaves the series flat. It is safe on a nil receiver.
func (i *Instruments) RecordSupplyChainImpactWinnersSettleSkipped(ctx context.Context, reason string, rows int64) {
	if i == nil || i.SupplyChainImpactWinnersSettleSkipped == nil || rows <= 0 {
		return
	}
	switch reason {
	case SupplyChainImpactWinnersSettleSkipNotInChunk,
		SupplyChainImpactWinnersSettleSkipVersionMismatch:
	default:
		return
	}
	i.SupplyChainImpactWinnersSettleSkipped.Add(ctx, rows, metric.WithAttributes(attribute.String(MetricDimensionReason, reason)))
}

// RecordSupplyChainImpactWinnersWriteConflict counts one writer or tick
// statement the database aborted with a write conflict (#10851) or with the
// Dec 7 statement-timeout guard tripping. site must be one of the
// SupplyChainImpactWinnersConflictSite* constants and class one of deadlock,
// serialization_failure, or statement_timeout; an empty class records
// nothing, and an unknown site is dropped so a typo'd caller cannot open a
// new series. It is safe on a nil receiver and from any goroutine.
func (i *Instruments) RecordSupplyChainImpactWinnersWriteConflict(ctx context.Context, site, class string) {
	if i == nil || i.SupplyChainImpactWinnersWriteConflicts == nil || class == "" {
		return
	}
	switch site {
	case SupplyChainImpactWinnersConflictSiteWriterCapture,
		SupplyChainImpactWinnersConflictSiteWriterCommit,
		SupplyChainImpactWinnersConflictSiteTick:
	default:
		return
	}
	i.SupplyChainImpactWinnersWriteConflicts.Add(ctx, 1, metric.WithAttributes(
		attribute.String(MetricDimensionSite, site),
		attribute.String(MetricDimensionFailureClass, class),
	))
}

// --- Consolidated from instruments_supply_chain_impact_winners_scope_budget.go (issue #13610). ---

// Scope pair outcome label values for
// eshu_dp_supply_chain_impact_winners_scope_pairs_total (#11836). They are
// the closed set of the outcome label on that counter.
const (
	// SupplyChainImpactWinnersScopePairExpanded is an admitted scope pair the
	// keyed tick expanded and that held at least one supports row.
	SupplyChainImpactWinnersScopePairExpanded = "expanded"
	// SupplyChainImpactWinnersScopePairEmpty is an admitted scope pair the
	// tick expanded that held no supports row.
	SupplyChainImpactWinnersScopePairEmpty = "empty"
	// SupplyChainImpactWinnersScopePairDeferred is an admitted scope pair the
	// tick left queued because the supports-row budget was spent.
	SupplyChainImpactWinnersScopePairDeferred = "deferred"
)

// supplyChainImpactWinnersScopeMarks holds the last queued scope-mark count a
// tick sampled, for the observable gauge to report at scrape time.
type supplyChainImpactWinnersScopeMarks struct {
	marks   atomic.Int64
	sampled atomic.Bool
}

// registerSupplyChainImpactWinnersScopeBudgetInstruments registers the
// budgeted keyed scope expansion and sweep prefold signals (#11836, #11964):
//
//   - eshu_dp_supply_chain_impact_winners_scope_pairs_total{outcome}: admitted
//     scope pairs per keyed tick, by expanded, empty or deferred. Under sharded
//     execution (ESHU_SUPPLY_CHAIN_IMPACT_WINNERS_SHARDS=16) only shard 0
//     emits this counter so K-way scope fan-out preserves 1x logical
//     scope-pair conservation; a scope whose supports rows hash solely to
//     shards 1..15 (such as a single-finding scope) holds zero rows on shard 0
//     and increments outcome="empty" while the owning shard(s) still expand
//     the rows and increment ..._scope_rows_expanded_total. Off-shard-0
//     deferrals are reported on ..._shard_scope_pairs_deferred_total instead.
//     A steady deferred rate is the scope backlog draining over bounded ticks;
//     the queued-marks gauge falling beside it is a healthy drain.
//   - ..._shard_scope_pairs_deferred_total: scope pairs deferred by the
//     per-tick supports-row budget across every shard (0..K-1) under sharded
//     execution (#11964), with zero labels so off-shard-0 deferrals are never
//     silent.
//   - ..._scope_rows_expanded_total: supports rows the expanded pairs held,
//     the I/O the budget bounds (conserved across all shards).
//   - ..._dirty_log_scope_marks: scope rows queued in the dirty log at the
//     last sample.
//   - ..._full_sweep_prefold_steps_total: sweep starts that committed a
//     budget-truncated staging collapse instead of starting, so the start
//     records every pre-start mark.
//
// No label carries a shard, scope, generation, key, repository or CVE.
func registerSupplyChainImpactWinnersScopeBudgetInstruments(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.SupplyChainImpactWinnersScopePairs, err = meter.Int64Counter(
		"eshu_dp_supply_chain_impact_winners_scope_pairs_total",
		metric.WithDescription("Supply-chain impact winners scope pairs (scope, generation) a keyed tick admitted, by outcome: expanded (held supports rows), empty (held none) or deferred (left queued because the per-tick supports-row budget was spent). Under ESHU_SUPPLY_CHAIN_IMPACT_WINNERS_SHARDS=16 only shard 0 records this counter to preserve 1x logical scope-pair conservation across K-way fan-out: a scope whose supports rows hash solely to shards 1..15 increments outcome=empty on shard 0 while the owning shard(s) still increment scope_rows_expanded_total, and deferrals across all shards 0..K-1 are recorded on eshu_dp_supply_chain_impact_winners_shard_scope_pairs_deferred_total. A steady deferred rate with a falling dirty_log_scope_marks gauge is a scope backlog draining over bounded ticks."),
	); err != nil {
		return fmt.Errorf("register SupplyChainImpactWinnersScopePairs counter: %w", err)
	}
	if inst.SupplyChainImpactWinnersShardScopePairsDeferred, err = meter.Int64Counter(
		"eshu_dp_supply_chain_impact_winners_shard_scope_pairs_deferred_total",
		metric.WithDescription("Supply-chain impact winners scope pairs (scope, generation) left queued by the per-tick supports-row budget across every shard (0..K-1) under sharded winners execution (ESHU_SUPPLY_CHAIN_IMPACT_WINNERS_SHARDS=16). Unlike scope_pairs_total (which samples shard 0 only to preserve 1x logical scope-pair conservation), every shard increments this counter whenever its tick defers pairs, so off-shard-0 scope-budget deferrals are never silent."),
	); err != nil {
		return fmt.Errorf("register SupplyChainImpactWinnersShardScopePairsDeferred counter: %w", err)
	}
	if inst.SupplyChainImpactWinnersScopeRowsExpanded, err = meter.Int64Counter(
		"eshu_dp_supply_chain_impact_winners_scope_rows_expanded_total",
		metric.WithDescription("Supply-chain impact winners supports rows the keyed tick's expanded scope pairs held: the read the per-tick scope budget (50,000 rows by default) bounds. One tick reads at most the budget plus its largest admitted pair."),
	); err != nil {
		return fmt.Errorf("register SupplyChainImpactWinnersScopeRowsExpanded counter: %w", err)
	}
	inst.supplyChainImpactWinnersScopeMarks = new(supplyChainImpactWinnersScopeMarks)
	marks := inst.supplyChainImpactWinnersScopeMarks
	if inst.SupplyChainImpactWinnersDirtyLogScopeMarks, err = meter.Float64ObservableGauge(
		"eshu_dp_supply_chain_impact_winners_dirty_log_scope_marks",
		metric.WithDescription("Scope marks queued in the supply-chain impact winners dirty log at the last tick this process sampled. A count that does not fall over three reads ten minutes apart means the keyed ticks are not draining the scope backlog."),
		metric.WithFloat64Callback(func(_ context.Context, o metric.Float64Observer) error {
			if marks.sampled.Load() {
				o.Observe(float64(marks.marks.Load()))
			}
			return nil
		}),
	); err != nil {
		return fmt.Errorf("register SupplyChainImpactWinnersDirtyLogScopeMarks gauge: %w", err)
	}
	if inst.SupplyChainImpactWinnersFullSweepPrefolds, err = meter.Int64Counter(
		"eshu_dp_supply_chain_impact_winners_full_sweep_prefold_steps_total",
		metric.WithDescription("Bounded full winners sweep starts (contract, supports-ready or keyed-cap) whose own staging collapse was cut by the per-transaction budget, so the transaction committed that collapse as a prefold step instead of starting. A sweep starts only once its collapse folded every staged mark it saw, so the start records every pre-start scope mark."),
	); err != nil {
		return fmt.Errorf("register SupplyChainImpactWinnersFullSweepPrefolds counter: %w", err)
	}
	return nil
}

// RecordSupplyChainImpactWinnersScopeExpansion counts one keyed tick's scope
// expansion: pairs expanded with rows, empty pairs, deferred pairs, and the
// supports rows read. Zero counts record nothing. It is safe on a nil
// receiver.
func (i *Instruments) RecordSupplyChainImpactWinnersScopeExpansion(ctx context.Context, expanded, empty, deferred, rows int64) {
	if i == nil {
		return
	}
	if i.SupplyChainImpactWinnersScopePairs != nil {
		for outcome, n := range map[string]int64{
			SupplyChainImpactWinnersScopePairExpanded: expanded,
			SupplyChainImpactWinnersScopePairEmpty:    empty,
			SupplyChainImpactWinnersScopePairDeferred: deferred,
		} {
			if n > 0 {
				i.SupplyChainImpactWinnersScopePairs.Add(ctx, n, metric.WithAttributes(attribute.String(MetricDimensionOutcome, outcome)))
			}
		}
	}
	if i.SupplyChainImpactWinnersScopeRowsExpanded != nil && rows > 0 {
		i.SupplyChainImpactWinnersScopeRowsExpanded.Add(ctx, rows)
	}
}

// RecordSupplyChainImpactWinnersShardScopePairsDeferred counts scope pairs
// deferred by the per-tick supports-row budget on any shard (0..K-1) under
// sharded execution (#11964). Zero or negative counts record nothing. It is
// safe on a nil receiver.
func (i *Instruments) RecordSupplyChainImpactWinnersShardScopePairsDeferred(ctx context.Context, deferred int64) {
	if i == nil || i.SupplyChainImpactWinnersShardScopePairsDeferred == nil || deferred <= 0 {
		return
	}
	i.SupplyChainImpactWinnersShardScopePairsDeferred.Add(ctx, deferred)
}

// RecordSupplyChainImpactWinnersDirtyLogScopeMarks sets the queued scope-mark
// count the gauge reports. It is safe on a nil receiver and from any
// goroutine.
func (i *Instruments) RecordSupplyChainImpactWinnersDirtyLogScopeMarks(marks int64) {
	if i == nil || i.supplyChainImpactWinnersScopeMarks == nil {
		return
	}
	i.supplyChainImpactWinnersScopeMarks.marks.Store(marks)
	i.supplyChainImpactWinnersScopeMarks.sampled.Store(true)
}

// RecordSupplyChainImpactWinnersFullSweepPrefold counts one prefold step. It
// is safe on a nil receiver.
func (i *Instruments) RecordSupplyChainImpactWinnersFullSweepPrefold(ctx context.Context) {
	if i == nil || i.SupplyChainImpactWinnersFullSweepPrefolds == nil {
		return
	}
	i.SupplyChainImpactWinnersFullSweepPrefolds.Add(ctx, 1)
}

// --- Consolidated from instruments_supply_chain_impact_write_statements.go (issue #13610). ---

// Per-statement write-transaction groups for
// eshu_dp_supply_chain_impact_write_tx_statement_duration_seconds (#11430).
// They are the closed set of the statement label: one series per pass per
// entered group, never one series per chunk, and no scope, generation, CVE,
// fact id or repository reaches the label.
const (
	// SupplyChainImpactWriteTxStatementConflictLock is the conflict-domain
	// advisory lock that serializes one (scope, generation).
	SupplyChainImpactWriteTxStatementConflictLock = "conflict_lock"
	// SupplyChainImpactWriteTxStatementSuppressionDiff is the suppression
	// diff read and walk inside the write transaction.
	SupplyChainImpactWriteTxStatementSuppressionDiff = "suppression_diff"
	// SupplyChainImpactWriteTxStatementAffectedProductDiff is the own-scope
	// affected_product diff read and walk inside the write transaction (#11743).
	SupplyChainImpactWriteTxStatementAffectedProductDiff = "affected_product_diff"
	// SupplyChainImpactWriteTxStatementAdmission is the fencing-token
	// admission check that rejects a stale pass whole.
	SupplyChainImpactWriteTxStatementAdmission = "admission"
	// SupplyChainImpactWriteTxStatementStoredRead is the read of the stored
	// rows the pass is about to overwrite.
	SupplyChainImpactWriteTxStatementStoredRead = "stored_read"
	// SupplyChainImpactWriteTxStatementFactInsert is the chunked finding-fact
	// upsert, aggregated to one sample per pass no matter how many chunks it
	// took.
	SupplyChainImpactWriteTxStatementFactInsert = "fact_insert"
	// SupplyChainImpactWriteTxStatementSupportsUpsert is the per-support
	// upsert of the fact ids the pass just wrote.
	SupplyChainImpactWriteTxStatementSupportsUpsert = "supports_upsert"
	// SupplyChainImpactWriteTxStatementWinnersCapture is the winners dirty-key
	// staging of the identifiers the pass wrote.
	SupplyChainImpactWriteTxStatementWinnersCapture = "winners_capture"
	// SupplyChainImpactWriteTxStatementRetract is the replace-set retraction
	// that tombstones the rows the pass did not rewrite.
	SupplyChainImpactWriteTxStatementRetract = "retract"
	// SupplyChainImpactWriteTxStatementSupportsDelete is the removal of the
	// supports of the facts the retraction tombstoned.
	SupplyChainImpactWriteTxStatementSupportsDelete = "supports_delete"
	// SupplyChainImpactWriteTxStatementRecoveryRead is the recovery report of
	// every CVE and advisory-group id the scope's rows name.
	SupplyChainImpactWriteTxStatementRecoveryRead = "recovery_read"
	// SupplyChainImpactWriteTxStatementPassState is the durable per-scope
	// pass-state record.
	SupplyChainImpactWriteTxStatementPassState = "pass_state"
	// SupplyChainImpactWriteTxStatementGoEvidenceClose is the closing
	// go-evidence shared locks, recheck and owed marker.
	SupplyChainImpactWriteTxStatementGoEvidenceClose = "go_evidence_close"
	// SupplyChainImpactWriteTxStatementCommit is the transaction commit
	// itself, timed on every pass, committed or not.
	SupplyChainImpactWriteTxStatementCommit = "commit"
)

// SupplyChainImpactWriteTxStatementLabels returns the closed statement label
// set in emission order.
func SupplyChainImpactWriteTxStatementLabels() []string {
	return []string{
		SupplyChainImpactWriteTxStatementConflictLock,
		SupplyChainImpactWriteTxStatementSuppressionDiff,
		SupplyChainImpactWriteTxStatementAffectedProductDiff,
		SupplyChainImpactWriteTxStatementAdmission,
		SupplyChainImpactWriteTxStatementStoredRead,
		SupplyChainImpactWriteTxStatementFactInsert,
		SupplyChainImpactWriteTxStatementSupportsUpsert,
		SupplyChainImpactWriteTxStatementWinnersCapture,
		SupplyChainImpactWriteTxStatementRetract,
		SupplyChainImpactWriteTxStatementSupportsDelete,
		SupplyChainImpactWriteTxStatementRecoveryRead,
		SupplyChainImpactWriteTxStatementPassState,
		SupplyChainImpactWriteTxStatementGoEvidenceClose,
		SupplyChainImpactWriteTxStatementCommit,
	}
}

// SupplyChainImpactWriteTxStatementTiming is one accumulated per-statement
// observation for a pass: the statement group and its wall time in seconds,
// already aggregated across chunks. The outcome travels beside the slice, not
// in it, so one slice serves the committed and the rolled-back emission.
type SupplyChainImpactWriteTxStatementTiming struct {
	Statement string
	Seconds   float64
}

// supplyChainImpactWriteTxStatementBuckets spans one statement group inside an
// impact write transaction from an uncontended advisory grant (sub-millisecond)
// to the 300 s ceiling a ~10k-row chunked upsert shares with the whole-tx
// buckets, so a per-statement tail reads against the same scale as the pass.
var supplyChainImpactWriteTxStatementBuckets = []float64{0.0005, 0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60, 120, 300}

// registerSupplyChainImpactWriteTxStatementInstruments registers the
// per-statement impact write-transaction signal of #11430:
//
//   - eshu_dp_supply_chain_impact_write_tx_statement_duration_seconds{statement,
//     outcome}: the wall time of one statement group inside one impact write
//     transaction. The fact_insert sample aggregates the whole chunked bulk
//     insert to one observation per pass; a rolled-back pass records the
//     groups that ran. Compare the committed fact_insert and commit series to
//     split the write_findings tail.
//
// No label carries a scope, repository, canonical key or CVE.
func registerSupplyChainImpactWriteTxStatementInstruments(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.SupplyChainImpactWriteTxStatementDuration, err = meter.Float64Histogram(
		"eshu_dp_supply_chain_impact_write_tx_statement_duration_seconds",
		metric.WithDescription("Wall time of one statement group inside one supply-chain impact write transaction, by statement (closed set: conflict_lock, suppression_diff, affected_product_diff, admission, stored_read, fact_insert, supports_upsert, winners_capture, retract, supports_delete, recovery_read, pass_state, go_evidence_close, commit) and outcome (committed, rolled_back). The fact_insert sample is one pass-level aggregate no matter how many bulk-insert chunks the pass took, and the commit sample is timed on every pass. A rolled-back pass records the groups that ran before the failure. Use the committed fact_insert and commit series to split the write_findings tail."),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(supplyChainImpactWriteTxStatementBuckets...),
	); err != nil {
		return fmt.Errorf("register SupplyChainImpactWriteTxStatementDuration histogram: %w", err)
	}
	return nil
}

// RecordSupplyChainImpactWriteTxStatements records one pass's accumulated
// per-statement write-transaction timings under outcome (committed or
// rolled_back). Each entry carries exactly the statement and outcome labels,
// so the series stay in the closed set. A nil or empty slice records nothing.
// It is safe on a nil receiver and on an Instruments that did not register
// the instrument.
func (i *Instruments) RecordSupplyChainImpactWriteTxStatements(ctx context.Context, outcome string, statements []SupplyChainImpactWriteTxStatementTiming) {
	if i == nil || i.SupplyChainImpactWriteTxStatementDuration == nil {
		return
	}
	for _, statement := range statements {
		i.SupplyChainImpactWriteTxStatementDuration.Record(ctx, statement.Seconds,
			metric.WithAttributes(AttrStatement(statement.Statement), AttrOutcome(outcome)))
	}
}
