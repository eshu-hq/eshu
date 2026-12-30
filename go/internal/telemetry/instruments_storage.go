// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package telemetry //nolint:filelength // Consolidated instrument registrations for the storage domain (#13610); the registry is reviewed as one table per domain, mirroring instruments.go.

import (
	"context"
	"errors"
	"fmt"

	"github.com/eshu-hq/eshu/go/internal/telemetry/contract"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// --- Consolidated from instruments_content_search_index_finalize.go (issue #13610). ---

// Closed outcome values of eshu_dp_content_search_index_finalize_runs_total and
// eshu_dp_content_search_index_finalize_duration_seconds (#9964).
const (
	// ContentSearchIndexFinalizeOutcomeSuccess: the pass built the indexes and
	// published ready.
	ContentSearchIndexFinalizeOutcomeSuccess = "success"
	// ContentSearchIndexFinalizeOutcomeSkipped: the trigger held but the pass
	// built nothing: the maintenance gate paused it, another session held the
	// finalizer lock, or the state was already ready under the lock.
	ContentSearchIndexFinalizeOutcomeSkipped = "skipped"
	// ContentSearchIndexFinalizeOutcomeError: a read, the claim, or the build
	// failed; the next poll retries after a backoff.
	ContentSearchIndexFinalizeOutcomeError = "error"
	// ContentSearchIndexFinalizeOutcomeCanceled: shutdown canceled the pass.
	ContentSearchIndexFinalizeOutcomeCanceled = "canceled"
)

func validContentSearchIndexFinalizeOutcome(outcome string) bool {
	switch outcome {
	case ContentSearchIndexFinalizeOutcomeSuccess, ContentSearchIndexFinalizeOutcomeSkipped,
		ContentSearchIndexFinalizeOutcomeError, ContentSearchIndexFinalizeOutcomeCanceled:
		return true
	}
	return false
}

// RecordContentSearchIndexFinalizeRun counts one finalizer pass by closed
// outcome. Unknown outcomes and nil instruments record nothing.
func (inst *Instruments) RecordContentSearchIndexFinalizeRun(ctx context.Context, outcome string) {
	if inst == nil || inst.ContentSearchIndexFinalizeRuns == nil || !validContentSearchIndexFinalizeOutcome(outcome) {
		return
	}
	inst.ContentSearchIndexFinalizeRuns.Add(ctx, 1, metric.WithAttributes(attribute.String(MetricDimensionOutcome, outcome)))
}

// RecordContentSearchIndexFinalizeDuration records the wall time of one build
// attempt by closed outcome. Unknown outcomes and nil instruments record
// nothing.
func (inst *Instruments) RecordContentSearchIndexFinalizeDuration(ctx context.Context, outcome string, seconds float64) {
	if inst == nil || inst.ContentSearchIndexFinalizeDuration == nil || !validContentSearchIndexFinalizeOutcome(outcome) {
		return
	}
	inst.ContentSearchIndexFinalizeDuration.Record(ctx, seconds, metric.WithAttributes(attribute.String(MetricDimensionOutcome, outcome)))
}

// RecordContentSearchIndexFinalizeLastSuccess stores the Unix second of the
// last pass that published ready. Nil instruments record nothing.
func (inst *Instruments) RecordContentSearchIndexFinalizeLastSuccess(ctx context.Context, unixSeconds int64) {
	if inst == nil || inst.ContentSearchIndexFinalizeLastSuccess == nil {
		return
	}
	inst.ContentSearchIndexFinalizeLastSuccess.Record(ctx, unixSeconds)
}

// registerContentSearchIndexFinalize appends the #9964 finalizer build span,
// unconditionally at the end and independent of every earlier step.
func registerContentSearchIndexFinalize() {
	spanNames = append(spanNames, contract.SpanContentSearchIndexFinalize)
}

// registerContentSearchIndexFinalizeInstruments registers the reducer's
// content search index finalizer counter, histogram, and gauge (#9964).
func registerContentSearchIndexFinalizeInstruments(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.ContentSearchIndexFinalizeRuns, err = meter.Int64Counter(
		"eshu_dp_content_search_index_finalize_runs_total",
		metric.WithDescription("Reducer content search index finalizer passes whose trigger held (state not ready, content present, queue drained on two consecutive polls), by outcome (success, skipped, error, canceled); ready and still-waiting polls are not counted"),
	); err != nil {
		return fmt.Errorf("register ContentSearchIndexFinalizeRuns counter: %w", err)
	}
	if inst.ContentSearchIndexFinalizeDuration, err = meter.Float64Histogram(
		"eshu_dp_content_search_index_finalize_duration_seconds",
		metric.WithDescription("Wall time of one reducer content search index build attempt (claim, trigram index build, ANALYZE, ready publication), by outcome"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(0.01, 0.1, 0.5, 1, 5, 15, 60, 300, 900, 1800, 3600),
	); err != nil {
		return fmt.Errorf("register ContentSearchIndexFinalizeDuration histogram: %w", err)
	}
	if inst.ContentSearchIndexFinalizeLastSuccess, err = meter.Int64Gauge(
		"eshu_dp_content_search_index_finalize_last_success_unixtime",
		metric.WithDescription("Unix second of the last reducer content search index finalizer pass that published the substring indexes ready"),
	); err != nil {
		return fmt.Errorf("register ContentSearchIndexFinalizeLastSuccess gauge: %w", err)
	}
	return nil
}

// --- Consolidated from instruments_content_store_policy.go (issue #13610). ---

// Closed outcome set of eshu_dp_content_file_upserts_total (#8950). The
// postgres ContentWriter classifies each content_files row of an upsert batch
// against the stored row it found before the write:
//
//   - inserted: no stored row for (repo_id, relative_path).
//   - unchanged_skipped: every compared column and the content digest match, so
//     the upsert guard (#8915) skips the row.
//   - metadata_only: the content digest matches and only commit_sha and/or
//     generation_id differ, so the row is rewritten with unchanged content
//     (the #8950 candidate for a HOT metadata-only update).
//   - content_changed: the row is rewritten for any other reason (digest or
//     size changed, or another stored column changed).
//
// The measure-first classification compares the caller-supplied content
// digest and the body size, not the text, so it is a proxy for body equality.
const (
	ContentFileUpsertOutcomeInserted         = "inserted"
	ContentFileUpsertOutcomeUnchangedSkipped = "unchanged_skipped"
	ContentFileUpsertOutcomeMetadataOnly     = "metadata_only"
	ContentFileUpsertOutcomeContentChanged   = "content_changed"
)

// Closed snapshot set of eshu_dp_content_file_upserts_total: full when the
// Write carried the repository's complete file set, delta otherwise.
const (
	ContentFileSnapshotFull  = "full"
	ContentFileSnapshotDelta = "delta"
)

// Closed reason set of eshu_dp_content_file_upsert_unclassified_rows_total
// (#8950): the rows of upsert batches that were written but not classified.
// sampled_out means the writer skipped the pre-read for a small batch to keep
// its fixed cost off the write path; classify_failed means the pre-read failed.
const (
	ContentFileUnclassifiedSampledOut     = "sampled_out"
	ContentFileUnclassifiedClassifyFailed = "classify_failed"
)

// Closed batch-class set of the content_files upsert counters (#8950). The
// ContentWriter classifies every batch of at least the sampling minimum (100
// rows) and one smaller batch in eight, so a share computed over the
// classified rows weights small-batch rows at one eighth. The batch_class label
// lets a query weight them back: large is a batch at or above the minimum
// (always classified), small is a batch below it (sampled).
const (
	ContentFileBatchSmall = "small"
	ContentFileBatchLarge = "large"
)

// MetricDimensionBatchClass labels the content_files upsert counters with the
// size class of the batch a row was written in (#8950). The value set is closed:
// small or large.
const MetricDimensionBatchClass = "batch_class"

// AttrBatchClass returns a batch_class attribute. v must be ContentFileBatchSmall
// or ContentFileBatchLarge.
func AttrBatchClass(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionBatchClass, v)
}

// MetricDimensionSnapshot labels eshu_dp_content_file_upserts_total with the
// snapshot shape of the Write (#8950). The value set is closed: full or delta.
const MetricDimensionSnapshot = "snapshot"

// AttrSnapshot returns a snapshot attribute. v must be ContentFileSnapshotFull
// or ContentFileSnapshotDelta.
func AttrSnapshot(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionSnapshot, v)
}

// registerContentStorePolicyInstruments registers the content-store policy
// counter (#8812). One add per (policy, redactor, outcome) per collected fact
// stream, where policy is metadata or redact, redactor is the redact mode
// (marker or skeleton, #8833) or none, and outcome is metadata (body withheld),
// redacted (at least one value replaced), clean (nothing to replace), or
// redactor_failed (the redactor errored or the body was not UTF-8, so the file
// became a metadata row; never the raw body). A rising redactor_failed count
// means a credential-bearing file is silently losing its body.
//
// It also registers the four content_files upsert outcome counters
// ContentFileUpserts, ContentFileUpsertBodyBytes, ContentFileUpsertUnclassifiedRows
// and ContentFileUpsertUnclassifiedBodyBytes (#8950), which the postgres
// ContentWriter emits; they are unrelated to the policy counter and sit here
// only to avoid a new file in this directory.
func registerContentStorePolicyInstruments(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.ContentStorePolicyFiles, err = meter.Int64Counter(
		"eshu_dp_collector_content_store_files_total",
		metric.WithDescription("Files the git collector applied a non-store content-store policy to, by policy (metadata, redact), redactor (marker, skeleton, none) and outcome (metadata, redacted, clean, redactor_failed)"),
	); err != nil {
		return fmt.Errorf("register ContentStorePolicyFiles counter: %w", err)
	}

	if inst.ContentFileUpserts, err = meter.Int64Counter(
		"eshu_dp_content_file_upserts_total",
		metric.WithDescription("content_files rows per ContentWriter upsert batch by outcome (inserted, unchanged_skipped, metadata_only, content_changed), snapshot (full, delta) and batch_class (small, large; small batches are classified one in eight, so weight them back with the unclassified counters); outcome is classified by a content-free pre-read that compares the caller-supplied content digest, so it is a proxy for body equality"),
		metric.WithUnit("{file}"),
	); err != nil {
		return fmt.Errorf("register ContentFileUpserts counter: %w", err)
	}
	if inst.ContentFileUpsertUnclassifiedRows, err = meter.Int64Counter(
		"eshu_dp_content_file_upsert_unclassified_rows_total",
		metric.WithDescription("content_files rows of ContentWriter upsert batches that were written but not classified, by reason (sampled_out, classify_failed), snapshot (full, delta) and batch_class (small, large); eshu_dp_content_file_upserts_total plus this counter is every row written"),
		metric.WithUnit("{file}"),
	); err != nil {
		return fmt.Errorf("register ContentFileUpsertUnclassifiedRows counter: %w", err)
	}
	if inst.ContentFileUpsertUnclassifiedBodyBytes, err = meter.Int64Counter(
		"eshu_dp_content_file_upsert_unclassified_body_bytes_total",
		metric.WithDescription("Body bytes of the content_files rows counted by eshu_dp_content_file_upsert_unclassified_rows_total, by reason (sampled_out, classify_failed), snapshot (full, delta) and batch_class (small, large); with eshu_dp_content_file_upsert_body_bytes_total it accounts for every body byte written"),
		metric.WithUnit("By"),
	); err != nil {
		return fmt.Errorf("register ContentFileUpsertUnclassifiedBodyBytes counter: %w", err)
	}
	if inst.ContentFileUpsertBodyBytes, err = meter.Int64Counter(
		"eshu_dp_content_file_upsert_body_bytes_total",
		metric.WithDescription("Body bytes of the classified content_files rows per ContentWriter upsert batch by outcome (inserted, unchanged_skipped, metadata_only, content_changed), snapshot (full, delta) and batch_class (small, large); the bytes the writer was handed, not the bytes written"),
		metric.WithUnit("By"),
	); err != nil {
		return fmt.Errorf("register ContentFileUpsertBodyBytes counter: %w", err)
	}
	if inst.ContentFileWriteConflictRetries, err = meter.Int64Counter(
		"eshu_dp_content_file_write_conflict_retries_total",
		metric.WithDescription("content_files batches the two-statement ContentWriter retried after a transient deadlock (40P01) or serialization failure (40001), by failure_class (deadlock, serialization_failure)"),
	); err != nil {
		return fmt.Errorf("register ContentFileWriteConflictRetries counter: %w", err)
	}
	return nil
}

// ContentPolicyRawRowsObserver reports the detector-visible raw credential
// lines still stored on paths a content-store policy governs (#8833).
type ContentPolicyRawRowsObserver interface {
	// ContentPolicyRawRows returns the count of unsuppressed hardcoded-secret
	// lines on governed paths that carry no REDACTED_<finding_kind> marker
	// and are not value-free HCL block openers.
	ContentPolicyRawRows(ctx context.Context) (int64, error)
}

// RegisterContentPolicyRawRowsObservableGauge registers
// eshu_dp_content_policy_raw_rows (#8833), one input to the #8813 cleanup
// runbook's exit signal: zero means no governed row keeps a detector-visible
// raw line (an unsuppressed finding with no REDACTED_<finding_kind> marker
// that is not a value-free HCL block opener). A non-zero value means raw
// credential lines are still in content_files on a governed path: a
// repository the reindex has not reached, or an ingester still on an old
// binary. The runbook's census raw_files column, not this gauge, proves every
// governed file was stored again under its policy. A nil observer registers
// nothing.
func RegisterContentPolicyRawRowsObservableGauge(inst *Instruments, meter metric.Meter, observer ContentPolicyRawRowsObserver) error {
	if inst == nil {
		return errors.New("instruments are required")
	}
	if meter == nil {
		return errors.New("meter is required")
	}
	if observer == nil {
		return nil
	}
	var err error
	inst.ContentPolicyRawRows, err = meter.Int64ObservableGauge(
		"eshu_dp_content_policy_raw_rows",
		metric.WithDescription("Unsuppressed hardcoded-secret lines on content-store governed paths that carry no REDACTED_<finding_kind> marker and are not value-free HCL block openers: zero means no detector-visible raw line remains on a governed path; the cleanup runbook census raw_files column is the re-storage proof"),
		metric.WithInt64Callback(func(ctx context.Context, o metric.Int64Observer) error {
			count, err := observer.ContentPolicyRawRows(ctx)
			if err != nil {
				return fmt.Errorf("observe content policy raw rows: %w", err)
			}
			o.Observe(count)
			return nil
		}),
	)
	if err != nil {
		return fmt.Errorf("register ContentPolicyRawRows gauge: %w", err)
	}
	return nil
}

// --- Consolidated from instruments_fileless_guard.go (issue #13610). ---

// registerCanonicalFilelessWipeGuard registers the file-less wipe guard
// counter (#8657) on inst.
func registerCanonicalFilelessWipeGuard(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.CanonicalFilelessWipeGuard, err = meter.Int64Counter(
		"eshu_dp_canonical_fileless_wipe_guard_total",
		metric.WithDescription("Canonical writer file-less wipe guard decisions, by closed outcome (refused_prior_files, probe_unsupported, probe_failed)"),
	); err != nil {
		return fmt.Errorf("register CanonicalFilelessWipeGuard counter: %w", err)
	}
	return nil
}

// --- Consolidated from instruments_generation_retention.go (issue #13610). ---

// searchIndexPartitionReindexBuckets span a sub-second lock skip up to a
// 30-minute default REINDEX timeout and 1-hour ceiling (#11944 Stage 2).
var searchIndexPartitionReindexBuckets = []float64{0.1, 0.5, 1, 5, 15, 30, 60, 120, 300, 600, 1200, 1800, 3600}

// generationRetentionPhaseBuckets span a sub-millisecond catalog check to a
// multi-minute prune. A phase or lock hold past 10 s is the #7279 symptom: a
// concurrent fact insert into a locked scope waits that long.
var generationRetentionPhaseBuckets = []float64{0.001, 0.01, 0.05, 0.1, 0.5, 1, 5, 10, 30, 60, 300}

// generationRetentionSearchIndexBatchBuckets span one pass's search index
// pre-delete batch count (#7427): two batches drain an empty generation's
// tables, and the default 2,000,000-row cap is about 100 full batches.
var generationRetentionSearchIndexBatchBuckets = []float64{1, 2, 4, 8, 16, 32, 64, 128, 256, 512}

// generationRetentionPredrainedRowBuckets span one pass's predrained rows
// for generations it did not prune (#10677): a single bounded page (about
// 100 rows) up to a full row-cap drain (500,000 rows by default).
var generationRetentionPredrainedRowBuckets = []float64{1, 10, 100, 1000, 10000, 100000, 500000, 1000000}

// SpanGenerationRetentionExpiredReport wraps one expired-generations
// live-signal report read (#7585 PR3): the lock-free SELECT plus the
// in-memory evaluation. The span carries the report counts; each
// expired-but-blocked generation adds one
// generation_retention.expired_blocked event carrying its scope_id,
// generation_id, reason, and age. Scope and generation identifiers stay
// in span events and structured logs, never in metric labels.
const SpanGenerationRetentionExpiredReport = "generation_retention.expired_report"

// GenerationRetentionExpiredBlockedEvent is the span event one
// expired-but-blocked generation adds to the expired-report span.
const GenerationRetentionExpiredBlockedEvent = "generation_retention.expired_blocked"

// SpanGenerationRetentionRelationshipSweep wraps one relationship retention
// pass (#10823): the orphan census and, when deletes are enabled, the committed
// batches. The span carries the pass counts; each committed batch adds one
// generation_retention.relationship_batch event with its row counts. Generation
// identifiers stay out of span attributes and metric labels.
const SpanGenerationRetentionRelationshipSweep = "generation_retention.relationship_sweep"

// GenerationRetentionRelationshipBatchEvent is the span event one committed
// relationship retention batch adds to the sweep span.
const GenerationRetentionRelationshipBatchEvent = "generation_retention.relationship_batch"

// SpanGenerationRetentionContainerImageSupportSweep wraps one container-image
// support retention pass (#12152): the unreferenced-set census and, when
// deletes are enabled, the committed batches. Set identifiers stay out of span
// attributes and metric labels.
const SpanGenerationRetentionContainerImageSupportSweep = "generation_retention.container_image_support_sweep"

// GenerationRetentionContainerImageSupportBatchEvent is the span event one
// committed container-image support retention batch adds to the sweep span.
const GenerationRetentionContainerImageSupportBatchEvent = "generation_retention.container_image_support_batch"

// registerGenerationRetentionPhaseInstruments registers the per-phase,
// scope-lock-hold and search index pre-delete batch histograms of the
// generation retention cycle, the search index orphan census gauge and
// swept-rows counter (#7427 PR2), and the relationship retention census gauge
// and sweep counters (#10823), on inst.
func registerGenerationRetentionPhaseInstruments(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.GenerationRetentionPhaseDuration, err = meter.Float64Histogram(
		"eshu_dp_generation_retention_phase_duration_seconds",
		metric.WithDescription("Generation retention transaction time by bounded phase"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(generationRetentionPhaseBuckets...),
	); err != nil {
		return fmt.Errorf("register GenerationRetentionPhaseDuration histogram: %w", err)
	}
	if inst.GenerationRetentionScopeLockHold, err = meter.Float64Histogram(
		"eshu_dp_generation_retention_scope_lock_hold_seconds",
		metric.WithDescription("Time one generation retention transaction held its ingestion scope row locks"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(generationRetentionPhaseBuckets...),
	); err != nil {
		return fmt.Errorf("register GenerationRetentionScopeLockHold histogram: %w", err)
	}
	if inst.GenerationRetentionSearchIndexBatches, err = meter.Int64Histogram(
		"eshu_dp_generation_retention_search_index_batches",
		metric.WithDescription("Search index pre-delete batch transactions one generation retention pass committed before its prune"),
		metric.WithUnit("{batch}"),
		metric.WithExplicitBucketBoundaries(generationRetentionSearchIndexBatchBuckets...),
	); err != nil {
		return fmt.Errorf("register GenerationRetentionSearchIndexBatches histogram: %w", err)
	}
	if inst.GenerationRetentionChunkPredeleteBatches, err = meter.Int64Histogram(
		"eshu_dp_generation_retention_chunk_predelete_batches",
		metric.WithDescription("Chunk pre-delete batch transactions one generation retention pass committed before its prune"),
		metric.WithUnit("{batch}"),
		metric.WithExplicitBucketBoundaries(generationRetentionSearchIndexBatchBuckets...),
	); err != nil {
		return fmt.Errorf("register GenerationRetentionChunkPredeleteBatches histogram: %w", err)
	}
	if inst.GenerationRetentionPredrainedOverLimitGenerations, err = meter.Int64Histogram(
		"eshu_dp_generation_retention_predrained_over_limit_generations",
		metric.WithDescription("Drain members that exceeded the row limit on own facts at the predrain read, per generation retention pass"),
		metric.WithUnit("{generation}"),
		metric.WithExplicitBucketBoundaries(generationRetentionSearchIndexBatchBuckets...),
	); err != nil {
		return fmt.Errorf("register GenerationRetentionPredrainedOverLimitGenerations histogram: %w", err)
	}
	if inst.GenerationRetentionPredrainedSkippedRows, err = meter.Int64Histogram(
		"eshu_dp_generation_retention_predrained_skipped_rows",
		metric.WithDescription("Fact and content rows the chunk pre-delete drained for generations one retention pass did not prune, per generation retention pass"),
		metric.WithUnit("{row}"),
		metric.WithExplicitBucketBoundaries(generationRetentionPredrainedRowBuckets...),
	); err != nil {
		return fmt.Errorf("register GenerationRetentionPredrainedSkippedRows histogram: %w", err)
	}
	if inst.GenerationRetentionPrunedByClass, err = meter.Int64Counter(
		"eshu_dp_generation_retention_generations_pruned_by_class_total",
		metric.WithDescription("Generations pruned by bounded retention cleanup, by closed retention class (deactivated, vuln_intel, failed, general)"),
		metric.WithUnit("{generation}"),
	); err != nil {
		return fmt.Errorf("register GenerationRetentionPrunedByClass counter: %w", err)
	}
	if inst.GenerationRetentionSupportsPredrainRows, err = meter.Int64Counter(
		"eshu_dp_generation_retention_supports_predrain_rows_total",
		metric.WithDescription("Rows deleted from supply_chain_impact_finding_supports in committed predrain batches before the prune transaction"),
		metric.WithUnit("{row}"),
	); err != nil {
		return fmt.Errorf("register GenerationRetentionSupportsPredrainRows counter: %w", err)
	}
	if inst.GenerationRetentionSupportsPredrainBatchDuration, err = meter.Float64Histogram(
		"eshu_dp_generation_retention_supports_predrain_batch_duration_seconds",
		metric.WithDescription("Duration of one committed supply_chain_impact_finding_supports predrain batch"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(generationRetentionPhaseBuckets...),
	); err != nil {
		return fmt.Errorf("register GenerationRetentionSupportsPredrainBatchDuration histogram: %w", err)
	}
	if inst.SearchIndexOrphanGenerations, err = meter.Int64Gauge(
		"eshu_dp_search_index_orphan_generations",
		metric.WithDescription("Search index (scope_id, generation_id) pairs whose scope_generations row is gone, by table, at the last orphan census"),
		metric.WithUnit("{generation}"),
	); err != nil {
		return fmt.Errorf("register SearchIndexOrphanGenerations gauge: %w", err)
	}
	if inst.SearchIndexOrphanRowsSwept, err = meter.Int64Counter(
		"eshu_dp_search_index_orphan_rows_swept_total",
		metric.WithDescription("Search index rows the orphan sweep deleted because their generation no longer exists, by table"),
		metric.WithUnit("{row}"),
	); err != nil {
		return fmt.Errorf("register SearchIndexOrphanRowsSwept counter: %w", err)
	}
	if inst.SearchIndexSupersededRowsSwept, err = meter.Int64Counter(
		"eshu_dp_search_index_superseded_rows_swept_total",
		metric.WithDescription("Search index rows the superseded sweep deleted from a still-existing superseded generation whose facts stay held, by table"),
		metric.WithUnit("{row}"),
	); err != nil {
		return fmt.Errorf("register SearchIndexSupersededRowsSwept counter: %w", err)
	}
	if inst.SearchIndexPartitionBytes, err = meter.Int64Gauge(
		"eshu_dp_search_index_partition_bytes",
		metric.WithDescription("Search index terms leaf size in bytes, by partition (p00-p63) and component (heap, index, total), at the last size census"),
		metric.WithUnit("{byte}"),
	); err != nil {
		return fmt.Errorf("register SearchIndexPartitionBytes gauge: %w", err)
	}
	if inst.SearchIndexPartitionEstimatedRows, err = meter.Int64Gauge(
		"eshu_dp_search_index_partition_estimated_rows",
		metric.WithDescription("Search index terms leaf estimated live rows (n_live_tup when positive, else reltuples), by partition (p00-p63), at the last size census"),
		metric.WithUnit("{row}"),
	); err != nil {
		return fmt.Errorf("register SearchIndexPartitionEstimatedRows gauge: %w", err)
	}
	if inst.SearchIndexPartitionBytesPerRow, err = meter.Float64Gauge(
		"eshu_dp_search_index_partition_bytes_per_row",
		metric.WithDescription("Search index terms leaf total bytes per estimated row, by partition (p00-p63), at the last size census"),
		metric.WithUnit("{byte}"),
	); err != nil {
		return fmt.Errorf("register SearchIndexPartitionBytesPerRow gauge: %w", err)
	}
	if inst.RelationshipRetentionOrphanGenerations, err = meter.Int64Gauge(
		"eshu_dp_relationship_retention_orphan_generations",
		metric.WithDescription("Distinct relationship generations no scope_generations row, active generation row or scope active pointer keeps alive, by table, at the last census (saturates at the census list limit)"),
		metric.WithUnit("{generation}"),
	); err != nil {
		return fmt.Errorf("register RelationshipRetentionOrphanGenerations gauge: %w", err)
	}
	if inst.RelationshipRetentionRowsSwept, err = meter.Int64Counter(
		"eshu_dp_relationship_retention_rows_swept_total",
		metric.WithDescription("Relationship rows the retention sweep deleted from orphan generations, by table"),
		metric.WithUnit("{row}"),
	); err != nil {
		return fmt.Errorf("register RelationshipRetentionRowsSwept counter: %w", err)
	}
	if inst.RelationshipRetentionGenerationsSkipped, err = meter.Int64Counter(
		"eshu_dp_relationship_retention_generations_skipped_total",
		metric.WithDescription("Orphan relationship generations a sweep pass left for a later pass, by reason (lock_busy, lock_timeout, ineligible)"),
		metric.WithUnit("{generation}"),
	); err != nil {
		return fmt.Errorf("register RelationshipRetentionGenerationsSkipped counter: %w", err)
	}
	if inst.RelationshipRetentionCapped, err = meter.Int64Counter(
		"eshu_dp_relationship_retention_capped_total",
		metric.WithDescription("Relationship retention sweep passes that stopped with orphans left, by cap (rows, deadline, list)"),
		metric.WithUnit("{pass}"),
	); err != nil {
		return fmt.Errorf("register RelationshipRetentionCapped counter: %w", err)
	}
	if err := registerContainerImageSupportRetentionInstruments(meter, inst); err != nil {
		return err
	}
	return registerSearchIndexPartitionReindexInstruments(meter, inst)
}

func registerSearchIndexPartitionReindexInstruments(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.SearchIndexPartitionReindexRuns, err = meter.Int64Counter(
		"eshu_dp_search_index_partition_reindex_total",
		metric.WithDescription("Automated search index terms PK reindex attempts, by partition (p00-p63) and closed outcome (reindexed, failed, skipped_lock_held, skipped_advisory_busy, skipped_stale_stats, skipped_max_index_bytes)"),
		metric.WithUnit("{run}"),
	); err != nil {
		return fmt.Errorf("register SearchIndexPartitionReindexRuns counter: %w", err)
	}
	if inst.SearchIndexPartitionReindexBytesReclaimed, err = meter.Int64Counter(
		"eshu_dp_search_index_partition_reindex_bytes_reclaimed_total",
		metric.WithDescription("PK bytes reclaimed by automated REINDEX INDEX CONCURRENTLY runs, by partition (p00-p63)"),
		metric.WithUnit("{byte}"),
	); err != nil {
		return fmt.Errorf("register SearchIndexPartitionReindexBytesReclaimed counter: %w", err)
	}
	if inst.SearchIndexPartitionReindexDuration, err = meter.Float64Histogram(
		"eshu_dp_search_index_partition_reindex_duration_seconds",
		metric.WithDescription("Wall duration of automated per-leaf search index PK reindex runs, by partition (p00-p63) and outcome"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(searchIndexPartitionReindexBuckets...),
	); err != nil {
		return fmt.Errorf("register SearchIndexPartitionReindexDuration histogram: %w", err)
	}
	return nil
}

func registerContainerImageSupportRetentionInstruments(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.RetentionContainerImageSupportUnreferencedSets, err = meter.Int64Gauge(
		"eshu_dp_retention_container_image_support_unreferenced_sets",
		metric.WithDescription("Unreferenced container-image support sets older than the grace window not referenced by active_set_id or last_set_id, at the last census (saturates at the census list limit)"),
		metric.WithUnit("{set}"),
	); err != nil {
		return fmt.Errorf("register RetentionContainerImageSupportUnreferencedSets gauge: %w", err)
	}
	if inst.RetentionContainerImageSupportRowsSwept, err = meter.Int64Counter(
		"eshu_dp_retention_container_image_support_rows_swept_total",
		metric.WithDescription("Container-image support rows the retention sweep deleted from unreferenced support sets, by table"),
		metric.WithUnit("{row}"),
	); err != nil {
		return fmt.Errorf("register RetentionContainerImageSupportRowsSwept counter: %w", err)
	}
	if inst.RetentionContainerImageSupportSetsSkipped, err = meter.Int64Counter(
		"eshu_dp_retention_container_image_support_sets_skipped_total",
		metric.WithDescription("Unreferenced container-image support sets a sweep pass left for a later pass, by reason (lock_busy, lock_timeout, ineligible)"),
		metric.WithUnit("{set}"),
	); err != nil {
		return fmt.Errorf("register RetentionContainerImageSupportSetsSkipped counter: %w", err)
	}
	if inst.RetentionContainerImageSupportCapped, err = meter.Int64Counter(
		"eshu_dp_retention_container_image_support_capped_total",
		metric.WithDescription("Container-image support retention sweep passes that stopped with unreferenced sets left, by cap (rows, deadline, list)"),
		metric.WithUnit("{pass}"),
	); err != nil {
		return fmt.Errorf("register RetentionContainerImageSupportCapped counter: %w", err)
	}
	return nil
}

// registerGenerationRetentionExpiredReportInstruments registers the
// expired-generations live-signal report instruments (#7585 PR3) on inst:
// the expired-but-blocked counter by closed blocked reason and the report
// duration histogram. The report's failures reuse the shared
// GenerationRetentionFailures counter with the expired_report_error reason,
// so no new failure instrument is registered here.
func registerGenerationRetentionExpiredReportInstruments(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.GenerationRetentionExpiredBlocked, err = meter.Int64Counter(
		"eshu_dp_generation_retention_expired_blocked_total",
		metric.WithDescription("Expired superseded generations retained by a safety exception, by closed blocked reason (active_current, live_work, retrying, dependency_pin)"),
		metric.WithUnit("{generation}"),
	); err != nil {
		return fmt.Errorf("register GenerationRetentionExpiredBlocked counter: %w", err)
	}
	if inst.GenerationRetentionExpiredReportDuration, err = meter.Float64Histogram(
		"eshu_dp_generation_retention_expired_report_duration_seconds",
		metric.WithDescription("One expired-generations live-signal report read: the lock-free SELECT plus the in-memory evaluation"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(generationRetentionPhaseBuckets...),
	); err != nil {
		return fmt.Errorf("register GenerationRetentionExpiredReportDuration histogram: %w", err)
	}
	return nil
}

// --- Consolidated from instruments_graph_id_anchor_census.go (issue #13610). ---

// registerGraphIDAnchorCensusInstruments registers the reducer's id-anchor
// census gauges, counter, and histogram on inst (#7212). The census is one
// AllNodesScan, so the reducer samples it on an interval and records the
// result after the pass; none of these instruments reads the graph on a scrape.
func registerGraphIDAnchorCensusInstruments(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.GraphIDAnchorUnreachableNodes, err = meter.Int64Gauge(
		"eshu_dp_graph_id_anchor_unreachable_nodes",
		metric.WithDescription("Snapshot of graph nodes with an id that the labeled Neo4j entity-context anchor cannot reach, from the last successful census pass; one read transaction, not a point in time, and a failed pass keeps the last good value"),
	); err != nil {
		return fmt.Errorf("register GraphIDAnchorUnreachableNodes gauge: %w", err)
	}
	if inst.GraphIDAnchorIDBearingNodes, err = meter.Int64Gauge(
		"eshu_dp_graph_id_anchor_id_bearing_nodes",
		metric.WithDescription("Snapshot of graph nodes that carry an id, from the same successful id-anchor census pass as the unreachable-nodes gauge; zero unreachable nodes proves the invariant only while this gauge is above zero, because an empty graph also reads zero unreachable, and a failed pass keeps the last good value"),
	); err != nil {
		return fmt.Errorf("register GraphIDAnchorIDBearingNodes gauge: %w", err)
	}
	if inst.GraphIDAnchorCensusLastSuccess, err = meter.Int64Gauge(
		"eshu_dp_graph_id_anchor_census_last_success_unixtime",
		metric.WithDescription("Unix second of the last successful id-anchor census pass; time() minus this gauge is the age of the unreachable-nodes snapshot"),
	); err != nil {
		return fmt.Errorf("register GraphIDAnchorCensusLastSuccess gauge: %w", err)
	}
	if inst.GraphIDAnchorCensusPasses, err = meter.Int64Counter(
		"eshu_dp_graph_id_anchor_census_passes_total",
		metric.WithDescription("Id-anchor census passes by outcome (ok, failed)"),
	); err != nil {
		return fmt.Errorf("register GraphIDAnchorCensusPasses counter: %w", err)
	}
	if inst.GraphIDAnchorCensusDuration, err = meter.Float64Histogram(
		"eshu_dp_graph_id_anchor_census_duration_seconds",
		metric.WithDescription("Wall time of one id-anchor census pass, by outcome"),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(0.1, 0.5, 1, 2, 5, 10, 30, 60, 120),
	); err != nil {
		return fmt.Errorf("register GraphIDAnchorCensusDuration histogram: %w", err)
	}
	return nil
}

// --- Consolidated from instruments_query_read_cache.go (issue #13610). ---

// Closed route family values for query read-cache telemetry (#12490).
const (
	QueryReadCacheFamilySecurity       = "security"
	QueryReadCacheFamilyCloudResources = "cloud_resources"
	QueryReadCacheFamilySupplyChain    = "supply_chain"
	QueryReadCacheFamilyStatus         = "status"
)

// Closed request outcome values for eshu_dp_query_read_cache_requests_total (#12490).
const (
	QueryReadCacheOutcomeHit         = "hit"
	QueryReadCacheOutcomeNotModified = "not_modified"
	QueryReadCacheOutcomeMiss        = "miss"
	QueryReadCacheOutcomeCoalesced   = "coalesced"
	QueryReadCacheOutcomeBypass      = "bypass"
	QueryReadCacheOutcomeCanceled    = "canceled"
	QueryReadCacheOutcomeError       = "error"
)

// Closed eviction reason values for eshu_dp_query_read_cache_evictions_total (#12490).
const (
	QueryReadCacheEvictionExpired  = "expired"
	QueryReadCacheEvictionCapacity = "capacity"
	QueryReadCacheEvictionPurge    = "purge"
)

// AttrQueryReadCacheFamily returns the bounded route-family attribute for query
// read-cache counters (#12490). v must be one of the closed
// QueryReadCacheFamily* constants.
func AttrQueryReadCacheFamily(v string) attribute.KeyValue {
	return attribute.String(MetricDimensionOwnershipFamily, v)
}

// registerQueryReadCache appends SpanQueryReadCache to the frozen span list.
func registerQueryReadCache() {
	spanNames = append(spanNames, SpanQueryReadCache)
}

// registerQueryReadCacheInstruments registers the #12490 query read-cache
// counters and gauges on inst.
func registerQueryReadCacheInstruments(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.QueryReadCacheRequests, err = meter.Int64Counter(
		"eshu_dp_query_read_cache_requests_total",
		metric.WithDescription("Query read-cache middleware request outcomes by closed route family (security, cloud_resources, supply_chain, status) and outcome (hit, not_modified, miss, coalesced, bypass, canceled, error)"),
		metric.WithUnit("{request}"),
	); err != nil {
		return fmt.Errorf("register QueryReadCacheRequests counter: %w", err)
	}
	if inst.QueryReadCacheEvictions, err = meter.Int64Counter(
		"eshu_dp_query_read_cache_evictions_total",
		metric.WithDescription("Query read-cache entry evictions by closed route family and reason (expired, capacity, purge)"),
		metric.WithUnit("{entry}"),
	); err != nil {
		return fmt.Errorf("register QueryReadCacheEvictions counter: %w", err)
	}
	if inst.QueryReadCacheEntries, err = meter.Int64Gauge(
		"eshu_dp_query_read_cache_entries",
		metric.WithDescription("Current number of live entries stored in the query read cache"),
		metric.WithUnit("{entry}"),
	); err != nil {
		return fmt.Errorf("register QueryReadCacheEntries gauge: %w", err)
	}
	if inst.QueryReadCacheBytes, err = meter.Int64Gauge(
		"eshu_dp_query_read_cache_bytes",
		metric.WithDescription("Current cached payload byte footprint stored in the query read cache"),
		metric.WithUnit("By"),
	); err != nil {
		return fmt.Errorf("register QueryReadCacheBytes gauge: %w", err)
	}
	return nil
}

// RecordQueryReadCacheRequest records one query read-cache request outcome for
// a closed route family and outcome. Nil instruments are a no-op.
func (i *Instruments) RecordQueryReadCacheRequest(ctx context.Context, family, outcome string) {
	if i == nil || i.QueryReadCacheRequests == nil {
		return
	}
	i.QueryReadCacheRequests.Add(ctx, 1, metric.WithAttributes(
		AttrQueryReadCacheFamily(family),
		AttrOutcome(outcome),
	))
}

// RecordQueryReadCacheEviction records count evicted entries for a closed route
// family and reason. Nil instruments or non-positive counts are a no-op.
func (i *Instruments) RecordQueryReadCacheEviction(ctx context.Context, family, reason string, count int64) {
	if i == nil || i.QueryReadCacheEvictions == nil || count <= 0 {
		return
	}
	i.QueryReadCacheEvictions.Add(ctx, count, metric.WithAttributes(
		AttrQueryReadCacheFamily(family),
		AttrReason(reason),
	))
}

// RecordQueryReadCacheSize updates the current query read-cache entry count and
// payload byte footprint gauges. Negative counts are clamped to zero.
func (i *Instruments) RecordQueryReadCacheSize(ctx context.Context, entries, bytes int64) {
	if i == nil {
		return
	}
	if i.QueryReadCacheEntries != nil {
		i.QueryReadCacheEntries.Record(ctx, max(entries, 0))
	}
	if i.QueryReadCacheBytes != nil {
		i.QueryReadCacheBytes.Record(ctx, max(bytes, 0))
	}
}

// --- Consolidated from instruments_search_document_supersede.go (issue #13610). ---

// registerSearchDocumentGenerationSuperseded registers the search-document
// abandon counter (#7458) on inst. It is separate from
// eshu_dp_superseded_generation_fence_total because that counter's contract is
// projector failure_class values, and an abandoned search-document projection
// carries no failure class: a routine supersede is acked succeeded.
func registerSearchDocumentGenerationSuperseded(meter metric.Meter, inst *Instruments) error {
	var err error
	if inst.SearchDocumentGenerationSuperseded, err = meter.Int64Counter(
		"eshu_dp_search_document_generation_superseded_total",
		metric.WithDescription("Search-document projections abandoned because their generation was superseded, by phase (page, finalize)"),
	); err != nil {
		return fmt.Errorf("register SearchDocumentGenerationSuperseded counter: %w", err)
	}
	return nil
}
