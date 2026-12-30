// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package telemetry //nolint:filelength // Consolidated instrument registrations for the ingestion domain (#13610); the registry is reviewed as one table per domain, mirroring instruments.go.

import (
	"context"
	"fmt"
	"slices"

	"github.com/eshu-hq/eshu/go/internal/telemetry/contract"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// --- Consolidated from instruments_changed_since.go (issue #13610). ---

// Bucket boundaries of the changed-since link histograms (#7127 PR-3a). A
// link of the largest repository takes about 13 s warm in the QA environment and is
// bounded by a 120 s statement timeout; delta rows and keys span a
// one-file change to a 1.3M-key scope.
var (
	changedSinceLinkDurationBuckets = []float64{0.01, 0.05, 0.1, 0.5, 1, 2.5, 5, 10, 20, 30, 60, 120}
	changedSinceLinkRowBuckets      = []float64{0, 1, 10, 100, 1000, 10000, 100000, 1000000}
	changedSinceLinkKeyBuckets      = []float64{10, 100, 1000, 10000, 100000, 500000, 1000000, 2000000}
)

// registerChangedSinceLinkInstruments registers the changed-since link
// writer's counters, gauges and histograms on inst.
func registerChangedSinceLinkInstruments(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.GenerationRetentionOverLimitBatches, err = meter.Int64Counter(
		"eshu_dp_generation_retention_over_limit_batches_total",
		metric.WithDescription("Generation retention batches of one generation admitted over BatchRowLimit by its changed-since ledger rows"),
	); err != nil {
		return fmt.Errorf("register GenerationRetentionOverLimitBatches counter: %w", err)
	}
	if inst.ChangedSinceLinks, err = meter.Int64Counter(
		"eshu_dp_changed_since_links_total",
		metric.WithDescription("Changed-since link attempts by link_kind and outcome"),
	); err != nil {
		return fmt.Errorf("register ChangedSinceLinks counter: %w", err)
	}
	if inst.ChangedSinceAckJournal, err = meter.Int64Counter(
		"eshu_dp_changed_since_ack_journal_total",
		metric.WithDescription("Committed projector Acks with the changed-since journal on, by outcome (journaled, exists, gate_skipped)"),
	); err != nil {
		return fmt.Errorf("register ChangedSinceAckJournal counter: %w", err)
	}
	if inst.ChangedSinceLinkRetries, err = meter.Int64Counter(
		"eshu_dp_changed_since_link_retries_total",
		metric.WithDescription("Non-counting changed-since link outcomes by reason"),
	); err != nil {
		return fmt.Errorf("register ChangedSinceLinkRetries counter: %w", err)
	}
	if inst.ChangedSinceLinkFailures, err = meter.Int64Counter(
		"eshu_dp_changed_since_link_failures_total",
		metric.WithDescription("Counting changed-since link failures by failure_class"),
	); err != nil {
		return fmt.Errorf("register ChangedSinceLinkFailures counter: %w", err)
	}
	if inst.ChangedSinceLinkRetryingScopes, err = meter.Int64Gauge(
		"eshu_dp_changed_since_link_retrying_scopes",
		metric.WithDescription("Scopes whose head changed-since activation has a counted failure pending"),
	); err != nil {
		return fmt.Errorf("register ChangedSinceLinkRetryingScopes gauge: %w", err)
	}
	if inst.ChangedSinceLinkPoisonedScopes, err = meter.Int64Gauge(
		"eshu_dp_changed_since_link_poisoned_scopes",
		metric.WithDescription("Scopes carrying the link_poisoned marker until their next full link"),
	); err != nil {
		return fmt.Errorf("register ChangedSinceLinkPoisonedScopes gauge: %w", err)
	}
	if inst.ChangedSinceChainBreaks, err = meter.Int64Counter(
		"eshu_dp_changed_since_chain_breaks_total",
		metric.WithDescription("Changed-since activations advanced without a link, by reason"),
	); err != nil {
		return fmt.Errorf("register ChangedSinceChainBreaks counter: %w", err)
	}
	if inst.ChangedSinceLinkBacklog, err = meter.Int64Gauge(
		"eshu_dp_changed_since_link_backlog",
		metric.WithDescription("Changed-since activation rows above their scope cursor"),
	); err != nil {
		return fmt.Errorf("register ChangedSinceLinkBacklog gauge: %w", err)
	}
	if inst.ChangedSinceLinkLag, err = meter.Float64Gauge(
		"eshu_dp_changed_since_link_lag_seconds",
		metric.WithDescription("Age of the oldest changed-since activation above its scope cursor"),
		metric.WithUnit("s"),
	); err != nil {
		return fmt.Errorf("register ChangedSinceLinkLag gauge: %w", err)
	}
	if inst.ChangedSinceStateBytes, err = meter.Int64Gauge(
		"eshu_dp_changed_since_state_bytes",
		metric.WithDescription("Total size of the changed-since key-state table"),
		metric.WithUnit("By"),
	); err != nil {
		return fmt.Errorf("register ChangedSinceStateBytes gauge: %w", err)
	}
	if inst.ChangedSinceStateRows, err = meter.Int64Gauge(
		"eshu_dp_changed_since_state_rows",
		metric.WithDescription("Planner row estimate of the changed-since key-state table"),
	); err != nil {
		return fmt.Errorf("register ChangedSinceStateRows gauge: %w", err)
	}
	if inst.ChangedSinceDeltasBytes, err = meter.Int64Gauge(
		"eshu_dp_changed_since_deltas_bytes",
		metric.WithDescription("Total size of the changed-since link-delta table"),
		metric.WithUnit("By"),
	); err != nil {
		return fmt.Errorf("register ChangedSinceDeltasBytes gauge: %w", err)
	}
	if inst.ChangedSinceDeltasRows, err = meter.Int64Gauge(
		"eshu_dp_changed_since_deltas_rows",
		metric.WithDescription("Planner row estimate of the changed-since link-delta table"),
	); err != nil {
		return fmt.Errorf("register ChangedSinceDeltasRows gauge: %w", err)
	}
	if inst.ChangedSinceLedgerOrphans, err = meter.Int64Gauge(
		"eshu_dp_changed_since_ledger_orphans",
		metric.WithDescription("Changed-since ledger rows naming a pruned generation, or bucket counts with no link, by kind"),
	); err != nil {
		return fmt.Errorf("register ChangedSinceLedgerOrphans gauge: %w", err)
	}
	if inst.ChangedSinceLedgerReads, err = meter.Int64Counter(
		"eshu_dp_changed_since_ledger_reads_total",
		metric.WithDescription("Changed-since read attempts with the ledger-read switch on, by outcome (ledger_single, ledger_chain, fallback_<reason>)"),
	); err != nil {
		return fmt.Errorf("register ChangedSinceLedgerReads counter: %w", err)
	}
	if inst.ChangedSinceLinkDuration, err = meter.Float64Histogram(
		"eshu_dp_changed_since_link_duration_seconds",
		metric.WithDescription("Committed changed-since link transaction duration by link_kind"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(changedSinceLinkDurationBuckets...),
	); err != nil {
		return fmt.Errorf("register ChangedSinceLinkDuration histogram: %w", err)
	}
	if inst.ChangedSinceLinkDeltaRows, err = meter.Int64Histogram(
		"eshu_dp_changed_since_link_delta_rows",
		metric.WithDescription("Link delta rows written by one changed-since link, by link_kind"),
		metric.WithExplicitBucketBoundaries(changedSinceLinkRowBuckets...),
	); err != nil {
		return fmt.Errorf("register ChangedSinceLinkDeltaRows histogram: %w", err)
	}
	if inst.ChangedSinceLinkKeys, err = meter.Int64Histogram(
		"eshu_dp_changed_since_link_keys",
		metric.WithDescription("Effective keys of the generation one changed-since link reached, by link_kind"),
		metric.WithExplicitBucketBoundaries(changedSinceLinkKeyBuckets...),
	); err != nil {
		return fmt.Errorf("register ChangedSinceLinkKeys histogram: %w", err)
	}
	return nil
}

// --- Consolidated from instruments_collector_cursor.go (issue #13610). ---

// Closed outcomes for eshu_dp_collector_cursor_decisions_total. Every outcome
// outside this set folds to CollectorCursorOutcomeOther so no satellite or
// caller value can widen the label cardinality.
const (
	// CollectorCursorOutcomeInjected: a stored cursor was loaded and injected
	// into Request.Config["host_scope_cursor"] for the claimed work item.
	CollectorCursorOutcomeInjected = "injected"
	// CollectorCursorOutcomeMiss: no stored cursor existed for the scope on
	// this claim, so the request omitted host_scope_cursor.
	CollectorCursorOutcomeMiss = "miss"
	// CollectorCursorOutcomeAdvanced: a complete or partial result armed a
	// compare-and-advance cursor writer for atomic commit with facts.
	CollectorCursorOutcomeAdvanced = "advanced"
	// CollectorCursorOutcomeUnchangedShortCircuit: an unchanged result
	// completed with zero facts and validated, touched, or rotated its cursor
	// (or kept the zero-DB-write path when no cursor existed).
	CollectorCursorOutcomeUnchangedShortCircuit = "unchanged_short_circuit"
	// CollectorCursorOutcomeHeld: the satellite explicitly held the cursor
	// (cursor.hold=true) without advancing cursor fields.
	CollectorCursorOutcomeHeld = "held"
	// CollectorCursorOutcomeCASConflict: compare-and-advance or unchanged
	// touch observed a stale cas_version during commit.
	CollectorCursorOutcomeCASConflict = "cas_conflict"
	// CollectorCursorOutcomeInvalidCursor: the satellite emitted a malformed,
	// oversized, intermediate-page, failure-state, or single-call cursor
	// payload that failed closed as invalid_result.
	CollectorCursorOutcomeInvalidCursor = "invalid_cursor"
	// CollectorCursorOutcomeOther counts an outcome outside this closed set.
	CollectorCursorOutcomeOther = "other"
)

var collectorCursorOutcomes = [...]string{
	CollectorCursorOutcomeInjected,
	CollectorCursorOutcomeMiss,
	CollectorCursorOutcomeAdvanced,
	CollectorCursorOutcomeUnchangedShortCircuit,
	CollectorCursorOutcomeHeld,
	CollectorCursorOutcomeCASConflict,
	CollectorCursorOutcomeInvalidCursor,
	CollectorCursorOutcomeOther,
}

// CollectorCursorOutcomes returns the closed, ordered collector cursor outcome set.
func CollectorCursorOutcomes() []string {
	return slices.Clone(collectorCursorOutcomes[:])
}

// CollectorCursorOutcome maps outcome onto the closed collector cursor outcome set.
func CollectorCursorOutcome(outcome string) string {
	if slices.Contains(collectorCursorOutcomes[:], outcome) {
		return outcome
	}
	return CollectorCursorOutcomeOther
}

// CollectorCursorKind maps collectorKind onto the closed scope.AllCollectorKinds
// label set, folding any unknown or blank value to GenerationCollectorKindOther.
func CollectorCursorKind(collectorKind string) string {
	if _, known := generationCollectorKinds[collectorKind]; known {
		return collectorKind
	}
	return GenerationCollectorKindOther
}

// RecordCollectorCursorDecision counts one generic collector scope cursor
// decision. Nil instruments skip the metric. Labels are strictly bounded to
// collector_kind (closed scope.AllCollectorKinds set with "other" fallback)
// and outcome (closed CollectorCursorOutcomes set with "other" fallback): no
// scope_id, instance_id, etag, cursor_value, or generation_id ever becomes a
// label.
func (inst *Instruments) RecordCollectorCursorDecision(ctx context.Context, collectorKind, outcome string) {
	if inst == nil || inst.CollectorCursorDecisions == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	inst.CollectorCursorDecisions.Add(context.WithoutCancel(ctx), 1, metric.WithAttributes(
		AttrCollectorKind(CollectorCursorKind(collectorKind)),
		AttrOutcome(CollectorCursorOutcome(outcome)),
	))
}

// registerCollectorCursorDecisions registers eshu_dp_collector_cursor_decisions_total.
func registerCollectorCursorDecisions(meter metric.Meter, inst *Instruments) error {
	var err error
	inst.CollectorCursorDecisions, err = meter.Int64Counter(
		"eshu_dp_collector_cursor_decisions_total",
		metric.WithDescription("Generic collector scope cursor decisions by collector_kind and closed outcome (injected, miss, advanced, unchanged_short_circuit, held, cas_conflict, invalid_cursor, other). Labels are strictly bounded; scope_id, instance_id, etag, cursor_value, and generation_id never become labels"),
	)
	if err != nil {
		return fmt.Errorf("register CollectorCursorDecisions counter: %w", err)
	}
	return nil
}

// --- Consolidated from instruments_collector_instance_projection.go (issue #13610). ---

// Closed pass outcomes of the collector_instances projection repair sweep
// (eshu-hq/eshu#11715): the outcome label of
// eshu_dp_collector_instance_projection_repair_passes_total.
const (
	// CollectorInstanceProjectionRepairSuccess: the sweep read every row that
	// was not current and tried to repair each one.
	CollectorInstanceProjectionRepairSuccess = "success"
	// CollectorInstanceProjectionRepairError: a read or write failed and the
	// pass stopped. Rows it did not reach stay not current; the satellite
	// reader refuses an enabled live one.
	CollectorInstanceProjectionRepairError = "error"
	// CollectorInstanceProjectionRepairCanceled: the coordinator shut down
	// mid-pass (the pass context is done and the error wraps
	// context.Canceled). Nothing failed; the next run resumes the sweep.
	CollectorInstanceProjectionRepairCanceled = "canceled"
)

// Closed row outcomes of one repair pass: the outcome label of
// eshu_dp_collector_instance_projection_repair_rows_total.
const (
	// collectorInstanceProjectionRowRepaired: the compare-and-set wrote the
	// projection and the row is now current.
	collectorInstanceProjectionRowRepaired = "repaired"
	// collectorInstanceProjectionRowRaced: the compare-and-set matched no row
	// because the row changed under it: its configuration changed after the
	// read, another writer made it current first, or it was deleted.
	collectorInstanceProjectionRowRaced = "raced"
	// collectorInstanceProjectionRowSuppressed: the compare-and-set matched no
	// row, yet a re-read finds the row still not current with the same
	// digest: a row-level trigger dropped the write. The migration 254 fence
	// does this to a public-advisory-owned row for any role that does not own
	// scanner_advisory_owned_instances; only the protected reconcile can
	// project such a row.
	collectorInstanceProjectionRowSuppressed = "suppressed"
)

var collectorInstanceProjectionRepairOutcomes = [...]string{
	CollectorInstanceProjectionRepairSuccess,
	CollectorInstanceProjectionRepairError,
	CollectorInstanceProjectionRepairCanceled,
}

// CollectorInstanceProjectionRepairOutcomes returns the closed, ordered pass
// outcome set.
func CollectorInstanceProjectionRepairOutcomes() []string {
	return slices.Clone(collectorInstanceProjectionRepairOutcomes[:])
}

// registerCollectorInstanceProjectionRepair registers the #11715 repair sweep
// instruments on inst.
func registerCollectorInstanceProjectionRepair(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.CollectorInstanceProjectionRepairPasses, err = meter.Int64Counter(
		"eshu_dp_collector_instance_projection_repair_passes_total",
		metric.WithDescription("collector_instances projection repair passes run by the workflow coordinator after reconcile, by closed outcome"),
		metric.WithUnit("{pass}"),
	); err != nil {
		return fmt.Errorf("register CollectorInstanceProjectionRepairPasses counter: %w", err)
	}
	if inst.CollectorInstanceProjectionRepairRows, err = meter.Int64Counter(
		"eshu_dp_collector_instance_projection_repair_rows_total",
		metric.WithDescription("collector_instances rows the projection repair sweep tried, by closed outcome repaired, raced, or suppressed"),
		metric.WithUnit("{row}"),
	); err != nil {
		return fmt.Errorf("register CollectorInstanceProjectionRepairRows counter: %w", err)
	}
	if inst.CollectorInstanceProjectionNotCurrentRows, err = meter.Int64Gauge(
		"eshu_dp_collector_instance_projection_not_current_rows",
		metric.WithDescription("enabled, live collector_instances rows whose projection was still not current after the last successful repair pass: the rows the satellite reader refuses"),
		metric.WithUnit("{row}"),
	); err != nil {
		return fmt.Errorf("register CollectorInstanceProjectionNotCurrentRows gauge: %w", err)
	}
	if inst.CollectorInstanceProjectionAckedDisabledNotCurrentRows, err = meter.Int64Gauge(
		"eshu_dp_collector_instance_projection_acked_disabled_not_current_rows",
		metric.WithDescription("disabled or deactivated collector_instances rows whose projection was still not current after the last successful repair pass and that a hosted-sensitive terminal-failure acknowledgement names: the rows the satellite acknowledgements reader refuses"),
		metric.WithUnit("{row}"),
	); err != nil {
		return fmt.Errorf("register CollectorInstanceProjectionAckedDisabledNotCurrentRows gauge: %w", err)
	}
	return nil
}

// RecordCollectorInstanceProjectionRepair records one repair pass: the pass
// outcome, the rows it repaired, the rows whose compare-and-set raced, the rows
// a row-level trigger suppressed, and, on success only, the enabled live rows
// still not current after it and the acknowledged disabled rows still not
// current (#11755). An error or canceled pass did not measure the backlog, so
// it leaves both gauges at the last measured value. A successful pass that
// found nothing not current records 0 on both, since the caller skips the
// recounts exactly then. Row counts add
// no series when zero. Labels stay outcome-only: no instance id or collector
// kind becomes a label. Nil instruments skip the signal.
func (inst *Instruments) RecordCollectorInstanceProjectionRepair(ctx context.Context, outcome string, repaired, raced, suppressed, notCurrent, ackedDisabledNotCurrent int64) {
	if inst == nil {
		return
	}
	if inst.CollectorInstanceProjectionRepairPasses != nil {
		inst.CollectorInstanceProjectionRepairPasses.Add(ctx, 1, metric.WithAttributes(AttrOutcome(outcome)))
	}
	if inst.CollectorInstanceProjectionRepairRows != nil {
		if repaired > 0 {
			inst.CollectorInstanceProjectionRepairRows.Add(ctx, repaired, metric.WithAttributes(AttrOutcome(collectorInstanceProjectionRowRepaired)))
		}
		if raced > 0 {
			inst.CollectorInstanceProjectionRepairRows.Add(ctx, raced, metric.WithAttributes(AttrOutcome(collectorInstanceProjectionRowRaced)))
		}
		if suppressed > 0 {
			inst.CollectorInstanceProjectionRepairRows.Add(ctx, suppressed, metric.WithAttributes(AttrOutcome(collectorInstanceProjectionRowSuppressed)))
		}
	}
	if outcome == CollectorInstanceProjectionRepairSuccess && inst.CollectorInstanceProjectionNotCurrentRows != nil {
		inst.CollectorInstanceProjectionNotCurrentRows.Record(ctx, max(notCurrent, 0))
	}
	if outcome == CollectorInstanceProjectionRepairSuccess && inst.CollectorInstanceProjectionAckedDisabledNotCurrentRows != nil {
		inst.CollectorInstanceProjectionAckedDisabledNotCurrentRows.Record(ctx, max(ackedDisabledNotCurrent, 0))
	}
}

// --- Consolidated from instruments_collector_terminal_failure_ack.go (issue #13610). ---

// registerCollectorTerminalFailureAcknowledgements registers the operator
// acknowledgement outcome counter for collector terminal failures (#8830) on
// inst.
func registerCollectorTerminalFailureAcknowledgements(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.CollectorTerminalFailureAcknowledgements, err = meter.Int64Counter(
		"eshu_dp_collector_terminal_failure_acknowledgements_total",
		metric.WithDescription("Operator acknowledgement requests for a collector terminal failure, by closed outcome"),
		metric.WithUnit("{acknowledgement}"),
	); err != nil {
		return fmt.Errorf("register CollectorTerminalFailureAcknowledgements counter: %w", err)
	}
	return nil
}

// registerCollectorGenerationQuarantine registers the counter for generations
// Service.Run quarantined instead of stopping the collector (#13523) on inst.
func registerCollectorGenerationQuarantine(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.CollectorGenerationQuarantined, err = meter.Int64Counter(
		"eshu_dp_collector_generation_quarantined_total",
		metric.WithDescription("Generations dead-lettered and skipped because one repository failed collection, by collector_kind and closed failure_class (terminal_failure, missing_terminal, frame_too_large, invalid_frame, process_exit, other)"),
		metric.WithUnit("{generation}"),
	); err != nil {
		return fmt.Errorf("register CollectorGenerationQuarantined counter: %w", err)
	}
	return nil
}

// --- Consolidated from instruments_delta_baseline.go (issue #13610). ---

// registerProjectorDeltaBaselineFence registers the delta-baseline fence
// counter (#7319) on inst. It is separate from
// eshu_dp_superseded_generation_fence_total because a baseline refusal is an
// expected result of projector lag, not the alert-worthy #7130 signal.
func registerProjectorDeltaBaselineFence(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.ProjectorDeltaBaselineFence, err = meter.Int64Counter(
		"eshu_dp_projector_delta_baseline_fence_total",
		metric.WithDescription("Projector delta-baseline fence decisions by phase (preflight, ack) and outcome"),
	); err != nil {
		return fmt.Errorf("register ProjectorDeltaBaselineFence counter: %w", err)
	}
	return nil
}

// registerProjectorDeltaBaseMissingReindex registers the base-missing reindex
// request counter on inst. A base-missing refusal commits first and the
// per-repository reindex watermark is a best-effort second statement, so a
// watermark that fails every cycle would otherwise be invisible: this counter
// is the operator signal for that statement's outcome.
func registerProjectorDeltaBaseMissingReindex(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.ProjectorDeltaBaseMissingReindex, err = meter.Int64Counter(
		"eshu_dp_projector_delta_base_missing_reindex_total",
		metric.WithDescription("Reindex-watermark requests issued after a delta base-missing refusal, by outcome: "+
			"requested, failed, incomplete, skipped_unsupported_scope"),
	); err != nil {
		return fmt.Errorf("register ProjectorDeltaBaseMissingReindex counter: %w", err)
	}
	return nil
}

// deltaTouchedRatioBuckets bounds the cumulative-delta touched ratio: the
// #8780 shim measured p95 0.126 on the busiest repositories, and the growth
// valve fires at 0.5. A ratio above 1 means more touched paths than base
// files (a mostly added tree).
var deltaTouchedRatioBuckets = []float64{0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2}

// registerCollectorDeltaTouchedRatio registers the #8780 cumulative-delta
// growth histogram on inst. The outcome label is the closed set delta (the
// cumulative delta was used) or delta_exceeds_base_half (the growth valve took
// a full snapshot instead).
func registerCollectorDeltaTouchedRatio(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.DeltaTouchedRatio, err = meter.Float64Histogram(
		"eshu_dp_collector_delta_touched_ratio",
		metric.WithDescription("Cumulative git delta touched paths over the union base's tracked files per delta sync, "+
			"by outcome: delta (used) or delta_exceeds_base_half (the growth valve took a full snapshot)"),
		metric.WithExplicitBucketBoundaries(deltaTouchedRatioBuckets...),
	); err != nil {
		return fmt.Errorf("register DeltaTouchedRatio histogram: %w", err)
	}
	return nil
}

// AttrPhase returns a phase attribute naming a closed phase: the fence phase
// that recorded a delta-baseline decision (preflight or ack), or the keyed
// winners tick phase (the SupplyChainImpactWinnersPhase* constants, #9975).
func AttrPhase(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionPhase, v)
}

// --- Consolidated from instruments_delta_union.go (issue #13610). ---

// Closed mode values for eshu_dp_projector_delta_projection_duration_seconds
// and structured delta_projection_mode log fields.
const (
	DeltaProjectionModeFastPath               = "fast_path"
	DeltaProjectionModeUnionRebuild           = "union_rebuild"
	DeltaProjectionModeUnionCrossFileFallback = "union_cross_file_fallback"
)

// Closed stage values for eshu_dp_projector_delta_projection_duration_seconds.
const (
	DeltaProjectionStageLoadFacts       = "load_facts"
	DeltaProjectionStageBuildProjection = "build_projection"
	DeltaProjectionStageCanonicalWrite  = "canonical_write"
	DeltaProjectionStageContentWrite    = "content_write"
)

// deltaUnionFactCountBuckets bounds the union fact-count histogram: delta
// generations stay small while their base can reach six figures.
var deltaUnionFactCountBuckets = []float64{10, 100, 1000, 10000, 50000, 100000, 250000}

// registerProjectorDeltaUnion registers the #7797 and Incremental Indexing v2
// delta-projection instruments on inst: one counter of union/fast-path read
// outcomes, one histogram of the fact counts behind each decision, and one
// per-stage duration histogram reusing projectorStageDurationBuckets. Labels
// stay bounded: outcome is the closed projector.DeltaUnionOutcome set
// (union_base_found, union_base_missing_refused, union_resolve_failed,
// union_scope_mismatch, fast_path, union_cross_file_fallback, union_rebuild),
// kind is base, delta, or union, mode is fast_path/union_rebuild/
// union_cross_file_fallback, and stage is load_facts/build_projection/
// canonical_write/content_write. Commit SHAs, scope ids, and generation ids
// never become labels.
func registerProjectorDeltaUnion(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.ProjectorDeltaUnion, err = meter.Int64Counter(
		"eshu_dp_projector_delta_union_total",
		metric.WithDescription("Delta-base union and fast-path fact-load decisions by outcome: "+
			"union_base_found (the delta projected over its base full generation), "+
			"union_base_missing_refused (no projected base, the delta was refused), "+
			"union_resolve_failed (non-refusal lookup error, the work retries), "+
			"union_scope_mismatch (resolved union with no delta_generation fact, loaded additively with a WARN), "+
			"fast_path (pending delta loaded only its own changed/deleted facts with zero base rows), "+
			"union_cross_file_fallback (pending delta fell back to full chain union for cross-file Helm/Flux canonical rules), or "+
			"union_rebuild (active or no-prior-active delta loaded full chain union for from-empty convergence)"),
	); err != nil {
		return fmt.Errorf("register ProjectorDeltaUnion counter: %w", err)
	}
	if inst.ProjectorDeltaUnionFacts, err = meter.Int64Histogram(
		"eshu_dp_projector_delta_union_facts",
		metric.WithDescription("Fact counts behind one delta-base union or fast-path read, by outcome and kind (base, delta, union)"),
		metric.WithExplicitBucketBoundaries(deltaUnionFactCountBuckets...),
	); err != nil {
		return fmt.Errorf("register ProjectorDeltaUnionFacts histogram: %w", err)
	}
	if inst.ProjectorDeltaProjectionDuration, err = meter.Float64Histogram(
		"eshu_dp_projector_delta_projection_duration_seconds",
		metric.WithDescription("Delta projection substage wall time in seconds, by closed mode (fast_path, union_rebuild, union_cross_file_fallback) and stage (load_facts, build_projection, canonical_write, content_write)"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(projectorStageDurationBuckets...),
	); err != nil {
		return fmt.Errorf("register ProjectorDeltaProjectionDuration histogram: %w", err)
	}
	return nil
}

// --- Consolidated from instruments_delta_union_code_call_jvm.go (issue #13610). ---

// registerDeltaUnionCodeCallJVMInstruments registers the delta-union outcome
// counters of the code-call symbol definition read (#10003 row 1) and the
// JVM reachability read (#10003 row 2) on inst. Both mirror the manifest
// dependency read's delta-union counter (#9991): one point per delta-active
// scope a read reached, by read and outcome.
func registerDeltaUnionCodeCallJVMInstruments(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.CodeCallSymbolDefinitionReadDeltaUnion, err = meter.Int64Counter(
		"eshu_dp_code_call_symbol_definition_read_delta_union_total",
		metric.WithDescription("Delta-base union decisions of code-call symbol definition reads, one per delta-active scope a read reached (union_resolve_failed: once per failed read), by read and outcome"),
	); err != nil {
		return fmt.Errorf("register CodeCallSymbolDefinitionReadDeltaUnion counter: %w", err)
	}
	if inst.JVMReachabilityReadDeltaUnion, err = meter.Int64Counter(
		"eshu_dp_jvm_reachability_read_delta_union_total",
		metric.WithDescription("Delta-base union decisions of JVM reachability reads, one per delta-active scope a read reached (union_resolve_failed: once per failed read), by read and outcome"),
	); err != nil {
		return fmt.Errorf("register JVMReachabilityReadDeltaUnion counter: %w", err)
	}
	return nil
}

// --- Consolidated from instruments_fact_id_owner_conflict.go (issue #13610). ---

// Fact id owner-conflict reasons (#11203), recorded on the existing reason
// dimension of eshu_dp_fact_id_scope_conflicts_total. The set is closed.
const (
	// FactIDOwnerConflictReasonScope means the fact_id is already held by a
	// different scope.
	FactIDOwnerConflictReasonScope = "scope"
	// FactIDOwnerConflictReasonGeneration means the fact_id is already held by
	// a different generation of the same scope.
	FactIDOwnerConflictReasonGeneration = "generation"
)

// Fact id owner-conflict writers (#11213), recorded on the existing writer
// dimension of eshu_dp_fact_id_scope_conflicts_total. The set is closed: the
// collector save path and the three reducer fact writers.
const (
	// FactIDOwnerConflictWriterIngestion is the collector ingestion save.
	FactIDOwnerConflictWriterIngestion = "ingestion"
	// FactIDOwnerConflictWriterReducerSingle is the reducer single-row insert.
	FactIDOwnerConflictWriterReducerSingle = "reducer_single"
	// FactIDOwnerConflictWriterReducerBatch is the reducer batched insert.
	FactIDOwnerConflictWriterReducerBatch = "reducer_batch"
	// FactIDOwnerConflictWriterReducerVersioned is the reducer versioned batched insert.
	FactIDOwnerConflictWriterReducerVersioned = "reducer_versioned"
)

// registerFactIDOwnerConflictInstruments registers the #11203 fact id scope
// conflict counter on inst. One increment per conflicting fact found, labeled only by the
// closed reason set: no scope, generation, or fact id label, which are
// unbounded. The scope and generation ids ride on the fact_id_owner_conflict
// ERROR log.
func registerFactIDOwnerConflictInstruments(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.FactIDScopeConflicts, err = meter.Int64Counter(
		"eshu_dp_fact_id_scope_conflicts_total",
		metric.WithDescription("Facts whose fact_id is already held by another scope or generation, by reason (scope: the stored scope differs; generation: the scope matches and the generation differs) and writer (ingestion: the streaming fact save; reducer_single, reducer_batch, reducer_versioned: the reducer fact statements). Counted per conflicting fact found. The ingestion save stops at the first conflicting batch and refuses the generation; a reducer write is refused and its intent dead-letters (fact_id_owner_conflict). Either way a non-zero rate is a producer minting an id that omits scope or generation"),
		metric.WithUnit("{fact}"),
	); err != nil {
		return fmt.Errorf("register FactIDScopeConflicts counter: %w", err)
	}
	return nil
}

// --- Consolidated from instruments_ingestion_claim_fence.go (issue #13610). ---

// registerIngestionClaimFenceInstruments registers the #9376 claim-plane
// commit fence instruments on inst: the rejection counter (label reason),
// the re-pin counter (label outcome), and the unlabeled slack histogram.
func registerIngestionClaimFenceInstruments(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.IngestionClaimFenceRejections, err = meter.Int64Counter(
		"eshu_dp_ingestion_claim_fence_rejections_total",
		metric.WithDescription("Claim-plane ingestion commits refused by the cross-service commit fence, "+
			"by reason: stale_fence, not_found, fence_token, fence_claim_mismatch (terminal) or "+
			"deadline, pin_unavailable (retryable)"),
	); err != nil {
		return fmt.Errorf("register IngestionClaimFenceRejections counter: %w", err)
	}
	if inst.IngestionCommitRepins, err = meter.Int64Counter(
		"eshu_dp_ingestion_commit_repins_total",
		metric.WithDescription("Claim-plane pin extensions during one ingestion commit, by outcome: "+
			"ok, stale (the commit is cancelled), error (the pre-COMMIT deadline check decides)"),
	); err != nil {
		return fmt.Errorf("register IngestionCommitRepins counter: %w", err)
	}
	if inst.IngestionCommitPinSlack, err = meter.Float64Histogram(
		"eshu_dp_ingestion_commit_pin_slack_seconds",
		metric.WithDescription("Latest claim-plane pin deadline minus the Go clock at the pre-COMMIT check of a "+
			"claim-plane ingestion commit; a sample below the 5 s margin is a deadline refusal"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(ingestionCommitPinSlackBuckets...),
	); err != nil {
		return fmt.Errorf("register IngestionCommitPinSlack histogram: %w", err)
	}
	return nil
}

// registerIngestionClaimFence appends the claim-plane commit fence span
// (#9376) to the frozen span list.
func registerIngestionClaimFence() {
	spanNames = append(spanNames, contract.SpanIngestionCommitClaimFence)
}

// --- Consolidated from instruments_media_transcript.go (issue #13610). ---

// mediaTranscriptEngineBuckets spans sub-second fixture runs through the
// multi-minute ceiling a long local speech-to-text run can reach before its
// wall-clock cap kills it.
var mediaTranscriptEngineBuckets = []float64{0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60, 120, 300, 600, 1200}

// registerMediaTranscriptEngineInstruments records bounded out-of-process
// speech-to-text engine signals for the document/media Engine contract
// (#9729). Labels are the closed outcome or segment kind only; the engine
// identity rides on the span and log line, and no source, path, model, or
// transcript value is a label.
func registerMediaTranscriptEngineInstruments(meter metric.Meter, inst *Instruments) error {
	var err error
	inst.MediaTranscriptEngineRuns, err = meter.Int64Counter(
		"eshu_dp_media_transcript_engine_runs_total",
		metric.WithDescription("Local media transcript engine runs by closed outcome: completed, no_speech, timeout, canceled, resource_limit_exceeded, unsupported_format, malformed_media, malformed_output, or engine_failed"),
	)
	if err != nil {
		return fmt.Errorf("register MediaTranscriptEngineRuns counter: %w", err)
	}
	inst.MediaTranscriptEngineDuration, err = meter.Float64Histogram(
		"eshu_dp_media_transcript_engine_duration_seconds",
		metric.WithDescription("Wall-clock seconds for one local media transcript engine run, from input validation through output parsing, by closed outcome"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(mediaTranscriptEngineBuckets...),
	)
	if err != nil {
		return fmt.Errorf("register MediaTranscriptEngineDuration histogram: %w", err)
	}
	inst.MediaTranscriptEngineSegments, err = meter.Int64Counter(
		"eshu_dp_media_transcript_engine_segments_total",
		metric.WithDescription("Transcript segments returned by a local media transcript engine, by closed kind: kept or non_speech_dropped"),
	)
	if err != nil {
		return fmt.Errorf("register MediaTranscriptEngineSegments counter: %w", err)
	}
	inst.MediaTranscriptExtractions, err = meter.Int64Counter(
		"eshu_dp_media_transcript_extractions_total",
		metric.WithDescription("Media transcript extractions by closed transcript_status (completed, no_text, no_speech, skipped, failed), counted by the caller"),
	)
	if err != nil {
		return fmt.Errorf("register MediaTranscriptExtractions counter: %w", err)
	}
	inst.MediaTranscriptRedactedSegments, err = meter.Int64Counter(
		"eshu_dp_media_transcript_redacted_segments_total",
		metric.WithDescription("Transcript segments whose text was redacted before documentation facts were built"),
	)
	if err != nil {
		return fmt.Errorf("register MediaTranscriptRedactedSegments counter: %w", err)
	}
	return nil
}

// --- Consolidated from instruments_producer_activation.go (issue #13610). ---

// registerProducerActivationInstruments registers the #7635 producer
// activation consumer's counters, gauges and histograms on inst. Labels are
// closed sets (status, outcome, reason, domain); no scope or generation id
// is ever a label, the consumer's per-obligation log line carries them.
func registerProducerActivationInstruments(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.ProducerActivations, err = meter.Int64Gauge(
		"eshu_dp_producer_activations",
		metric.WithDescription("Producer activation obligation rows by status (pending, leased, completed, obsolete, inapplicable), sampled once per consumer cycle"),
	); err != nil {
		return fmt.Errorf("register ProducerActivations gauge: %w", err)
	}
	if inst.ProducerActivationOldestOpenAge, err = meter.Float64Gauge(
		"eshu_dp_producer_activation_oldest_open_age_seconds",
		metric.WithDescription("Age of the oldest pending or leased producer activation obligation, sampled once per consumer cycle"),
		metric.WithUnit("s"),
	); err != nil {
		return fmt.Errorf("register ProducerActivationOldestOpenAge gauge: %w", err)
	}
	if inst.ProducerActivationClaimAge, err = meter.Float64Histogram(
		"eshu_dp_producer_activation_claim_age_seconds",
		metric.WithDescription("Age of a producer activation obligation when a consumer claimed it"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(activationObligationAgeBuckets...),
	); err != nil {
		return fmt.Errorf("register ProducerActivationClaimAge histogram: %w", err)
	}
	if inst.ProducerActivationSettles, err = meter.Int64Counter(
		"eshu_dp_producer_activation_settle_total",
		metric.WithDescription("Producer activation settle attempts by outcome (completed, obsolete, inapplicable, not_owner, missing, lease_lost, error)"),
	); err != nil {
		return fmt.Errorf("register ProducerActivationSettles counter: %w", err)
	}
	if inst.ProducerActivationReopened, err = meter.Int64Counter(
		"eshu_dp_producer_activation_reopened_total",
		metric.WithDescription("Consumer rows reopened by committed producer activation settles, by consumer domain"),
	); err != nil {
		return fmt.Errorf("register ProducerActivationReopened counter: %w", err)
	}
	if inst.ProducerActivationPruned, err = meter.Int64Counter(
		"eshu_dp_producer_activation_pruned_total",
		metric.WithDescription("Finished producer activation obligations deleted by the bounded prune"),
	); err != nil {
		return fmt.Errorf("register ProducerActivationPruned counter: %w", err)
	}
	if inst.ProducerActivationFailures, err = meter.Int64Counter(
		"eshu_dp_producer_activation_failures_total",
		metric.WithDescription("Producer activation consumer step failures by reason (claim, settle, prune, stats); settle_lock_timeout is lock contention logged at Warn"),
	); err != nil {
		return fmt.Errorf("register ProducerActivationFailures counter: %w", err)
	}
	return nil
}

// --- Consolidated from instruments_reconcile_parse_skip.go (issue #13610). ---

// registerReconcileParseSkipDecisions registers the pre-parse skip decision
// counter (#7978 follow-up, ruling a9-143). One increment per forced reconcile
// the git collector evaluates, labeled outcome: skipped when the parse was
// skipped and the active generation re-projected, stamped_without_parse when
// the opt-in first-sweep stamp (#8095) wrote the identity without parsing, or
// the reason it parsed (reason_ineligible, disabled, no_active_full,
// delta_active, head_moved, identity_absent, identity_mismatch,
// submodules_present, dirty_tree, valve_due, read_error), or the store's
// answer to a skip that did not re-open (reprojection_pending: already in
// flight, no parse; reprojection_superseded: fenced, the collector parses).
func registerReconcileParseSkipDecisions(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.ReconcileParseSkipDecisions, err = meter.Int64Counter(
		"eshu_dp_collector_reconcile_parse_skip_decisions_total",
		metric.WithDescription("Pre-parse skip decisions of forced git reconciles by outcome"),
	); err != nil {
		return fmt.Errorf("register ReconcileParseSkipDecisions counter: %w", err)
	}
	if inst.PreparseIdentityDropped, err = meter.Int64Counter(
		"eshu_dp_collector_preparse_identity_dropped_total",
		metric.WithDescription("Git snapshots and fact streams that kept the pre-parse identity off a generation, by reason"),
	); err != nil {
		return fmt.Errorf("register PreparseIdentityDropped counter: %w", err)
	}
	if inst.ReconcileParseSkipPersistentDrops, err = meter.Int64Counter(
		"eshu_dp_collector_reconcile_parse_skip_persistent_drops_total",
		metric.WithDescription("Forced git reconciles that skipped the parse while carrying recorded stream drops"),
	); err != nil {
		return fmt.Errorf("register ReconcileParseSkipPersistentDrops counter: %w", err)
	}
	return nil
}

// PreparseIdentityDropReason is the closed `reason` label of
// eshu_dp_collector_preparse_identity_dropped_total (#7978 review F-2, F-7):
// why the git collector kept the pre-parse identity off a generation. Every
// call site uses one of the constants below; TestPreparseDropReasonsAreClosed
// reads the call sites and this registry.
type PreparseIdentityDropReason string

// Snapshot-phase reasons (the snapshot degraded before any fact was emitted)
// and stream-phase reasons (the fact stream could not read a file between the
// parse and the emit).
const (
	PreparseDropSCIPBinaryUnavailable PreparseIdentityDropReason = "scip_binary_unavailable"
	PreparseDropSCIPIndexerFailed     PreparseIdentityDropReason = "scip_indexer_failed"
	PreparseDropSCIPParseFailed       PreparseIdentityDropReason = "scip_parse_failed"
	PreparseDropFileReadFailed        PreparseIdentityDropReason = "file_read_failed"
	PreparseDropDocsReadFailed        PreparseIdentityDropReason = "docs_read_failed"
	PreparseDropCodeownersReadFailed  PreparseIdentityDropReason = "codeowners_read_failed"
	PreparseDropWorkflowDigestFailed  PreparseIdentityDropReason = "workflow_digest_failed"
	PreparseDropContentReadFailed     PreparseIdentityDropReason = "content_read_failed"
	PreparseDropWorkflowReadFailed    PreparseIdentityDropReason = "workflow_read_failed" // #nosec G101 -- metric label value, not a credential
	PreparseDropDocsBodyReadFailed    PreparseIdentityDropReason = "docs_body_read_failed"
	// PreparseDropOther is the bounded fallback label for a value outside the
	// set; NormalizePreparseIdentityDropReason maps any unknown value to it.
	PreparseDropOther PreparseIdentityDropReason = "other"
)

// PreparseIdentityDropReasons returns the closed reason set in a stable order,
// without the PreparseDropOther fallback.
func PreparseIdentityDropReasons() []PreparseIdentityDropReason {
	return []PreparseIdentityDropReason{
		PreparseDropSCIPBinaryUnavailable, PreparseDropSCIPIndexerFailed, PreparseDropSCIPParseFailed,
		PreparseDropFileReadFailed, PreparseDropDocsReadFailed, PreparseDropCodeownersReadFailed,
		PreparseDropWorkflowDigestFailed, PreparseDropContentReadFailed, PreparseDropWorkflowReadFailed,
		PreparseDropDocsBodyReadFailed,
	}
}

// NormalizePreparseIdentityDropReason returns reason when it is in the closed
// set and PreparseDropOther otherwise, so the label can never grow unbounded.
func NormalizePreparseIdentityDropReason(reason PreparseIdentityDropReason) PreparseIdentityDropReason {
	for _, known := range PreparseIdentityDropReasons() {
		if reason == known {
			return reason
		}
	}
	return PreparseDropOther
}

// --- Consolidated from instruments_recovery_delta_active.go (issue #13610). ---

// registerRecoveryDeltaActiveScopes registers the #7797 counter of scopes a
// refinalize re-enqueued through a delta generation, by outcome.
func registerRecoveryDeltaActiveScopes(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.RecoveryDeltaActiveScopes, err = meter.Int64Counter(
		"eshu_dp_recovery_delta_active_scopes_total",
		metric.WithDescription("Total scopes an operator refinalize re-enqueued through a delta generation, "+
			"which stay incomplete in the graph until a full generation activates, by outcome "+
			"(reindex_requested/reindex_unsupported)"),
	); err != nil {
		return fmt.Errorf("register RecoveryDeltaActiveScopes counter: %w", err)
	}
	return nil
}

// --- Consolidated from instruments_repository_selection.go (issue #13610). ---

// Closed outcome values for
// eshu_dp_collector_repository_selection_evaluations_total (#7625). The git
// collector records exactly one per selector evaluation on repository
// shard 0. Explicit selectors only ever record evaluated or store_error.
const (
	// RepositorySelectionOutcomeEvaluated means the selector was evaluated
	// and the observation batch was written.
	RepositorySelectionOutcomeEvaluated = "evaluated"
	// RepositorySelectionOutcomeListingTruncated means the org listing
	// stopped at the repository limit, so nothing was read or written.
	RepositorySelectionOutcomeListingTruncated = "listing_truncated"
	// RepositorySelectionOutcomeGuardTripped means the mass-miss guard held
	// the write: too many newly unlisted scopes, or an empty listing while
	// known scopes exist.
	RepositorySelectionOutcomeGuardTripped = "guard_tripped"
	// RepositorySelectionOutcomeStoreError means the observation store read
	// or write failed; the collector cycle continued.
	RepositorySelectionOutcomeStoreError = "store_error"
)

// Closed selector_kind values for
// eshu_dp_collector_repository_selection_evaluations_total (#7625).
const (
	// RepositorySelectionSelectorKindGitHubOrg is a githubOrg collector
	// evaluating a complete org listing.
	RepositorySelectionSelectorKindGitHubOrg = "github_org"
	// RepositorySelectionSelectorKindExplicit is an explicit-mode collector
	// recording which configured repositories it selects.
	RepositorySelectionSelectorKindExplicit = "explicit"
	// RepositorySelectionSelectorKindGitLabGroup is a gitlabGroup collector
	// evaluating a complete group listing, including subgroups (#7765).
	RepositorySelectionSelectorKindGitLabGroup = "gitlab_group"
)

// Closed outcome values for
// eshu_dp_collector_repository_listing_requests_total (#7765): one GitLab
// group listing or group resolve request.
const (
	// RepositoryListingOutcomeSuccess means the request decoded a page.
	RepositoryListingOutcomeSuccess = "success"
	// RepositoryListingOutcomeRetried means a retryable status or transport
	// fault was retried; the request still ended in another outcome.
	RepositoryListingOutcomeRetried = "retried"
	// RepositoryListingOutcomeRateLimited means 429s exhausted the retry
	// budget.
	RepositoryListingOutcomeRateLimited = "rate_limited"
	// RepositoryListingOutcomeHTTPError means a final HTTP status failed it.
	RepositoryListingOutcomeHTTPError = "http_error"
	// RepositoryListingOutcomeTransportError means the network failed it.
	RepositoryListingOutcomeTransportError = "transport_error"
	// RepositoryListingOutcomeDecodeError means the body did not decode.
	RepositoryListingOutcomeDecodeError = "decode_error"
)

// Closed state values for eshu_dp_collector_repository_selection_scopes
// (#7625): the evaluating githubOrg selector's known repository scopes after
// an evaluated cycle.
const (
	// RepositorySelectionStateSelected counts scopes the listing selects.
	RepositorySelectionStateSelected = "selected"
	// RepositorySelectionStateNotListedPending counts unlisted scopes that
	// have not yet passed confirmation (two evaluations spanning at least
	// five minutes).
	RepositorySelectionStateNotListedPending = "not_listed_pending"
	// RepositorySelectionStateNotListed counts confirmed unlisted scopes.
	RepositorySelectionStateNotListed = "not_listed"
	// RepositorySelectionStateArchivedExcluded counts listed scopes the
	// archive policy excludes.
	RepositorySelectionStateArchivedExcluded = "archived_excluded"
	// RepositorySelectionStateRuleExcluded counts listed scopes no configured
	// repository rule matches.
	RepositorySelectionStateRuleExcluded = "rule_excluded"
)

// registerRepositorySelection registers the #7625 repository selection
// evaluation counter and scope gauge, the #7774 expired-row deletion
// counter, and the #7765 GitLab listing request counter, on inst. Labels
// are closed sets (collector_kind, selector_kind, outcome, state,
// provider); repository slugs ride only on logs.
func registerRepositorySelection(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.RepositorySelectionEvaluations, err = meter.Int64Counter(
		"eshu_dp_collector_repository_selection_evaluations_total",
		metric.WithDescription("Git collector repository selection evaluations by collector_kind, selector_kind (github_org, explicit, gitlab_group), and outcome (evaluated, listing_truncated, guard_tripped, store_error)"),
	); err != nil {
		return fmt.Errorf("register RepositorySelectionEvaluations counter: %w", err)
	}
	if inst.RepositorySelectionScopes, err = meter.Int64Gauge(
		"eshu_dp_collector_repository_selection_scopes",
		metric.WithDescription("Known repository scopes of the evaluating githubOrg or gitlabGroup selector by collector_kind and state (selected, not_listed_pending, not_listed, archived_excluded, rule_excluded), sampled after each evaluated cycle"),
	); err != nil {
		return fmt.Errorf("register RepositorySelectionScopes gauge: %w", err)
	}
	if inst.RepositorySelectionProbe, err = meter.Int64Counter(
		"eshu_dp_collector_repository_selection_probe_total",
		metric.WithDescription("Git collector upstream classification probe answers by collector_kind and outcome (transferred, renamed, still_present, not_found_or_inaccessible, kept_prior); kept_prior means the probe was inconclusive and the prior verdict stands"),
	); err != nil {
		return fmt.Errorf("register RepositorySelectionProbe counter: %w", err)
	}
	if inst.RepositorySelectionClassifications, err = meter.Int64Gauge(
		"eshu_dp_collector_repository_selection_classifications",
		metric.WithDescription("Confirmed not_listed repository scopes of the probing githubOrg selector by collector_kind and classification (transferred, renamed, still_present, not_found_or_inaccessible, unclassified), sampled after each evaluated cycle that probed"),
	); err != nil {
		return fmt.Errorf("register RepositorySelectionClassifications gauge: %w", err)
	}
	if inst.RepositoryListingRequests, err = meter.Int64Counter(
		"eshu_dp_collector_repository_listing_requests_total",
		metric.WithDescription("Git collector repository listing requests by collector_kind, provider (gitlab), and outcome (success, retried, rate_limited, http_error, transport_error, decode_error)"),
	); err != nil {
		return fmt.Errorf("register RepositoryListingRequests counter: %w", err)
	}
	if inst.RepositorySelectionObservationsDeleted, err = meter.Int64Counter(
		"eshu_dp_collector_repository_selection_observations_deleted_total",
		metric.WithDescription("Expired repository_selection_observations rows deleted by the git collector's sweep, by collector_kind; a row is deleted only after its liveness window plus the expired-observation grace, and a not_listed row only once its selector's cycle marker is older than that too"),
	); err != nil {
		return fmt.Errorf("register RepositorySelectionObservationsDeleted counter: %w", err)
	}
	if inst.RepositorySelectionNotListedReclaimed, err = meter.Int64Counter(
		"eshu_dp_collector_repository_selection_not_listed_reclaimed_total",
		metric.WithDescription("Abandoned selectors' not_listed repository_selection_observations rows reclaimed by the git collector's sweep, by collector_kind; a subset of eshu_dp_collector_repository_selection_observations_deleted_total, counted when the selector's cycle marker is missing or older than the row's liveness window plus the expired-observation grace"),
	); err != nil {
		return fmt.Errorf("register RepositorySelectionNotListedReclaimed counter: %w", err)
	}
	return nil
}

// AttrState returns a state attribute naming the closed repository selection
// state of a scope gauge sample.
func AttrState(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionState, v)
}

// AttrSelectorKind returns a selector_kind attribute naming the closed kind
// of the repository selector an evaluation counter sample belongs to.
func AttrSelectorKind(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionSelectorKind, v)
}

// Closed probe outcome and classification values for
// eshu_dp_collector_repository_selection_probe_total and
// eshu_dp_collector_repository_selection_classifications (#8454). The four
// verdicts reuse the stored classification strings; the two sentinels below
// cover the inconclusive probe and the never-probed row.
const (
	// RepositorySelectionProbeOutcomeKeptPrior means the probe was
	// inconclusive (5xx, rate-limit, network, or decode failure, or a
	// probe error) and the prior verdict stands unwritten.
	RepositorySelectionProbeOutcomeKeptPrior = "kept_prior"
	// RepositorySelectionClassificationUnclassified means no probe has
	// reported for the scope yet.
	RepositorySelectionClassificationUnclassified = "unclassified"
)

// AttrClassification returns a classification attribute naming the closed
// upstream classification of a probe counter or gauge sample.
func AttrClassification(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionClassification, v)
}

// --- Consolidated from instruments_source_consult.go (issue #13610). ---

// sourceConsultBuckets are second-scale boundaries for one per-source
// backpressure consult (#10882, #11512). With the partial claimable-source
// index (fact_work_items_reducer_claimable_source_idx, migration 378), the
// 0.05 to 0.15 edges resolve the Decision 6 enablement gate and named
// p95-100ms alert threshold (consult p95 at or below 100 ms), and the 0.1 edge
// is the gate edge. The range ends at 5 s so a stalled consult lands in a
// finite bucket.
var sourceConsultBuckets = []float64{0.001, 0.005, 0.01, 0.025, 0.05, 0.075, 0.1, 0.15, 0.25, 0.5, 1, 2.5, 5}

// registerSourceConsultInstruments registers the #10882 per-source
// backpressure consult-duration histogram on inst. The consult series carries
// only the closed outcome set (ok, error) plus exactly one of source_system
// (the per-source consult: admission, projector pre-write, git selection) or
// collector_kind (the family consult at a coordinator claim grant); both are
// bounded sets. No scope, generation, or work item id is a label.
func registerSourceConsultInstruments(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.ReducerAdmissionSourceConsultDuration, err = meter.Float64Histogram(
		"eshu_dp_reducer_admission_source_consult_duration_seconds",
		metric.WithDescription("Wall time of one per-source reducer backpressure consult by outcome (ok, error): the signal read or cache hit, the latch read, and any latch write. Labeled source_system for the per-source consult (ingester admission, projector pre-write, git selection) or collector_kind for the family consult at a claim grant"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(sourceConsultBuckets...),
	); err != nil {
		return fmt.Errorf("register ReducerAdmissionSourceConsultDuration histogram: %w", err)
	}
	return nil
}
