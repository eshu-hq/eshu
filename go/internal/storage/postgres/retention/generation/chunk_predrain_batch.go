// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package generation

// This file holds one chunk pre-delete batch (#10020): the advisory
// try-lock, the eligibility re-check with the row lock, one bounded page
// delete with its content prunes, and the commit, plus the page statements
// the batch runs. The pass that drives batches lives in
// generation_retention_chunk_predrain.go.

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/coordination"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	factkeys "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/keys"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/infra/inventory"
	retentioncache "github.com/eshu-hq/eshu/go/internal/storage/postgres/retention/cache"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/retention/statements"
	indexretention "github.com/eshu-hq/eshu/go/internal/storage/postgres/search/index/retention"
)

// generationRetentionChunkPredrainLockMarker tags the predrain batch's
// eligibility re-check and row lock.
const generationRetentionChunkPredrainLockMarker = "-- retention: chunk predrain batch lock"

// ChunkPredrainLockQuery re-checks one generation's full
// prune eligibility (window, rank, live work, uncovered writer, delta base,
// same-identity witness) and locks its scope and generation rows FOR NO KEY
// UPDATE ... SKIP LOCKED. It is the shipped targeted candidate lock with
// weakened locks: the predicates are identical, so a member eligible at
// selection is still eligible here unless its row changed under it, and a
// concurrent activation or work claim that commits between the batch's
// snapshot and its row lock fails the re-check (EvalPlanQual) instead of
// being deleted under. $1 soft cutoff, $2 general minimum newer generations,
// $3 excluded ids, $4 scope ids, $5 generation ids, $6 hard-ceiling cutoff,
// $7 vuln_intel minimum newer generations, $8 deactivated cutoff, $9 failed cutoff.
var ChunkPredrainLockQuery = generationRetentionChunkPredrainLockMarker + "\n" +
	strings.ReplaceAll(statements.TargetedCandidateLock, "FOR UPDATE OF ", "FOR NO KEY UPDATE OF ")

// ChunkPredrainFailedLockQuery is the failed-class variant of
// ChunkPredrainLockQuery: it locks the target failed scope_generations row
// FOR UPDATE SKIP LOCKED while keeping ingestion_scopes FOR NO KEY UPDATE
// SKIP LOCKED (#13568). Holding FOR UPDATE on the target generation row
// blocks concurrent FK FOR KEY SHARE inserts into fact_work_items (such as
// refinalize EnqueueProjectorWork or ProjectorQueue.Enqueue) between
// recheckChunkPredrainWork and fenceFailedGenerationForPredrain so a phantom
// work row cannot be inserted and claimed before Batch 1 commits
// status='superseded', while keeping ingestion_scopes FOR NO KEY UPDATE so
// concurrent fact_records inserts on sibling generations of the same scope
// never block.
var ChunkPredrainFailedLockQuery = generationRetentionChunkPredrainLockMarker + "\n" +
	strings.Replace(
		statements.TargetedCandidateLock,
		"FOR UPDATE OF generation, scope SKIP LOCKED",
		"FOR UPDATE OF generation SKIP LOCKED\n    FOR NO KEY UPDATE OF scope SKIP LOCKED",
		1,
	)

// generationRetentionChunkPredrainWorkLockQuery is statements.LockAndRecheckCandidateWork
// weakened to FOR NO KEY UPDATE NOWAIT so a predrain batch locks
// fact_work_items in work_item_id COLLATE "C" order without blocking and
// rechecks protected work and the write-start marker before deleting any facts
// or supports (#12049).
var generationRetentionChunkPredrainWorkLockQuery = strings.Replace(
	statements.LockAndRecheckCandidateWork, "\n    FOR UPDATE NOWAIT\n", "\n    FOR NO KEY UPDATE NOWAIT\n", 1)

func init() {
	if ChunkPredrainFailedLockQuery == generationRetentionChunkPredrainLockMarker+"\n"+statements.TargetedCandidateLock {
		panic("ChunkPredrainFailedLockQuery: failed to split FOR UPDATE OF generation, scope SKIP LOCKED")
	}
	if generationRetentionChunkPredrainWorkLockQuery == statements.LockAndRecheckCandidateWork {
		panic("generationRetentionChunkPredrainWorkLockQuery: failed to weaken FOR UPDATE NOWAIT to FOR NO KEY UPDATE NOWAIT")
	}
}

// generationRetentionChunkPredrainLockTimeout bounds how long one predrain
// batch waits for a row lock another session holds. It sits below the
// server's default deadlock_timeout (1 s), so the batch, not a writer,
// gives way: the generation stays undrained for this pass and the next
// pass retries it.
const generationRetentionChunkPredrainLockTimeout = "500ms"

// generationRetentionChunkPredrainSetLockTimeout is SET LOCAL lock_timeout:
// it ends with the batch transaction and never leaks onto the pooled
// connection.
const generationRetentionChunkPredrainSetLockTimeout = `SELECT set_config('lock_timeout', $1, true)`

// ChunkPredrainStopReason names why a generation's drain ended without a
// short page. The empty reason means the batch committed and the drain
// continues.
type ChunkPredrainStopReason string

// Chunk predrain stop reasons.
const (
	// ChunkPredrainStopBusy indicates the scope's advisory lock was held.
	ChunkPredrainStopBusy ChunkPredrainStopReason = "advisory_lock_busy"
	// ChunkPredrainStopRowBusy indicates the candidate's row or work lock was busy.
	ChunkPredrainStopRowBusy ChunkPredrainStopReason = "row_lock_busy"
	// ChunkPredrainStopIneligible indicates the candidate is no longer eligible.
	ChunkPredrainStopIneligible ChunkPredrainStopReason = "ineligible"
	// ChunkPredrainStopLockTimeout is a lock wait that outlasted the
	// batch's lock_timeout (SQLSTATE 55P03): the timed-out statement
	// applied nothing and the batch transaction rolls back, so the
	// generation stays undrained and the next pass retries it.
	ChunkPredrainStopLockTimeout ChunkPredrainStopReason = "lock_timeout"
)

// ChunkPredrainBatchResult is one committed (or refused) predrain batch.
type ChunkPredrainBatchResult struct {
	Committed       bool
	Drained         bool
	Stopped         ChunkPredrainStopReason
	Chunk           ChunkCounts
	Elapsed         time.Duration
	supportsElapsed time.Duration
}

// predrainChunkedTarget drains one over-limit generation until a short page
// (it fits now), the budget runs out, a lock is busy, or the generation
// flips ineligible. Rows deleted by committed batches stay deleted; a
// generation that stops mid-drain is retried by the next pass.
func (s GenerationRetentionStore) predrainChunkedTarget(
	ctx context.Context,
	beginner db.Beginner,
	now time.Time,
	policy GenerationRetentionPolicy,
	target Candidate,
	chunkRows int,
	budget *generationRetentionChunkBudget,
	predrain *generationRetentionChunkPredrain,
) error {
	predrain.targets = append(predrain.targets, target)
	aggregate := predrain.chunks[target.GenerationID]
	for {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("generation retention: chunk predrain: %w", err)
		}
		if budget.exhausted(time.Now()) {
			break
		}
		result, err := s.PredrainChunkBatch(ctx, beginner, now, policy, target, chunkRows)
		if err != nil {
			return err
		}
		predrain.duration += result.Elapsed
		if !result.Committed {
			break
		}
		// Touched means the pass deleted rows here: an empty page commits
		// to release its locks but deletes nothing, so it neither merges
		// progress at finish nor suppresses the exclusion skip.
		if result.Chunk.rows() > 0 {
			predrain.touched[target.GenerationID] = true
		}
		predrain.batches++
		budget.batches++
		budget.rows += result.Chunk.rows()
		if result.Chunk.supportsDeleted > 0 {
			predrain.supportsRows += result.Chunk.supportsDeleted
			predrain.supportsBatches++
			predrain.supportsDuration += result.supportsElapsed
			predrain.supportsBatchDurations = append(predrain.supportsBatchDurations, result.supportsElapsed)
		}
		aggregate = aggregate.merged(result.Chunk)
		predrain.chunks[target.GenerationID] = aggregate
		if result.Drained {
			// A short or empty page means nothing remains to drain: the
			// prune transaction may admit the generation this pass.
			predrain.drained[target.GenerationID] = true
			break
		}
	}
	return nil
}

// PredrainChunkBatch runs one chunk predrain batch transaction: the
// advisory try-lock, the eligibility re-check with the row lock, one
// bounded page delete with its content prunes, and the commit. A busy lock
// or an ineligible generation rolls the batch back with nothing applied.
// A lock wait that outlasts the batch's SET LOCAL lock_timeout (SQLSTATE
// 55P03, e.g. a repo advisory lock or a page delete queued behind a writer)
// is a graceful stop with the same shape: the timed-out statement applied
// nothing and the rollback leaves the generation undrained for the next
// pass, so it must not fail the pass.
func (s GenerationRetentionStore) PredrainChunkBatch(
	ctx context.Context,
	beginner db.Beginner,
	now time.Time,
	policy GenerationRetentionPolicy,
	target Candidate,
	chunkRows int,
) (result ChunkPredrainBatchResult, err error) {
	start := time.Now()
	finish := func(result ChunkPredrainBatchResult) ChunkPredrainBatchResult {
		result.Elapsed = time.Since(start)
		return result
	}
	defer func() {
		if err != nil && coordination.IsLockNotAvailable(err) {
			result = finish(ChunkPredrainBatchResult{Stopped: ChunkPredrainStopLockTimeout})
			err = nil
		}
	}()
	tx, err := beginner.Begin(ctx)
	if err != nil {
		return ChunkPredrainBatchResult{}, fmt.Errorf("generation retention: begin chunk predrain batch: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()
	if _, err := tx.ExecContext(ctx, generationRetentionChunkPredrainSetLockTimeout, generationRetentionChunkPredrainLockTimeout); err != nil {
		return ChunkPredrainBatchResult{}, fmt.Errorf("generation retention: set chunk predrain lock_timeout: %w", err)
	}
	locked, err := indexretention.TryLockGenerations(ctx, tx, []string{target.GenerationID})
	if err != nil {
		return ChunkPredrainBatchResult{}, fmt.Errorf("generation retention: %w", err)
	}
	if !locked[target.GenerationID] {
		return finish(ChunkPredrainBatchResult{Stopped: ChunkPredrainStopBusy}), nil
	}
	if resolvedClass, stop, err := s.lockChunkPredrainTarget(ctx, tx, now, policy, target); err != nil {
		return ChunkPredrainBatchResult{}, err
	} else if stop != "" {
		return finish(ChunkPredrainBatchResult{Stopped: stop}), nil
	} else if resolvedClass != "" {
		target.RetentionClass = resolvedClass
	}
	page, err := queryChunkPage(ctx, tx, target, chunkRows)
	if err != nil {
		return ChunkPredrainBatchResult{}, err
	}
	var chunk ChunkCounts
	var supportsElapsed time.Duration
	if len(page.ids) > 0 {
		if s.BeforeChunkPredrainPage != nil {
			s.BeforeChunkPredrainPage()
		}
		// The infra repository locks derive from the generation's facts, so
		// they are taken before the page delete removes them; the orphan
		// delete after the entity prune takes the page's repos explicitly.
		if len(page.entityRepos) > 0 {
			if err := inventory.LockRepositoriesForGenerations(ctx, tx, []string{target.GenerationID}); err != nil {
				return ChunkPredrainBatchResult{}, fmt.Errorf("generation retention: lock chunk predrain repositories: %w", err)
			}
		}
		if chunk.factKeysPruned, err = factkeys.DeletePage(ctx, tx, target.ScopeID, target.GenerationID, page.ids); err != nil {
			return ChunkPredrainBatchResult{}, fmt.Errorf("generation retention: %w", err)
		}
		deleted, err := ExecRowsAffected(ctx, tx, ChunkDeleteFactsQuery, page.ids, page.families)
		if err != nil {
			return ChunkPredrainBatchResult{}, fmt.Errorf("generation retention: delete chunk predrain facts: %w", err)
		}
		chunk.FactsDeleted = deleted
		if len(page.fileRepos) > 0 {
			var refs, files, secrets int64
			if err := queryChunkPruneCounts(ctx, tx, ChunkPruneFilesQuery,
				page.fileRepos, page.filePaths, &refs, &files, &secrets); err != nil {
				return ChunkPredrainBatchResult{}, fmt.Errorf("generation retention: prune chunk predrain files: %w", err)
			}
			chunk.referencesPruned = refs
			chunk.filesPruned = files
			chunk.secretLinesPruned = secrets
		}
		if len(page.entityRepos) > 0 {
			var entities int64
			if err := queryChunkPruneCounts(ctx, tx, ChunkPruneEntitiesQuery,
				page.entityRepos, page.entityIDs, &entities); err != nil {
				return ChunkPredrainBatchResult{}, fmt.Errorf("generation retention: prune chunk predrain entities: %w", err)
			}
			chunk.entitiesPruned = entities
			mirror, err := ExecRowsAffected(ctx, tx,
				ChunkDeleteMirrorOrphansQuery, page.entityRepos)
			if err != nil {
				return ChunkPredrainBatchResult{}, fmt.Errorf("generation retention: delete chunk predrain mirror orphans: %w", err)
			}
			chunk.mirrorPruned = mirror
		}
	}
	supportsLimit := chunkRows - len(page.ids)
	supportsDrained := false
	if supportsLimit > 0 {
		if s.BeforeSupportsPredrainBatch != nil {
			s.BeforeSupportsPredrainBatch()
		}
		supportsStart := time.Now()
		supportsDeleted, err := ExecRowsAffected(ctx, tx, statements.SupportsPredrainDelete,
			target.GenerationID, supportsLimit)
		if err != nil {
			return ChunkPredrainBatchResult{}, fmt.Errorf("generation retention: delete chunk predrain supports: %w", err)
		}
		if supportsDeleted > 0 {
			chunk.supportsDeleted = supportsDeleted
			supportsElapsed = time.Since(supportsStart)
		}
		supportsDrained = supportsDeleted < int64(supportsLimit)
	}
	if chunk.rows() > 0 {
		if err := fenceFailedGenerationForPredrain(ctx, tx, target, now); err != nil {
			return ChunkPredrainBatchResult{}, err
		}
		if err := retentioncache.Invalidate(ctx, tx, target.GenerationID); err != nil {
			return ChunkPredrainBatchResult{}, fmt.Errorf("generation retention: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return ChunkPredrainBatchResult{}, fmt.Errorf("generation retention: commit chunk predrain batch: %w", err)
	}
	committed = true
	return finish(ChunkPredrainBatchResult{
		Committed:       true,
		Drained:         len(page.ids) < chunkRows && supportsDrained,
		Chunk:           chunk,
		supportsElapsed: supportsElapsed,
	}), nil
}

// ChunkPageQuery pages one over-limit generation's own
// facts oldest-first through the keyset index (#7981), returning the page's
// ids plus the content keys its doomed-key prunes need, and each fact's
// domain_family so the page delete can match the partitioned primary key
// (#13647). It stays cross-family: domain_family is returned, never
// filtered. $1 scope id, $2 generation id, $3 page bound.
const ChunkPageQuery = `-- retention: over-limit chunk page
SELECT fact.fact_id, fact.fact_kind, fact.is_tombstone,
    COALESCE(fact.payload->>'repo_id', '') AS repo_id,
    COALESCE(fact.payload->>'relative_path', '') AS relative_path,
    COALESCE(fact.payload->>'entity_id', '') AS entity_id,
    fact.domain_family
FROM fact_records AS fact
WHERE fact.scope_id = $1
  AND fact.generation_id = $2
ORDER BY fact.observed_at, fact.fact_id
LIMIT $3
`

// ChunkDeleteFactsQuery deletes exactly the paged facts by
// primary key (#7981): one PK seek per fact, never a scan, and only rows of
// the chunk's own (scope, generation). fact_records is LIST-partitioned on
// domain_family with PRIMARY KEY (domain_family, fact_id), so the delete
// matches exact (domain_family, fact_id) pairs (#13647): run-time partition
// pruning then seeks only the page's leaf primary keys, with or without
// planner statistics. A fact_id-only predicate could neither prune nor seek
// and Seq Scanned every leaf once per page. The pairs come from one unnest
// of the two parallel arrays, never two independent = ANY arrays, whose
// cross product could match a same-id fact of another family. $1 fact ids,
// $2 their domain families, index-aligned.
const ChunkDeleteFactsQuery = `-- retention: over-limit chunk fact delete
DELETE FROM fact_records
WHERE (domain_family, fact_id) IN (
    SELECT page.domain_family, page.fact_id
    FROM unnest($1::text[], $2::text[]) AS page(fact_id, domain_family)
)
`

// ChunkPruneFilesQuery prunes content file rows whose
// only live fact was in the deleted page (#7981): page keys replace the
// batch prune's generation facts, and the doomed probe keeps a key any live
// fact still names. The probe uses LEFT JOIN LATERAL (... LIMIT 1) instead of
// NOT EXISTS so PostgreSQL always seeks fact_records_file_key_idx per page key
// rather than collapsing into a Nested Loop Anti Join + Materialize over
// fact_records_code on cold planner stats or generic plans (#13742). References
// go in the same statement; secret lines follow by FK cascade and are counted
// up front from the same doomed set, since the cascade would hide them from a
// post-delete count. $1 repo ids, $2 paths, parallel page-key arrays.
const ChunkPruneFilesQuery = `-- retention: over-limit chunk file prune
WITH page_keys AS (
    SELECT DISTINCT unnest($1::text[]) AS repo_id, unnest($2::text[]) AS relative_path
),
doomed AS (
    SELECT page_key.repo_id, page_key.relative_path
    FROM page_keys AS page_key
    LEFT JOIN LATERAL (
        SELECT 1 AS found
        FROM fact_records AS retained
        WHERE retained.fact_kind = 'file' AND retained.is_tombstone = FALSE
          AND retained.domain_family = 'code'
          AND retained.payload->>'repo_id' = page_key.repo_id
          AND retained.payload->>'relative_path' = page_key.relative_path
        LIMIT 1
    ) AS live ON TRUE
    WHERE live.found IS NULL
),
doomed_secrets AS (
    SELECT count(*) AS n
    FROM content_file_secret_lines AS secret
    WHERE EXISTS (
        SELECT 1 FROM doomed AS d
        WHERE d.repo_id = secret.repo_id AND d.relative_path = secret.relative_path
    )
),
deleted_references AS (
    DELETE FROM content_file_references AS ref
    USING doomed AS d
    WHERE ref.repo_id = d.repo_id AND ref.relative_path = d.relative_path
    RETURNING 1
),
deleted_files AS (
    DELETE FROM content_files AS content
    USING doomed AS d
    WHERE content.repo_id = d.repo_id AND content.relative_path = d.relative_path
    RETURNING content.repo_id
),
invalidated_coverage_summaries AS (
    DELETE FROM repository_content_coverage_summaries AS summary
    WHERE summary.repo_id IN (SELECT DISTINCT repo_id FROM deleted_files)
)
SELECT (SELECT count(*) FROM deleted_references), (SELECT count(*) FROM deleted_files), (SELECT n FROM doomed_secrets)
`

// ChunkPruneEntitiesQuery prunes content entity rows whose
// only live fact was in the deleted page (#7981), same page-key/doomed shape
// as files. doomed is explicitly MATERIALIZED because it is referenced once by
// deleted_entities: inlining it lets PostgreSQL join page_keys against
// content_entities before the retained-fact probe, touching non-doomed
// content_entities rows on every batch (#13742). The caller locks repositories
// first and deletes mirror orphans after, the batch order. $1 repo ids, $2
// entity ids, parallel arrays.
const ChunkPruneEntitiesQuery = `-- retention: over-limit chunk entity prune
WITH page_keys AS (
    SELECT DISTINCT unnest($1::text[]) AS repo_id, unnest($2::text[]) AS entity_id
),
doomed AS MATERIALIZED (
    SELECT page_key.repo_id, page_key.entity_id
    FROM page_keys AS page_key
    LEFT JOIN LATERAL (
        SELECT 1 AS found
        FROM fact_records AS retained
        WHERE retained.fact_kind = 'content_entity' AND retained.is_tombstone = FALSE
          AND retained.domain_family = 'code'
          AND retained.payload->>'repo_id' = page_key.repo_id
          AND retained.payload->>'entity_id' = page_key.entity_id
        LIMIT 1
    ) AS live ON TRUE
    WHERE live.found IS NULL
),
deleted_entities AS (
    DELETE FROM content_entities AS entity
    USING doomed AS d
    WHERE entity.repo_id = d.repo_id AND entity.entity_id = d.entity_id
    RETURNING entity.repo_id
),
invalidated_coverage_summaries AS (
    DELETE FROM repository_content_coverage_summaries AS summary
    WHERE summary.repo_id IN (SELECT DISTINCT repo_id FROM deleted_entities)
)
SELECT count(*) FROM deleted_entities
`

// ChunkDeleteMirrorOrphansQuery drops infra mirror rows
// whose content row the chunk just deleted (#7981), scoped to the page's
// repository ids explicitly: fact-derived scoping would miss repositories
// whose entity facts drained entirely in this chunk. $1 repo ids.
const ChunkDeleteMirrorOrphansQuery = `-- retention: over-limit chunk mirror orphans
DELETE FROM infra_resource_entities AS mirror
WHERE mirror.repo_id = ANY($1::text[])
  AND NOT EXISTS (
      SELECT 1 FROM content_entities AS entity
      WHERE entity.entity_id = mirror.entity_id
  )
`

// retentionChunkPage is one fact page: the ids to delete with their
// index-aligned domain families (the partitioned primary key), and the live
// content keys (non-tombstone file and content_entity facts only, the batch
// prune's key shape) their doomed-key prunes need.
type retentionChunkPage struct {
	ids         []string
	families    []string
	fileRepos   []string
	filePaths   []string
	entityRepos []string
	entityIDs   []string
}
