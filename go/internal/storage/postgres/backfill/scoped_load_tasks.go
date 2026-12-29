// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package backfill

import (
	"context"
	"errors"
	"log"
	"sort"

	relationships "github.com/eshu-hq/eshu/go/internal/contract/relationship"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/telemetry"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"
)

// deferredScopedRepoIDChunkSize keeps the repo-id self-exclusion arm bounded for
// oversized catalogs without multiplying the representative 896-repository
// corpus into repeated per-scope scans.
const deferredScopedRepoIDChunkSize = 1024

type deferredScopedFactLoadTask struct {
	partition ScopeGenerationPartition
	params    DeferredScopedFactQueryParams
}

func mergeDeferredScopedTaskFacts(perTask [][]facts.Envelope) []facts.Envelope {
	total := 0
	for _, envelopes := range perTask {
		total += len(envelopes)
	}
	if total == 0 {
		return nil
	}
	seen := make(map[string]struct{}, total)
	merged := make([]facts.Envelope, 0, total)
	for _, envelopes := range perTask {
		for _, envelope := range envelopes {
			if envelope.FactID != "" {
				if _, ok := seen[envelope.FactID]; ok {
					continue
				}
				seen[envelope.FactID] = struct{}{}
			}
			merged = append(merged, envelope)
		}
	}
	return merged
}

func buildDeferredScopedFactLoadTasks(
	partitions []ScopeGenerationPartition,
	params DeferredScopedFactQueryParams,
) []deferredScopedFactLoadTask {
	tasks := make([]deferredScopedFactLoadTask, 0, len(partitions))
	for _, partition := range partitions {
		repoIDValues := []string(params.RepoIDValues)
		repoIDReferenceKeys := []string(DeferredRepoIDReferenceKeys(params.RepoIDValues, params.RepoIDReferenceKey))
		if len(repoIDValues) == 0 {
			tasks = append(tasks, deferredScopedFactLoadTask{partition: partition, params: params})
			continue
		}
		for start := 0; start < len(repoIDValues); start += deferredScopedRepoIDChunkSize {
			end := start + deferredScopedRepoIDChunkSize
			if end > len(repoIDValues) {
				end = len(repoIDValues)
			}
			taskParams := DeferredScopedFactQueryParams{
				RepoIDValues:       array.StringArray(repoIDValues[start:end]),
				RepoIDReferenceKey: array.StringArray(repoIDReferenceKeys[start:end]),
			}
			if start == 0 {
				taskParams.NonRepoIDLike = params.NonRepoIDLike
			} else {
				taskParams.NonRepoIDLike = array.StringArray{}
			}
			tasks = append(tasks, deferredScopedFactLoadTask{
				partition: partition,
				params:    taskParams,
			})
		}
	}
	return tasks
}

// FactLoadBudgetExceededReason is the closed reason label for a partition
// parked on the fact-load budget (#11536). The obligation hold reason, the
// targeted-maintenance error reason, and the park counter's reason label
// all carry this value, so an operator can join the three signals. It is a
// retryable classification, never a fatal one: the parked partition keeps
// no readiness and no memo row, so a later pass reloads it once it fits
// (or times in) under the budget.
const FactLoadBudgetExceededReason = "fact_load_budget_exceeded"

// PartitionLoadPark is the typed degraded state of a deferred scoped fact
// load whose budget breached on one or more partitions (#11536). A parked
// partition's facts are excluded from the load, and the partition receives
// no readiness publication, no memo row, and no reopen skip-set credit
// this pass — the phase-two withheld-fan-in discipline of
// PhaseTwoDegraded, per partition rather than whole-pass, so healthy
// siblings commit normally. A nil park means no partition parked.
type PartitionLoadPark struct {
	// Partitions are the parked (scope_id, generation_id) partitions,
	// sorted by (scope_id, generation_id) with duplicates removed.
	Partitions []ScopeGenerationPartition
}

// Contains reports whether partition parked in this load.
func (p *PartitionLoadPark) Contains(partition ScopeGenerationPartition) bool {
	if p == nil {
		return false
	}
	for _, parked := range p.Partitions {
		if parked == partition {
			return true
		}
	}
	return false
}

// Empty reports whether no partition parked.
func (p *PartitionLoadPark) Empty() bool { return p == nil || len(p.Partitions) == 0 }

// isFactLoadBudgetParkError reports whether a per-partition load error
// parks its partition instead of failing the pass. Two shapes map onto
// the same budget sentinel across this package's loaders, and both park:
//
//   - a byte-budget breach: the error satisfies errors.Is against
//     ErrRelationshipFactLoadBudgetExceeded (the streaming and keyed
//     loaders return it when a partition's raw payload bytes exceed the
//     budget, and the timeout mapping in backfillTimeoutExceeded wraps
//     it too);
//   - a statement timeout on the deferred per-partition query: that query
//     runs under the 120s statement_timeout guard and returns the raw
//     SQLSTATE 57014 cancel instead of the sentinel, so isBackfillTimeoutError
//     classifies it here.
//
// A canceled or deadlined worker context (caller shutdown, caller deadline,
// or groupCtx canceled after a sibling latched a non-budget error — which
// pgx/PostgreSQL can surface as SQLSTATE 57014) never parks: parking on a
// canceled context would misreport a shutdown or sibling abort as a budget
// breach. Plain context.Canceled is not a timeout under either shape.
func isFactLoadBudgetParkError(ctx context.Context, err error) bool {
	if err == nil || ctx.Err() != nil {
		return false
	}
	return errors.Is(err, ErrRelationshipFactLoadBudgetExceeded) || isBackfillTimeoutError(err)
}

// recordPartitionPark emits the three operator signals for one newly
// parked partition: the reason-labeled counter (no scope cardinality on
// the metric), a span event naming the partition (span events are the
// trace-side identity, like partition_load_failed), and the structured
// log line the on-call greps for the scope. It runs under the fan-out's
// parked-set mutex, once per partition, so the counter increments once
// per parked partition however many query tasks the partition split into.
func recordPartitionPark(
	ctx context.Context,
	span trace.Span,
	instruments *telemetry.Instruments,
	partition ScopeGenerationPartition,
	err error,
) {
	if instruments != nil && instruments.DeferredBackfillPartitionsParked != nil {
		instruments.DeferredBackfillPartitionsParked.Add(ctx, 1,
			metric.WithAttributes(attribute.String("reason", FactLoadBudgetExceededReason)))
	}
	span.AddEvent("partition_load_parked", trace.WithAttributes(
		attribute.String("scope_id", partition.ScopeID),
		attribute.String("generation_id", partition.GenerationID),
		attribute.String("reason", FactLoadBudgetExceededReason),
	))
	log.Printf(
		"deferred_backfill_partition_parked scope_id=%q generation_id=%q reason=%q error=%q",
		partition.ScopeID, partition.GenerationID, FactLoadBudgetExceededReason, err,
	)
}

// sortedPark builds the exported park view from the fan-out's set. The
// set insertion is the dedupe: a partition split into several query
// tasks parks once.
func sortedPark(set map[ScopeGenerationPartition]struct{}) *PartitionLoadPark {
	if len(set) == 0 {
		return nil
	}
	park := &PartitionLoadPark{Partitions: make([]ScopeGenerationPartition, 0, len(set))}
	for partition := range set {
		park.Partitions = append(park.Partitions, partition)
	}
	sort.Slice(park.Partitions, func(i, j int) bool {
		if park.Partitions[i].ScopeID != park.Partitions[j].ScopeID {
			return park.Partitions[i].ScopeID < park.Partitions[j].ScopeID
		}
		return park.Partitions[i].GenerationID < park.Partitions[j].GenerationID
	})
	return park
}

// excludeParkedFromSnapshotAndSkipSet removes parked partitions from the
// two channels through which a partition could otherwise be published or
// credited this pass: a scope missing from snapshotGenerations is skipped
// by both the batch guard and the fan-in guard (#3725), so its
// contributions never reach publication; and a partition missing from the
// memo skip-set earns no reopen-redundant credit. Parked partitions are
// memo-gate survivors, so they cannot be in the skip-set today — the
// delete keeps that invariant structural rather than incidental.
func excludeParkedFromSnapshotAndSkipSet(
	park *PartitionLoadPark,
	snapshotGenerations map[string]string,
	skippedPartitions map[ScopeGenerationPartition]struct{},
) {
	if park.Empty() {
		return
	}
	for _, partition := range park.Partitions {
		delete(snapshotGenerations, partition.ScopeID)
		delete(skippedPartitions, partition)
	}
}

// LoadDeferredScopedFactsAcrossPartitions is the legacy park-blind shape
// of LoadDeferredScopedFactsAcrossPartitionsWithPark: it discards the
// park. Only read-only test callers remain (both targeted-maintenance
// production callers — closure discovery and the main pass load — call
// LoadDeferredScopedFactsAcrossPartitionsWithPark), so discarding the park
// cannot publish a parked partition; parked facts are still excluded from
// the returned set either way.
func (s Store) LoadDeferredScopedFactsAcrossPartitions(
	ctx context.Context,
	queryer db.Queryer,
	params DeferredScopedFactQueryParams,
	partitions []ScopeGenerationPartition,
	instruments *telemetry.Instruments,
) ([]facts.Envelope, map[ScopeGenerationPartition]struct{}, error) {
	merged, skipped, _, err := s.LoadDeferredScopedFactsAcrossPartitionsWithPark(
		ctx, queryer, params, partitions, instruments)
	return merged, skipped, err
}

// LoadDeferredAnchorScopedRelationshipFacts is the legacy park-blind
// shape documented on loadDeferredAnchorScopedRelationshipFacts. The
// engine calls the park-aware core; this wrapper keeps the shipped
// signature for read-only callers. A parked partition is still excluded
// from the returned facts, snapshot, and skip-set, so a caller that
// discards the park cannot publish it.
func (s Store) LoadDeferredAnchorScopedRelationshipFacts(
	ctx context.Context,
	queryer db.Queryer,
	catalog []relationships.CatalogEntry,
	instruments *telemetry.Instruments,
) ([]facts.Envelope, map[string]string, map[ScopeGenerationPartition]struct{}, *PhaseTwoDegraded, error) {
	loaded, snapshot, skipped, degraded, _, err := s.loadDeferredAnchorScopedRelationshipFacts(
		ctx, queryer, catalog, instruments)
	return loaded, snapshot, skipped, degraded, err
}

// logParkedPassCompleted emits the completion line for a whole pass that
// parked at least one partition (#11536). It never uses the clean
// deferred_backfill_completed shape: parked_partitions names how much of
// the fleet the next pass must reconverge, while readiness_rows still
// counts the healthy siblings this pass published.
func logParkedPassCompleted(dur float64, totalEvidence int64, readinessRows int, park *PartitionLoadPark) {
	log.Printf("deferred_backfill_completed_parked evidence_facts=%d readiness_rows=%d duration_s=%.2f batch_size=%d parked_partitions=%d reason=%q",
		totalEvidence, readinessRows, dur, DeferredMaintenanceRepoBatchSize, len(park.Partitions), FactLoadBudgetExceededReason)
}

// endFactLoadBlock ends the fact_load block for a load that produced
// facts (or the empty set): clean when nothing parked, degraded with the
// parked count when the park is non-empty, so the block line never reads
// as plain success over a parked fleet (#11536).
func endFactLoadBlock(block *BlockSpan, park *PartitionLoadPark, partitions, factCount, workers int) {
	if park.Empty() {
		block.End(nil, IntAttr("partitions", partitions), IntAttr("facts", factCount), IntAttr("workers", workers))
		return
	}
	block.EndDegraded(ErrRelationshipFactLoadBudgetExceeded,
		IntAttr("partitions", partitions), IntAttr("facts", factCount), IntAttr("workers", workers),
		IntAttr("parked_partitions", len(park.Partitions)))
}
