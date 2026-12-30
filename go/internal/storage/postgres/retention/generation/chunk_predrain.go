// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package generation

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/retention/statements"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// This file holds the batch chunk pre-delete (#10020): every eligible
// generation with facts drains its fact and content pages in committed
// batches before the prune transaction opens — over-limit chunk targets and
// normal-batch generations alike — following the #7427 search index
// pre-delete precedent. The narrow scope lock then
// covers only the re-lock, the locked recount, the events, and the final
// whole-generation delete; no page ever drains under it.
//
// Every batch is its own transaction: it takes the generation's advisory
// lock with pg_try_advisory_xact_lock(7427, hashtext(generation_id)) — the
// same lock the search pre-delete batches and the prune's admission take —
// lock_timeout below deadlock_timeout, re-checks eligibility and locks the
// generation and scope rows in its own snapshot (`FOR NO KEY UPDATE OF
// generation, scope SKIP LOCKED` for superseded classes, and `FOR UPDATE OF
// generation SKIP LOCKED` plus `FOR NO KEY UPDATE OF scope SKIP LOCKED` for
// failed-class targets so concurrent FK `FOR KEY SHARE` work-item inserts on
// the target failed generation cannot bypass the work recheck while sibling
// generations on the same scope stay unblocked), and locks the generation's
// fact_work_items rows FOR NO KEY UPDATE NOWAIT to
// recheck protected work (including pending rows on failed generations) and
// write-start markers (#12049). A busy lock, a missed row lock, an ineligible
// generation, or a lock wait that outlasts the batch's lock_timeout (SQLSTATE
// 55P03) ends that generation's drain with no row deleted; the next pass
// retries it. Rows deleted by earlier committed batches stay deleted; for
// failed generations, Batch 1 atomically fences scope_generations (status =
// 'superseded', superseded_at = ingested_at, payload.retention_predrain_fenced
// = true) and terminal fact_work_items before commit so racing replays drop
// under EPQ, a crash resumes on the fenced row with no progress table, and a
// rolled-back prior release still prunes the row.

// generationRetentionChunkPredrainReadMarker tags the predrain's candidate
// read, so pg_stat_statements and the store's test doubles tell it apart
// from the prune transaction's own selection.
const generationRetentionChunkPredrainReadMarker = "-- retention: chunk predrain candidate read"

// ChunkPredrainReadQuery is the shipped selection with
// its FOR UPDATE ... SKIP LOCKED clauses weakened to FOR NO KEY UPDATE ...
// SKIP LOCKED, run in its own short transaction that rolls back before the
// first pre-delete batch. Like the search pre-delete's read it never blocks
// ingestion and never holds a lock across a batch.
var ChunkPredrainReadQuery = weakenedCandidateReadQuery(
	generationRetentionChunkPredrainReadMarker, statements.CandidateQuery)

// generationRetentionChunkPredrainReadWorkMemStatement is the read's work_mem
// setting, tagged so it is told apart from the prune transaction's: the
// work_mem probe observes the prune transaction only.
const generationRetentionChunkPredrainReadWorkMemStatement = WorkMemStatement + " " + generationRetentionChunkPredrainReadMarker

// generationRetentionChunkRows bounds one predrain page, and the whole
// under-lock chunk mechanism it retires: a raised BatchRowLimit must not
// turn the bounded per-cycle page into an unbounded one.
func generationRetentionChunkRows(policy GenerationRetentionPolicy) int {
	return min(policy.BatchRowLimit, defaultGenerationRetentionRowLimit)
}

// generationRetentionChunkBudget bounds one pass's chunk pre-delete: the
// rows it may delete and the wall-clock deadline. The first batch of a pass
// always runs, so every pass makes progress on its oldest over-limit
// generation. A Budget is not safe for concurrent use; one pass drains its
// generations one after another.
type generationRetentionChunkBudget struct {
	rowCap   int64
	deadline time.Time
	rows     int64
	batches  int
}

// exhausted reports whether the pass may start no further batch.
func (b *generationRetentionChunkBudget) exhausted(now time.Time) bool {
	if b.batches == 0 {
		return false
	}
	return b.rows >= b.rowCap || (!b.deadline.IsZero() && !now.Before(b.deadline))
}

// generationRetentionChunkPredrain carries one pass's chunk pre-delete into
// the prune transaction: the per-generation drained rows, which targets saw
// deletions, and the batches the pass committed, so the pass can merge them
// into its result and log any generation it then left unpruned. drained
// marks the targets a batch left with a short or empty page: fully drained,
// safe to admit. starved marks the drain-list tail the row cap or deadline
// stopped before its first batch: never attempted, must wait for the next
// pass. overLimit names the drain members that exceeded the row limit on
// own facts at read time, for the Gate-3 chunk-shape signal.
type generationRetentionChunkPredrain struct {
	targets   []Candidate
	chunks    map[string]ChunkCounts
	touched   map[string]bool
	drained   map[string]bool
	starved   map[string]bool
	overLimit map[string]bool
	// readOwnFacts is the predrain read's per-generation own-fact count,
	// taken before any batch drains. overLimitCarry adds it back for a
	// pruned generation this pass drained that was not over the limit on
	// its own facts, so the recount-plus-carry equals the pre-drain total
	// absent concurrent ledger writes between the read and the recount.
	readOwnFacts           map[string]int64
	batches                int
	duration               time.Duration
	supportsRows           int64
	supportsBatches        int
	supportsDuration       time.Duration
	supportsBatchDurations []time.Duration
}

// overLimitCarry restores the ledger-driven over-limit signal the predrain
// drained away (#10020): the prune's recount runs after the predrain deleted
// the generation's facts, so a generation over the limit only because of its
// changed-since ledger rows would recount within the limit. Adding back the
// predrain read's own-fact count makes recount-plus-carry equal the
// pre-drain total absent concurrent ledger writes between the read and the
// recount, which is what the recount saw before the batch predrain existed
// (arbiter ruling arb-7127-3d-b). Only a generation this pass drained
// carries: an untouched generation's recount still holds its full facts,
// so adding the read count back would double-count them. A generation that
// was already over the limit on its own facts at the read carries nothing:
// it took the chunk path then and reports no over-limit now.
func (cp *generationRetentionChunkPredrain) overLimitCarry(generationID string) int64 {
	if cp == nil || !cp.drained[generationID] || cp.overLimit[generationID] {
		return 0
	}
	return cp.readOwnFacts[generationID]
}

// predrainChunkedGenerations runs the pass's chunk pre-delete before the
// prune transaction opens (#10020): it reads the eligible candidates in a
// transaction it rolls back first, drops uncovered writers, delta-protected
// generations and each identity group's newest copy as the prune's planning
// does, and drains every other eligible generation oldest first in committed
// batches under the policy's row cap and deadline: over-limit chunk targets
// and normal-batch generations alike, since both hold fact volume the
// prune transaction must not cover (#10020 batch predrain). It checks the
// retention key indexes first, so a cycle the prune would refuse changes
// nothing.
func (s GenerationRetentionStore) predrainChunkedGenerations(
	ctx context.Context,
	beginner db.Beginner,
	now time.Time,
	policy GenerationRetentionPolicy,
) (*generationRetentionChunkPredrain, error) {
	if err := checkGenerationRetentionKeyIndexes(ctx, s.database); err != nil {
		return nil, err
	}
	// The candidate read runs every pass, even with zero over-limit
	// generations, and stays out of count_rows so Gate 3 keeps measuring
	// exactly the prune's own unlocked planning: the read is predrain work,
	// so its time folds into the predrain_chunk phase below. When no batch
	// commits, finish reports no predrain_chunk phase — the read was then
	// one bounded SELECT, told apart in pg_stat_statements by its marker,
	// the same exclusion the #7427 search pre-delete read already uses.
	readStart := time.Now()
	candidates, overLimit, readOwnFacts, err := s.readChunkPredrainCandidates(ctx, beginner, now, policy)
	if err != nil {
		return nil, err
	}
	readElapsed := time.Since(readStart)
	predrain := &generationRetentionChunkPredrain{
		chunks:       make(map[string]ChunkCounts),
		touched:      make(map[string]bool),
		drained:      make(map[string]bool),
		starved:      make(map[string]bool),
		readOwnFacts: readOwnFacts,
		duration:     readElapsed,
	}
	chunkRows := generationRetentionChunkRows(policy)
	budget := &generationRetentionChunkBudget{
		rowCap:   policy.ChunkPredeleteRowCap,
		deadline: time.Now().Add(policy.ChunkPredeleteDeadline),
	}
	for i := range candidates {
		if budget.exhausted(time.Now()) {
			for _, remaining := range candidates[i:] {
				predrain.starved[remaining.GenerationID] = true
			}
			break
		}
		if overLimit[candidates[i].GenerationID] {
			if predrain.overLimit == nil {
				predrain.overLimit = make(map[string]bool)
			}
			predrain.overLimit[candidates[i].GenerationID] = true
		}
		if err := s.predrainChunkedTarget(ctx, beginner, now, policy, candidates[i], chunkRows, budget, predrain); err != nil {
			return nil, err
		}
	}
	return predrain, nil
}

// readChunkPredrainCandidates runs the predrain's candidate read in its own
// transaction and rolls it back before returning, releasing the selection's
// row locks. It mirrors selectPrunableCandidates' unlocked planning —
// uncovered and delta-protected members never drain and the witness retains
// each identity group's newest copy — but drains every other eligible
// member with facts still present, oldest first, instead of only the
// over-limit ones: the fact volume of a normal batch belongs pre-Begin just
// like a chunk page (#10020 batch predrain). It never tallies: the prune's
// own selection reports every skip again on the post-drain facts. The
// returned over-limit set names the drain members that exceeded the row
// limit on own facts at read time, for the Gate-3 chunk-shape signal.
func (s GenerationRetentionStore) readChunkPredrainCandidates(
	ctx context.Context,
	beginner db.Beginner,
	now time.Time,
	policy GenerationRetentionPolicy,
) ([]Candidate, map[string]bool, map[string]int64, error) {
	tx, err := beginner.Begin(ctx)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("generation retention: begin chunk predrain candidate read: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, generationRetentionChunkPredrainReadWorkMemStatement); err != nil {
		return nil, nil, nil, fmt.Errorf("generation retention: set chunk predrain candidate read work_mem: %w", err)
	}
	rows, err := tx.QueryContext(ctx, ChunkPredrainReadQuery, policy.CandidateQueryArgs(now)...)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("generation retention: read chunk predrain candidates: %w", err)
	}
	candidates, err := ScanCandidates(rows)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("generation retention: read chunk predrain candidates: %w", err)
	}
	sortRetentionCandidatesOldestFirst(candidates)
	prunable := candidates[:0]
	for _, candidate := range candidates {
		if !candidate.Uncovered && !candidate.DeltaProtected {
			prunable = append(prunable, candidate)
		}
	}
	prunable, _ = dropNewestSameIdentityPerBatch(prunable)
	ownFacts, err := s.prescreenOwnFacts(ctx, tx, prunable)
	if err != nil {
		return nil, nil, nil, err
	}
	rowLimit := int64(policy.BatchRowLimit)
	drain := make([]Candidate, 0, len(prunable))
	overLimit := make(map[string]bool)
	for _, candidate := range prunable {
		facts := ownFacts[candidate.GenerationID]
		if facts > rowLimit {
			overLimit[candidate.GenerationID] = true
		}
		if facts > 0 {
			drain = append(drain, candidate)
		}
	}
	return drain, overLimit, ownFacts, nil
}

// excludeChunkTarget drops a still-over-limit chunk target instead of
// draining a page under the scope lock (#10020): its presence after the
// predrain means the predrain did not finish it this pass, so it waits for
// the next pass rather than holding the lock for a page drain. A target the
// predrain touched reports its drained rows with the row_limit_chunked skip
// at finish; an untouched one reports the skip here.
func (cp *generationRetentionChunkPredrain) excludeChunkTarget(
	chunkTarget *Candidate,
	result *GenerationRetentionResult,
) {
	if chunkTarget == nil {
		return
	}
	if !cp.touched[chunkTarget.GenerationID] {
		result.Skipped[ChunkedProgressSkippedReason]++
	}
}

// excludeUndrainedCandidates drops the provisionally selected candidates
// the predrain did not finish this pass: a touched-but-unfinished
// generation, and a drain-list tail the row cap or deadline starved before
// its first batch, both still hold fact volume the prune must not cover, so
// they wait for the next pass like an unfinished chunk target. Generations
// the predrain stopped on for other reasons on the first batch (lock busy,
// timed out, ineligible) keep the status-quo path and are admitted: their
// rows were never touched pre-Begin, and the re-lock stays the backstop.
// A dropped generation whose committed batches already reported rows merges
// through finish without a second tally here; a dropped generation with no
// committed rows tallies the deferral here, so every deferred generation is
// reported exactly once and never silently.
func (cp *generationRetentionChunkPredrain) excludeUndrainedCandidates(
	candidates []Candidate,
	result *GenerationRetentionResult,
) []Candidate {
	kept := candidates[:0]
	for _, candidate := range candidates {
		id := candidate.GenerationID
		if cp.drained[id] || (!cp.touched[id] && !cp.starved[id]) {
			kept = append(kept, candidate)
			continue
		}
		if cp.chunks[id].rows() == 0 {
			result.Skipped[ChunkedProgressSkippedReason]++
		}
	}
	return kept
}

// eventCounts returns the per-generation event row counts with each pruned
// generation's predrained chunk rows added: the recount under the lock runs
// after the predrain and sees those tables smaller, so without this a
// pruned generation's retention event would record 0 rows the counter
// (finish) still adds. It copies every inner map it changes; generations
// this pass did not prune are left to finish, which reports them without
// events.
func (cp *generationRetentionChunkPredrain) eventCounts(
	perGeneration map[string]map[string]int64,
) map[string]map[string]int64 {
	out := make(map[string]map[string]int64, len(perGeneration))
	for generationID, tables := range perGeneration {
		out[generationID] = tables
	}
	for generationID, chunk := range cp.chunks {
		tables, ok := out[generationID]
		if !ok {
			continue
		}
		changed := make(map[string]int64, len(tables)+7)
		for table, rows := range tables {
			changed[table] = rows
		}
		changed["fact_records"] += chunk.FactsDeleted
		if chunk.supportsDeleted > 0 {
			changed["supply_chain_impact_finding_supports"] += chunk.supportsDeleted
		}
		changed["content_files"] += chunk.filesPruned
		changed["content_file_secret_lines"] += chunk.secretLinesPruned
		changed["content_file_references"] += chunk.referencesPruned
		changed["content_entities"] += chunk.entitiesPruned
		changed["infra_resource_entities"] += chunk.mirrorPruned
		for table, rows := range chunk.factKeysPruned {
			changed[table] += rows
		}
		out[generationID] = changed
	}
	return out
}

// finish merges the predrained rows into RowsPruned once pruneCandidates
// has rebuilt it from the batch counts. Rows of generations the prune
// removed sit in their events too (eventCounts); rows predrained for a
// generation this pass did not prune merge with the row_limit_chunked skip
// instead, because no event is written for it. It folds the pass's batch
// count and phase time, and logs every touched generation the prune did
// not then remove: its predrained rows are already gone, which is harmless
// for a terminal superseded generation, and a later pass prunes the rest.
func (cp *generationRetentionChunkPredrain) finish(
	ctx context.Context,
	logger *slog.Logger,
	result *GenerationRetentionResult,
	pruned []Candidate,
	now time.Time,
) {
	prunedIDs := make(map[string]bool, len(pruned))
	for _, candidate := range pruned {
		prunedIDs[candidate.GenerationID] = true
	}
	byID := make(map[string]Candidate, len(cp.targets))
	for _, target := range cp.targets {
		byID[target.GenerationID] = target
	}
	for generationID, chunk := range cp.chunks {
		if chunk.rows() == 0 {
			continue
		}
		if prunedIDs[generationID] {
			result.RowsPruned["fact_records"] += chunk.FactsDeleted
			if chunk.supportsDeleted > 0 {
				result.RowsPruned["supply_chain_impact_finding_supports"] += chunk.supportsDeleted
			}
			result.RowsPruned["content_files"] += chunk.filesPruned
			result.RowsPruned["content_file_references"] += chunk.referencesPruned
			result.RowsPruned["content_entities"] += chunk.entitiesPruned
			result.RowsPruned["infra_resource_entities"] += chunk.mirrorPruned
			result.RowsPruned["content_file_secret_lines"] += chunk.secretLinesPruned
			if result.FactKeyRowsCounted == nil {
				result.FactKeyRowsCounted = make(map[string]int64, len(chunk.factKeysPruned))
			}
			if result.FactKeyRowsPruned == nil {
				result.FactKeyRowsPruned = make(map[string]int64, len(chunk.factKeysPruned))
			}
			for table, rows := range chunk.factKeysPruned {
				result.RowsPruned[table] += rows
				result.FactKeyRowsCounted[table] += rows
				result.FactKeyRowsPruned[table] += rows
			}
			continue
		}
		if target, ok := byID[generationID]; ok {
			mergeChunkProgress(result, target, chunk, now)
		}
	}
	result.ChunkPredeleteBatches = cp.batches
	result.SupportsPredrainRows = cp.supportsRows
	result.SupportsPredrainBatches = cp.supportsBatches
	result.SupportsPredrainDuration = cp.supportsDuration
	result.SupportsPredrainBatchDurations = cp.supportsBatchDurations
	for generationID := range cp.overLimit {
		if cp.touched[generationID] {
			result.PredrainedOverLimitGenerations++
		}
	}
	if cp.batches > 0 {
		result.PhaseDurations[GenerationRetentionPhasePredrainChunk] += cp.duration
	}
	if logger == nil {
		return
	}
	for _, target := range cp.targets {
		if !cp.touched[target.GenerationID] || prunedIDs[target.GenerationID] {
			continue
		}
		logger.InfoContext(ctx, "generation retention chunk pre-deleted generation left for a later pass",
			slog.String(telemetry.LogKeyScopeID, target.ScopeID),
			slog.String(telemetry.LogKeyGenerationID, target.GenerationID),
			telemetry.PhaseAttr(telemetry.PhaseReduction),
		)
	}
}
